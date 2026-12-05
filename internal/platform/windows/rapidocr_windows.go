//go:build windows

package windows

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"game-translator/internal/core"
	"game-translator/internal/platform"
	"game-translator/internal/updater"
	"game-translator/internal/version"
)

const (
	defaultRapidOCRZipURL  = "https://github.com/" + version.GitHubRepo + "/releases/latest/download/rapidocr-windows-amd64.zip"
	ppOCRv4ServerRecURL    = "https://huggingface.co/SWHL/RapidOCR/resolve/main/PP-OCRv4/ch_PP-OCRv4_rec_server_infer.onnx"
	ppOCRv4ServerRecFile   = "ch_PP-OCRv4_rec_server_infer.onnx"
	ppOCRv4ServerConfigTxt = "config_server_v4.txt"
)

type rapidOCRWorker struct {
	mu           sync.Mutex
	baseDir      string
	tempBMP      string
	cmd          *execCmdHandle
	activeConfig string

	downloading       atomic.Bool
	installed         atomic.Bool
	downloadingServer atomic.Bool
	lastErrMu         sync.Mutex
	lastErr           string
}

type execCmdHandle struct {
	cmd    *os.Process
	waitFn func() error
	stdin  io.WriteCloser
	stdout *bufio.Scanner
}

func newRapidOCRWorker() *rapidOCRWorker {
	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		cacheDir = os.TempDir()
	}
	baseDir := filepath.Join(cacheDir, "GameTranslator", "rapidocr")
	w := &rapidOCRWorker{
		baseDir: baseDir,
		tempBMP: filepath.Join(os.TempDir(), "gametranslator_rapidocr.bmp"),
	}
	if _, ok := w.findExePath(); ok {
		w.installed.Store(true)
	}
	return w
}

func (w *rapidOCRWorker) findExePath() (string, bool) {
	direct := filepath.Join(w.baseDir, "RapidOCR-json.exe")
	if st, err := os.Stat(direct); err == nil && !st.IsDir() {
		return direct, true
	}
	// Also check one level down in case zip extracted into a subfolder.
	entries, err := os.ReadDir(w.baseDir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		cand := filepath.Join(w.baseDir, e.Name(), "RapidOCR-json.exe")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, true
		}
	}
	return "", false
}

func (w *rapidOCRWorker) isInstalled() bool {
	if w.installed.Load() {
		return true
	}
	if _, ok := w.findExePath(); ok {
		w.installed.Store(true)
		return true
	}
	return false
}

func (w *rapidOCRWorker) isDownloading() bool {
	return w.downloading.Load()
}

func (w *rapidOCRWorker) isServerModelInstalled() bool {
	exePath, ok := w.findExePath()
	if !ok {
		return false
	}
	modelPath := filepath.Join(filepath.Dir(exePath), "models", ppOCRv4ServerRecFile)
	st, err := os.Stat(modelPath)
	return err == nil && !st.IsDir() && st.Size() > 10*1024*1024
}

func (w *rapidOCRWorker) isServerModelDownloading() bool {
	return w.downloadingServer.Load()
}

// ensureServerModelAsync downloads the high-accuracy PP-OCRv4 Server recognition model (~90MB)
// once into rapidocr/models/ and writes config_server_v4.txt derived from config_chinese.txt.
func (w *rapidOCRWorker) ensureServerModelAsync(onStatus func(msg string)) {
	if w.isServerModelInstalled() {
		return
	}
	if !w.downloadingServer.CompareAndSwap(false, true) {
		return
	}

	go func() {
		defer w.downloadingServer.Store(false)

		// Wait up to 3 minutes if base RapidOCR bundle is still downloading.
		for i := 0; i < 180 && !w.isInstalled(); i++ {
			if !w.isDownloading() {
				w.ensureInstalledAsync(onStatus)
			}
			time.Sleep(1 * time.Second)
		}
		exePath, ok := w.findExePath()
		if !ok {
			if onStatus != nil {
				onStatus("PP-OCRv4 Server 下載失敗：尚未安裝 RapidOCR 基礎套件")
			}
			return
		}

		modelsDir := filepath.Join(filepath.Dir(exePath), "models")
		dstPath := filepath.Join(modelsDir, ppOCRv4ServerRecFile)

		if onStatus != nil {
			onStatus("正在下載 PP-OCRv4 Server 高精度模型（約 90MB）...")
		}
		log.Printf("[rapidocr] downloading PP-OCRv4 server rec model to %s", dstPath)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		client := &http.Client{Timeout: 10 * time.Minute}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ppOCRv4ServerRecURL, nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "GameTranslator/"+version.Commit)

		resp, err := client.Do(req)
		if err != nil {
			log.Printf("[rapidocr] server model download error: %v", err)
			if onStatus != nil {
				onStatus("PP-OCRv4 Server 下載失敗（暫用 Mobile 版）")
			}
			return
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			log.Printf("[rapidocr] server model HTTP %d", resp.StatusCode)
			if onStatus != nil {
				onStatus(fmt.Sprintf("PP-OCRv4 Server 下載失敗 (HTTP %d)", resp.StatusCode))
			}
			return
		}

		tmpPath := dstPath + ".tmp"
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return
		}
		n, copyErr := io.Copy(f, resp.Body)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil || n < 10*1024*1024 {
			_ = os.Remove(tmpPath)
			if onStatus != nil {
				onStatus("PP-OCRv4 Server 寫入失敗（暫用 Mobile 版）")
			}
			return
		}
		if err := os.Rename(tmpPath, dstPath); err != nil {
			_ = os.Remove(tmpPath)
			return
		}

		if err := writeServerConfigFile(modelsDir); err != nil {
			log.Printf("[rapidocr] write server config failed: %v", err)
		}

		log.Printf("[rapidocr] PP-OCRv4 server model installed (%d bytes)", n)
		if onStatus != nil {
			onStatus("就緒｜PP-OCRv4 Server 高精度模型已啟用")
		}
	}()
}

// writeServerConfigFile derives models/config_server_v4.txt from models/config_chinese.txt
// replacing only the rec_model filename with ch_PP-OCRv4_rec_server_infer.onnx.
func writeServerConfigFile(modelsDir string) error {
	baseCfg := filepath.Join(modelsDir, "config_chinese.txt")
	data, err := os.ReadFile(baseCfg)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	replaced := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "rec ") || strings.HasPrefix(trim, "rec=") || strings.Contains(trim, "_rec_") {
			if idx := strings.Index(line, "="); idx >= 0 {
				lines[i] = line[:idx+1] + ppOCRv4ServerRecFile
				replaced = true
			} else if fields := strings.Fields(line); len(fields) >= 2 && strings.HasPrefix(fields[0], "rec") {
				lines[i] = fields[0] + " " + ppOCRv4ServerRecFile
				replaced = true
			}
		}
	}
	if !replaced {
		lines = append(lines, "rec="+ppOCRv4ServerRecFile)
	}
	outPath := filepath.Join(modelsDir, ppOCRv4ServerConfigTxt)
	return os.WriteFile(outPath, []byte(strings.Join(lines, "\n")), 0644)
}

// ensureInstalledAsync downloads and extracts RapidOCR-json + PP-OCRv4 models once in the background.
func (w *rapidOCRWorker) ensureInstalledAsync(onStatus func(msg string)) {
	if w.isInstalled() {
		return
	}
	if !w.downloading.CompareAndSwap(false, true) {
		return
	}

	go func() {
		defer w.downloading.Store(false)

		if onStatus != nil {
			onStatus("正在下載 PaddleOCR 離線模型（首次約 25MB）...")
		}
		log.Printf("[rapidocr] downloading RapidOCR bundle into %s", w.baseDir)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		dlURL := defaultRapidOCRZipURL
		expectedSHA := ""
		if res, err := updater.New().Check(ctx); err == nil && res != nil && res.Manifest != nil {
			if strings.TrimSpace(res.Manifest.RapidOCRWindowsURL) != "" {
				dlURL = strings.TrimSpace(res.Manifest.RapidOCRWindowsURL)
				expectedSHA = strings.TrimSpace(res.Manifest.RapidOCRWindowsSHA256)
			}
		}

		if err := w.downloadAndExtract(ctx, dlURL, expectedSHA); err != nil {
			log.Printf("[rapidocr] install failed: %v", err)
			w.lastErrMu.Lock()
			w.lastErr = err.Error()
			w.lastErrMu.Unlock()
			if onStatus != nil {
				onStatus("PaddleOCR 下載失敗（暫用 Windows 內建 OCR）")
			}
			return
		}

		w.installed.Store(true)
		w.lastErrMu.Lock()
		w.lastErr = ""
		w.lastErrMu.Unlock()
		log.Printf("[rapidocr] installed successfully")
		if onStatus != nil {
			onStatus("就緒｜PaddleOCR 離線引擎已啟用")
		}
	}()
}

func (w *rapidOCRWorker) downloadAndExtract(ctx context.Context, dlURL, expectedSHA string) error {
	client := &http.Client{Timeout: 5 * time.Minute}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "GameTranslator/"+version.Commit)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下載連線失敗: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下載失敗 (HTTP %d)", resp.StatusCode)
	}

	tmpZip, err := os.CreateTemp("", "gametranslator-rapidocr-*.zip")
	if err != nil {
		return err
	}
	zipPath := tmpZip.Name()
	defer os.Remove(zipPath)

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpZip, hasher), resp.Body); err != nil {
		tmpZip.Close()
		return err
	}
	if err := tmpZip.Close(); err != nil {
		return err
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	exp := strings.ToLower(strings.TrimSpace(expectedSHA))
	if exp != "" && gotSHA != exp {
		return fmt.Errorf("RapidOCR SHA-256 校驗失敗")
	}

	parent := filepath.Dir(w.baseDir)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stageDir := w.baseDir + ".staging"
	_ = os.RemoveAll(stageDir)
	if err := extractZipSafe(zipPath, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("解壓失敗: %w", err)
	}

	_ = os.RemoveAll(w.baseDir)
	if err := os.Rename(stageDir, w.baseDir); err != nil {
		_ = os.RemoveAll(stageDir)
		return err
	}

	if _, ok := w.findExePath(); !ok {
		return errors.New("解壓完成但找不到 RapidOCR-json.exe")
	}
	return nil
}

func extractZipSafe(zipPath, destDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	if err := os.MkdirAll(cleanDest, 0755); err != nil {
		return err
	}

	for _, f := range zr.File {
		targetPath := filepath.Join(cleanDest, filepath.FromSlash(f.Name))
		cleanTarget := filepath.Clean(targetPath)
		if !strings.HasPrefix(cleanTarget, cleanDest+string(os.PathSeparator)) && cleanTarget != cleanDest {
			return fmt.Errorf("unsafe zip path: %s", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(cleanTarget, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(cleanTarget), 0755); err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(cleanTarget, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func findConfigFile(modelsDir, sourceLang, modelProfile string) string {
	entries, err := os.ReadDir(modelsDir)
	if err != nil {
		return ""
	}
	var txts []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), "config_") && strings.HasSuffix(strings.ToLower(e.Name()), ".txt") {
			txts = append(txts, e.Name())
		}
	}
	if len(txts) == 0 {
		return ""
	}

	pick := func(substrs ...string) string {
		for _, sub := range substrs {
			for _, name := range txts {
				if strings.Contains(strings.ToLower(name), sub) {
					return filepath.Join("models", name)
				}
			}
		}
		return ""
	}

	// High-accuracy PP-OCRv4 Server recognition model (90MB PPHGNetV2) if downloaded.
	if modelProfile == "ppocrv4_server" {
		serverOnnx := filepath.Join(modelsDir, ppOCRv4ServerRecFile)
		if st, err := os.Stat(serverOnnx); err == nil && !st.IsDir() && st.Size() > 10*1024*1024 {
			serverCfg := filepath.Join(modelsDir, ppOCRv4ServerConfigTxt)
			if _, err := os.Stat(serverCfg); err != nil {
				_ = writeServerConfigFile(modelsDir)
			}
			if _, err := os.Stat(serverCfg); err == nil {
				return filepath.Join("models", ppOCRv4ServerConfigTxt)
			}
		}
		// Fallback to Mobile PP-OCRv4 while Server model is downloading.
		if p := pick("config_chinese.txt", "chinese"); p != "" {
			return p
		}
	}

	// Optional override: force PP-OCRv4 Chinese+English Mobile model.
	if modelProfile == "ppocrv4_ch" {
		if p := pick("config_chinese.txt", "chinese"); p != "" {
			return p
		}
	}

	switch strings.TrimSpace(sourceLang) {
	case "en", "fr", "de", "es":
		if p := pick("config_en.txt", "_en"); p != "" {
			return p
		}
	case "ja":
		if p := pick("japan", "jp"); p != "" {
			return p
		}
	case "ko":
		if p := pick("korean", "kr"); p != "" {
			return p
		}
	case "zh-Hant":
		if p := pick("cht", "chinese.txt"); p != "" {
			return p
		}
	}
	if p := pick("config_chinese.txt", "chinese"); p != "" {
		return p
	}
	return filepath.Join("models", txts[0])
}

func (w *rapidOCRWorker) ensureStartedLocked(sourceLang string, params platform.RapidOCRParams) error {
	exePath, ok := w.findExePath()
	if !ok {
		return core.ErrRapidOCRNotReady
	}
	if params.BoxThresh <= 0 {
		params.BoxThresh = 0.30
	}
	if params.UnClipRatio <= 0 {
		params.UnClipRatio = 1.7
	}
	if params.MaxSideLen < 0 {
		params.MaxSideLen = 2048
	}

	workDir := filepath.Dir(exePath)
	modelsDir := filepath.Join(workDir, "models")
	cfgPath := findConfigFile(modelsDir, sourceLang, params.ModelProfile)

	sig := fmt.Sprintf("%s|msl=%d|bt=%.2f|uc=%.1f", cfgPath, params.MaxSideLen, params.BoxThresh, params.UnClipRatio)

	// Reuse running worker if already started with identical language & tuning parameters.
	if w.cmd != nil && w.activeConfig == sig {
		return nil
	}
	w.stopLocked()

	threads := runtime.NumCPU()
	if threads > 6 {
		threads = 6
	}
	if threads < 2 {
		threads = 2
	}

	args := []string{
		"--models=models",
		"--ensureAscii=1",
		fmt.Sprintf("--numThread=%d", threads),
		"--padding=0",
		fmt.Sprintf("--maxSideLen=%d", params.MaxSideLen),
		"--doAngle=false",
		fmt.Sprintf("--boxThresh=%.2f", params.BoxThresh),
		fmt.Sprintf("--unClipRatio=%.1f", params.UnClipRatio),
	}
	if cfgPath != "" {
		args = append(args, "--config_path="+cfgPath)
	}

	cmd := exec.Command(exePath, args...)
	cmd.Dir = workDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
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
		return fmt.Errorf("啟動 RapidOCR-json.exe 失敗: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)

	// Wait for "OCR init completed." banner (with 20s timeout).
	readyCh := make(chan error, 1)
	go func() {
		for scanner.Scan() {
			line := scanner.Text()
			if strings.Contains(line, "OCR init completed") {
				readyCh <- nil
				return
			}
		}
		if err := scanner.Err(); err != nil {
			readyCh <- err
			return
		}
		readyCh <- errors.New("RapidOCR 初始化未完成即結束")
	}()

	select {
	case err := <-readyCh:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return err
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return errors.New("RapidOCR 初始化逾時")
	}

	w.cmd = &execCmdHandle{
		cmd:    cmd.Process,
		waitFn: cmd.Wait,
		stdin:  stdin,
		stdout: scanner,
	}
	w.activeConfig = sig
	log.Printf("[rapidocr] started (%s threads=%d)", sig, threads)
	return nil
}

func (w *rapidOCRWorker) recognizeBGRA(ctx context.Context, bgra []byte, width, height int, sourceLang string, params platform.RapidOCRParams) ([]platform.OCRBox, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err := w.ensureStartedLocked(sourceLang, params); err != nil {
		return nil, err
	}

	if err := writeBMP32(w.tempBMP, bgra, width, height); err != nil {
		return nil, fmt.Errorf("寫入 RapidOCR 截圖失敗: %w", err)
	}

	reqPayload, err := json.Marshal(struct {
		ImagePath string `json:"image_path"`
	}{ImagePath: w.tempBMP})
	if err != nil {
		return nil, err
	}
	reqPayload = append(reqPayload, '\n')

	if _, err := w.cmd.stdin.Write(reqPayload); err != nil {
		w.stopLocked()
		if err2 := w.ensureStartedLocked(sourceLang, params); err2 != nil {
			return nil, err2
		}
		if _, err3 := w.cmd.stdin.Write(reqPayload); err3 != nil {
			return nil, err3
		}
	}

	if !w.cmd.stdout.Scan() {
		scanErr := w.cmd.stdout.Err()
		w.stopLocked()
		if scanErr != nil {
			return nil, scanErr
		}
		return nil, io.EOF
	}

	return core.ParseRapidOCRJSON(w.cmd.stdout.Bytes())
}

func (w *rapidOCRWorker) stopLocked() {
	if w.cmd != nil {
		if w.cmd.stdin != nil {
			_, _ = w.cmd.stdin.Write([]byte("{\"image_path\":\"exit\"}\n"))
			_ = w.cmd.stdin.Close()
		}
		if w.cmd.cmd != nil {
			_ = w.cmd.cmd.Kill()
		}
		if w.cmd.waitFn != nil {
			_ = w.cmd.waitFn()
		}
		w.cmd = nil
		w.activeConfig = ""
	}
}

func (w *rapidOCRWorker) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopLocked()
	_ = os.Remove(w.tempBMP)
}
