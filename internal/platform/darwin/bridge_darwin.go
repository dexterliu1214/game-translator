//go:build darwin

package darwin

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=14.0
#cgo LDFLAGS: -framework Cocoa -framework CoreGraphics -framework CoreText -framework QuartzCore -framework ScreenCaptureKit -framework Vision -framework ApplicationServices
#include <stdlib.h>
#include "bridge_darwin.h"
*/
import "C"

import (
	"context"
	"errors"
	"sync"
	"unsafe"

	"game-translator/internal/platform"
	"game-translator/internal/version"
)

var (
	cbMu      sync.RWMutex
	callbacks platform.AppCallbacks
)

func hotkeyToMode(choice platform.HotkeyChoice) C.int {
	switch choice {
	case platform.HotkeyRightOption:
		return 1
	case platform.HotkeyRightCmd:
		return 2
	default:
		return 0
	}
}

func modeToHotkey(mode C.int) platform.HotkeyChoice {
	switch mode {
	case 1:
		return platform.HotkeyRightOption
	case 2:
		return platform.HotkeyRightCmd
	default:
		return platform.HotkeyRightCtrl
	}
}

//export goOnHotkeyDown
func goOnHotkeyDown() {
	cbMu.RLock()
	fn := callbacks.OnHotkeyDown
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goOnHotkeyUp
func goOnHotkeyUp() {
	cbMu.RLock()
	fn := callbacks.OnHotkeyUp
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goOnSourceLangChanged
func goOnSourceLangChanged(code *C.char) {
	s := C.GoString(code)
	cbMu.RLock()
	fn := callbacks.OnSourceLangChanged
	cbMu.RUnlock()
	if fn != nil {
		fn(s)
	}
}

//export goOnTargetLangChanged
func goOnTargetLangChanged(code *C.char) {
	s := C.GoString(code)
	cbMu.RLock()
	fn := callbacks.OnTargetLangChanged
	cbMu.RUnlock()
	if fn != nil {
		fn(s)
	}
}

//export goOnHotkeyChanged
func goOnHotkeyChanged(mode C.int) {
	choice := modeToHotkey(mode)
	cbMu.RLock()
	fn := callbacks.OnHotkeyChanged
	cbMu.RUnlock()
	if fn != nil {
		fn(choice)
	}
}

//export goOnPixelFontModeChanged
func goOnPixelFontModeChanged(enabled C.int) {
	cbMu.RLock()
	fn := callbacks.OnPixelFontModeChanged
	cbMu.RUnlock()
	if fn != nil {
		fn(enabled != 0)
	}
}

//export goOnTestScan
func goOnTestScan() {
	cbMu.RLock()
	fn := callbacks.OnTestScan
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goOnCheckUpdate
func goOnCheckUpdate() {
	cbMu.RLock()
	fn := callbacks.OnCheckUpdate
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goOnQuit
func goOnQuit() {
	cbMu.RLock()
	fn := callbacks.OnQuit
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goOnHotkeyPermissionState
func goOnHotkeyPermissionState(active C.int) {
	if active != 0 {
		setStatus("就緒｜按住熱鍵原位翻譯")
	} else {
		setStatus("需要「輔助使用 / 輸入監控」權限以監聽熱鍵")
	}
}

func setStatus(text string) {
	cs := C.CString(text)
	defer C.free(unsafe.Pointer(cs))
	C.gt_app_set_status(cs)
}

// Host implements platform.AppHost, platform.ScreenOCR, and platform.OverlayRenderer for macOS.
type Host struct {
	initialSrc    string
	initialDst    string
	initialHotkey platform.HotkeyChoice
}

func NewHost(initialSrc, initialDst string, initialHotkey platform.HotkeyChoice) *Host {
	return &Host{
		initialSrc:    initialSrc,
		initialDst:    initialDst,
		initialHotkey: initialHotkey,
	}
}

func (h *Host) Run(cbs platform.AppCallbacks) error {
	cbMu.Lock()
	callbacks = cbs
	cbMu.Unlock()

	cSrc := C.CString(h.initialSrc)
	cDst := C.CString(h.initialDst)
	cVer := C.CString(version.Commit)
	defer C.free(unsafe.Pointer(cSrc))
	defer C.free(unsafe.Pointer(cDst))
	defer C.free(unsafe.Pointer(cVer))

	C.gt_app_init(cSrc, cDst, hotkeyToMode(h.initialHotkey), cVer)
	C.gt_app_run()
	return nil
}

func (h *Host) Quit() {
	C.gt_app_quit()
}

func (h *Host) SetStatusText(text string) {
	setStatus(text)
}

func (h *Host) SetHotkey(choice platform.HotkeyChoice) {
	mode := hotkeyToMode(choice)
	C.gt_hotkey_set_mode(mode)
	C.gt_app_set_hotkey_menu(mode)
}

func (h *Host) ActiveDisplay() platform.DisplayInfo {
	d := C.gt_get_active_display()
	return platform.DisplayInfo{
		DisplayID: uint32(d.display_id),
		FrameX:    float64(d.frame_x),
		FrameY:    float64(d.frame_y),
		Width:     float64(d.width),
		Height:    float64(d.height),
		Scale:     float64(d.scale),
	}
}

func (h *Host) CaptureAndRecognize(ctx context.Context, sourceLang string, pixelFontMode bool) (*platform.CaptureOCRResult, error) {
	type ocrRes struct {
		result *platform.CaptureOCRResult
		err    error
	}

	ch := make(chan ocrRes, 1)
	go func() {
		cLang := C.CString(sourceLang)
		defer C.free(unsafe.Pointer(cLang))

		pm := C.int(0)
		if pixelFontMode {
			pm = 1
		}
		raw := C.gt_capture_and_ocr(cLang, pm)
		defer C.gt_free_capture_ocr_result(&raw)

		out := &platform.CaptureOCRResult{
			Display: platform.DisplayInfo{
				DisplayID: uint32(raw.display.display_id),
				FrameX:    float64(raw.display.frame_x),
				FrameY:    float64(raw.display.frame_y),
				Width:     float64(raw.display.width),
				Height:    float64(raw.display.height),
				Scale:     float64(raw.display.scale),
			},
		}

		if raw.error_msg != nil {
			ch <- ocrRes{result: out, err: errors.New(C.GoString(raw.error_msg))}
			return
		}

		count := int(raw.count)
		if count > 0 && raw.boxes != nil {
			cBoxes := unsafe.Slice(raw.boxes, count)
			out.Boxes = make([]platform.OCRBox, 0, count)
			for _, cb := range cBoxes {
				if cb.text == nil {
					continue
				}
				out.Boxes = append(out.Boxes, platform.OCRBox{
					Text: C.GoString(cb.text),
					Rect: platform.Rect{
						X: float64(cb.x),
						Y: float64(cb.y),
						W: float64(cb.w),
						H: float64(cb.h),
					},
					Confidence: float32(cb.confidence),
					BgColor: platform.Color{
						R: uint8(cb.bg_r),
						G: uint8(cb.bg_g),
						B: uint8(cb.bg_b),
						A: 255,
					},
				})
			}
		}

		ch <- ocrRes{result: out}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		return r.result, r.err
	}
}

func toCDisplay(d platform.DisplayInfo) C.GTDisplayInfo {
	return C.GTDisplayInfo{
		display_id: C.uint32_t(d.DisplayID),
		frame_x:    C.double(d.FrameX),
		frame_y:    C.double(d.FrameY),
		width:      C.double(d.Width),
		height:     C.double(d.Height),
		scale:      C.double(d.Scale),
	}
}

func (h *Host) ShowStatus(display platform.DisplayInfo, message string) {
	cMsg := C.CString(message)
	defer C.free(unsafe.Pointer(cMsg))
	C.gt_overlay_show_status(toCDisplay(display), cMsg)
}

func (h *Host) ShowItems(display platform.DisplayInfo, items []platform.OverlayItem, banner string) {
	var cBanner *C.char
	if banner != "" {
		cBanner = C.CString(banner)
		defer C.free(unsafe.Pointer(cBanner))
	}

	if len(items) == 0 {
		C.gt_overlay_show_items(toCDisplay(display), nil, 0, cBanner)
		return
	}

	cItems := make([]C.GTOverlayItem, len(items))
	cStrs := make([]*C.char, len(items))
	for i, it := range items {
		cs := C.CString(it.Text)
		cStrs[i] = cs
		cItems[i] = C.GTOverlayItem{
			text: cs,
			x:    C.double(it.Rect.X),
			y:    C.double(it.Rect.Y),
			w:    C.double(it.Rect.W),
			h:    C.double(it.Rect.H),
			bg_r: C.uint8_t(it.BgColor.R),
			bg_g: C.uint8_t(it.BgColor.G),
			bg_b: C.uint8_t(it.BgColor.B),
			bg_a: C.uint8_t(it.BgColor.A),
			fg_r: C.uint8_t(it.TextColor.R),
			fg_g: C.uint8_t(it.TextColor.G),
			fg_b: C.uint8_t(it.TextColor.B),
			fg_a: C.uint8_t(it.TextColor.A),
		}
	}
	defer func() {
		for _, cs := range cStrs {
			C.free(unsafe.Pointer(cs))
		}
	}()

	C.gt_overlay_show_items(toCDisplay(display), &cItems[0], C.int(len(cItems)), cBanner)
}

func (h *Host) Hide() {
	C.gt_overlay_hide()
}

func ocrImageFileForTest(path, sourceLang string) ([]string, error) {
	cPath := C.CString(path)
	cLang := C.CString(sourceLang)
	defer C.free(unsafe.Pointer(cPath))
	defer C.free(unsafe.Pointer(cLang))

	raw := C.gt_ocr_image_file(cPath, cLang)
	defer C.gt_free_capture_ocr_result(&raw)
	if raw.error_msg != nil {
		return nil, errors.New(C.GoString(raw.error_msg))
	}
	count := int(raw.count)
	out := make([]string, 0, count)
	if count > 0 && raw.boxes != nil {
		cBoxes := unsafe.Slice(raw.boxes, count)
		for _, b := range cBoxes {
			if b.text != nil {
				out = append(out, C.GoString(b.text))
			}
		}
	}
	return out, nil
}
