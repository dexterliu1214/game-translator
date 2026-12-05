//go:build darwin

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CleanupOldBinary is a no-op on macOS (the detached shell script removes the backup .app).
func CleanupOldBinary() {}

// applyPlatformUpdate extracts the downloaded macOS .zip and spawns a detached shell script
// that waits for the current process to exit, swaps GameTranslator.app, and relaunches it.
func applyPlatformUpdate(downloadedZipPath string) error {
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, _ = filepath.EvalSymlinks(exePath)

	// Expect <AppDir>/Contents/MacOS/game-translator
	appDir := filepath.Clean(filepath.Join(filepath.Dir(exePath), "..", ".."))
	if !strings.HasSuffix(appDir, ".app") {
		return ErrUnsupportedInstallLayout
	}

	stageDir, err := os.MkdirTemp("", "gametranslator-stage-*")
	if err != nil {
		return err
	}

	// Extract zip preserving macOS resource forks & signatures via ditto.
	extractCmd := exec.Command("/usr/bin/ditto", "-x", "-k", downloadedZipPath, stageDir)
	if out, err := extractCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("解壓 macOS 更新檔失敗: %v (%s)", err, string(out))
	}
	_ = os.Remove(downloadedZipPath)

	newApp := filepath.Join(stageDir, "GameTranslator.app")
	if st, err := os.Stat(newApp); err != nil || !st.IsDir() {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("更新壓縮檔中找不到 GameTranslator.app")
	}

	pid := os.Getpid()
	script := `
PID="$1"
OLD_APP="$2"
NEW_APP="$3"
STAGE_DIR="$4"

for i in $(seq 1 50); do
  if ! kill -0 "$PID" 2>/dev/null; then
    break
  fi
  sleep 0.1
done

BACKUP="${OLD_APP}.bak"
rm -rf "$BACKUP"
mv "$OLD_APP" "$BACKUP" || exit 1
if mv "$NEW_APP" "$OLD_APP"; then
  xattr -dr com.apple.quarantine "$OLD_APP" 2>/dev/null || true
  rm -rf "$BACKUP" "$STAGE_DIR"
  open "$OLD_APP"
else
  mv "$BACKUP" "$OLD_APP"
  rm -rf "$STAGE_DIR"
  exit 1
fi
`
	cmd := exec.Command("/bin/sh", "-c", script, "updater", fmt.Sprintf("%d", pid), appDir, newApp, stageDir)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(stageDir)
		return fmt.Errorf("啟動更新程序失敗: %w", err)
	}
	return nil
}
