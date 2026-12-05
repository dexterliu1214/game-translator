//go:build windows

package updater

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
)

// CleanupOldBinary removes the previous executable left over after a self-update restart.
func CleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	_ = os.Remove(exe + ".old")
}

// applyPlatformUpdate atomically replaces the running Windows executable:
// Windows allows renaming a running .exe, so we move current -> .old, copy new -> current,
// launch the new executable, and let the caller exit cleanly.
func applyPlatformUpdate(downloadedExePath string) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("無法取得執行檔路徑: %w", err)
	}

	oldPath := exePath + ".old"
	stagedPath := exePath + ".new"

	_ = os.Remove(oldPath)
	_ = os.Remove(stagedPath)

	// Copy downloaded file into the same directory (handles cross-volume TEMP -> target drive).
	if err := copyFile(downloadedExePath, stagedPath); err != nil {
		return fmt.Errorf("複製更新檔失敗: %w", err)
	}
	_ = os.Remove(downloadedExePath)

	// Rename running executable aside.
	if err := os.Rename(exePath, oldPath); err != nil {
		_ = os.Remove(stagedPath)
		return fmt.Errorf("無法替換執行檔（請確認資料夾具寫入權限）: %w", err)
	}

	// Move new executable into place.
	if err := os.Rename(stagedPath, exePath); err != nil {
		// Rollback if moving new binary failed.
		_ = os.Rename(oldPath, exePath)
		_ = os.Remove(stagedPath)
		return fmt.Errorf("套用新執行檔失敗: %w", err)
	}

	// Launch the newly updated executable detached.
	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x00000008, // DETACHED_PROCESS
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("啟動新版本失敗: %w", err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
