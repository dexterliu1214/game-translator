package platform

// Rect represents a rectangle in logical screen points with top-left origin
// relative to the target display.
type Rect struct {
	X float64
	Y float64
	W float64
	H float64
}

// Color represents an RGBA color (0..255).
type Color struct {
	R uint8
	G uint8
	B uint8
	A uint8
}

// DisplayInfo describes the target monitor in OS global logical coordinates.
type DisplayInfo struct {
	DisplayID uint32
	FrameX    float64
	FrameY    float64
	Width     float64
	Height    float64
	Scale     float64
}

// OCRBox represents a single OCR-detected text line and its sampled surrounding background color.
type OCRBox struct {
	Text       string
	Rect       Rect
	Confidence float32
	BgColor    Color
}

// CaptureOCRResult holds the target display geometry and all OCR text lines found on it.
type CaptureOCRResult struct {
	Display DisplayInfo
	Boxes   []OCRBox
}

// OverlayItem represents one translated text block ready to render over original text.
type OverlayItem struct {
	Rect      Rect
	Text      string
	BgColor   Color
	TextColor Color
}

// HotkeyChoice defines selectable hold-to-translate modifier keys.
type HotkeyChoice string

const (
	HotkeyRightCtrl   HotkeyChoice = "rctrl"
	HotkeyRightOption HotkeyChoice = "ropt"
	HotkeyRightCmd    HotkeyChoice = "rcmd"
)

// OCREngineChoice selects which local OCR backend to use.
type OCREngineChoice string

const (
	OCREngineRapidOCR OCREngineChoice = "rapidocr" // PaddleOCR / RapidOCR (deep learning, best for games & pixel fonts)
	OCREngineSystem   OCREngineChoice = "system"   // OS built-in OCR (Windows.Media.Ocr / Apple Vision)
)

// RapidOCRParams configures RapidOCR-json / PaddleOCR runtime tuning parameters.
type RapidOCRParams struct {
	MaxSideLen   int     `json:"max_side_len"`  // 0 = original (no downscale), 1280, 2048
	BoxThresh    float64 `json:"box_thresh"`    // 0.15 (sensitive), 0.30 (default), 0.50 (strict)
	UnClipRatio  float64 `json:"unclip_ratio"`  // 1.5 (tight), 1.7 (default), 2.2 (wide, avoids clipping pixel edges)
	ModelProfile string  `json:"model_profile"` // "auto" or "ppocrv4_ch"
}

func DefaultRapidOCRParams() RapidOCRParams {
	return RapidOCRParams{
		MaxSideLen:   2048,
		BoxThresh:    0.30,
		UnClipRatio:  1.7,
		ModelProfile: "auto",
	}
}

// OCROptions passes runtime OCR parameters to ScreenOCR.
type OCROptions struct {
	SourceLang    string
	PixelFontMode bool
	Engine        OCREngineChoice
	RapidParams   RapidOCRParams
}
