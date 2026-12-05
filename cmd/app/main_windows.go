//go:build windows

package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"game-translator/internal/config"
	"game-translator/internal/core"
	"game-translator/internal/platform"
	winplat "game-translator/internal/platform/windows"
	"game-translator/internal/translate"
)

func init() {
	// Win32 message loop & WH_KEYBOARD_LL hook must stay pinned to the main OS thread.
	runtime.LockOSThread()
}

func main() {
	logPath := filepath.Join(os.TempDir(), "game-translator.log")
	if logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, logFile))
		defer logFile.Close()
	}
	log.Println("[app] starting GameTranslator (Windows)")

	state := config.NewDefaultState()

	translator := translate.NewWindowsDefaultTranslator()
	defer translator.Close()

	host := winplat.NewHost(state)
	pipeline := core.NewPipeline(state, host, translator, host)
	defer pipeline.Close()

	triggerManualUpdate := startAutoUpdater(host, host, host, pipeline, func() {
		pipeline.EndHold()
		pipeline.Close()
		_ = translator.Close()
	})

	updateStatus := func() {
		src, dst := state.GetLanguages()
		host.SetStatusText(fmt.Sprintf("就緒｜%s → %s（Edge / Google 翻譯）", src, dst))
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
			updateStatus()
		},
		OnTargetLangChanged: func(code string) {
			state.SetTargetLang(code)
			log.Printf("[config] target language -> %s", code)
			updateStatus()
		},
		OnHotkeyChanged: func(choice platform.HotkeyChoice) {
			state.SetHotkey(choice)
			log.Printf("[config] trigger hotkey -> %s", choice)
		},
		OnPixelFontModeChanged: func(enabled bool) {
			state.SetPixelFontMode(enabled)
			log.Printf("[config] pixel font mode -> %v", enabled)
		},
		OnOCREngineChanged: func(engine platform.OCREngineChoice) {
			state.SetOCREngine(engine)
			log.Printf("[config] ocr engine -> %s", engine)
		},
		OnRapidParamsChanged: func(params platform.RapidOCRParams) {
			state.SetRapidParams(params)
			log.Printf("[config] rapidocr params -> %+v", params)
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

	updateStatus()

	if err := host.Run(cbs); err != nil {
		log.Fatalf("app error: %v", err)
	}
}
