# ServerMaster commands: manifest spec v2

A **command** (the code calls it a template) is a script, or one script per operating system, that ServerMaster runs on one or many servers over SSH, together with the form the user fills in first. This document is the contract between the author (a person, or the assistant), the app, and the tools that check a command before it is saved.

A command is written as a **manifest** in YAML (JSON works too). The machine-readable form of this document is `command-manifest.schema.json`; the examples below are tested with the linter, so they stay correct.

In the app, commands are on the settings page **指令** (Commands). Its button **用 AI 助手编写** (Write with AI assistant) opens an assistant that only writes and tests commands: it follows this workflow, and trying a saved command on a server needs a server the user names and their approval.

Workflow for an author: read this (assistant: `template.schema`) -> write the manifest -> `template.validate` (lint) -> `template.dry_run` (see the rendered scripts and their risk for a server) -> `template.save` (the user approves).

## 1. Fields

| field | | meaning |
|---|---|---|
| `spec` | optional | Manifest version; omit it or write `2`. |
| `id` | required | Short stable id: lower-case letters, digits, `.`, `_`, `-`. Saving a manifest with the id of a built-in command stores the user's edit of that built-in. |
| `name` | required | What the list shows. |
| `group` | recommended | Heading in the list ("系统维护"). |
| `description` | optional | One or two sentences. |
| `risk` | required | `low` (reads only), `medium` (changes the server), `high` (destructive, hard to undo). **Must not be lower than what the risk rules say about any script**; the linter and `save` enforce it. A run is shown to the user at the higher of the declared risk and the rated rendered script. The rules rate each command (a pipeline segment, a line) on its own and rate commands they do not know, shell variable assignments, `exit` and function definitions as `medium`: a read-only script with variables and functions is therefore `medium`, and a `low` command must be plain read-only commands (see the disk usage example). |
| `root` | optional | `true` when the script needs root. If the login user is not root, the app runs it through `sudo -n`; if that is not possible the script sees `id -u` != 0 and should say so (see "Failing well"). Do not call `sudo` yourself. |
| `timeout` | optional | Seconds before the run is stopped, 1 to 86400. Default 1800. |
| `needs` | optional | Programs the script uses: `curl`, `curl\|wget` (either), `systemd` (means `systemctl`), `bash`, `docker`, `openssl`... Documentation and lint; it is shown in the dry run. The script must still handle a missing program itself. |
| `effects` | optional | What the command changes, declared: `ports` (`443`, `443/tcp`, `8000-8010`, `{{param}}`), `files` (absolute paths written or removed), `services` (started, stopped, enabled). Shown before running. A command with effects cannot be `risk: low`. |
| `result` | optional | `true` when the script ends with a result line (section 5). |
| `params` | optional | The form (section 2). |
| `scripts` | required | Per OS (section 4). |

## 2. Parameters

```yaml
params:
  - { name: 端口, type: int, default: 443, min: 1, max: 65535, help: 客户端连接用的端口 }
```

| key | meaning |
|---|---|
| `name` | Shown in the form and used in scripts as `{{name}}`. Any text without braces; not starting with `#` or `/`. Chinese names are normal here. |
| `type` | `string`, `int`, `bool`, `choice`, `secret`. |
| `default` | Used when the field is left empty, and for a parameter that is hidden. |
| `required` | An empty required parameter (with no default) stops the run before anything is sent. |
| `help` | One line under the field. |
| `options` | `choice`: the allowed values (the form shows buttons; anything else is rejected). `string`: suggestions only. |
| `pattern` | Regular expression (Go syntax) the **whole** value must match (`[a-z]+`, not `^[a-z]+$`). Not applied to an empty value. |
| `min`, `max` | `int`: the range. `string`/`secret`: the length. |
| `when` | Show the parameter only while the expression is true (below). |

Types:

- `string`: text. See "How values reach the script" for the quoting.
- `int`: a whole number (anything else is refused); `min`/`max` apply.
- `bool`: a switch. `{{#if name}}…{{else}}…{{/if}}` selects text; `{{name}}` itself renders as `true` or `false`.
- `choice`: one of `options`.
- `secret`: a string that is a password, key or token. The form shows it as a password field. It is passed to the script like any string (as one single-quoted word), but it is **never written to the execution history** (the job's parameters leave it out), it is masked (`***`) by `template.dry_run`. Do not give it a `default`. A secret on a command line is visible to other users in the process list while the program runs: shell built-ins (`printf`, `echo`, here-documents) do not show up there, so feed it to programs through stdin or a here-document when you can (the `service-check` example does).

### Conditional display: `when`

A parameter with `when` is shown in the form only while the expression is true for the values chosen so far. A hidden parameter is not checked and takes its `default` (an empty string, or `false`, when it has none), so the script can always refer to it.

```
协议 == Shadowsocks                    equal (the text of the value is compared)
协议 != VLESS+Reality                  not equal
协议 in [Shadowsocks, "VMess+WebSocket"]
保留现有配置                            a bare name: true when the value is true / non-empty / non-zero
!保留现有配置      a && b      a || b      ( … )     (&& binds tighter than ||)
```

Words with spaces or special characters go in quotes. A parameter cannot depend on itself, and `when` conditions cannot form a circle.

## 3. How values reach the script

The script is text with placeholders; the app fills them in **before** sending it, then runs it on the server with `sh -s` (Linux, script on stdin) or PowerShell (Windows).

- `{{name}}` is replaced by the value, quoted for the shell:
  - `int`: the digits as they are; `bool`: `true` / `false`;
  - `string`, `choice`: split at whitespace into words, each word single-quoted when it needs it, so `htop fail2ban` becomes two arguments and `a;rm -rf /` cannot become a command. An empty value gives nothing (`NAME=` ), so write `NAME={{x}}` or `set -- {{x}}; V="$*"` rather than `"{{x}}"`.
  - `secret`: always one word, single-quoted, spaces kept.
  - Windows scripts use PowerShell single quotes (`'` doubled).
- `{{#if flag}}text{{else}}other{{/if}}`: `flag` is a parameter; the text is chosen by its truth. `{{else}}` is optional; blocks cannot be nested.
- A `{{name}}` that is not a declared parameter is an error at render time, so typos never reach a server. Two names are **reserved** and left in the text for the result: `{{host}}` and `{{name}}` (section 5), unless you declare a parameter of that name.
- A value that breaks the manifest (required, type, `options`, `pattern`, `min`/`max`) is refused before anything is sent.
- Validate again in the script anyway when the value ends up in something that is not plain text for the shell (a config file, a URL, JSON): quoting protects the shell only.

## 4. Scripts per OS

`scripts` has up to five keys: `apt`, `dnf`, `apk` (Debian/Ubuntu, RHEL/Rocky, Alpine), `linux` (any Linux), `windows`. For a server, the app uses the key of the server's package family; if there is none, `linux`; if that is missing too, the command is skipped for that server ("this OS is not supported"). Write the OS-specific script only where the commands differ.

Rules for every script:

- **Non-interactive.** There is no terminal: no prompts, editors, pagers, `top`, `read`. Package installs need `-y` (and `DEBIAN_FRONTEND=noninteractive`). The linter rejects interactive programs.
- **No secrets in the script.** Take them as `secret` parameters. The linter warns about `password=…`-like lines and refuses private keys.
- **Exit status is the verdict.** Exit non-zero on failure; the batch marks the server failed. Print progress lines (`==> step`) for the log.
- **Declare the risk honestly** (section 1). The rules rate the script by its commands; when in doubt choose the higher.
- Keep `set -e` out unless you want any failure to abort without a message; prefer checking and calling a `fail "reason"` function that prints the result line (section 5) and exits.

## 5. The result protocol

A script that produces something worth showing (a link, a report, a test outcome) ends with **one line**:

```
__VPSM_RESULT__{"ok":true,"title":"…","summary":"…","blocks":[ … ]}
```

Set `result: true` in the manifest. The line may appear anywhere in the output, the **last** one counts, and it is hidden from the log. After the run the app opens one generic window per run (one section per server) that renders it. A run with no result line shows only the normal progress/output panel. The window opens when any server produced a result line; a server that failed without one is shown as failed with the end of its log.

| key | meaning |
|---|---|
| `ok` | `true` or `false`. Required. `false` shows the error and the log. Keep it consistent with the exit status (exit 0 iff `ok`). |
| `error` | Why it failed, one line, for `ok:false`. |
| `title` | The window title; the command's name when omitted. |
| `summary` | A short line for the green badge ("installed, self-test passed"); "Success" when omitted. |
| `blocks` | What to show, in order. |

Blocks (`kind`, optional `title`, then):

| kind | fields | rendered as |
|---|---|---|
| `link` | `url`, `qr` (bool) | a selectable monospace box, a copy button, and with `"qr":true` a QR code |
| `kv` | `pairs`: `[["key","value"], …]` (or `{"k":…,"v":…}`) | aligned facts |
| `table` | `columns`: `[…]`, `rows`: `[[…], …]` (numbers and booleans are fine in cells) | a table; every row has as many cells as there are columns |
| `text` | `text` | a paragraph |
| `log` | `text` | monospace, scrollable, with a copy button |

The whole line must be valid JSON: build it with `printf` and escape what you insert (strip `"` and `\`, turn newlines into spaces, or `\n`). Test it with `template.validate`, passing a `sample_output`.

### `{{host}}` and `{{name}}`: the server's address

A script usually does not know the address clients reach the server on (behind NAT, a different public IP). So the app fills it in: in the text of the result, `{{host}}` is the address of the server in the app and `{{name}}` its alias.

- In a link `url`: an IPv6 address gets its brackets (`vless://id@[2001:db8::1]:443`), and `{{name}}` is URL-escaped (for a `#fragment`).
- In a `vmess://` link the payload is base64 JSON; the app decodes it, fills `{{host}}` (plain, no brackets) and `{{name}}`, and encodes it again. Build it as `vmess://$(printf '%s' "$JSON" | base64 | tr -d '\n')` with `"add":"{{host}}"` inside `$JSON`.
- Elsewhere (titles, text, kv, table cells) they are replaced as they are.

These two names pass through `Render` untouched, which is why the script can write them literally.

### Legacy: `__VPSM_XRAY__`

The first version of the Xray command reported `__VPSM_XRAY__{"ok":true,"uuid":…}` and the app built the link. That line is still understood (it is converted to a kv block and a link block with a QR code) so older scripts and saved copies keep working, but new commands use `__VPSM_RESULT__`; the linter says so.

### Failing well

A failing script should print what went wrong, then the result line with `ok:false`, then exit non-zero:

```sh
fail() { echo "✗ $1"; printf '__VPSM_RESULT__{"ok":false,"error":"%s"}\n' "$(printf '%s' "$1" | tr -d '"\\' | tr '\n' ' ')"; exit 1; }
[ "$(id -u)" = 0 ] || fail "需要 root 权限"
```

## 6. Checks (`template.validate`)

The linter reports findings with a severity (`error` blocks saving; `warning` and `info` do not), a stable `code`, a place and a message:

| area | codes |
|---|---|
| shape | `id-missing` `id-format` `name-missing` `group-missing` `spec-version` `risk-invalid` `timeout-range` `timeout-long` `scripts-missing` `script-key` `script-empty` |
| parameters | `param-name` `param-duplicate` `param-type` `param-help` `choice-options` `choice-default` `secret-default` `secret-options` `bool-default` `bool-rules` `int-default` `int-pattern` `min-max` `pattern-syntax` `pattern-default` `when-syntax` `when-required` `when-self` `when-unknown` `when-cycle` |
| references | `ref-unknown` `param-unused` `if-unbalanced` `render` `windows-unchecked` |
| scripts | `shell-syntax` (each Linux script, rendered with default values and again with every switch on, goes through `sh -n`) `risk-too-low` `risk-optional` `interactive` `no-yes` `sudo` `needs-root` `secret-in-script` |
| declarations | `effects-port` `effects-file` `effects-service` `effects-ref` `effects-risk` `effects-ports-missing` `effects-services-missing` `effects-files-missing` `needs-syntax` `needs-missing` |
| result | `result-missing` `result-inconsistent` `result-ok` `result-legacy` `result-undeclared`, and for a sample output `result-absent` `result-block` `result-not-last` |

`template.dry_run` renders the scripts for the values and a server, rates each rendered script with the risk rules, and returns which script would run and the effective risk: nothing is executed and secrets show as `***`.

## 7. Examples

### A simple command: disk usage

Read-only, one `int` parameter with a range, a table result, written as one pipeline so that the risk rules can see that it only reads (no variables, no `exit`).

```yaml
spec: 2
id: disk-usage
name: 磁盘使用情况
group: 系统信息
description: 列出各个挂载点的容量，可以只看使用率超过阈值的。
risk: low
result: true
params:
  - { name: 阈值, type: int, default: 0, min: 0, max: 100, help: 只列出使用率不低于这个百分比的挂载点；0 表示全部 }
scripts:
  linux: |
    df -P -h | tail -n +2 | grep -v -e '^tmpfs ' -e '^devtmpfs ' -e '^overlay ' -e '^udev ' | awk -v min={{阈值}} 'BEGIN{printf "__VPSM_RESULT__{\"ok\":true,\"title\":\"磁盘使用情况\",\"blocks\":[{\"kind\":\"table\",\"columns\":[\"挂载点\",\"容量\",\"已用\",\"使用率\"],\"rows\":["} $5+0>=min{printf "%s[\"%s\",\"%s\",\"%s\",\"%s\"]", (n++?",":""), $6, $2, $3, $5} END{print "]}]}"}'
```

### A command with a self-test and a report

Checks a service, a port and a health URL; it reads only, but uses variables and functions, so it is declared `medium`. It shows a table, and on failure the service log. `令牌` is a `secret` that is only shown when a URL is given (`when`), and is fed to `curl` through stdin.

```yaml
spec: 2
id: service-check
name: 服务自检
group: 系统维护
description: 检查一个 systemd 服务是否在运行、端口是否在监听、健康检查地址是否有响应，并给出报告。
risk: medium
needs: [systemd, "curl|wget"]
result: true
timeout: 120
params:
  - { name: 服务, type: string, required: true, pattern: "[A-Za-z0-9@._-]+", help: systemd 服务名，例如 nginx }
  - { name: 端口, type: int, default: 0, min: 0, max: 65535, help: 要检查的监听端口；0 表示不检查 }
  - { name: 健康检查地址, type: string, default: "", pattern: "https?://[^\\s'\"]+|", help: 例如 http://127.0.0.1:8080/health ；留空不检查 }
  - { name: 令牌, type: secret, default: "", when: "健康检查地址", help: 健康检查地址需要的 Bearer 令牌；留空表示不带 }
scripts:
  linux: |
    SVC={{服务}}
    PORT={{端口}}
    URL={{健康检查地址}}
    TOKEN={{令牌}}
    OK=1; ROWS=
    jesc() { printf '%s' "$1" | tr -d '"\\' | tr '\n\r\t' '   '; }
    add() { ROWS="$ROWS${ROWS:+,}[\"$(jesc "$1")\",\"$(jesc "$2")\",\"$(jesc "$3")\"]"; }
    echo "==> 检查服务 $SVC"
    if systemctl is-active --quiet "$SVC"; then add 服务 "$SVC" 运行中; else add 服务 "$SVC" 没有运行; OK=0; fi
    if [ "$PORT" -gt 0 ]; then
      echo "==> 检查端口 $PORT"
      if ss -ltn 2>/dev/null | grep -q ":$PORT "; then add 端口 "$PORT" 在监听; else add 端口 "$PORT" 没有监听; OK=0; fi
    fi
    if [ -n "$URL" ]; then
      echo "==> 请求 $URL"
      CODE=$({ [ -n "$TOKEN" ] && printf 'Authorization: Bearer %s\n' "$TOKEN"; } | curl -sS -m 10 -o /dev/null -w '%{http_code}' -H @- "$URL" 2>/dev/null)
      case "$CODE" in 2??|3??) add 健康检查 "$URL" "HTTP $CODE" ;; *) add 健康检查 "$URL" "HTTP ${CODE:-无响应}"; OK=0 ;; esac
    fi
    if [ "$OK" = 1 ]; then
      printf '__VPSM_RESULT__{"ok":true,"summary":"自检通过","blocks":[{"kind":"table","title":"检查结果","columns":["检查项","对象","结果"],"rows":[%s]}]}\n' "$ROWS"
    else
      LOG=$(journalctl -u "$SVC" --no-pager -n 20 2>&1 | tr -d '"\\' | awk '{printf "%s\\n", $0}')
      printf '__VPSM_RESULT__{"ok":false,"error":"有检查项没有通过","blocks":[{"kind":"table","title":"检查结果","columns":["检查项","对象","结果"],"rows":[%s]},{"kind":"log","title":"最近的服务日志","text":"%s"}]}\n' "$ROWS" "$LOG"
      exit 1
    fi
```

### Xray: a link with a QR code

The built-in "安装或升级 Xray" command (see `shared/templates/builtin.yaml` for the whole script) in this format. The manifest:

```yaml
- id: xray
  spec: 2
  risk: high
  root: true
  result: true
  timeout: 1200
  needs: [systemd, "curl|wget", bash]
  effects:
    ports: ["{{端口}}"]
    files: [/usr/local/bin/xray, /usr/local/etc/xray/config.json]
    services: [xray]
  params:
    - { name: 协议, type: choice, default: VLESS+Reality, options: [VLESS+Reality, Shadowsocks, VMess+WebSocket] }
    - { name: 端口, type: int, default: 443, min: 1, max: 65535 }
    - { name: 伪装域名, type: string, default: www.microsoft.com, when: "协议 == VLESS+Reality" }
    - { name: WS路径, type: string, default: "", when: "协议 == VMess+WebSocket" }
```

and the end of its script, which builds the link with the server address left to the app:

```sh
LINK="vless://$UUID@{{host}}:$PORT?encryption=none&flow=xtls-rprx-vision&security=reality&sni=$SNI&fp=chrome&pbk=$PBK&sid=$SID&type=tcp#$(urlenc "$NAME")"
printf '__VPSM_RESULT__{"ok":true,"title":"Xray","summary":"安装成功，自测通过","blocks":[{"kind":"kv","pairs":[["版本","%s"],["端口","%s"]]},{"kind":"link","title":"分享链接","url":"%s","qr":true}]}\n' "$VER" "$PORT" "$LINK"
```

The VLESS+Reality-only field `伪装域名` is hidden for the other protocols, the WebSocket path appears only for VMess, and the window shows the facts, the link and its QR code (or the error and the log).

## 8. Checklist

1. `risk` honest, `root` set if it writes outside the home directory; `effects` declared.
2. Non-interactive, exit status meaningful, no secrets in the text.
3. Every `{{name}}` declared; validation in `pattern`/`min`/`max`/`options` instead of hand-written `case` blocks where possible.
4. A result line when there is something to show (`result: true`).
5. `template.validate` has no errors, `template.dry_run` shows the script you expect for each OS.
