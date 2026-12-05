//go:build !windows && !darwin

package updater

// CleanupOldBinary is a no-op on platforms without self-update support.
func CleanupOldBinary() {}

func applyPlatformUpdate(downloadedPath string) error {
	_ = downloadedPath
	return ErrUnsupportedInstallLayout
}
