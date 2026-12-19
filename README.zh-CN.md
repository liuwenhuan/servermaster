# ServerMaster

**一款开源、免费的桌面软件：在一个窗口里监控和维护你所有的 VPS，数据只在你自己的电脑上。**

[English](README.md) | 简体中文 | [繁體中文](README.zh-TW.md) | [Español](README.es.md) | [Português](README.pt.md) | [Русский](README.ru.md)

ServerMaster 通过 SSH 连接你的服务器，不要求在服务器上预先安装任何东西。服务器列表、费用和设置都保存在本机；登录密码、私钥口令和模型 API Key 只放在系统钥匙串里。支持 Windows x64、macOS（Intel 和 Apple Silicon）、Linux（deb、rpm、AppImage）和 Android。

![主机总览，卡片上显示三网回程](docs/screenshots/zh/overview-net.png)

## 功能

- **服务器总览**：卡片和列表两种视图，显示 CPU、内存、硬盘、流量、网速、在线时长；超过阈值的标为「需关注」，顶部汇总「N 件事需要处理」；可按名称、国家、服务商分组，拖动排序。
- **三网回程**：可选地在卡片上显示电信、联通、移动三网的回程线路，以及延迟和丢包的变化（默认关闭，开启前会征求你的同意）。
- **SSH 终端**：内嵌在主窗口，断网自动重连，可选用 tmux 保持会话；可弹出为独立窗口，独立窗口里用标签页。
- **文件传输**：双栏窗口，本机与服务器、服务器与服务器之间上传、下载和复制，带传输队列、大小与 SHA-256 校验。
- **批量执行与指令模板**：一台或多台服务器同时执行命令，按只读、中风险、高风险分级确认；内置系统升级、安装软件、清理日志、查看磁盘等指令，也可以自己编写。
- **网络测试**：延迟与丢包、回程路由、带宽测速、性能基准、流媒体解锁和 IP 纯净度检测。
- **AI 助手**：用自然语言查看状态、诊断问题、批量处理；修改类操作先让你确认；敏感信息在本机用占位符替换，不发给模型。
- **费用与续费**：记录价格、周期、到期日和流量额度，到期和流量超限时发系统通知，多币种自动换算。
- **主机监控服务（可选）**：在服务器上装一个轻量的记录器，应用关闭期间也保留流量、联网中断和路由变化。
- **其他**：跳板机和代理（SOCKS5、HTTP）、从 ~/.ssh/config 导入、加密导出和导入配置、查看和管理两种模式、浅色深色和液态玻璃外观、插件、MCP 与命令行接入、手机版界面。

![SSH 终端](docs/screenshots/zh/term.png)

![双栏文件传输](docs/screenshots/zh/files.png)

![网络测试](docs/screenshots/zh/tests.png)

## 安装

到发布页下载对应系统的安装包：<https://github.com/liuwenhuan/servermaster/releases>

| 系统 | 安装包 |
|---|---|
| Windows x64 | 安装程序，或免安装的 ServerMaster.exe |
| macOS Intel / Apple Silicon | dmg（按芯片类型选择） |
| Linux deb | `sudo apt install ./servermaster_<version>_amd64.deb` |
| Linux rpm | `sudo dnf install ./servermaster-<version>-1.x86_64.rpm` |
| Linux AppImage | `chmod +x ServerMaster*.AppImage && ./ServerMaster*.AppImage` |
| Android | apk |

## 快速开始

1. 安装并打开 ServerMaster。
2. 点工具栏的「添加服务器」（Ctrl N），填写名称、主机、端口、用户名和登录方式（密码、私钥或 ssh-agent）。
3. 点「测试连接」，成功后点「保存」，主机就出现在总览里。
4. 点卡片上的终端按钮打开 SSH 终端，或点「更多操作」查看详情。
5. 在「设置 › AI助手」添加一个兼容 OpenAI 接口的模型（云端服务或本机 Ollama），就可以问「哪些服务器现在需要关注？」。

## AI 助手的安全边界

![助手批量升级前的确认卡片](docs/screenshots/zh/ai-confirm.png)

- 每个动作都有风险等级：只读、中风险（新增修改）、高风险（删除、覆盖、改凭据）。每个对话可选三档自动执行：全部确认、只读自动、中风险也自动；高风险每次都会问你，且要再确认一次。
- 发给云端模型的内容先在本机脱敏：服务器 IP、主机名、用户名、密码、私钥和令牌等换成占位符，命令发往服务器时才在本机还原。本机模型（如 Ollama）不脱敏，数据不出本机。
- 助手要用密码时由应用弹出输入框，只给模型一个占位符，真实值不会发给模型，也不会进入对话记录。
- 助手不能修改审批策略、访问令牌和 MCP 开关，看不到任何密码、密钥和令牌，也不能读取密钥、凭据一类的受保护文件。
- 可选的 MCP 和命令行接入默认关闭，需要你开启并创建访问令牌，同样经过风险分级和确认。

## 从源码构建

需要 Go 工具链。只维护 `app-mygo/`。

```bash
cd app-mygo
go vet ./... && go test ./...
go tool mygo build        # 产物在 build/<系统>-<架构>/servermaster
```

## 仓库结构

| 路径 | 内容 |
|---|---|
| `app-mygo/` | 应用本体（Go + mygo GUI）：界面、动作注册表、SSH、监控、助手等 |
| `shared/` | 规则、测试数据、设计令牌、内置命令模板 |
| `website/` | 项目网站和多语言使用手册源文件 |
| `docs/` | 文档和截图 |

使用说明请参阅在线手册，也可以在 `website/` 目录里找到它的源文件。

## 参与

欢迎在 <https://github.com/liuwenhuan/servermaster> 提交 Issue 和 Pull Request。新增功能请登记为 `app-mygo/internal/actions` 里的「动作」，这样助手、MCP 和命令行就自动支持它。
