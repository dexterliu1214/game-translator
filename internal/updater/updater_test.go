package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCheckAndDownloadVerify(t *testing.T) {
	payload := []byte("fake-binary-content-v2")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	manifest := Manifest{
		Commit:        "abc1234",
		Tag:           "latest",
		WindowsURL:    "https://mock.local/GameTranslator.exe",
		WindowsSHA256: hexSum,
		MacOSURL:      "https://mock.local/GameTranslator-macOS-arm64.zip",
		MacOSSHA256:   hexSum,
	}
	manifestBytes, _ := json.Marshal(manifest)

	u := &Updater{
		manifestURL:   "https://mock.local/version.json",
		currentCommit: "1111111",
		goos:          "windows",
		client: &http.Client{
			Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/version.json" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(manifestBytes)),
						Header:     make(http.Header),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewReader(payload)),
					Header:     make(http.Header),
				}, nil
			}),
		},
	}

	res, err := u.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !res.Available {
		t.Fatalf("expected update to be available")
	}

	// Valid SHA-256 should pass.
	path, err := u.DownloadAndVerify(context.Background(), res.DownloadURL, res.SHA256)
	if err != nil {
		t.Fatalf("DownloadAndVerify failed: %v", err)
	}
	defer os.Remove(path)

	// Tampered SHA-256 must fail and not leave a file behind.
	if badPath, err := u.DownloadAndVerify(context.Background(), res.DownloadURL, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		_ = os.Remove(badPath)
		t.Fatalf("expected checksum mismatch error")
	}

	// Up-to-date commit should report Available == false.
	u.currentCommit = "abc1234"
	res2, err := u.Check(context.Background())
	if err != nil {
		t.Fatalf("Check #2 failed: %v", err)
	}
	if res2.Available {
		t.Fatalf("expected Available == false when commit matches")
	}
}
