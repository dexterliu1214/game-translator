package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"game-translator/internal/platform"
)

// LanguageOption describes a selectable language in the menu bar.
type LanguageOption struct {
	Code  string // BCP-47 tag (e.g., "auto", "en", "ja", "zh-Hant")
	Label string // Display label in UI
}

var SourceLanguages = []LanguageOption{
	{Code: "auto", Label: "自動偵測 (Auto)"},
	{Code: "en", Label: "英文 (English)"},
	{Code: "ja", Label: "日文 (日本語)"},
	{Code: "ko", Label: "韓文 (한국어)"},
	{Code: "zh-Hans", Label: "簡體中文"},
	{Code: "zh-Hant", Label: "繁體中文"},
	{Code: "fr", Label: "法文 (Français)"},
	{Code: "de", Label: "德文 (Deutsch)"},
	{Code: "es", Label: "西班牙文 (Español)"},
}

var TargetLanguages = []LanguageOption{
	{Code: "zh-Hant", Label: "繁體中文"},
	{Code: "zh-Hans", Label: "簡體中文"},
	{Code: "en", Label: "英文 (English)"},
	{Code: "ja", Label: "日文 (日本語)"},
	{Code: "ko", Label: "韓文 (한국어)"},
}

type persistedSettings struct {
	SourceLang    string                   `json:"source_lang"`
	TargetLang    string                   `json:"target_lang"`
	Hotkey        platform.HotkeyChoice    `json:"hotkey"`
	PixelFontMode bool                     `json:"pixel_font_mode"`
	OCREngine     platform.OCREngineChoice `json:"ocr_engine"`
	RapidParams   platform.RapidOCRParams  `json:"rapid_params"`
}

// State holds thread-safe runtime user preferences with automatic JSON persistence.
type State struct {
	mu            sync.RWMutex
	filePath      string
	sourceLang    string
	targetLang    string
	hotkey        platform.HotkeyChoice
	pixelFontMode bool
	ocrEngine     platform.OCREngineChoice
	rapidParams   platform.RapidOCRParams
}

func DefaultSettingsPath() string {
	dir, err := os.UserCacheDir()
	if err != nil || dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "GameTranslator", "settings.json")
}

func NewDefaultState() *State {
	return NewStateWithPath(DefaultSettingsPath())
}

func NewStateWithPath(filePath string) *State {
	defaultEngine := platform.OCREngineSystem
	if runtime.GOOS == "windows" {
		defaultEngine = platform.OCREngineRapidOCR
	}
	s := &State{
		filePath:      filePath,
		sourceLang:    "en",
		targetLang:    "zh-Hant",
		hotkey:        platform.HotkeyRightCtrl,
		pixelFontMode: false,
		ocrEngine:     defaultEngine,
		rapidParams:   platform.DefaultRapidOCRParams(),
	}
	if filePath != "" {
		s.loadFromDisk()
	}
	return s
}

func (s *State) loadFromDisk() {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return
	}
	var ps persistedSettings
	if err := json.Unmarshal(data, &ps); err != nil {
		return
	}
	if ps.SourceLang != "" {
		s.sourceLang = ps.SourceLang
	}
	if ps.TargetLang != "" {
		s.targetLang = ps.TargetLang
	}
	if ps.Hotkey != "" {
		s.hotkey = ps.Hotkey
	}
	s.pixelFontMode = ps.PixelFontMode
	if ps.OCREngine != "" {
		s.ocrEngine = ps.OCREngine
	}
	if ps.RapidParams.BoxThresh > 0 {
		s.rapidParams.BoxThresh = ps.RapidParams.BoxThresh
	}
	if ps.RapidParams.UnClipRatio > 0 {
		s.rapidParams.UnClipRatio = ps.RapidParams.UnClipRatio
	}
	if ps.RapidParams.MaxSideLen >= 0 {
		s.rapidParams.MaxSideLen = ps.RapidParams.MaxSideLen
	}
	if ps.RapidParams.ModelProfile != "" {
		s.rapidParams.ModelProfile = ps.RapidParams.ModelProfile
	}
}

func (s *State) saveLocked() {
	if s.filePath == "" {
		return
	}
	ps := persistedSettings{
		SourceLang:    s.sourceLang,
		TargetLang:    s.targetLang,
		Hotkey:        s.hotkey,
		PixelFontMode: s.pixelFontMode,
		OCREngine:     s.ocrEngine,
		RapidParams:   s.rapidParams,
	}
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.filePath), 0755)
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0600); err == nil {
		_ = os.Rename(tmp, s.filePath)
	}
}

func (s *State) GetLanguages() (source, target string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sourceLang, s.targetLang
}

func (s *State) SetSourceLang(code string) {
	s.mu.Lock()
	s.sourceLang = code
	s.saveLocked()
	s.mu.Unlock()
}

func (s *State) SetTargetLang(code string) {
	s.mu.Lock()
	s.targetLang = code
	s.saveLocked()
	s.mu.Unlock()
}

func (s *State) GetHotkey() platform.HotkeyChoice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hotkey
}

func (s *State) SetHotkey(choice platform.HotkeyChoice) {
	s.mu.Lock()
	s.hotkey = choice
	s.saveLocked()
	s.mu.Unlock()
}

func (s *State) GetPixelFontMode() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pixelFontMode
}

func (s *State) SetPixelFontMode(enabled bool) {
	s.mu.Lock()
	s.pixelFontMode = enabled
	s.saveLocked()
	s.mu.Unlock()
}

func (s *State) GetOCREngine() platform.OCREngineChoice {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ocrEngine
}

func (s *State) SetOCREngine(engine platform.OCREngineChoice) {
	s.mu.Lock()
	s.ocrEngine = engine
	s.saveLocked()
	s.mu.Unlock()
}

func (s *State) GetRapidParams() platform.RapidOCRParams {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rapidParams
}

func (s *State) SetRapidParams(params platform.RapidOCRParams) {
	s.mu.Lock()
	s.rapidParams = params
	s.saveLocked()
	s.mu.Unlock()
}

func LabelForLang(code string) string {
	for _, opt := range SourceLanguages {
		if opt.Code == code {
			return opt.Label
		}
	}
	for _, opt := range TargetLanguages {
		if opt.Code == code {
			return opt.Label
		}
	}
	return code
}
