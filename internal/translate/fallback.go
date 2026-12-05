package translate

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"game-translator/internal/platform"
)

type providerSlot struct {
	name          string
	translator    platform.Translator
	cooldownUntil time.Time
}

// FallbackTranslator tries providers in order with an automatic circuit-breaker cooldown
// so if one free endpoint rate-limits or fails, requests route seamlessly to the backup.
type FallbackTranslator struct {
	mu       sync.Mutex
	slots    []*providerSlot
	cooldown time.Duration
}

func NewFallbackTranslator(named ...struct {
	Name       string
	Translator platform.Translator
}) *FallbackTranslator {
	slots := make([]*providerSlot, 0, len(named))
	for _, n := range named {
		if n.Translator == nil {
			continue
		}
		slots = append(slots, &providerSlot{name: n.Name, translator: n.Translator})
	}
	return &FallbackTranslator{
		slots:    slots,
		cooldown: 3 * time.Minute,
	}
}

func NewWindowsDefaultTranslator() *FallbackTranslator {
	return NewFallbackTranslator(
		struct {
			Name       string
			Translator platform.Translator
		}{Name: "Edge", Translator: NewEdgeTranslator()},
		struct {
			Name       string
			Translator platform.Translator
		}{Name: "Google", Translator: NewGoogleTranslator()},
	)
}

func (f *FallbackTranslator) orderedSlots() []*providerSlot {
	f.mu.Lock()
	defer f.mu.Unlock()

	now := time.Now()
	ready := make([]*providerSlot, 0, len(f.slots))
	cooling := make([]*providerSlot, 0, len(f.slots))
	for _, s := range f.slots {
		if now.Before(s.cooldownUntil) {
			cooling = append(cooling, s)
		} else {
			ready = append(ready, s)
		}
	}
	return append(ready, cooling...)
}

func (f *FallbackTranslator) markCooldown(s *providerSlot) {
	f.mu.Lock()
	s.cooldownUntil = time.Now().Add(f.cooldown)
	f.mu.Unlock()
}

func (f *FallbackTranslator) TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]string, len(texts))
	copy(out, texts)
	err := f.TranslateStream(ctx, sourceLang, targetLang, texts, func(index int, translated string) {
		if index >= 0 && index < len(out) {
			out[index] = translated
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (f *FallbackTranslator) TranslateStream(
	ctx context.Context,
	sourceLang, targetLang string,
	texts []string,
	onItem func(index int, translated string),
) error {
	if len(texts) == 0 {
		return nil
	}

	remainingIdx := make([]int, len(texts))
	for i := range texts {
		remainingIdx[i] = i
	}

	var lastErr error
	for _, slot := range f.orderedSlots() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(remainingIdx) == 0 {
			return nil
		}

		subTexts := make([]string, len(remainingIdx))
		for k, origIdx := range remainingIdx {
			subTexts[k] = texts[origIdx]
		}
		doneMap := make(map[int]bool, len(remainingIdx))

		err := slot.translator.TranslateStream(ctx, sourceLang, targetLang, subTexts, func(subIdx int, translated string) {
			if subIdx < 0 || subIdx >= len(remainingIdx) {
				return
			}
			origIdx := remainingIdx[subIdx]
			doneMap[origIdx] = true
			if onItem != nil {
				onItem(origIdx, translated)
			}
		})
		if err == nil {
			return nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return err
		}

		log.Printf("[translate] provider %s failed (%v); failing over", slot.name, err)
		f.markCooldown(slot)
		lastErr = err

		// Only send untranslated remainder to the next provider.
		nextRemaining := make([]int, 0, len(remainingIdx)-len(doneMap))
		for _, origIdx := range remainingIdx {
			if !doneMap[origIdx] {
				nextRemaining = append(nextRemaining, origIdx)
			}
		}
		remainingIdx = nextRemaining
	}

	if len(remainingIdx) == 0 {
		return nil
	}
	return lastErr
}

func (f *FallbackTranslator) CheckAvailability(ctx context.Context, sourceLang, targetLang string) (string, error) {
	_, _, _ = ctx, sourceLang, targetLang
	return "installed", nil
}

func (f *FallbackTranslator) Close() error {
	for _, s := range f.slots {
		_ = s.translator.Close()
	}
	return nil
}
