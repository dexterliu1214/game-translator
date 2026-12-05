package platform

import "context"

// ScreenOCR captures the active monitor (excluding the overlay itself) and performs local OCR.
type ScreenOCR interface {
	ActiveDisplay() DisplayInfo
	CaptureAndRecognize(ctx context.Context, opts OCROptions) (*CaptureOCRResult, error)
}

// OverlayRenderer manages the topmost, click-through, non-activating fullscreen overlay window.
type OverlayRenderer interface {
	ShowStatus(display DisplayInfo, message string)
	ShowItems(display DisplayInfo, items []OverlayItem, banner string)
	Hide()
}

// Translator translates text offline, supporting both batch and progressive streaming delivery.
type Translator interface {
	TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error)
	TranslateStream(ctx context.Context, sourceLang, targetLang string, texts []string, onItem func(index int, translated string)) error
	CheckAvailability(ctx context.Context, sourceLang, targetLang string) (string, error)
	Close() error
}

// AppCallbacks connects OS-level events (hotkeys, menu selections) back to Go core logic.
type AppCallbacks struct {
	OnHotkeyDown        func()
	OnHotkeyUp          func()
	OnSourceLangChanged    func(code string)
	OnTargetLangChanged    func(code string)
	OnHotkeyChanged        func(choice HotkeyChoice)
	OnPixelFontModeChanged func(enabled bool)
	OnOCREngineChanged     func(engine OCREngineChoice)
	OnRapidParamsChanged   func(params RapidOCRParams)
	OnTestScan             func()
	OnCheckUpdate       func()
	OnQuit              func()
}

// AppHost represents the native OS event loop, menu bar / tray, and global input hook.
type AppHost interface {
	Run(callbacks AppCallbacks) error
	SetStatusText(text string)
	SetHotkey(choice HotkeyChoice)
	Quit()
}
