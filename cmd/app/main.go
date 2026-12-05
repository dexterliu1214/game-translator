//go:build darwin

package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"time"

	"game-translator/internal/config"
	"game-translator/internal/core"
	"game-translator/internal/platform"
	"game-translator/internal/platform/darwin"
	"game-translator/internal/translate"
)

func init() {
	// macOS AppKit (NSApplication / NSPanel) must run on OS thread 0.
	runtime.LockOSThread()
}

func main() {
	if logFile, err := os.OpenFile("/tmp/game-translator.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, logFile))
		defer logFile.Close()
	}
	log.Println("[app] starting GameTranslator")

	state := config.NewDefaultState()
	initSrc, initDst := state.GetLanguages()
	initHotkey := state.GetHotkey()

	translator, err := translate.NewAppleTranslator()
	if err != nil {
		log.Fatalf("初始化 Apple 離線翻譯引擎失敗: %v", err)
	}
	defer translator.Close()

	host := darwin.NewHost(initSrc, initDst, initHotkey)
	pipeline := core.NewPipeline(state, host, translator, host)
	defer pipeline.Close()

	triggerManualUpdate := startAutoUpdater(host, host, host, pipeline, func() {
		pipeline.EndHold()
		pipeline.Close()
		_ = translator.Close()
	})

	updateLanguageStatus := func() {
		src, dst := state.GetLanguages()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			status, err := translator.CheckAvailability(ctx, src, dst)
			if err != nil {
				return
			}
			switch status {
			case "installed", "auto":
				host.SetStatusText(fmt.Sprintf("就緒｜%s → %s（離線）", src, dst))
				// Warm up the offline TranslationSession silently so first keypress is instant.
				if status == "installed" && src != dst {
					warmCtx, warmCancel := context.WithTimeout(context.Background(), 5*time.Second)
					_, _ = translator.TranslateBatch(warmCtx, src, dst, []string{"Hello"})
					warmCancel()
				}
			case "supported":
				host.SetStatusText(fmt.Sprintf("需下載語言包｜%s → %s", src, dst))
			default:
				host.SetStatusText(fmt.Sprintf("不支援組合｜%s → %s", src, dst))
			}
		}()
	}

	cbs := platform.AppCallbacks{
		OnHotkeyDown: func() {
			pipeline.StartHold()
		},
		OnHotkeyUp: func() {
			pipeline.EndHold()
		},
		OnSourceLangChanged: func(code string) {
			state.SetSourceLang(code)
			log.Printf("[config] source language -> %s", code)
			updateLanguageStatus()
		},
		OnTargetLangChanged: func(code string) {
			state.SetTargetLang(code)
			log.Printf("[config] target language -> %s", code)
			updateLanguageStatus()
		},
		OnHotkeyChanged: func(choice platform.HotkeyChoice) {
			state.SetHotkey(choice)
			log.Printf("[config] trigger hotkey -> %s", choice)
		},
		OnPixelFontModeChanged: func(enabled bool) {
			state.SetPixelFontMode(enabled)
			log.Printf("[config] pixel font mode -> %v", enabled)
		},
		OnTestScan: func() {
			pipeline.RunTimedPreview(4 * time.Second)
		},
		OnCheckUpdate: func() {
			triggerManualUpdate()
		},
		OnQuit: func() {
			pipeline.EndHold()
			pipeline.Close()
			_ = translator.Close()
		},
	}

	// Check initial language pack availability asynchronously after app launch.
	go func() {
		time.Sleep(600 * time.Millisecond)
		updateLanguageStatus()
	}()

	if err := host.Run(cbs); err != nil {
		log.Fatalf("app error: %v", err)
	}
}
