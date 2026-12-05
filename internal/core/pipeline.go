package core

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"game-translator/internal/config"
	"game-translator/internal/platform"
)

const defaultHoldDebounce = 60 * time.Millisecond

// Pipeline orchestrates the hold-to-translate lifecycle with progressive streaming overlay updates:
// KeyDown -> 60ms debounce -> Single-slot Capture & OCR -> Group -> Paint cached -> Stream translate -> Render
// KeyUp   -> Cancel in-flight task immediately & Hide Overlay
type Pipeline struct {
	state        *config.State
	ocr          platform.ScreenOCR
	translator   platform.Translator
	overlay      platform.OverlayRenderer
	cache        *LRUCache
	holdDebounce time.Duration
	ocrSem       chan struct{} // Strictly 1 active OCR capture at a time; cancelled taps drop immediately.

	mu       sync.Mutex
	active   bool
	runID    uint64
	cancelFn context.CancelFunc
}

func NewPipeline(
	state *config.State,
	ocr platform.ScreenOCR,
	translator platform.Translator,
	overlay platform.OverlayRenderer,
) *Pipeline {
	return &Pipeline{
		state:        state,
		ocr:          ocr,
		translator:   translator,
		overlay:      overlay,
		cache:        NewPersistentLRUCache(DefaultCachePath(), DefaultCacheCapacity, DefaultCacheMaxBytes, DefaultCacheTTL),
		holdDebounce: defaultHoldDebounce,
		ocrSem:       make(chan struct{}, 1),
	}
}

// Close flushes pending cache updates cleanly to disk.
func (p *Pipeline) Close() {
	if p.cache != nil {
		p.cache.Close()
	}
}

func (p *Pipeline) StartHold() {
	p.mu.Lock()
	if p.active {
		p.mu.Unlock()
		return
	}
	p.active = true
	p.runID++
	myRunID := p.runID
	if p.cancelFn != nil {
		p.cancelFn()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	p.cancelFn = cancel
	debounce := p.holdDebounce
	p.mu.Unlock()

	go p.execute(ctx, myRunID, 0, debounce)
}

func (p *Pipeline) EndHold() {
	p.mu.Lock()
	p.active = false
	p.runID++
	if p.cancelFn != nil {
		p.cancelFn()
		p.cancelFn = nil
	}
	p.mu.Unlock()

	p.overlay.Hide()
}

func (p *Pipeline) RunTimedPreview(duration time.Duration) {
	p.mu.Lock()
	p.active = true
	p.runID++
	myRunID := p.runID
	if p.cancelFn != nil {
		p.cancelFn()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	p.cancelFn = cancel
	p.mu.Unlock()

	go p.execute(ctx, myRunID, duration, 0)
}

// IsActive reports whether a hold-to-translate session is currently in progress.
func (p *Pipeline) IsActive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active
}

func (p *Pipeline) isStillCurrent(myRunID uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.active && p.runID == myRunID
}

func (p *Pipeline) execute(ctx context.Context, myRunID uint64, autoHideAfter, debounce time.Duration) {
	// Debounce accidental ultra-short key taps so we don't fire unnecessary captures.
	if debounce > 0 {
		timer := time.NewTimer(debounce)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if !p.isStillCurrent(myRunID) {
			return
		}
	}

	startTime := time.Now()
	srcLang, dstLang := p.state.GetLanguages()
	pixelMode := p.state.GetPixelFontMode()
	ocrEngine := p.state.GetOCREngine()

	modeTag := ""
	if ocrEngine == platform.OCREngineRapidOCR {
		modeTag += "｜PaddleOCR"
	}
	if pixelMode {
		modeTag += "｜像素強化"
	}

	// Immediate visual feedback (overlay has NSWindowSharingNone / WDA_EXCLUDEFROMCAPTURE so it won't pollute screenshots).
	display := p.ocr.ActiveDisplay()
	if display.Width > 0 && display.Height > 0 {
		p.overlay.ShowStatus(display, fmt.Sprintf("正在掃描畫面（%s → %s%s）...", srcLang, dstLang, modeTag))
	}

	// Single-slot OCR gate: never pile up concurrent OCR jobs during rapid key spamming.
	// Cancelled intermediate presses drop immediately here without running OCR.
	select {
	case p.ocrSem <- struct{}{}:
	case <-ctx.Done():
		return
	}
	if !p.isStillCurrent(myRunID) {
		<-p.ocrSem
		return
	}

	// Step 1: Capture active display & run local OCR.
	captureRes, err := p.ocr.CaptureAndRecognize(ctx, platform.OCROptions{
		SourceLang:    srcLang,
		PixelFontMode: pixelMode,
		Engine:        ocrEngine,
		RapidParams:   p.state.GetRapidParams(),
	})
	<-p.ocrSem
	if err != nil {
		if errors.Is(err, context.Canceled) || !p.isStillCurrent(myRunID) {
			return
		}
		log.Printf("[pipeline] capture/ocr error: %v", err)
		errDisplay := display
		if captureRes != nil && captureRes.Display.Width > 0 {
			errDisplay = captureRes.Display
		}
		if errDisplay.Width > 0 {
			p.overlay.ShowStatus(errDisplay, fmt.Sprintf("擷取/OCR 失敗：%v", err))
		}
		p.maybeAutoHide(myRunID, autoHideAfter)
		return
	}
	if !p.isStillCurrent(myRunID) {
		return
	}

	if captureRes.Display.Width > 0 {
		display = captureRes.Display
	}
	ocrElapsed := time.Since(startTime)

	// Step 2: Merge nearby OCR lines into dialogue/tooltip paragraphs.
	groups := GroupOCRBoxes(captureRes.Boxes, srcLang)
	if len(groups) == 0 {
		log.Printf("[pipeline] no text detected (ocr=%dms raw_boxes=%d)", ocrElapsed.Milliseconds(), len(captureRes.Boxes))
		p.overlay.ShowStatus(display, fmt.Sprintf("畫面未偵測到可翻譯文字（OCR %dms）", ocrElapsed.Milliseconds()))
		p.maybeAutoHide(myRunID, autoHideAfter)
		return
	}

	// Step 3: Resolve cached items immediately & deduplicate cache misses.
	translated := make([]string, len(groups))
	hasTranslated := make([]bool, len(groups))

	type uniqueMiss struct {
		text      string
		groupIdxs []int
		priority  float64
	}
	missByText := make(map[string]*uniqueMiss)
	var misses []*uniqueMiss

	centerX := display.Width * 0.5
	centerY := display.Height * 0.58 // Slightly lower than center (game dialogue / subtitles area)

	cachedCount := 0
	for i, g := range groups {
		cleanText := strings.Join(strings.Fields(strings.TrimSpace(g.Text)), " ")
		if cached, ok := p.cache.Get(srcLang, dstLang, cleanText); ok {
			translated[i] = cached
			hasTranslated[i] = true
			cachedCount++
			continue
		}
		dedupKey := NormalizeCacheText(cleanText)
		if dedupKey == "" {
			dedupKey = cleanText
		}
		if existing, ok := missByText[dedupKey]; ok {
			existing.groupIdxs = append(existing.groupIdxs, i)
			continue
		}
		// Higher priority for text near center/dialogue area and larger font height.
		gx := g.Rect.X + g.Rect.W*0.5
		gy := g.Rect.Y + g.Rect.H*0.5
		dx := (gx - centerX) / math.Max(1, display.Width)
		dy := (gy - centerY) / math.Max(1, display.Height)
		dist := math.Hypot(dx, dy)
		sizeBonus := math.Min(g.Rect.H/40.0, 0.5)
		um := &uniqueMiss{
			text:      cleanText,
			groupIdxs: []int{i},
			priority:  dist - sizeBonus,
		}
		missByText[dedupKey] = um
		misses = append(misses, um)
	}

	// Sort misses so the most prominent/central text translates and renders FIRST.
	sort.Slice(misses, func(i, j int) bool {
		return misses[i].priority < misses[j].priority
	})

	buildItems := func() []platform.OverlayItem {
		items := make([]platform.OverlayItem, 0, len(groups))
		for i, g := range groups {
			if !hasTranslated[i] || translated[i] == "" {
				continue
			}
			items = append(items, platform.OverlayItem{
				Rect:      g.Rect,
				Text:      translated[i],
				BgColor:   g.BgColor,
				TextColor: g.TextColor,
			})
		}
		return items
	}

	// Render cached items immediately if we have any.
	if cachedCount > 0 && len(misses) > 0 {
		p.overlay.ShowItems(
			display,
			buildItems(),
			fmt.Sprintf("離線翻譯中 %s → %s｜已譯 %d/%d（OCR %dms）", srcLang, dstLang, cachedCount, len(groups), ocrElapsed.Milliseconds()),
		)
	} else if len(misses) > 0 {
		p.overlay.ShowStatus(
			display,
			fmt.Sprintf("正在離線翻譯 %d 處文字（%s → %s｜OCR %dms）...", len(misses), srcLang, dstLang, ocrElapsed.Milliseconds()),
		)
	}

	// Step 4: Stream translate unique misses and repaint overlay progressively as each block arrives!
	if len(misses) > 0 {
		missTexts := make([]string, len(misses))
		for i, m := range misses {
			missTexts[i] = m.text
		}

		doneGroups := cachedCount
		var lastRender time.Time

		err := p.translator.TranslateStream(ctx, srcLang, dstLang, missTexts, func(missIdx int, outText string) {
			if !p.isStillCurrent(myRunID) || missIdx < 0 || missIdx >= len(misses) {
				return
			}
			m := misses[missIdx]
			if outText == "" {
				outText = m.text
			}
			p.cache.Set(srcLang, dstLang, m.text, outText)
			for _, gi := range m.groupIdxs {
				translated[gi] = outText
				hasTranslated[gi] = true
				doneGroups++
			}

			// Throttle UI repaints lightly (~80ms) while showing the very first block instantly.
			now := time.Now()
			if lastRender.IsZero() || now.Sub(lastRender) >= 80*time.Millisecond || doneGroups == len(groups) {
				lastRender = now
				banner := fmt.Sprintf("離線翻譯中 %s → %s｜%d/%d 處", srcLang, dstLang, doneGroups, len(groups))
				p.overlay.ShowItems(display, buildItems(), banner)
			}
		})

		if err != nil {
			if errors.Is(err, context.Canceled) || !p.isStillCurrent(myRunID) {
				return
			}
			log.Printf("[pipeline] translate error: %v", err)
			items := buildItems()
			if len(items) > 0 {
				p.overlay.ShowItems(display, items, fmt.Sprintf("部分翻譯失敗：%v", err))
			} else {
				p.overlay.ShowStatus(display, fmt.Sprintf("翻譯失敗：%v", err))
			}
			p.maybeAutoHide(myRunID, autoHideAfter)
			return
		}
	}

	if !p.isStillCurrent(myRunID) {
		return
	}

	finalItems := buildItems()
	totalMs := time.Since(startTime).Milliseconds()
	log.Printf("[pipeline] rendered %d/%d items (%s->%s, unique_misses=%d) in %dms (ocr=%dms)",
		len(finalItems), len(groups), srcLang, dstLang, len(misses), totalMs, ocrElapsed.Milliseconds())
	banner := fmt.Sprintf("離線翻譯 %s → %s｜%d 處｜%dms", srcLang, dstLang, len(finalItems), totalMs)
	p.overlay.ShowItems(display, finalItems, banner)
	p.maybeAutoHide(myRunID, autoHideAfter)
}

func (p *Pipeline) maybeAutoHide(myRunID uint64, d time.Duration) {
	if d <= 0 {
		return
	}
	time.AfterFunc(d, func() {
		if p.isStillCurrent(myRunID) {
			p.EndHold()
		}
	})
}
