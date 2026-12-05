package core

import (
	"testing"

	"game-translator/internal/platform"
)

func TestGroupOCRBoxesMergesParagraphAndKeepsSeparateColumns(t *testing.T) {
	boxes := []platform.OCRBox{
		{
			Text:       "You have discovered a",
			Rect:       platform.Rect{X: 100, Y: 500, W: 260, H: 22},
			Confidence: 0.95,
			BgColor:    platform.Color{R: 20, G: 20, B: 25, A: 255},
		},
		{
			Text:       "hidden treasure chest!",
			Rect:       platform.Rect{X: 102, Y: 528, W: 245, H: 22},
			Confidence: 0.96,
			BgColor:    platform.Color{R: 24, G: 24, B: 30, A: 255},
		},
		{
			Text:       "Inventory",
			Rect:       platform.Rect{X: 700, Y: 500, W: 110, H: 22},
			Confidence: 0.98,
			BgColor:    platform.Color{R: 240, G: 240, B: 240, A: 255},
		},
		{
			Text:       "9999",
			Rect:       platform.Rect{X: 900, Y: 40, W: 50, H: 20},
			Confidence: 0.99,
		},
	}

	groups := GroupOCRBoxes(boxes, "en")
	if len(groups) != 2 {
		t.Fatalf("expected 2 merged groups (excluding pure numbers), got %d: %+v", len(groups), groups)
	}

	if groups[0].Text != "You have discovered a hidden treasure chest!" {
		t.Fatalf("unexpected merged text: %q", groups[0].Text)
	}
	if groups[0].TextColor.R < 200 {
		t.Fatalf("expected light text on dark background, got %+v", groups[0].TextColor)
	}

	if groups[1].Text != "Inventory" {
		t.Fatalf("unexpected second group text: %q", groups[1].Text)
	}
	if groups[1].TextColor.R > 50 {
		t.Fatalf("expected dark text on light background, got %+v", groups[1].TextColor)
	}
}
