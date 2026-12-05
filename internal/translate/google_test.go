package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestParseGoogleSingleResponse(t *testing.T) {
	sample := `[[["新任務解鎖。","New Quest Unlocked.",null,null,10],["按右 Ctrl 進行翻譯","Press Right Ctrl to translate",null,null,10]],null,"en"]`
	got, err := parseGoogleSingleResponse([]byte(sample))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := "新任務解鎖。按右 Ctrl 進行翻譯"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestMapGoogleLang(t *testing.T) {
	cases := map[string]string{
		"auto":    "auto",
		"zh-Hant": "zh-TW",
		"zh-Hans": "zh-CN",
		"en":      "en",
		"ja":      "ja",
	}
	for in, want := range cases {
		if got := mapGoogleLang(in); got != want {
			t.Fatalf("mapGoogleLang(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGoogleTranslatorSequentialChunkingAndStreaming(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var totalReqs atomic.Int32

	tr := NewGoogleTranslator()
	tr.endpoint = "http://mock.local/translate"
	tr.requestDelay = 10 * time.Millisecond
	tr.maxChunkSize = 3
	tr.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			totalReqs.Add(1)

			q := r.URL.Query().Get("q")
			lines := strings.Split(q, "\n")
			var segs []any
			for i, l := range lines {
				suffix := "\n"
				if i == len(lines)-1 {
					suffix = ""
				}
				segs = append(segs, []any{"[ZH]" + l + suffix, l + suffix})
			}
			body, _ := json.Marshal([]any{segs, nil, "en"})
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(body)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	inputs := []string{"Attack", "Defense", "Magic", "Inventory", "Settings"}
	got := make([]string, len(inputs))
	err := tr.TranslateStream(context.Background(), "en", "zh-Hant", inputs, func(idx int, translated string) {
		got[idx] = translated
	})
	if err != nil {
		t.Fatalf("TranslateStream failed: %v", err)
	}

	if maxInFlight.Load() != 1 {
		t.Fatalf("expected strictly sequential requests (maxInFlight=1), got %d", maxInFlight.Load())
	}
	if totalReqs.Load() != 2 {
		t.Fatalf("expected 5 items chunked by 3 into 2 HTTP requests, got %d", totalReqs.Load())
	}
	for i, in := range inputs {
		want := "[ZH]" + in
		if got[i] != want {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want)
		}
	}
}
