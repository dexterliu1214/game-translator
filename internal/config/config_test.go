package config

import (
	"path/filepath"
	"testing"

	"game-translator/internal/platform"
)

func TestStatePersistenceAndRapidParams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")

	s1 := NewStateWithPath(path)
	s1.SetSourceLang("ja")
	s1.SetTargetLang("zh-Hant")
	s1.SetPixelFontMode(true)
	s1.SetRapidParams(platform.RapidOCRParams{
		MaxSideLen:   0,
		BoxThresh:    0.15,
		UnClipRatio:  2.2,
		ModelProfile: "ppocrv4_ch",
	})

	s2 := NewStateWithPath(path)
	src, dst := s2.GetLanguages()
	if src != "ja" || dst != "zh-Hant" {
		t.Fatalf("unexpected persisted langs: %s -> %s", src, dst)
	}
	if !s2.GetPixelFontMode() {
		t.Fatalf("expected PixelFontMode=true to persist")
	}
	rp := s2.GetRapidParams()
	if rp.MaxSideLen != 0 || rp.BoxThresh != 0.15 || rp.UnClipRatio != 2.2 || rp.ModelProfile != "ppocrv4_ch" {
		t.Fatalf("unexpected persisted RapidParams: %+v", rp)
	}
}
