# GameTranslator（離線全螢幕遊戲原位翻譯）

使用 **Go 核心 + macOS 原生橋接（Objective-C / Swift）** 打造的全離線、低延遲、不搶焦點全螢幕遊戲覆蓋翻譯工具。

## 功能特色

- **按住即譯、放開即隱**：預設按住 **右 Ctrl** 擷取目前滑鼠所在螢幕，放開立刻隱藏並中止未完成請求（狀態列亦可切換為 **右 Option ⌥** 或 **右 Command ⌘**，方便 MacBook 內建鍵盤使用）。
- **100% 純離線、零額外模型體積**：
  - **OCR**：macOS 內建 **Apple Vision Framework**（Apple Silicon Neural Engine 加速）。
  - **翻譯**：macOS 26+ 內建 **Apple `Translation` Framework**（支援系統批次離線翻譯與 `NaturalLanguage` 自動語言偵測）。
- **全螢幕遊戲安全覆蓋**：
  - 使用原生 `NSPanel`（`NonactivatingPanel` + `ScreenSaverWindowLevel` + `FullScreenAuxiliary` + `ignoresMouseEvents` + `LSUIElement`），能覆蓋在全螢幕 Space 上方、完全不搶焦點、點擊穿透回遊戲。
  - `ScreenCaptureKit` 擷取時會自動排除自家 Overlay 視窗，避免覆蓋層干擾 OCR。
- **視覺原位融合**：自動對每個文字區塊邊緣取中位數背景色、計算高對比字色、智慧合併多行段落，並自動縮放字級貼合原文字框。
- **跨平台架構**：所有狀態機、段落聚合（`internal/core/layout.go`）、LRU 快取（`internal/core/cache.go`）與平台介面（`internal/platform/interfaces.go`）皆為純 Go，未來可直接新增 `internal/platform/windows/` 與 `internal/translate/llamacpp.go` 擴充至 Windows / Linux。

## 建置與執行

```bash
# 執行核心與翻譯單元測試
make test

# 編譯 macOS 版（GameTranslator.app）
make build-macos

# 在 macOS 上直接交叉編譯 Windows 版（單一 6.8MB 執行檔 GameTranslator.exe）
make build-windows

# 同時編譯雙平台
make build-all

# 啟動 macOS App（會出現在右上角系統狀態列）
make run
```

## Windows 版使用說明（`build/GameTranslator.exe`）

- **純單檔免安裝**：無需任何外部 DLL 或模型檔，直接把 `GameTranslator.exe` 複製到 Windows 10/11 電腦執行即可常駐右下角系統匣。
- **OCR**：使用 Windows 10/11 系統內建離線 **`Windows.Media.Ocr`**（背景常駐 worker 加速）；若需辨識日文、韓文等遊戲，請先在 Windows「設定 → 時間與語言 → 語言」新增對應語言包。
- **翻譯**：使用 **Google 翻譯免費端點**（4 執行緒並發 + 逐條串流即時顯示 + LRU 快取去重）。
- **全螢幕遊戲注意事項**：
  - 請將遊戲設為「無邊框全螢幕（Borderless Windowed）」以確保安全覆蓋且不觸發反作弊。
  - 若某款遊戲是以「系統管理員身分」啟動的，請同樣對 `GameTranslator.exe` 右鍵「以系統管理員身分執行」，全域右 Ctrl 熱鍵才能穿透管理員視窗。

## 首次使用必備設定（macOS）

啟動後點擊右上角狀態列的翻譯圖示，可在「**權限與系統離線語言包**」選單直接跳轉以下設定頁：

1. **螢幕錄製（Screen Recording）**：允許 `GameTranslator` 擷取遊戲畫面。
2. **輸入監控（Input Monitoring）** 或 **輔助使用（Accessibility）**：允許全域監聽按住右 Ctrl。
3. **翻譯語言包**：前往「系統設定 → 一般 → 語言與地區 → 翻譯語言」，下載欲離線翻譯的語言包（例如：英文、日文、繁體中文）。

> 提示：若在全螢幕遊戲中遇到無法覆蓋的情況，請將遊戲顯示模式設為「無邊框全螢幕（Borderless Windowed）」。
