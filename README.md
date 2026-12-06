# GameTranslator（跨平台全螢幕遊戲原位翻譯）

使用 **Go 核心 + 原生平台層（Windows Win32 / macOS Objective-C & Swift）** 打造的輕量、低延遲、不搶焦點全螢幕遊戲原位覆蓋翻譯工具。

> 直接下載最新版執行檔：[GitHub Releases](https://github.com/dexterliu1214/game-translator/releases) ｜ [Windows `.exe` 直連下載](https://github.com/dexterliu1214/game-translator/releases/latest/download/GameTranslator.exe)

---

## 核心功能特色

- **按住即譯、放開即隱**：
  - 預設按住 **右 Ctrl** 擷取目前滑鼠所在螢幕，放開立刻隱藏並中止未完成請求（系統匣／狀態列可自由切換觸發熱鍵：Windows 支援 `右 Ctrl / 右 Alt / 右 Win`；macOS 支援 `右 Ctrl / 右 Option ⌥ / 右 Command ⌘`）。
  - 內建 **60ms 按鍵防抖（Debounce）** 與 **單軌 OCR 閘門**，快速連按不會堆積卡頓。
- **全螢幕遊戲安全原位覆蓋**：
  - **Windows**：原生 `WS_EX_TOPMOST | WS_EX_LAYERED | WS_EX_TRANSPARENT | WS_EX_NOACTIVATE` 分層視窗 + `WDA_EXCLUDEFROMCAPTURE`（自動排除自家覆蓋層不被截圖），支援多螢幕與 Per-Monitor DPI v2。
  - **macOS**：原生 `NSPanel`（`NonactivatingPanel` + `ScreenSaverWindowLevel` + `FullScreenAuxiliary` + `ignoresMouseEvents` + `NSWindowSharingNone` + `LSUIElement`），可直接覆蓋在全螢幕 Space 上方且絕不搶焦點。
  - 自動對每個文字區塊邊緣取中位數背景色、計算高對比字色、防過度合併段落，並自動縮放字級貼合原文字框。
- **串流逐條即時顯示**：
  - 優先翻譯螢幕中央／對話區與字體較大的文字，每翻完一批即刻繪製到畫面上，不必等整頁全部完成。
- **智慧快取與自動記憶設定**：
  - **持久化 LRU 翻譯快取**（`cache.json`）：嚴格限制 **5,000 筆 / 2 MB / 30 天自動過期**，內建 OCR 邊緣雜訊與大小寫／全半形標點容錯（保留數字避免誤撞），已翻譯文字 **0ms 瞬顯**。
  - **自動記憶設定**（`settings.json`）：來源／目標語言、熱鍵、OCR 引擎、像素字體強化與微調參數跨重啟與更新皆自動保留。
- **跨平台自動更新**：
  - 透過 GitHub Releases 的 `version.json` + **SHA-256 校驗**，啟動 6 秒後與每 4 小時背景自動檢查並無縫替換重啟；亦可從系統匣／狀態列手動點選「**檢查更新**」。

---

## 雙平台 OCR 與翻譯引擎對照

| 項目 | Windows (`GameTranslator.exe`) | macOS (`GameTranslator.app`) |
| :--- | :--- | :--- |
| **OCR 辨識引擎** | **1. PaddleOCR / RapidOCR（預設，遊戲推薦）**：首次啟動自動下載一次 ONNX 離線模型包；內建 **PP-OCRv4 Mobile** 與 **PP-OCRv4 Server（90MB 高精度，選單一鍵自動下載）**，支援系統匣即時微調 `maxSideLen` / `boxThresh` / `unClipRatio` / 模型組。<br>**2. Windows 系統內建 `Windows.Media.Ocr`**：輕量免下載，作為下載期間自動備援且可隨時切換。 | **macOS 內建 Apple Vision Framework**（純離線、零模型體積）：歐美語系自動走 `Fast` 極速模式（~50–160ms，避開 ANE 異常），中日韓走 `Accurate`（含 5 秒防卡死 Watchdog）。 |
| **像素字體強化** | 系統匣開關「**像素字體強化（Minecraft 等）**」：搭配 PaddleOCR 走**全彩 2x 雙線性平滑放大**；搭配 Windows 內建 OCR 走 S 曲線高對比強化。 | 狀態列開關「**像素字體強化（Minecraft 等）**」：啟用色彩對比 S 曲線與 3×3 平滑濾波。 |
| **翻譯引擎** | **Microsoft Edge 免費原生批次翻譯（主力）**（單次送 20 筆、低延遲防限流）＋ **Google 翻譯免費端點（自動熔斷備援）**（單執行緒節流打包）。 | **macOS 26+ 系統內建 Apple `Translation` Framework**（100% 純離線、`NaturalLanguage` 自動語言偵測、串流輸出）。 |
| **快取與設定路徑** | `%LOCALAPPDATA%\GameTranslator\` | `~/Library/Caches/GameTranslator/` |
| **執行日誌路徑** | `%TEMP%\game-translator.log` | `/tmp/game-translator.log` |

---

## Windows 版使用說明

1. 從 [Releases](https://github.com/dexterliu1214/game-translator/releases) 下載單檔 `GameTranslator.exe`（免安裝，建議放在一般可寫入資料夾如桌面或自建目錄，以便自動更新自我替換）。
2. 雙擊執行後常駐右下角系統匣，右鍵點擊圖示可切換：
   - **來源語言 / 目標語言**（支援自動偵測、英、日、韓、繁／簡中、法、德、西）
   - **按住觸發熱鍵**（`右 Ctrl` / `右 Alt` / `右 Win`）
   - **OCR 辨識引擎**（`PaddleOCR / RapidOCR` 或 `Windows 系統內建 OCR`）
   - **PaddleOCR 微調參數**（模型組、`maxSideLen`、`boxThresh`、`unClipRatio`）
   - **像素字體強化（Minecraft 等）**
   - **檢查更新**
3. **全螢幕遊戲注意事項**：
   - 建議將遊戲設為「**無邊框全螢幕（Borderless Windowed）**」，確保安全覆蓋且不觸發反作弊。
   - 若遊戲以「系統管理員身分」啟動，請同樣對 `GameTranslator.exe` 右鍵「以系統管理員身分執行」，全域熱鍵才能穿透管理員視窗。
   - 若切換回 Windows 系統內建 OCR 辨識日／韓文，請先在 Windows「設定 → 時間與語言 → 語言」新增對應語言包。

---

## macOS 版首次使用設定

啟動後點擊右上角狀態列的翻譯圖示，可在「**權限與系統離線語言包**」選單直接跳轉設定：

1. **螢幕錄製（Screen Recording）**：允許 `GameTranslator` 擷取遊戲畫面（首次勾選後需結束並重開 App 才會生效）。
2. **輸入監控（Input Monitoring）** 或 **輔助使用（Accessibility）**：允許全域監聽按住熱鍵。
3. **翻譯語言包**：前往「系統設定 → 一般 → 語言與地區 → 翻譯語言」，下載欲離線翻譯的語言包（例如英文、日文、繁體中文）。

---

## 專案結構

```text
game-translator/
├── .github/workflows/release.yml   # GitHub Actions：測試 + 編譯 Win/macOS + 打包 RapidOCR + 更新 Release 與 version.json
├── cmd/app/
│   ├── main.go                     # macOS 入口
│   ├── main_windows.go             # Windows 入口
│   └── autoupdate.go               # 跨平台自動更新排程與手動觸發
├── internal/
│   ├── config/                     # 執行時狀態與 settings.json 持久化
│   ├── core/                       # 狀態機管線、段落合併、限容磁碟快取、像素前處理、RapidOCR JSON 解析
│   ├── platform/
│   │   ├── darwin/                 # macOS 原生層（CGo + ObjC：MenuBar / CGEventTap / ScreenCaptureKit / Vision / NSPanel）
│   │   └── windows/                # Windows 原生層（純 Go Win32：Tray / WH_KEYBOARD_LL / BitBlt / RapidOCR / WinRT OCR / Layered Overlay）
│   ├── translate/                  # Edge 批次翻譯、Google 節流備援、容錯熔斷、Apple 內建離線翻譯 Helper (Swift)
│   ├── updater/                    # GitHub Releases manifest 檢查、SHA-256 校驗、Win/macOS 自我替換
│   └── version/                    # 編譯期注入 Commit / Tag 版本資訊
├── packaging/macos/Info.plist      # LSUIElement = true（純狀態列常駐）
└── Makefile
```

## 本地建置與測試

```bash
# 執行全部單元測試（核心、設定、翻譯、自動更新）
make test

# 編譯 macOS 版（build/GameTranslator.app）
make build-macos

# 在 macOS 上直接交叉編譯 Windows 版（build/GameTranslator.exe）
make build-windows

# 同時編譯雙平台
make build-all

# 編譯並啟動 macOS App
make run
```
