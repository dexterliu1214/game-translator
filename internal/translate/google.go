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

// GoogleTranslator uses the free Google Translate HTTP endpoint with bounded concurrency
// and progressive streaming callbacks. Works across Windows, macOS, and Linux with zero setup.
type GoogleTranslator struct {
	client      *http.Client
	endpoint    string
	concurrency int
}

func NewGoogleTranslator() *GoogleTranslator {
	return &GoogleTranslator{
		client: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     60 * time.Second,
			},
		},
		endpoint:    "https://translate.googleapis.com/translate_a/single",
		concurrency: 4,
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

func (g *GoogleTranslator) translateOne(ctx context.Context, src, dst, text string) (string, error) {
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
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	resp, err := g.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		return "", errors.New("Google 翻譯請求過於頻繁（429），請稍後再試")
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

func (g *GoogleTranslator) TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]string, len(texts))
	copy(out, texts)

	var mu sync.Mutex
	err := g.TranslateStream(ctx, sourceLang, targetLang, texts, func(index int, translated string) {
		mu.Lock()
		if index >= 0 && index < len(out) {
			out[index] = translated
		}
		mu.Unlock()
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

	type job struct {
		index int
		text  string
	}

	jobs := make(chan job, len(texts))
	for i, t := range texts {
		jobs <- job{index: i, text: t}
	}
	close(jobs)

	workers := g.concurrency
	if workers <= 0 {
		workers = 4
	}
	if len(texts) < workers {
		workers = len(texts)
	}

	var (
		wg       sync.WaitGroup
		cbMu     sync.Mutex
		errMu    sync.Mutex
		firstErr error
		okCount  int
	)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					return
				}
				translated, err := g.translateOne(ctx, src, dst, j.text)
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					continue
				}
				cbMu.Lock()
				okCount++
				if onItem != nil && ctx.Err() == nil {
					onItem(j.index, translated)
				}
				cbMu.Unlock()
			}
		}()
	}

	wg.Wait()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if okCount == 0 && firstErr != nil {
		return firstErr
	}
	return nil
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
