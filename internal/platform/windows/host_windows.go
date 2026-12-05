//go:build windows

package windows

import (
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"game-translator/internal/config"
	"game-translator/internal/platform"
	"game-translator/internal/version"
)

const (
	menuIDBaseSource  = 1000
	menuIDBaseTarget  = 2000
	menuIDHotkeyCtrl  = 3001
	menuIDHotkeyAlt   = 3002
	menuIDHotkeyWin   = 3003
	menuIDTestScan      = 4001
	menuIDQuit          = 4002
	menuIDCheckUpdate   = 4003
	menuIDPixelFont     = 4004
	menuIDOCRRapidOCR   = 4010
	menuIDOCRSystem     = 4011
)

var (
	activeHostMu sync.RWMutex
	activeHost   *Host
)

// Host implements platform.AppHost, platform.ScreenOCR, and platform.OverlayRenderer for Windows 10/11.
type Host struct {
	mu           sync.RWMutex
	callbacks    platform.AppCallbacks
	currentSrc    string
	currentDst    string
	hotkeyChoice  platform.HotkeyChoice
	pixelFontMode bool
	ocrEngine     platform.OCREngineChoice
	statusText    string

	targetVK atomic.Uint32
	keyDown  atomic.Bool

	hInstance   uintptr
	trayHwnd    uintptr
	overlayHwnd uintptr
	kbdHook     uintptr

	uiMu         sync.Mutex
	pendingState *overlayRenderState

	ocrWorker *winOCRWorker
	rapidOCR  *rapidOCRWorker
}

func NewHost(initialSrc, initialDst string, initialHotkey platform.HotkeyChoice) *Host {
	h := &Host{
		currentSrc:   initialSrc,
		currentDst:   initialDst,
		hotkeyChoice: initialHotkey,
		ocrEngine:    platform.OCREngineRapidOCR,
		statusText:   "就緒｜按住右 Ctrl 翻譯（PaddleOCR + Edge）",
		ocrWorker:    newWinOCRWorker(),
		rapidOCR:     newRapidOCRWorker(),
	}
	h.setTargetVK(initialHotkey)
	return h
}

func (h *Host) setTargetVK(choice platform.HotkeyChoice) {
	switch choice {
	case platform.HotkeyRightOption:
		h.targetVK.Store(vkRMenu)
	case platform.HotkeyRightCmd:
		h.targetVK.Store(vkRWin)
	default:
		h.targetVK.Store(vkRControl)
	}
}

func (h *Host) Run(cbs platform.AppCallbacks) error {
	enablePerMonitorDPI()

	h.mu.Lock()
	h.callbacks = cbs
	h.mu.Unlock()

	activeHostMu.Lock()
	activeHost = h
	activeHostMu.Unlock()
	defer func() {
		activeHostMu.Lock()
		if activeHost == h {
			activeHost = nil
		}
		activeHostMu.Unlock()
		h.ocrWorker.close()
		h.rapidOCR.close()
	}()

	h.hInstance, _, _ = procGetModuleHandleW.Call(0)

	if err := h.createTrayWindow(); err != nil {
		return err
	}
	defer h.removeTrayIcon()

	if err := h.createOverlayWindow(); err != nil {
		return err
	}

	// Auto-install PaddleOCR / RapidOCR once in background (and pre-warm Windows OCR as backup).
	h.rapidOCR.ensureInstalledAsync(h.SetStatusText)
	go func() {
		h.ocrWorker.mu.Lock()
		_ = h.ocrWorker.ensureStartedLocked()
		h.ocrWorker.mu.Unlock()
	}()

	// Install global low-level keyboard hook for Right Ctrl (hold-to-translate).
	hookCB := syscall.NewCallback(lowLevelKeyboardProc)
	h.kbdHook, _, _ = procSetWindowsHookExW.Call(whKeyboardLL, hookCB, h.hInstance, 0)
	if h.kbdHook != 0 {
		defer procUnhookWindowsHookEx.Call(h.kbdHook)
	}

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (h *Host) SetStatusText(text string) {
	h.mu.Lock()
	h.statusText = text
	h.mu.Unlock()

	if h.trayHwnd != 0 {
		var nid notifyIconDataW
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		nid.HWnd = h.trayHwnd
		nid.UID = 1
		nid.UFlags = nifTip
		copyUTF16(nid.SzTip[:], "GameTranslator - "+text)
		_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	}
}

func (h *Host) SetHotkey(choice platform.HotkeyChoice) {
	if h.keyDown.Swap(false) {
		h.mu.RLock()
		fn := h.callbacks.OnHotkeyUp
		h.mu.RUnlock()
		if fn != nil {
			fn()
		}
	}
	h.mu.Lock()
	h.hotkeyChoice = choice
	h.mu.Unlock()
	h.setTargetVK(choice)
}

func (h *Host) ShowStatus(display platform.DisplayInfo, message string) {
	h.postOverlayState(overlayRenderState{
		display: display,
		items:   nil,
		banner:  message,
	})
}

func (h *Host) ShowItems(display platform.DisplayInfo, items []platform.OverlayItem, banner string) {
	copied := make([]platform.OverlayItem, len(items))
	copy(copied, items)
	h.postOverlayState(overlayRenderState{
		display: display,
		items:   copied,
		banner:  banner,
	})
}

func (h *Host) Hide() {
	if h.trayHwnd != 0 {
		_, _, _ = procPostMessageW.Call(h.trayHwnd, wmHideOverlay, 0, 0)
	}
}

func (h *Host) Quit() {
	if h.trayHwnd != 0 {
		_, _, _ = procPostMessageW.Call(h.trayHwnd, wmQuitApp, 0, 0)
	}
}

func (h *Host) postOverlayState(st overlayRenderState) {
	h.uiMu.Lock()
	h.pendingState = &st
	h.uiMu.Unlock()
	if h.trayHwnd != 0 {
		_, _, _ = procPostMessageW.Call(h.trayHwnd, wmUpdateUI, 0, 0)
	}
}

func (h *Host) createTrayWindow() error {
	className := utf16Ptr("GameTranslatorTrayWindow")
	icon, _, _ := procLoadIconW.Call(0, idiApplication)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(trayWndProc),
		HInstance:     h.hInstance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr("GameTranslator"))),
		0,
		0, 0, 0, 0,
		0, 0, h.hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("create tray window failed: %w", err)
	}
	h.trayHwnd = hwnd

	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayIcon
	nid.HIcon = icon
	copyUTF16(nid.SzTip[:], "GameTranslator（按住右 Ctrl 原位翻譯）")

	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	return nil
}

func (h *Host) removeTrayIcon() {
	if h.trayHwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = h.trayHwnd
	nid.UID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (h *Host) createOverlayWindow() error {
	className := utf16Ptr("GameTranslatorOverlayWindow")
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(overlayWndProc),
		HInstance:     h.hInstance,
		LpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	exStyle := uintptr(wsExTopmost | wsExLayered | wsExTransparent | wsExNoActivate | wsExToolWindow)
	hwnd, _, err := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(utf16Ptr("GameTranslatorOverlay"))),
		wsPopup,
		0, 0, 1, 1,
		0, 0, h.hInstance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("create overlay window failed: %w", err)
	}
	h.overlayHwnd = hwnd

	// Exclude our overlay from Windows screenshots (Win10 2004+ / Win11).
	if procSetWindowDisplayAffinity.Find() == nil {
		_, _, _ = procSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
	}
	return nil
}

func (h *Host) showTrayMenu() {
	h.mu.RLock()
	curSrc := h.currentSrc
	curDst := h.currentDst
	curHK := h.hotkeyChoice
	curPixel := h.pixelFontMode
	curEngine := h.ocrEngine
	status := h.statusText
	h.mu.RUnlock()

	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	// Status header
	_, _, _ = procAppendMenuW.Call(menu, mfString|mfGrayed|mfDisabled, 0, uintptr(unsafe.Pointer(utf16Ptr(status))))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)

	// Source languages submenu
	srcMenu, _, _ := procCreatePopupMenu.Call()
	for i, opt := range config.SourceLanguages {
		flags := uintptr(mfString)
		if opt.Code == curSrc {
			flags |= mfChecked
		}
		_, _, _ = procAppendMenuW.Call(srcMenu, flags, uintptr(menuIDBaseSource+i), uintptr(unsafe.Pointer(utf16Ptr(opt.Label))))
	}
	_, _, _ = procAppendMenuW.Call(menu, mfPopup, srcMenu, uintptr(unsafe.Pointer(utf16Ptr("來源語言"))))

	// Target languages submenu
	dstMenu, _, _ := procCreatePopupMenu.Call()
	for i, opt := range config.TargetLanguages {
		flags := uintptr(mfString)
		if opt.Code == curDst {
			flags |= mfChecked
		}
		_, _, _ = procAppendMenuW.Call(dstMenu, flags, uintptr(menuIDBaseTarget+i), uintptr(unsafe.Pointer(utf16Ptr(opt.Label))))
	}
	_, _, _ = procAppendMenuW.Call(menu, mfPopup, dstMenu, uintptr(unsafe.Pointer(utf16Ptr("目標語言"))))

	// Trigger hotkey submenu
	hkMenu, _, _ := procCreatePopupMenu.Call()
	hkItems := []struct {
		id     uintptr
		choice platform.HotkeyChoice
		label  string
	}{
		{menuIDHotkeyCtrl, platform.HotkeyRightCtrl, "右 Ctrl（預設）"},
		{menuIDHotkeyAlt, platform.HotkeyRightOption, "右 Alt"},
		{menuIDHotkeyWin, platform.HotkeyRightCmd, "右 Win"},
	}
	for _, it := range hkItems {
		flags := uintptr(mfString)
		if curHK == it.choice {
			flags |= mfChecked
		}
		_, _, _ = procAppendMenuW.Call(hkMenu, flags, it.id, uintptr(unsafe.Pointer(utf16Ptr(it.label))))
	}
	_, _, _ = procAppendMenuW.Call(menu, mfPopup, hkMenu, uintptr(unsafe.Pointer(utf16Ptr("按住觸發熱鍵"))))

	// OCR Engine submenu
	ocrMenu, _, _ := procCreatePopupMenu.Call()
	rapidLabel := "PaddleOCR / RapidOCR（遊戲與像素字推薦）"
	if h.rapidOCR.isDownloading() {
		rapidLabel = "PaddleOCR / RapidOCR（下載模型中...）"
	} else if !h.rapidOCR.isInstalled() {
		rapidLabel = "PaddleOCR / RapidOCR（點此下載啟用）"
	}
	rapidFlags := uintptr(mfString)
	if curEngine == platform.OCREngineRapidOCR {
		rapidFlags |= mfChecked
	}
	_, _, _ = procAppendMenuW.Call(ocrMenu, rapidFlags, menuIDOCRRapidOCR, uintptr(unsafe.Pointer(utf16Ptr(rapidLabel))))

	sysFlags := uintptr(mfString)
	if curEngine == platform.OCREngineSystem {
		sysFlags |= mfChecked
	}
	_, _, _ = procAppendMenuW.Call(ocrMenu, sysFlags, menuIDOCRSystem, uintptr(unsafe.Pointer(utf16Ptr("Windows 系統內建 OCR（輕量免下載）"))))
	_, _, _ = procAppendMenuW.Call(menu, mfPopup, ocrMenu, uintptr(unsafe.Pointer(utf16Ptr("OCR 辨識引擎"))))

	pixelFlags := uintptr(mfString)
	if curPixel {
		pixelFlags |= mfChecked
	}
	_, _, _ = procAppendMenuW.Call(menu, pixelFlags, menuIDPixelFont, uintptr(unsafe.Pointer(utf16Ptr("像素字體強化（Minecraft 等）"))))

	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuIDTestScan, uintptr(unsafe.Pointer(utf16Ptr("立即測試掃描（顯示 4 秒）"))))
	updateLabel := fmt.Sprintf("檢查更新（目前：%s）", version.Commit)
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuIDCheckUpdate, uintptr(unsafe.Pointer(utf16Ptr(updateLabel))))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuIDQuit, uintptr(unsafe.Pointer(utf16Ptr("結束 GameTranslator"))))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(h.trayHwnd)
	_, _, _ = procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, h.trayHwnd, 0)
}

func (h *Host) handleMenuCommand(id int) {
	if id >= menuIDBaseSource && id < menuIDBaseSource+len(config.SourceLanguages) {
		code := config.SourceLanguages[id-menuIDBaseSource].Code
		h.mu.Lock()
		h.currentSrc = code
		fn := h.callbacks.OnSourceLangChanged
		h.mu.Unlock()
		if fn != nil {
			fn(code)
		}
		return
	}

	if id >= menuIDBaseTarget && id < menuIDBaseTarget+len(config.TargetLanguages) {
		code := config.TargetLanguages[id-menuIDBaseTarget].Code
		h.mu.Lock()
		h.currentDst = code
		fn := h.callbacks.OnTargetLangChanged
		h.mu.Unlock()
		if fn != nil {
			fn(code)
		}
		return
	}

	switch id {
	case menuIDHotkeyCtrl:
		h.SetHotkey(platform.HotkeyRightCtrl)
		h.notifyHotkeyChanged(platform.HotkeyRightCtrl)
	case menuIDHotkeyAlt:
		h.SetHotkey(platform.HotkeyRightOption)
		h.notifyHotkeyChanged(platform.HotkeyRightOption)
	case menuIDHotkeyWin:
		h.SetHotkey(platform.HotkeyRightCmd)
		h.notifyHotkeyChanged(platform.HotkeyRightCmd)
	case menuIDPixelFont:
		h.mu.Lock()
		h.pixelFontMode = !h.pixelFontMode
		enabled := h.pixelFontMode
		fn := h.callbacks.OnPixelFontModeChanged
		h.mu.Unlock()
		if fn != nil {
			fn(enabled)
		}
	case menuIDOCRRapidOCR:
		h.mu.Lock()
		h.ocrEngine = platform.OCREngineRapidOCR
		fn := h.callbacks.OnOCREngineChanged
		h.mu.Unlock()
		h.rapidOCR.ensureInstalledAsync(h.SetStatusText)
		if fn != nil {
			fn(platform.OCREngineRapidOCR)
		}
	case menuIDOCRSystem:
		h.mu.Lock()
		h.ocrEngine = platform.OCREngineSystem
		fn := h.callbacks.OnOCREngineChanged
		h.mu.Unlock()
		if fn != nil {
			fn(platform.OCREngineSystem)
		}
	case menuIDTestScan:
		h.mu.RLock()
		fn := h.callbacks.OnTestScan
		h.mu.RUnlock()
		if fn != nil {
			fn()
		}
	case menuIDCheckUpdate:
		h.mu.RLock()
		fn := h.callbacks.OnCheckUpdate
		h.mu.RUnlock()
		if fn != nil {
			fn()
		}
	case menuIDQuit:
		h.mu.RLock()
		fn := h.callbacks.OnQuit
		h.mu.RUnlock()
		if fn != nil {
			fn()
		}
		if h.overlayHwnd != 0 {
			_, _, _ = procDestroyWindow.Call(h.overlayHwnd)
		}
		_, _, _ = procPostQuitMessage.Call(0)
	}
}

func (h *Host) notifyHotkeyChanged(choice platform.HotkeyChoice) {
	h.mu.RLock()
	fn := h.callbacks.OnHotkeyChanged
	h.mu.RUnlock()
	if fn != nil {
		fn(choice)
	}
}

func trayWndProc(hwnd uintptr, uMsg uint32, wParam, lParam uintptr) uintptr {
	activeHostMu.RLock()
	h := activeHost
	activeHostMu.RUnlock()

	if h != nil {
		switch uMsg {
		case wmTrayIcon:
			if uint32(lParam) == wmRButtonUp || uint32(lParam) == wmLButtonUp {
				h.showTrayMenu()
			}
			return 0
		case wmCommand:
			cmdID := int(wParam & 0xFFFF)
			h.handleMenuCommand(cmdID)
			return 0
		case wmUpdateUI:
			h.uiMu.Lock()
			st := h.pendingState
			h.pendingState = nil
			h.uiMu.Unlock()
			if st != nil {
				h.renderOverlayOnUIThread(*st)
			}
			return 0
		case wmHideOverlay:
			h.hideOverlayOnUIThread()
			return 0
		case wmQuitApp:
			if h.overlayHwnd != 0 {
				_, _, _ = procDestroyWindow.Call(h.overlayHwnd)
				h.overlayHwnd = 0
			}
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
	return ret
}

func overlayWndProc(hwnd uintptr, uMsg uint32, wParam, lParam uintptr) uintptr {
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(uMsg), wParam, lParam)
	return ret
}

func lowLevelKeyboardProc(nCode int32, wParam, lParam uintptr) uintptr {
	if nCode >= 0 && lParam != 0 {
		activeHostMu.RLock()
		h := activeHost
		activeHostMu.RUnlock()

		if h != nil {
			kb := (*kbdLLHookStruct)(unsafe.Pointer(lParam))
			target := h.targetVK.Load()
			if kb.VkCode == target {
				switch uint32(wParam) {
				case wmKeyDown, wmSysKeyDown:
					if !h.keyDown.Swap(true) {
						h.mu.RLock()
						fn := h.callbacks.OnHotkeyDown
						h.mu.RUnlock()
						if fn != nil {
							go fn()
						}
					}
				case wmKeyUp, wmSysKeyUp:
					if h.keyDown.Swap(false) {
						h.mu.RLock()
						fn := h.callbacks.OnHotkeyUp
						h.mu.RUnlock()
						if fn != nil {
							go fn()
						}
					}
				}
			}
		}
	}
	ret, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, lParam)
	return ret
}

func copyUTF16(dst []uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	n := copy(dst, u)
	if n > 0 && n == len(dst) {
		dst[len(dst)-1] = 0
	}
}
