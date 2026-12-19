# ServerMaster

**一款開源、免費的桌面軟體：在一個視窗裡監控和維護你所有的 VPS，資料只在你自己的電腦上。**

[English](README.md) | [简体中文](README.zh-CN.md) | 繁體中文 | [Español](README.es.md) | [Português](README.pt.md) | [Русский](README.ru.md)

ServerMaster 透過 SSH 連線你的伺服器，不需要事先在伺服器上安裝任何東西。伺服器列表、費用和設定都保存在本機；登入密碼、私鑰密語和模型 API Key 只放在系統金鑰圈裡。支援 Windows x64、macOS（Intel 和 Apple Silicon）、Linux（deb、rpm、AppImage）和 Android。

![主機總覽，卡片上顯示三網回程](docs/screenshots/zh/overview-net.png)

## 功能

- **伺服器總覽**：卡片和列表兩種檢視，顯示 CPU、記憶體、硬碟、流量、網速、上線時間；超過閾值的標為「需关注」，頂部彙整「N 件事需要处理」；可依名稱、國家、服務商分組，拖曳排序。
- **三網回程**：可選擇在卡片上顯示電信、聯通、移動三網的回程線路，以及延遲和封包遺失的變化（預設關閉，開啟前會徵求你的同意）。
- **SSH 終端機**：內嵌在主視窗，斷線自動重新連線，可選用 tmux 保持工作階段；可彈出為獨立視窗，獨立視窗裡使用分頁。
- **檔案傳輸**：雙欄視窗，本機與伺服器、伺服器與伺服器之間上傳、下載和複製，附傳輸佇列、大小與 SHA-256 驗證。
- **批次執行與指令範本**：一台或多台伺服器同時執行指令，依唯讀、中風險、高風險分級確認；內建系統升級、安裝軟體、清理日誌、查看磁碟等指令，也可以自己撰寫。
- **網路測試**：延遲與封包遺失、回程路由、頻寬測速、效能基準、串流媒體解鎖和 IP 純淨度檢測。
- **AI 助手**：用自然語言查看狀態、診斷問題、批次處理；修改類操作先讓你確認；敏感資訊在本機以預留位置取代，不會傳給模型。
- **費用與續約**：記錄價格、週期、到期日和流量額度，到期和流量超限時發送系統通知，多幣別自動換算。
- **主機監控服務（可選）**：在伺服器上安裝一個輕量的記錄器，應用程式關閉期間也能保留流量、網路中斷和路由變化。
- **其他**：跳板機和代理（SOCKS5、HTTP）、從 ~/.ssh/config 匯入、加密匯出和匯入設定、檢視和管理兩種模式、淺色深色和液態玻璃外觀、外掛、MCP 與命令列接入、手機版介面。

![SSH 終端機](docs/screenshots/zh/term.png)

![雙欄檔案傳輸](docs/screenshots/zh/files.png)

![網路測試](docs/screenshots/zh/tests.png)

## 安裝

到發布頁下載對應系統的安裝套件：<https://github.com/liuwenhuan/servermaster/releases>

| 系統 | 安裝套件 |
|---|---|
| Windows x64 | 安裝程式，或免安裝的 ServerMaster.exe |
| macOS Intel / Apple Silicon | dmg（依晶片類型選擇） |
| Linux deb | `sudo apt install ./servermaster_<version>_amd64.deb` |
| Linux rpm | `sudo dnf install ./servermaster-<version>-1.x86_64.rpm` |
| Linux AppImage | `chmod +x ServerMaster*.AppImage && ./ServerMaster*.AppImage` |
| Android | apk |

## 快速開始

1. 安裝並開啟 ServerMaster。
2. 點工具列的「添加服务器」（Ctrl N），填寫名稱、主機、連接埠、使用者名稱和登入方式（密碼、私鑰或 ssh-agent）。
3. 點「测试连接」，成功後點「保存」，主機就會出現在總覽裡。
4. 點卡片上的終端機按鈕開啟 SSH 終端機，或點「更多操作」查看詳情。
5. 在「设置 › AI助手」新增一個相容 OpenAI 介面的模型（雲端服務或本機 Ollama），就可以問「哪些服务器现在需要关注？」。

## AI 助手的安全邊界

![助手批次升級前的確認卡片](docs/screenshots/zh/ai-confirm.png)

- 每個動作都有風險等級：唯讀、中風險（新增修改）、高風險（刪除、覆寫、修改憑證）。每個對話可選三段自動執行：全部確認、唯讀自動、中風險也自動；高風險每次都會問你，且要再確認一次。
- 傳給雲端模型的內容先在本機去識別化：伺服器 IP、主機名稱、使用者名稱、密碼、私鑰和權杖等換成預留位置，指令送往伺服器時才在本機還原。本機模型（如 Ollama）不做去識別化，資料不會離開本機。
- 助手要用到密碼時由應用程式彈出輸入框，只給模型一個預留位置，真實值不會傳給模型，也不會進入對話紀錄。
- 助手不能修改核准原則、存取權杖和 MCP 開關，看不到任何密碼、金鑰和權杖，也不能讀取金鑰、憑證一類的受保護檔案。
- 可選的 MCP 和命令列接入預設關閉，需要你開啟並建立存取權杖，同樣經過風險分級和確認。

## 從原始碼建置

需要 Go 工具鏈。只維護 `app-mygo/`。

```bash
cd app-mygo
go vet ./... && go test ./...
go tool mygo build        # 产物在 build/<系统>-<架构>/servermaster
```

## 儲存庫結構

| 路徑 | 內容 |
|---|---|
| `app-mygo/` | 應用程式本體（Go + mygo GUI）：介面、動作註冊表、SSH、監控、助手等 |
| `shared/` | 規則、測試資料、設計令牌、內建指令範本 |
| `website/` | 專案網站和多語言使用手冊原始檔 |
| `docs/` | 文件和截圖 |

使用說明請參閱線上手冊，也可以在 `website/` 目錄裡找到它的原始檔。

## 參與

歡迎在 <https://github.com/liuwenhuan/servermaster> 提交 Issue 和 Pull Request。新增功能請登記為 `app-mygo/internal/actions` 裡的「動作」，這樣助手、MCP 和命令列就會自動支援它。
