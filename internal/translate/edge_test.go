package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"game-translator/internal/platform"
)

func TestEdgeTranslatorNativeBatching(t *testing.T) {
	var reqCount atomic.Int32
	tr := NewEdgeTranslator()
	tr.endpoint = "https://mock.edge.local/translate"
	tr.requestDelay = 5 * time.Millisecond
	tr.maxBatchSize = 20
	tr.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			reqCount.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var in []string
			if err := json.Unmarshal(raw, &in); err != nil {
				t.Fatalf("bad JSON body: %v", err)
			}
			out := make([]edgeResponseItem, len(in))
			for i, s := range in {
				out[i] = edgeResponseItem{
					Translations: []struct {
						Text string `json:"text"`
						To   string `json:"to"`
					}{{Text: "[EDGE]" + s, To: "zh-Hant"}},
				}
			}
			b, _ := json.Marshal(out)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(b)),
				Header:     make(http.Header),
			}, nil
		}),
	}

	texts := []string{"Attack", "Defense", "Magic", "Quest", "Map"}
	got := make([]string, len(texts))
	err := tr.TranslateStream(context.Background(), "en", "zh-Hant", texts, func(idx int, translated string) {
		got[idx] = translated
	})
	if err != nil {
		t.Fatalf("Edge TranslateStream failed: %v", err)
	}
	if reqCount.Load() != 1 {
		t.Fatalf("expected all 5 items in 1 single HTTP request, got %d", reqCount.Load())
	}
	for i, s := range texts {
		if got[i] != "[EDGE]"+s {
			t.Fatalf("got[%d]=%q, want %q", i, got[i], "[EDGE]"+s)
		}
	}
}

type failingTranslator struct{}

func (failingTranslator) TranslateBatch(ctx context.Context, s, d string, t []string) ([]string, error) {
	return nil, errors.New("429 rate limited")
}
func (failingTranslator) TranslateStream(ctx context.Context, s, d string, t []string, cb func(int, string)) error {
	return errors.New("429 rate limited")
}
func (failingTranslator) CheckAvailability(ctx context.Context, s, d string) (string, error) {
	return "installed", nil
}
func (failingTranslator) Close() error { return nil }

type stubTranslator struct{ prefix string }

func (st stubTranslator) TranslateBatch(ctx context.Context, s, d string, t []string) ([]string, error) {
	out := make([]string, len(t))
	for i, x := range t {
		out[i] = st.prefix + x
	}
	return out, nil
}
func (st stubTranslator) TranslateStream(ctx context.Context, s, d string, t []string, cb func(int, string)) error {
	for i, x := range t {
		cb(i, st.prefix+x)
	}
	return nil
}
func (st stubTranslator) CheckAvailability(ctx context.Context, s, d string) (string, error) {
	return "installed", nil
}
func (st stubTranslator) Close() error { return nil }

func TestFallbackTranslatorFailoverAndCooldown(t *testing.T) {
	fb := NewFallbackTranslator(
		struct {
			Name       string
			Translator platform.Translator
		}{Name: "Primary", Translator: failingTranslator{}},
		struct {
			Name       string
			Translator platform.Translator
		}{Name: "Backup", Translator: stubTranslator{prefix: "OK:"}},
	)
	res, err := fb.TranslateBatch(context.Background(), "en", "zh-Hant", []string{"Play", "Quit"})
	if err != nil {
		t.Fatalf("expected failover to succeed, got %v", err)
	}
	if res[0] != "OK:Play" || res[1] != "OK:Quit" {
		t.Fatalf("unexpected failover result: %v", res)
	}
}
