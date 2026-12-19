# ServerMaster

**A free, open-source desktop app for monitoring and maintaining all your VPS in one window, with your data staying on your own computer.**

English | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [Español](README.es.md) | [Português](README.pt.md) | [Русский](README.ru.md)

ServerMaster connects to your servers over SSH and does not require anything to be installed on them beforehand. The server list, costs and settings are stored locally; login passwords, key passphrases and model API keys go only into the system keychain. It supports Windows x64, macOS (Intel and Apple Silicon), Linux (deb, rpm, AppImage) and Android.

![Host overview with 3-carrier return routes on the cards](docs/screenshots/overview-net.png)

## Features

- **Server overview**: card and list views showing CPU, memory, disk, traffic, network speed and uptime; metrics over a threshold are marked "Needs attention", and the top of the page summarizes "N items need attention"; group by name, country or provider, and drag to reorder.
- **3-carrier return routes**: optionally show on the cards the return routes of China Telecom, China Unicom and China Mobile, plus how latency and packet loss change (off by default, and your consent is asked before it is turned on).
- **SSH terminal**: embedded in the main window, reconnects automatically after a network drop, optional tmux to keep sessions; it can be popped out into its own window, which uses tabs.
- **File transfer**: a two-pane window for uploading, downloading and copying between this computer and a server, or between servers, with a transfer queue and size and SHA-256 verification.
- **Batch execution and command templates**: run commands on one or more servers at once, with confirmation graded as read-only, medium risk and high risk; built-in commands for system upgrades, installing software, cleaning logs, checking disks and more, and you can write your own.
- **Network tests**: latency and packet loss, return routes, bandwidth speed test, performance benchmark, streaming unlock and IP reputation checks.
- **AI assistant**: view status, diagnose problems and handle servers in bulk in natural language; operations that change things ask for your confirmation first; sensitive information is replaced by placeholders on your computer and is not sent to the model.
- **Costs and renewals**: record price, billing cycle, due date and traffic quota, get system notifications for expiry and traffic overruns, with automatic multi-currency conversion.
- **Host monitoring service (optional)**: install a lightweight recorder on the server, so traffic, network interruptions and route changes are kept even while the app is closed.
- **More**: jump hosts and proxies (SOCKS5, HTTP), import from ~/.ssh/config, encrypted configuration export and import, view and manage modes, light, dark and liquid-glass looks, plug-ins, MCP and command-line access, and a phone interface.

![SSH terminal](docs/screenshots/term.png)

![Two-pane file transfer](docs/screenshots/files.png)

![Network tests](docs/screenshots/tests.png)

## Installation

Download the package for your system from the releases page: <https://github.com/liuwenhuan/servermaster/releases>

| System | Package |
|---|---|
| Windows x64 | Installer, or the portable ServerMaster.exe |
| macOS Intel / Apple Silicon | dmg (choose by chip type) |
| Linux deb | `sudo apt install ./servermaster_<version>_amd64.deb` |
| Linux rpm | `sudo dnf install ./servermaster-<version>-1.x86_64.rpm` |
| Linux AppImage | `chmod +x ServerMaster*.AppImage && ./ServerMaster*.AppImage` |
| Android | apk |

## Quick start

1. Install and open ServerMaster.
2. Click "Add server" on the toolbar (Ctrl N) and fill in the name, host, port, username and login method (password, private key or ssh-agent).
3. Click "Test connection", and after it succeeds click "Save"; the host appears in the overview.
4. Click the terminal button on the card to open an SSH terminal, or click "More actions" to see the details.
5. In "Settings › AI assistant" add a model with an OpenAI-compatible interface (a cloud service or a local Ollama), and you can ask "Which servers need attention right now?".

## Safety boundaries of the AI assistant

![Confirmation card before the assistant upgrades in bulk](docs/screenshots/ai-confirm.png)

- Every action has a risk level: read-only, medium risk (additions and changes), high risk (deleting, overwriting, changing credentials). Each conversation can choose one of three auto-run levels: confirm everything, read-only auto, medium risk too; high risk always asks you, and needs one more confirmation.
- What is sent to a cloud model is first redacted on your computer: server IPs, host names, usernames, passwords, private keys, tokens and so on are replaced by placeholders, and are restored locally only when a command is sent to the server. Local models (such as Ollama) are not redacted, and the data never leaves your computer.
- When the assistant needs a password, the app pops up an input box and gives the model only a placeholder; the real value is never sent to the model and never enters the conversation record.
- The assistant cannot change the approval policy, access tokens or the MCP switch, cannot see any password, key or token, and cannot read protected files such as keys and credentials.
- The optional MCP and command-line access is off by default; you need to turn it on and create an access token, and it goes through the same risk grading and confirmation.

## Building from source

Requires the Go toolchain. Only `app-mygo/` is maintained.

```bash
cd app-mygo
go vet ./... && go test ./...
go tool mygo build        # output in build/<os>-<arch>/servermaster
```

## Repository layout

| Path | Contents |
|---|---|
| `app-mygo/` | The application itself (Go + mygo GUI): interface, action registry, SSH, monitoring, assistant and more |
| `shared/` | Rules, test data, design tokens, built-in command templates |
| `website/` | Source files of the project website and the multilingual manual |
| `docs/` | Documentation and screenshots |

For usage instructions, see the online manual; its source files are also in the `website/` directory.

## Contributing

Issues and pull requests are welcome at <https://github.com/liuwenhuan/servermaster>. Please register new features as "actions" in `app-mygo/internal/actions`, so that the assistant, MCP and the command line support them automatically.
