package translate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// GoogleTranslator uses the free Google Translate HTTP endpoint sequentially
// with polite request pacing, small batch packing, and automatic 429 backoff
// so it avoids rate limiting while still streaming results quickly.
type GoogleTranslator struct {
	client       *http.Client
	endpoint     string
	requestDelay time.Duration
	maxChunkSize int
	maxChunkChar int
	mu           sync.Mutex // Serialize requests globally across presses to avoid bursts.
	lastReqAt    time.Time
}

func NewGoogleTranslator() *GoogleTranslator {
	return &GoogleTranslator{
		client: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 2,
				IdleConnTimeout:     60 * time.Second,
			},
		},
		endpoint:     "https://translate.googleapis.com/translate_a/single",
		requestDelay: 800 * time.Millisecond,
		maxChunkSize: 15,
		maxChunkChar: 1500,
	}
}

func mapGoogleLang(code string) string {
	switch strings.TrimSpace(code) {
	case "", "auto":
		return "auto"
	case "zh-Hant", "zh-TW":
		return "zh-TW"
	case "zh-Hans", "zh-CN":
		return "zh-CN"
	default:
		return code
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var errRateLimited = errors.New("Google 翻譯請求過於頻繁（429），請稍後再試")

func (g *GoogleTranslator) pacedRequest(ctx context.Context, src, dst, text string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !g.lastReqAt.IsZero() && g.requestDelay > 0 {
		wait := g.requestDelay - time.Since(g.lastReqAt)
		if wait > 0 {
			if err := sleepWithContext(ctx, wait); err != nil {
				return "", err
			}
		}
	}

	backoffs := []time.Duration{0, 1200 * time.Millisecond, 2500 * time.Millisecond}
	var lastErr error
	for attempt, backoff := range backoffs {
		if backoff > 0 {
			if err := sleepWithContext(ctx, backoff); err != nil {
				return "", err
			}
		}
		res, err := g.doRequest(ctx, src, dst, text)
		g.lastReqAt = time.Now()
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !errors.Is(err, errRateLimited) || attempt == len(backoffs)-1 {
			return "", err
		}
	}
	return "", lastErr
}

func (g *GoogleTranslator) doRequest(ctx context.Context, src, dst, text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return text, nil
	}
	if src != "auto" && src == dst {
		return text, nil
	}

	params := url.Values{}
	params.Set("client", "gtx")
	params.Set("sl", src)
	params.Set("tl", dst)
	params.Set("dt", "t")
	params.Set("q", text)

	reqURL := g.endpoint + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")

	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return "", errRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Google 翻譯 HTTP 錯誤：%d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	return parseGoogleSingleResponse(body)
}

// parseGoogleSingleResponse extracts the translated segments from Google's nested JSON array:
// [[[translatedSegment, originalSegment, ...], ...], ...]
func parseGoogleSingleResponse(body []byte) (string, error) {
	var root []any
	if err := json.Unmarshal(body, &root); err != nil {
		return "", fmt.Errorf("解析 Google 翻譯回應失敗: %w", err)
	}
	if len(root) == 0 {
		return "", errors.New("Google 翻譯回應為空")
	}
	sentences, ok := root[0].([]any)
	if !ok {
		return "", errors.New("Google 翻譯回應格式異常")
	}
	var sb strings.Builder
	for _, s := range sentences {
		seg, ok := s.([]any)
		if !ok || len(seg) == 0 {
			continue
		}
		if piece, ok := seg[0].(string); ok {
			sb.WriteString(piece)
		}
	}
	return sb.String(), nil
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}

type textChunk struct {
	indices []int
	lines   []string
}

func buildChunks(texts []string, maxSize, maxChars int) []textChunk {
	if maxSize <= 0 {
		maxSize = 1
	}
	if maxChars <= 0 {
		maxChars = 700
	}

	var chunks []textChunk
	var cur textChunk
	curChars := 0

	for i, raw := range texts {
		line := sanitizeSingleLine(raw)
		if line == "" {
			continue
		}
		if len(cur.lines) > 0 && (len(cur.lines) >= maxSize || curChars+len(line)+1 > maxChars) {
			chunks = append(chunks, cur)
			cur = textChunk{}
			curChars = 0
		}
		cur.indices = append(cur.indices, i)
		cur.lines = append(cur.lines, line)
		curChars += len(line) + 1
	}
	if len(cur.lines) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func (g *GoogleTranslator) TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]string, len(texts))
	copy(out, texts)

	err := g.TranslateStream(ctx, sourceLang, targetLang, texts, func(index int, translated string) {
		if index >= 0 && index < len(out) {
			out[index] = translated
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (g *GoogleTranslator) TranslateStream(
	ctx context.Context,
	sourceLang, targetLang string,
	texts []string,
	onItem func(index int, translated string),
) error {
	if len(texts) == 0 {
		return nil
	}

	src := mapGoogleLang(sourceLang)
	dst := mapGoogleLang(targetLang)
	if src != "auto" && src == dst {
		for i, t := range texts {
			if onItem != nil {
				onItem(i, t)
			}
		}
		return nil
	}

	chunks := buildChunks(texts, g.maxChunkSize, g.maxChunkChar)
	var firstErr error
	okCount := 0

	// Send strictly sequentially (one request at a time, paced by requestDelay) to prevent 429.
	for _, ch := range chunks {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if len(ch.lines) == 1 {
			translated, err := g.pacedRequest(ctx, src, dst, ch.lines[0])
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if firstErr == nil {
					firstErr = err
				}
				if errors.Is(err, errRateLimited) {
					break
				}
				continue
			}
			okCount++
			if onItem != nil {
				onItem(ch.indices[0], strings.TrimSpace(translated))
			}
			continue
		}

		// Pack small chunk separated by newline to slash HTTP request count by ~6x.
		joined := strings.Join(ch.lines, "\n")
		translated, err := g.pacedRequest(ctx, src, dst, joined)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			if errors.Is(err, errRateLimited) {
				break
			}
			continue
		}

		outLines := splitNonEmptyPreservingCount(translated, len(ch.lines))
		if len(outLines) == len(ch.lines) {
			for k, idx := range ch.indices {
				okCount++
				if onItem != nil {
					onItem(idx, strings.TrimSpace(outLines[k]))
				}
			}
			continue
		}

		// Fallback: if line alignment didn't match, translate items in this chunk one-by-one.
		for k, idx := range ch.indices {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			one, err := g.pacedRequest(ctx, src, dst, ch.lines[k])
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if firstErr == nil {
					firstErr = err
				}
				if errors.Is(err, errRateLimited) {
					break
				}
				continue
			}
			okCount++
			if onItem != nil {
				onItem(idx, strings.TrimSpace(one))
			}
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if okCount == 0 && firstErr != nil {
		return firstErr
	}
	return nil
}

func splitNonEmptyPreservingCount(s string, expected int) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	raw := strings.Split(strings.TrimSpace(s), "\n")
	if len(raw) == expected {
		return raw
	}
	// Sometimes Google inserts blank lines between translated lines; collapse blank lines if that matches.
	filtered := make([]string, 0, len(raw))
	for _, line := range raw {
		t := strings.TrimSpace(line)
		if t != "" {
			filtered = append(filtered, t)
		}
	}
	return filtered
}

func (g *GoogleTranslator) CheckAvailability(ctx context.Context, sourceLang, targetLang string) (string, error) {
	_ = ctx
	_ = sourceLang
	_ = targetLang
	return "installed", nil
}

func (g *GoogleTranslator) Close() error {
	g.client.CloseIdleConnections()
	return nil
}
