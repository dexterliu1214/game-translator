//go:build windows

package windows

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"game-translator/internal/core"
	"game-translator/internal/platform"
)

// Persistent hidden PowerShell worker calling Windows 10/11 built-in WinRT Windows.Media.Ocr.
// Keeps WinRT types loaded in memory so each OCR scan completes in ~40-90ms with zero external dependencies.
const psOCRWorkerScript = `
$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType=WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType=WindowsRuntime]

$asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`1" + `'
})[0]

function Await-WinRT($WinRtTask, $ResultType) {
    $netTask = $asTaskGeneric.MakeGenericMethod($ResultType).Invoke($null, @($WinRtTask))
    $netTask.Wait(-1) | Out-Null
    return $netTask.Result
}

$engineCache = @{}

function Get-OcrEngine($langTag) {
    if ($engineCache.ContainsKey($langTag)) {
        return $engineCache[$langTag]
    }
    $eng = $null
    if ($langTag -and $langTag -ne 'auto') {
        try {
            $lang = [Windows.Globalization.Language]::new($langTag)
            if ([Windows.Media.Ocr.OcrEngine]::IsLanguageSupported($lang)) {
                $eng = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage($lang)
            }
        } catch {}
    }
    if ($null -eq $eng) {
        $eng = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
    }
    if ($null -ne $eng) {
        $engineCache[$langTag] = $eng
    }
    return $eng
}

Write-Output '{"ready":true}'

while ($true) {
    $line = [Console]::In.ReadLine()
    if ($null -eq $line) { break }
    $line = $line.Trim()
    if ($line -eq '') { continue }
    if ($line -eq 'QUIT') { break }

    try {
        $req = $line | ConvertFrom-Json
        $imgPath = $req.path
        $langTag = $req.lang

        $engine = Get-OcrEngine $langTag
        if ($null -eq $engine) {
            $errObj = @{ error = 'Windows 尚未安裝對應的 OCR 語言包，請至「設定 → 時間與語言 → 語言」新增語言' }
            Write-Output ($errObj | ConvertTo-Json -Compress)
            continue
        }

        $file = Await-WinRT ([Windows.Storage.StorageFile]::GetFileFromPathAsync($imgPath)) ([Windows.Storage.StorageFile])
        $stream = Await-WinRT ($file.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
        $decoder = Await-WinRT ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
        $bitmap = Await-WinRT ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
        $ocrResult = Await-WinRT ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])

        $boxes = New-Object System.Collections.ArrayList
        foreach ($ocrLine in $ocrResult.Lines) {
            if ($ocrLine.Words.Count -eq 0) { continue }
            $minX = [double]::MaxValue
            $minY = [double]::MaxValue
            $maxX = 0.0
            $maxY = 0.0
            foreach ($w in $ocrLine.Words) {
                $r = $w.BoundingRect
                if ($r.X -lt $minX) { $minX = $r.X }
                if ($r.Y -lt $minY) { $minY = $r.Y }
                if (($r.X + $r.Width) -gt $maxX) { $maxX = $r.X + $r.Width }
                if (($r.Y + $r.Height) -gt $maxY) { $maxY = $r.Y + $r.Height }
            }
            if ($maxX -gt $minX -and $maxY -gt $minY) {
                $null = $boxes.Add(@{
                    text = $ocrLine.Text
                    x    = $minX
                    y    = $minY
                    w    = ($maxX - $minX)
                    h    = ($maxY - $minY)
                })
            }
        }

        $stream.Dispose()
        $bitmap.Dispose()

        $outObj = @{ boxes = $boxes }
        Write-Output ($outObj | ConvertTo-Json -Depth 4 -Compress)
    } catch {
        $errObj = @{ error = $_.Exception.Message }
        Write-Output ($errObj | ConvertTo-Json -Compress)
    }
}
`

type winOCRWorker struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     *bufio.Scanner
	scriptPath string
	tempBMP    string
}

type winOCRRequest struct {
	Path string `json:"path"`
	Lang string `json:"lang"`
}

type winOCRBoxJSON struct {
	Text string  `json:"text"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
}

type winOCRResponse struct {
	Ready bool            `json:"ready"`
	Boxes []winOCRBoxJSON `json:"boxes"`
	Error string          `json:"error"`
}

func newWinOCRWorker() *winOCRWorker {
	tmpDir := os.TempDir()
	return &winOCRWorker{
		scriptPath: filepath.Join(tmpDir, "gametranslator_ocr_worker.ps1"),
		tempBMP:    filepath.Join(tmpDir, "gametranslator_capture.bmp"),
	}
}

func (w *winOCRWorker) ensureStartedLocked() error {
	if w.cmd != nil && w.cmd.Process != nil && w.cmd.ProcessState == nil {
		return nil
	}
	if err := os.WriteFile(w.scriptPath, []byte(psOCRWorkerScript), 0600); err != nil {
		return fmt.Errorf("write OCR worker script: %w", err)
	}

	cmd := exec.Command("powershell.exe",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", w.scriptPath,
	)
	// CREATE_NO_WINDOW (0x08000000) prevents any console flash.
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000,
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Windows OCR worker: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	// Wait for {"ready":true} banner.
	if !scanner.Scan() {
		_ = cmd.Process.Kill()
		return errors.New("Windows OCR worker 啟動失敗")
	}

	w.cmd = cmd
	w.stdin = stdin
	w.stdout = scanner
	return nil
}

func (w *winOCRWorker) recognizeBGRA(ctx context.Context, bgra []byte, width, height int, langTag string) ([]winOCRBoxJSON, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	// Skip writing BMP and invoking OCR if the caller already released the hotkey while waiting.
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err := w.ensureStartedLocked(); err != nil {
		return nil, err
	}

	// Write temp BMP strictly inside w.mu so PowerShell never collides with a concurrent overwrite.
	if err := writeBMP32(w.tempBMP, bgra, width, height); err != nil {
		return nil, fmt.Errorf("寫入暫存截圖失敗: %w", err)
	}

	payload, err := json.Marshal(winOCRRequest{Path: w.tempBMP, Lang: langTag})
	if err != nil {
		return nil, err
	}
	payload = append(payload, '\n')

	if _, err := w.stdin.Write(payload); err != nil {
		w.stopLocked()
		if err2 := w.ensureStartedLocked(); err2 != nil {
			return nil, err2
		}
		if _, err3 := w.stdin.Write(payload); err3 != nil {
			return nil, err3
		}
	}

	if !w.stdout.Scan() {
		scanErr := w.stdout.Err()
		w.stopLocked()
		if scanErr != nil {
			return nil, scanErr
		}
		return nil, io.EOF
	}

	var resp winOCRResponse
	if err := json.Unmarshal(w.stdout.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("decode Windows OCR response: %w", err)
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	return resp.Boxes, nil
}

func (w *winOCRWorker) stopLocked() {
	if w.stdin != nil {
		_, _ = w.stdin.Write([]byte("QUIT\n"))
		_ = w.stdin.Close()
		w.stdin = nil
	}
	if w.cmd != nil {
		_ = w.cmd.Wait()
		w.cmd = nil
	}
}

func (w *winOCRWorker) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopLocked()
	_ = os.Remove(w.tempBMP)
}

func mapWinOCRLang(code string) string {
	switch strings.TrimSpace(code) {
	case "", "auto":
		return "auto"
	case "en":
		return "en-US"
	case "ja":
		return "ja-JP"
	case "ko":
		return "ko-KR"
	case "zh-Hans":
		return "zh-Hans-CN"
	case "zh-Hant":
		return "zh-Hant-TW"
	case "fr":
		return "fr-FR"
	case "de":
		return "de-DE"
	case "es":
		return "es-ES"
	default:
		return code
	}
}

func getActiveMonitorDisplay() platform.DisplayInfo {
	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// On x64 Windows, POINT (8 bytes) is passed by value as packed uintptr: low32=X, high32=Y.
	packedPt := uintptr(uint32(pt.X)) | (uintptr(uint32(pt.Y)) << 32)
	hMon, _, _ := procMonitorFromPoint.Call(packedPt, monitorDefaultToNearest)
	if hMon == 0 {
		return platform.DisplayInfo{Width: 1920, Height: 1080, Scale: 1.0}
	}

	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if ret == 0 {
		return platform.DisplayInfo{Width: 1920, Height: 1080, Scale: 1.0}
	}

	scale := 1.0
	if procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		hr, _, _ := procGetDpiForMonitor.Call(
			hMon, mdtEffectiveDPI,
			uintptr(unsafe.Pointer(&dpiX)),
			uintptr(unsafe.Pointer(&dpiY)),
		)
		if hr == 0 && dpiX > 0 {
			scale = float64(dpiX) / 96.0
		}
	}

	return platform.DisplayInfo{
		DisplayID: uint32(hMon),
		FrameX:    float64(mi.RcMonitor.Left),
		FrameY:    float64(mi.RcMonitor.Top),
		Width:     float64(mi.RcMonitor.Right - mi.RcMonitor.Left),
		Height:    float64(mi.RcMonitor.Bottom - mi.RcMonitor.Top),
		Scale:     scale,
	}
}

// captureDisplayBGRA captures the target monitor pixels into a top-down 32-bit BGRA slice.
func captureDisplayBGRA(d platform.DisplayInfo) ([]byte, int, int, error) {
	w := int(d.Width)
	h := int(d.Height)
	if w <= 0 || h <= 0 {
		return nil, 0, 0, errors.New("無效的顯示器解析度")
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, 0, 0, errors.New("無法取得螢幕 DC")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, 0, 0, errors.New("無法建立記憶體 DC")
	}
	defer procDeleteDC.Call(memDC)

	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h) // negative = top-down DIB
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0, 0,
	)
	if hBmp == 0 || bits == nil {
		return nil, 0, 0, errors.New("無法建立截圖 DIB")
	}
	defer procDeleteObject.Call(hBmp)

	oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldObj)

	ok, _, _ := procBitBlt.Call(
		memDC, 0, 0, uintptr(w), uintptr(h),
		screenDC, uintptr(int32(d.FrameX)), uintptr(int32(d.FrameY)),
		srcCopy,
	)
	if ok == 0 {
		return nil, 0, 0, errors.New("BitBlt 螢幕擷取失敗")
	}

	byteLen := w * h * 4
	srcSlice := unsafe.Slice((*byte)(bits), byteLen)
	pixels := make([]byte, byteLen)
	copy(pixels, srcSlice)
	return pixels, w, h, nil
}

// writeBMP32 writes a top-down 32-bit BGRA slice as an uncompressed BMP file (<3ms).
func writeBMP32(path string, bgra []byte, w, h int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	const headerSize = 14 + 40
	fileSize := uint32(headerSize + len(bgra))

	var hdr [headerSize]byte
	// BITMAPFILEHEADER
	hdr[0] = 'B'
	hdr[1] = 'M'
	binary.LittleEndian.PutUint32(hdr[2:6], fileSize)
	binary.LittleEndian.PutUint32(hdr[10:14], headerSize)
	// BITMAPINFOHEADER (negative height = top-down)
	binary.LittleEndian.PutUint32(hdr[14:18], 40)
	binary.LittleEndian.PutUint32(hdr[18:22], uint32(w))
	binary.LittleEndian.PutUint32(hdr[22:26], uint32(-int32(h)))
	binary.LittleEndian.PutUint16(hdr[26:28], 1)
	binary.LittleEndian.PutUint16(hdr[28:30], 32)
	binary.LittleEndian.PutUint32(hdr[30:34], biRGB)
	binary.LittleEndian.PutUint32(hdr[34:38], uint32(len(bgra)))

	if _, err := f.Write(hdr[:]); err != nil {
		return err
	}
	_, err = f.Write(bgra)
	return err
}

func sampleMedianBorderBGRA(bgra []byte, bufW, bufH int, r platform.Rect) platform.Color {
	if len(bgra) < bufW*bufH*4 || bufW <= 0 || bufH <= 0 {
		return platform.Color{R: 20, G: 22, B: 28, A: 255}
	}
	left := int(r.X)
	top := int(r.Y)
	right := int(r.X + r.W)
	bottom := int(r.Y + r.H)
	pad := 3

	pts := [16][2]int{
		{left, top - pad}, {left + (right-left)/3, top - pad}, {left + 2*(right-left)/3, top - pad}, {right, top - pad},
		{left, bottom + pad}, {left + (right-left)/3, bottom + pad}, {left + 2*(right-left)/3, bottom + pad}, {right, bottom + pad},
		{left - pad, top}, {left - pad, top + (bottom-top)/3}, {left - pad, top + 2*(bottom-top)/3}, {left - pad, bottom},
		{right + pad, top}, {right + pad, top + (bottom-top)/3}, {right + pad, top + 2*(bottom-top)/3}, {right + pad, bottom},
	}

	rs := make([]int, 0, 16)
	gs := make([]int, 0, 16)
	bs := make([]int, 0, 16)
	for _, p := range pts {
		px, py := p[0], p[1]
		if px < 0 {
			px = 0
		} else if px >= bufW {
			px = bufW - 1
		}
		if py < 0 {
			py = 0
		} else if py >= bufH {
			py = bufH - 1
		}
		off := (py*bufW + px) * 4
		bs = append(bs, int(bgra[off]))
		gs = append(gs, int(bgra[off+1]))
		rs = append(rs, int(bgra[off+2]))
	}
	sort.Ints(rs)
	sort.Ints(gs)
	sort.Ints(bs)
	mid := len(rs) / 2
	return platform.Color{
		R: uint8(rs[mid]),
		G: uint8(gs[mid]),
		B: uint8(bs[mid]),
		A: 255,
	}
}

func (h *Host) ActiveDisplay() platform.DisplayInfo {
	return getActiveMonitorDisplay()
}

func (h *Host) CaptureAndRecognize(ctx context.Context, opts platform.OCROptions) (*platform.CaptureOCRResult, error) {
	display := getActiveMonitorDisplay()
	out := &platform.CaptureOCRResult{Display: display}

	bgra, w, hPx, err := captureDisplayBGRA(display)
	if err != nil {
		return out, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	useRapid := opts.Engine == platform.OCREngineRapidOCR
	if useRapid && !h.rapidOCR.isInstalled() {
		// Kick off background download once and seamlessly fall back to Windows built-in OCR in the meantime.
		h.rapidOCR.ensureInstalledAsync(h.SetStatusText)
		useRapid = false
	}

	ocrBuf := bgra
	ocrW, ocrH := w, hPx
	scaleX, scaleY := 1.0, 1.0
	if opts.PixelFontMode {
		if useRapid {
			// Full-color 2x bilinear upscale preserves RGB cues for PaddleOCR's CNN while smoothing 14px pixel staircases.
			ocrBuf, ocrW, ocrH, scaleX, scaleY = core.UpscaleColorBGRA(bgra, w, hPx, 3200)
		} else {
			ocrBuf, ocrW, ocrH, scaleX, scaleY = core.EnhancePixelFontBGRA(bgra, w, hPx, 3840)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Primary: PaddleOCR / RapidOCR (deep learning, dramatically better on Minecraft & game fonts).
	if useRapid {
		type rapidRes struct {
			boxes []platform.OCRBox
			err   error
		}
		rch := make(chan rapidRes, 1)
		go func() {
			boxes, err := h.rapidOCR.recognizeBGRA(ctx, ocrBuf, ocrW, ocrH, opts.SourceLang, opts.RapidParams)
			rch <- rapidRes{boxes: boxes, err: err}
		}()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-rch:
			if r.err == nil {
				out.Boxes = make([]platform.OCRBox, 0, len(r.boxes))
				for _, b := range r.boxes {
					rc := platform.Rect{
						X: b.Rect.X / scaleX,
						Y: b.Rect.Y / scaleY,
						W: b.Rect.W / scaleX,
						H: b.Rect.H / scaleY,
					}
					out.Boxes = append(out.Boxes, platform.OCRBox{
						Text:       b.Text,
						Rect:       rc,
						Confidence: b.Confidence,
						BgColor:    sampleMedianBorderBGRA(bgra, w, hPx, rc),
					})
				}
				return out, nil
			}
			log.Printf("[rapidocr] recognize failed (%v); falling back to Windows OCR", r.err)
		}
	}

	// Fallback / System OCR: Windows 10/11 built-in Windows.Media.Ocr.
	type ocrRes struct {
		boxes []winOCRBoxJSON
		err   error
	}
	ch := make(chan ocrRes, 1)
	go func() {
		boxes, err := h.ocrWorker.recognizeBGRA(ctx, ocrBuf, ocrW, ocrH, mapWinOCRLang(opts.SourceLang))
		ch <- ocrRes{boxes: boxes, err: err}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			return out, r.err
		}
		out.Boxes = make([]platform.OCRBox, 0, len(r.boxes))
		for _, b := range r.boxes {
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			rc := platform.Rect{
				X: b.X / scaleX,
				Y: b.Y / scaleY,
				W: b.W / scaleX,
				H: b.H / scaleY,
			}
			out.Boxes = append(out.Boxes, platform.OCRBox{
				Text:       b.Text,
				Rect:       rc,
				Confidence: 0.95,
				BgColor:    sampleMedianBorderBGRA(bgra, w, hPx, rc),
			})
		}
		return out, nil
	}
}
