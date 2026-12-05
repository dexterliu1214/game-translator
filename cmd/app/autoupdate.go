package main

import (
	"context"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	"game-translator/internal/core"
	"game-translator/internal/platform"
	"game-translator/internal/updater"
	"game-translator/internal/version"
)

func startAutoUpdater(
	host platform.AppHost,
	ocr platform.ScreenOCR,
	overlay platform.OverlayRenderer,
	pipeline *core.Pipeline,
	onBeforeExit func(),
) (triggerManual func()) {
	updater.CleanupOldBinary()
	upd := updater.New()
	var running atomic.Bool

	showTempBanner := func(msg string, d time.Duration) {
		disp := ocr.ActiveDisplay()
		if disp.Width > 0 && disp.Height > 0 && !pipeline.IsActive() {
			overlay.ShowStatus(disp, msg)
			time.AfterFunc(d, func() {
				if !pipeline.IsActive() {
					overlay.Hide()
				}
			})
		}
	}

	runUpdate := func(manual bool) {
		if !running.CompareAndSwap(false, true) {
			return
		}
		defer running.Store(false)

		if manual {
			host.SetStatusText("正在檢查更新...")
			showTempBanner(fmt.Sprintf("正在檢查更新（目前版本：%s）...", version.Commit), 3*time.Second)
		}

		// Wait briefly if the user is actively holding Right Ctrl so we never interrupt mid-translation.
		for !manual && pipeline.IsActive() {
			time.Sleep(500 * time.Millisecond)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		applied, manifest, err := upd.DownloadAndApply(ctx, manual, func(msg string) {
			log.Printf("[updater] %s", msg)
			host.SetStatusText(msg)
			if manual {
				showTempBanner(msg, 6*time.Second)
			}
		})
		if err != nil {
			log.Printf("[updater] update check/apply failed: %v", err)
			if manual {
				host.SetStatusText("檢查更新失敗")
				showTempBanner(fmt.Sprintf("檢查更新失敗：%v", err), 4*time.Second)
			}
			return
		}

		if applied {
			log.Printf("[updater] applied update to %s; restarting", manifest.Commit)
			host.SetStatusText(fmt.Sprintf("已更新至 %s，正在重啟...", manifest.Commit))
			if onBeforeExit != nil {
				onBeforeExit()
			}
			host.Quit()
			return
		}

		if manual {
			ver := version.Commit
			if manifest != nil && manifest.Commit != "" {
				ver = manifest.Commit
			}
			host.SetStatusText(fmt.Sprintf("已是最新版本（%s）", ver))
			showTempBanner(fmt.Sprintf("已是最新版本（%s）", ver), 3*time.Second)
		}
	}

	// Background auto-update: check 6s after startup, then every 4 hours.
	go func() {
		time.Sleep(6 * time.Second)
		runUpdate(false)

		ticker := time.NewTicker(4 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			runUpdate(false)
		}
	}()

	return func() {
		go runUpdate(true)
	}
}
