package translate

import (
	"bytes"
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

// EdgeTranslator uses Microsoft Edge's native free batch translation endpoint.
// A single HTTP POST translates up to 20 text blocks at once with exact 1-to-1 JSON ordering,
// dramatically reducing request frequency and avoiding 429 rate limits.
type EdgeTranslator struct {
	client       *http.Client
	endpoint     string
	maxBatchSize int
	maxBatchChar int
	requestDelay time.Duration

	mu        sync.Mutex
	lastReqAt time.Time
}

func NewEdgeTranslator() *EdgeTranslator {
	return &EdgeTranslator{
		client: &http.Client{
			Timeout: 12 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 2,
				IdleConnTimeout:     60 * time.Second,
			},
		},
		endpoint:     "https://edge.microsoft.com/translate/translatetext",
		maxBatchSize: 20,
		maxBatchChar: 3000,
		requestDelay: 250 * time.Millisecond,
	}
}

func mapEdgeLang(code string) string {
	switch strings.TrimSpace(code) {
	case "", "auto":
		return ""
	case "zh-TW", "zh-Hant":
		return "zh-Hant"
	case "zh-CN", "zh-Hans":
		return "zh-Hans"
	default:
		return code
	}
}

type edgeResponseItem struct {
	Translations []struct {
		Text string `json:"text"`
		To   string `json:"to"`
	} `json:"translations"`
}

func (e *EdgeTranslator) translateBatchRequest(ctx context.Context, src, dst string, lines []string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if !e.lastReqAt.IsZero() && e.requestDelay > 0 {
		wait := e.requestDelay - time.Since(e.lastReqAt)
		if wait > 0 {
			if err := sleepWithContext(ctx, wait); err != nil {
				return nil, err
			}
		}
	}

	bodyBytes, err := json.Marshal(lines)
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Set("from", src)
	params.Set("to", dst)
	params.Set("isEnterpriseClient", "false")
	reqURL := e.endpoint + "?" + params.Encode()

	backoffs := []time.Duration{0, 1000 * time.Millisecond}
	var lastErr error
	for attempt, backoff := range backoffs {
		if backoff > 0 {
			if err := sleepWithContext(ctx, backoff); err != nil {
				return nil, err
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0")

		resp, err := e.client.Do(req)
		e.lastReqAt = time.Now()
		if err != nil {
			lastErr = err
			if attempt == len(backoffs)-1 {
				return nil, err
			}
			continue
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusTooManyRequests {
			lastErr = errors.New("Edge 翻譯請求過於頻繁（429）")
			if attempt == len(backoffs)-1 {
				return nil, lastErr
			}
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Edge 翻譯 HTTP 錯誤：%d", resp.StatusCode)
		}
		if readErr != nil {
			return nil, readErr
		}

		var items []edgeResponseItem
		if err := json.Unmarshal(respBody, &items); err != nil {
			return nil, fmt.Errorf("解析 Edge 翻譯回應失敗: %w", err)
		}
		if len(items) != len(lines) {
			return nil, fmt.Errorf("Edge 翻譯筆數不符（預期 %d，收到 %d）", len(lines), len(items))
		}

		out := make([]string, len(items))
		for i, it := range items {
			if len(it.Translations) > 0 {
				out[i] = strings.TrimSpace(it.Translations[0].Text)
			} else {
				out[i] = lines[i]
			}
		}
		return out, nil
	}
	return nil, lastErr
}

func (e *EdgeTranslator) TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]string, len(texts))
	copy(out, texts)
	err := e.TranslateStream(ctx, sourceLang, targetLang, texts, func(index int, translated string) {
		if index >= 0 && index < len(out) {
			out[index] = translated
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (e *EdgeTranslator) TranslateStream(
	ctx context.Context,
	sourceLang, targetLang string,
	texts []string,
	onItem func(index int, translated string),
) error {
	if len(texts) == 0 {
		return nil
	}

	src := mapEdgeLang(sourceLang)
	dst := mapEdgeLang(targetLang)
	if dst == "" {
		dst = "zh-Hant"
	}
	if src != "" && src == dst {
		for i, t := range texts {
			if onItem != nil {
				onItem(i, t)
			}
		}
		return nil
	}

	chunks := buildChunks(texts, e.maxBatchSize, e.maxBatchChar)
	var firstErr error
	okCount := 0

	for _, ch := range chunks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		results, err := e.translateBatchRequest(ctx, src, dst, ch.lines)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			return firstErr
		}
		for k, idx := range ch.indices {
			okCount++
			if onItem != nil && k < len(results) {
				onItem(idx, results[k])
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

func (e *EdgeTranslator) CheckAvailability(ctx context.Context, sourceLang, targetLang string) (string, error) {
	_, _, _ = ctx, sourceLang, targetLang
	return "installed", nil
}

func (e *EdgeTranslator) Close() error {
	e.client.CloseIdleConnections()
	return nil
}
