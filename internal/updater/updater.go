package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"game-translator/internal/version"
)

// Manifest is published alongside release assets as version.json.
type Manifest struct {
	Commit                string `json:"commit"`
	Tag                   string `json:"tag"`
	WindowsURL            string `json:"windows_url"`
	WindowsSHA256         string `json:"windows_sha256"`
	MacOSURL              string `json:"macos_url"`
	MacOSSHA256           string `json:"macos_sha256"`
	RapidOCRWindowsURL    string `json:"rapidocr_windows_url,omitempty"`
	RapidOCRWindowsSHA256 string `json:"rapidocr_windows_sha256,omitempty"`
}

// CheckResult describes whether a newer build is available.
type CheckResult struct {
	Available   bool
	Manifest    *Manifest
	DownloadURL string
	SHA256      string
}

type Updater struct {
	client        *http.Client
	manifestURL   string
	currentCommit string
	goos          string
}

func New() *Updater {
	return &Updater{
		client: &http.Client{
			Timeout: 90 * time.Second,
		},
		manifestURL:   version.ManifestURL,
		currentCommit: version.Commit,
		goos:          runtime.GOOS,
	}
}

func (u *Updater) Check(ctx context.Context) (*CheckResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.manifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "GameTranslator-Updater/"+u.currentCommit)

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("檢查更新連線失敗: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("檢查更新失敗（HTTP %d）", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}

	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("解析更新資訊失敗: %w", err)
	}

	targetOS := u.goos
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	dlURL, sha := assetForOS(&m, targetOS)
	if dlURL == "" {
		return &CheckResult{Available: false, Manifest: &m}, nil
	}

	remoteCommit := strings.TrimSpace(m.Commit)
	localCommit := strings.TrimSpace(u.currentCommit)
	available := remoteCommit != "" && !strings.EqualFold(remoteCommit, localCommit)

	return &CheckResult{
		Available:   available,
		Manifest:    &m,
		DownloadURL: dlURL,
		SHA256:      strings.ToLower(strings.TrimSpace(sha)),
	}, nil
}

func assetForOS(m *Manifest, goos string) (url, sha string) {
	switch goos {
	case "windows":
		return strings.TrimSpace(m.WindowsURL), m.WindowsSHA256
	case "darwin":
		return strings.TrimSpace(m.MacOSURL), m.MacOSSHA256
	default:
		return "", ""
	}
}

// DownloadAndVerify downloads url into a temporary file and verifies its SHA-256 hash if provided.
func (u *Updater) DownloadAndVerify(ctx context.Context, downloadURL, expectedSHA256 string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "GameTranslator-Updater/"+u.currentCommit)

	resp, err := u.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下載更新失敗: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下載更新失敗（HTTP %d）", resp.StatusCode)
	}

	ext := filepath.Ext(downloadURL)
	if ext == "" || len(ext) > 8 {
		ext = ".bin"
	}
	tmpFile, err := os.CreateTemp("", "gametranslator-update-*"+ext)
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()

	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmpFile, hasher), resp.Body)
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("寫入更新檔案失敗: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	expected := strings.ToLower(strings.TrimSpace(expectedSHA256))
	if expected != "" && gotSHA != expected {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("更新檔 SHA-256 校驗失敗（預期 %s，實際 %s）", expected[:12], gotSHA[:12])
	}

	return tmpPath, nil
}

// DownloadAndApply checks for a newer release, downloads & verifies it, and triggers self-replacement.
// Returns (true, manifest, nil) when an update was applied and the caller should exit immediately.
func (u *Updater) DownloadAndApply(ctx context.Context, allowDevOverride bool, onProgress func(msg string)) (bool, *Manifest, error) {
	if !allowDevOverride && (u.currentCommit == "" || u.currentCommit == "dev") {
		return false, nil, nil
	}

	res, err := u.Check(ctx)
	if err != nil {
		return false, nil, err
	}
	if !res.Available {
		return false, res.Manifest, nil
	}

	if onProgress != nil {
		onProgress(fmt.Sprintf("發現新版 %s，正在下載更新...", res.Manifest.Commit))
	}

	downloadedPath, err := u.DownloadAndVerify(ctx, res.DownloadURL, res.SHA256)
	if err != nil {
		return false, res.Manifest, err
	}

	if onProgress != nil {
		onProgress(fmt.Sprintf("正在套用新版 %s 並重啟...", res.Manifest.Commit))
	}

	if err := applyPlatformUpdate(downloadedPath); err != nil {
		_ = os.Remove(downloadedPath)
		return false, res.Manifest, err
	}
	return true, res.Manifest, nil
}

var ErrUnsupportedInstallLayout = errors.New("目前非標準打包執行環境，無法自動覆蓋")
