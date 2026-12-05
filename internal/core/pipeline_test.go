package core

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"game-translator/internal/config"
	"game-translator/internal/platform"
)

type mockOCR struct {
	delay         time.Duration
	calls         atomic.Int32
	inFlight      atomic.Int32
	maxConcurrent atomic.Int32
}

func (m *mockOCR) ActiveDisplay() platform.DisplayInfo {
	return platform.DisplayInfo{Width: 1920, Height: 1080, Scale: 1}
}

func (m *mockOCR) CaptureAndRecognize(ctx context.Context, sourceLang string, pixelFontMode bool) (*platform.CaptureOCRResult, error) {
	cur := m.inFlight.Add(1)
	for {
		prev := m.maxConcurrent.Load()
		if cur <= prev || m.maxConcurrent.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer m.inFlight.Add(-1)
	m.calls.Add(1)

	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	return &platform.CaptureOCRResult{
		Display: m.ActiveDisplay(),
		Boxes: []platform.OCRBox{
			{Text: "Press Start", Rect: platform.Rect{X: 100, Y: 100, W: 140, H: 24}, Confidence: 0.99},
		},
	}, nil
}

type mockTranslator struct{}

func (mockTranslator) TranslateBatch(ctx context.Context, src, dst string, texts []string) ([]string, error) {
	out := make([]string, len(texts))
	for i, s := range texts {
		out[i] = "譯:" + s
	}
	return out, nil
}

func (mockTranslator) TranslateStream(ctx context.Context, src, dst string, texts []string, onItem func(int, string)) error {
	for i, s := range texts {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		onItem(i, "譯:"+s)
	}
	return nil
}

func (mockTranslator) CheckAvailability(ctx context.Context, src, dst string) (string, error) {
	return "installed", nil
}

func (mockTranslator) Close() error { return nil }

type mockOverlay struct {
	mu          sync.Mutex
	shownItems  int
	shownStatus int
	visible     bool
}

func (m *mockOverlay) ShowStatus(display platform.DisplayInfo, message string) {
	m.mu.Lock()
	m.shownStatus++
	m.visible = true
	m.mu.Unlock()
}

func (m *mockOverlay) ShowItems(display platform.DisplayInfo, items []platform.OverlayItem, banner string) {
	m.mu.Lock()
	m.shownItems += len(items)
	m.visible = true
	m.mu.Unlock()
}

func (m *mockOverlay) Hide() {
	m.mu.Lock()
	m.visible = false
	m.mu.Unlock()
}

func TestPipelineDebounceIgnoresAccidentalShortTaps(t *testing.T) {
	ocr := &mockOCR{delay: 10 * time.Millisecond}
	ov := &mockOverlay{}
	p := NewPipeline(config.NewDefaultState(), ocr, mockTranslator{}, ov)
	p.cache = NewLRUCache(32)
	p.holdDebounce = 60 * time.Millisecond

	for i := 0; i < 5; i++ {
		p.StartHold()
		time.Sleep(15 * time.Millisecond)
		p.EndHold()
	}
	time.Sleep(100 * time.Millisecond)

	if got := ocr.calls.Load(); got != 0 {
		t.Fatalf("expected 0 OCR calls for short taps below debounce, got %d", got)
	}
	ov.mu.Lock()
	if ov.visible {
		ov.mu.Unlock()
		t.Fatalf("expected overlay to stay hidden")
	}
	ov.mu.Unlock()
}

func TestPipelineRapidSpamNeverConcurrentlyPilesOCR(t *testing.T) {
	ocr := &mockOCR{delay: 50 * time.Millisecond}
	ov := &mockOverlay{}
	p := NewPipeline(config.NewDefaultState(), ocr, mockTranslator{}, ov)
	p.cache = NewLRUCache(32)
	p.holdDebounce = 15 * time.Millisecond

	// Rapidly start/stop multiple times, then hold cleanly on the final press.
	for i := 0; i < 6; i++ {
		p.StartHold()
		time.Sleep(20 * time.Millisecond)
		p.EndHold()
	}
	p.StartHold()
	time.Sleep(180 * time.Millisecond)

	if maxC := ocr.maxConcurrent.Load(); maxC > 1 {
		t.Fatalf("expected at most 1 concurrent OCR job, got %d", maxC)
	}

	ov.mu.Lock()
	vis := ov.visible
	shown := ov.shownItems
	ov.mu.Unlock()
	if !vis || shown == 0 {
		t.Fatalf("expected final held press to render translated items (visible=%v, shown=%d)", vis, shown)
	}

	p.EndHold()
	ov.mu.Lock()
	if ov.visible {
		ov.mu.Unlock()
		t.Fatalf("expected overlay hidden after EndHold")
	}
	ov.mu.Unlock()
}
