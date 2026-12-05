package config

import (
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

// State holds thread-safe runtime user preferences.
type State struct {
	mu            sync.RWMutex
	sourceLang    string
	targetLang    string
	hotkey        platform.HotkeyChoice
	pixelFontMode bool
}

func NewDefaultState() *State {
	return &State{
		sourceLang:    "en",
		targetLang:    "zh-Hant",
		hotkey:        platform.HotkeyRightCtrl,
		pixelFontMode: false,
	}
}

func (s *State) GetPixelFontMode() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.pixelFontMode
}

func (s *State) SetPixelFontMode(enabled bool) {
	s.mu.Lock()
	s.pixelFontMode = enabled
	s.mu.Unlock()
}

func (s *State) GetLanguages() (source, target string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sourceLang, s.targetLang
}

func (s *State) SetSourceLang(code string) {
	s.mu.Lock()
	s.sourceLang = code
	s.mu.Unlock()
}

func (s *State) SetTargetLang(code string) {
	s.mu.Lock()
	s.targetLang = code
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
