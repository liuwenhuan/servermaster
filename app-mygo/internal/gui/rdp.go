package gui

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// The remote desktop button of a Windows host starts a client that is already on this computer: mstsc on Windows, the
// system's open on macOS, and on Linux Remmina or FreeRDP, whichever is installed. No client is built into the app. When
// none is found on Linux, a window says how to install one on this distribution.

// Seams for the tests.
var (
	rdpGOOS     = runtime.GOOS
	rdpLookPath = exec.LookPath
	rdpReadFile = os.ReadFile
	// rdpStart starts cmd; exited is called (from another goroutine) when it ends, with how long it ran.
	// rdpAskPassword asks for the password for the FreeRDP that can only read it from a terminal (blocks).
	rdpAskPassword = func(a *App, prompt, note string) (string, error) {
		return a.askSecretNote(context.Background(), prompt, note)
	}
	rdpGo    = func(f func()) { go f() }
	rdpTemp  = rdpTempDir
	rdpStart = func(cmd *exec.Cmd, exited func(err error, ran time.Duration)) error {
		t0 := time.Now()
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { exited(cmd.Wait(), time.Since(t0)) }()
		return nil
	}
)

// rdpClientKind says how a client program is started.
type rdpClientKind int

const (
	rdpRemmina rdpClientKind = iota
	rdpSDL                   // sdl-freerdp: asks for the password in a window of its own
	rdpX11                   // xfreerdp / wlfreerdp: asks on the terminal it was started from
	rdpFlatpak               // the Flatpak build of Remmina
)

// linuxClients are the programs looked for, best first: the ones that ask for the password in a window of their own
// come before the ones that read it from a terminal.
var linuxClients = []struct {
	bin  string
	kind rdpClientKind
}{
	{"remmina", rdpRemmina},
	{"sdl-freerdp3", rdpSDL}, {"sdl3-freerdp3", rdpSDL}, {"sdl-freerdp", rdpSDL},
	{"xfreerdp3", rdpX11}, {"xfreerdp", rdpX11}, {"wlfreerdp3", rdpX11}, {"wlfreerdp", rdpX11},
}

// findRDPClient looks for a client on Linux; kind is meaningful only when path is not "".
func findRDPClient() (path string, kind rdpClientKind) {
	for _, c := range linuxClients {
		if p, err := rdpLookPath(c.bin); err == nil {
			return p, c.kind
		}
	}
	if p, err := rdpLookPath("flatpak"); err == nil {
		if exec.Command(p, "info", "org.remmina.Remmina").Run() == nil {
			return p, rdpFlatpak
		}
	}
	return "", 0
}

// rdpArgs are the arguments for connecting to a host with a client of the given kind. The password is never on the
// command line: the client asks for it, or (rdpX11) the app asks and writes it to the client's standard input.
func rdpArgs(kind rdpClientKind, sv store.Server) []string {
	host, user := strings.TrimSpace(sv.Host), strings.TrimSpace(sv.Username)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") { // IPv6 literal: brackets keep a port apart
		host = "[" + host + "]"
	}
	switch kind {
	case rdpRemmina:
		return []string{"-c", fmt.Sprintf("rdp://%s@%s", user, host)}
	case rdpFlatpak:
		return []string{"run", "org.remmina.Remmina", "-c", fmt.Sprintf("rdp://%s@%s", user, host)}
	}
	args := []string{"/v:" + host}
	if dom, name, ok := strings.Cut(user, `\`); ok { // DOMAIN\user: FreeRDP wants the domain apart
		args = append(args, "/d:"+dom, "/u:"+name)
	} else {
		args = append(args, "/u:"+user)
	}
	args = append(args, "/dynamic-resolution", "/cert:tofu")
	if kind == rdpX11 {
		// Read the password from standard input before connecting. Without ":force" FreeRDP connects first and asks
		// only when the server wants it; with no terminal it then sends an empty password, which Windows counts as a
		// failed logon (enough of them lock the account). With it, an empty input ends FreeRDP before it connects.
		args = append(args, "/from-stdin:force")
	}
	return args
}

// rdpFileText is the .rdp file for mstsc / macOS: address and user name only (no password; the client asks). IPv6
// literals get brackets so the port is not mistaken for part of the address, and line breaks are dropped so a
// stored value cannot add settings of its own.
func rdpFileText(sv store.Server) string {
	clean := func(s string) string { return strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(s)) }
	host := clean(sv.Host)
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("full address:s:%s:3389\r\nusername:s:%s\r\nprompt for credentials:i:1\r\n", host, clean(sv.Username))
}

// openRDP opens the remote desktop client for a Windows host.
func (a *App) openRDP(sv store.Server) {
	if a.denyView() {
		return
	}
	var cmd *exec.Cmd
	var tmp string
	switch rdpGOOS {
	case "windows", "darwin":
		f, err := os.CreateTemp(rdpTemp(), "servermaster-*.rdp")
		if err != nil {
			log.Printf("rdp: %v", err)
			a.toastMsg = tr("无法启动远程桌面：") + err.Error()
			return
		}
		f.WriteString(rdpFileText(sv))
		f.Close()
		tmp = f.Name()
		if rdpGOOS == "windows" {
			cmd = exec.Command("mstsc", tmp)
		} else {
			cmd = exec.Command("open", tmp)
		}
	default:
		path, kind := findRDPClient()
		if path == "" {
			a.showRDPHelp(sv, "")
			return
		}
		if kind == rdpX11 {
			// It can only ask for the password on a terminal, and started from the app there is none: the app asks.
			rdpGo(func() { a.openRDPStdin(path, sv) })
			return
		}
		cmd = exec.Command(path, rdpArgs(kind, sv)...)
		cmd.Env = rdpEnv(sv)
	}
	err := rdpStart(cmd, func(error, time.Duration) {
		if tmp == "" {
			return
		}
		if rdpGOOS == "darwin" { // `open` returns at once and the client reads the file a little later
			time.Sleep(time.Minute)
		}
		_ = os.Remove(tmp) // the address file is not left behind
	})
	if err != nil {
		log.Printf("rdp %s: %v", sv.Host, err)
		if tmp != "" {
			_ = os.Remove(tmp)
		}
		a.toastMsg = tr("无法启动远程桌面：") + err.Error()
	}
}

// rdpEnv is the environment of a Linux client. FreeRDP (and Remmina, which is built on it) sends the connection
// through the proxy in https_proxy / HTTPS_PROXY unless no_proxy names the host (checked with FreeRDP 3.22: http_proxy
// and all_proxy are not read). The app's own SSH connection to a server goes direct unless the server is set to use a
// proxy or jump host, so the remote desktop does the same: a desktop-wide web proxy usually cannot reach a host on the
// LAN or a VPN (Tailscale) address. A server routed through a proxy or jump host keeps the environment as it is.
func rdpEnv(sv store.Server) []string {
	env := os.Environ()
	if sv.ProxyID != "" || sv.JumpID != "" {
		return env
	}
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "https_proxy") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// openRDPStdin asks for the password in a window of the app and hands it to FreeRDP on its standard input
// (/from-stdin:force), never on the command line. Runs off the main thread: the question blocks.
func (a *App) openRDPStdin(path string, sv store.Server) {
	if strings.TrimSpace(sv.Username) == "" {
		// FreeRDP would connect with an empty user name (a failed logon on the server) instead of asking for one.
		a.update(func() {
			a.toastMsg = tr("这台主机没有填写用户名，无法用 FreeRDP 连接远程桌面。请先在主机设置里填写用户名。")
		})
		return
	}
	target := strings.TrimSpace(sv.Username) + "@" + strings.TrimSpace(sv.Host)
	pw, err := rdpAskPassword(a, fmt.Sprintf(tr("远程桌面 %s 的密码"), target),
		tr("找到的 FreeRDP 只能在终端里输入密码，所以由本应用代为询问。密码经标准输入交给 FreeRDP，不出现在命令行里，也不会保存。"))
	if err != nil || pw == "" || strings.ContainsAny(pw, "\r\n") {
		return // cancelled: nothing is started, so nothing reaches the server
	}
	cmd := exec.Command(path, rdpArgs(rdpX11, sv)...)
	cmd.Env = rdpEnv(sv)
	cmd.Stdin = strings.NewReader(pw + "\n")
	errs := &tailBuffer{max: 16 << 10}
	cmd.Stderr, cmd.Stdout = errs, errs
	err = rdpStart(cmd, func(err error, ran time.Duration) {
		if msg := rdpExitMessage(err, errs.String()); msg != "" {
			log.Printf("rdp %s: %v (%s)", sv.Host, err, rdpErrorName(errs.String()))
			a.update(func() { a.toastMsg = msg })
		}
	})
	if err != nil {
		log.Printf("rdp %s: %v", sv.Host, err)
		a.update(func() { a.toastMsg = tr("无法启动远程桌面：") + err.Error() })
	}
}

// rdpErrorRE finds the error names FreeRDP writes to its log (ERRCONNECT_*, ERRINFO_*); they are the same in every
// version, unlike the exit codes of the clients.
var rdpErrorRE = regexp.MustCompile(`\b(ERRCONNECT|ERRINFO)_[A-Z_]+\b`)

// rdpErrorName is the most telling FreeRDP error name in its output: the first connection error (ERRCONNECT_*,
// later ones are follow-ups), else the last disconnect reason (ERRINFO_*). "" when there is none.
func rdpErrorName(out string) string {
	var info string
	for _, m := range rdpErrorRE.FindAllString(out, -1) {
		if strings.HasPrefix(m, "ERRCONNECT_") && m != "ERRCONNECT_SUCCESS" && m != "ERRCONNECT_NONE" {
			return m
		}
		if strings.HasPrefix(m, "ERRINFO_") && m != "ERRINFO_SUCCESS" && m != "ERRINFO_NONE" {
			info = m
		}
	}
	return info
}

// rdpExitMessage says what went wrong when FreeRDP ended, or "" when there is nothing to say (it was closed, or the
// user logged off).
func rdpExitMessage(err error, out string) string {
	name := rdpErrorName(out)
	switch name {
	case "ERRCONNECT_LOGON_FAILURE", "ERRCONNECT_AUTHENTICATION_FAILED", "ERRCONNECT_WRONG_PASSWORD",
		"ERRCONNECT_NO_OR_MISSING_CREDENTIALS":
		return tr("远程桌面登录失败：用户名或密码不对。连续输错多次可能会锁定这个 Windows 账号。")
	case "ERRCONNECT_ACCOUNT_LOCKED_OUT":
		return tr("远程桌面登录失败：这个 Windows 账号已被锁定，请稍后再试或请管理员解锁。")
	case "ERRCONNECT_ACCOUNT_DISABLED", "ERRCONNECT_ACCOUNT_EXPIRED", "ERRCONNECT_ACCOUNT_RESTRICTION",
		"ERRCONNECT_LOGON_TYPE_NOT_GRANTED", "ERRCONNECT_ACCESS_DENIED", "ERRCONNECT_INSUFFICIENT_PRIVILEGES",
		"ERRINFO_SERVER_DENIED_CONNECTION":
		return tr("远程桌面登录被拒绝：这个账号不允许远程登录（账号被停用、过期，或不在「远程桌面用户」组里）。")
	case "ERRCONNECT_PASSWORD_EXPIRED", "ERRCONNECT_PASSWORD_CERTAINLY_EXPIRED", "ERRCONNECT_PASSWORD_MUST_CHANGE":
		return tr("远程桌面登录失败：这个账号的密码已过期，需要先在 Windows 上修改。")
	case "ERRCONNECT_DNS_ERROR", "ERRCONNECT_DNS_NAME_NOT_FOUND":
		return tr("远程桌面连不上：找不到这个主机名。")
	case "ERRCONNECT_CONNECT_FAILED", "ERRCONNECT_CONNECT_TRANSPORT_FAILED", "ERRCONNECT_TLS_CONNECT_FAILED",
		"ERRCONNECT_SECURITY_NEGO_CONNECT_FAILED", "ERRCONNECT_MCS_CONNECT_INITIAL_ERROR":
		return tr("远程桌面连不上：请确认主机开着远程桌面、3389 端口可达（防火墙放行）。")
	case "ERRINFO_DISCONNECTED_BY_OTHER_CONNECTION", "ERRINFO_RPC_INITIATED_DISCONNECT":
		return tr("远程桌面已断开：这个会话被另一处登录接管了。")
	case "ERRINFO_LOGOFF_BY_USER", "ERRINFO_RPC_INITIATED_LOGOFF", "ERRINFO_RPC_INITIATED_DISCONNECT_BY_USER",
		"ERRCONNECT_CONNECT_CANCELLED":
		return ""
	case "ERRINFO_IDLE_TIMEOUT", "ERRINFO_LOGON_TIMEOUT":
		return tr("远程桌面已断开：空闲或登录超时。")
	}
	if err == nil {
		return ""
	}
	if name != "" {
		return tr("远程桌面出错：") + name
	}
	return tr("远程桌面客户端异常退出：") + err.Error()
}

// tailBuffer keeps the last max bytes written to it (the output of a client that may run for hours).
type tailBuffer struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.Clone(t.b))
}

// rdpTempDir is where the .rdp files for mstsc / macOS are written: a directory of the user's own in the cache dir
// (not the shared temp dir). Files of a run that ended before it could remove them (a crash) are removed here, an
// hour later, so the address does not stay behind.
func rdpTempDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	dir := filepath.Join(base, "servermaster", "rdp")
	if os.MkdirAll(dir, 0o700) != nil {
		return ""
	}
	old, _ := filepath.Glob(filepath.Join(dir, "servermaster-*.rdp"))
	for _, f := range old {
		if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > time.Hour {
			_ = os.Remove(f)
		}
	}
	return dir
}

// ---- how to install a client ----

// distroFamily reads os-release and says which family of distributions this is: debian, fedora, rhel, suse, arch,
// alpine, or "" when it is none of them; name is the distribution's own name for display.
func distroFamily() (family, name string) {
	b, err := rdpReadFile("/etc/os-release")
	if err != nil {
		b, _ = rdpReadFile("/usr/lib/os-release")
	}
	return parseOSRelease(string(b))
}

func parseOSRelease(text string) (family, name string) {
	kv := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok {
			kv[k] = strings.Trim(v, `"'`)
		}
	}
	name = kv["PRETTY_NAME"]
	if name == "" {
		name = kv["NAME"]
	}
	ids := strings.Fields(strings.ToLower(kv["ID"] + " " + kv["ID_LIKE"]))
	has := func(s ...string) bool {
		for _, id := range ids {
			for _, x := range s {
				if id == x {
					return true
				}
			}
		}
		return false
	}
	switch {
	case kv["ID"] == "fedora":
		return "fedora", name
	case has("rhel", "centos", "rocky", "almalinux", "ol"): // their ID_LIKE says fedora too, but they need EPEL
		return "rhel", name
	case has("fedora"):
		return "fedora", name
	case has("debian", "ubuntu", "deepin", "linuxmint", "raspbian", "kali", "pop"):
		return "debian", name
	case has("suse", "opensuse", "sles", "opensuse-leap", "opensuse-tumbleweed"):
		return "suse", name
	case has("arch", "manjaro", "endeavouros"):
		return "arch", name
	case has("alpine"):
		return "alpine", name
	}
	return "", name
}

// rdpHint is one way to get a client: what it is and the commands that install it.
type rdpHint struct {
	Title string
	Cmd   string
	Note  string
}

// rdpInstallHints lists the ways to install Remmina or FreeRDP on a family of distributions. The package names were
// checked against the package indexes of Debian 12 and 13, Ubuntu 22.04 and 24.04, Deepin 25, Fedora 43, EPEL 9 and 10,
// openSUSE Leap 15.6 and Tumbleweed, Arch and Alpine 3.20, 3.22 and edge (November 2026); they can differ a little in other
// releases, and the window says so.
func rdpInstallHints(family string) []rdpHint {
	remmina := tr("Remmina（图形界面，推荐）")
	flatpak := rdpHint{tr("Flatpak（各发行版通用）"), "flatpak install flathub org.remmina.Remmina", tr("需要先安装 Flatpak 并添加 Flathub 源。")}
	switch family {
	case "debian": // Debian 12/13, Ubuntu 22.04/24.04, Deepin 25
		return []rdpHint{
			{remmina, "sudo apt update && sudo apt install -y remmina remmina-plugin-rdp", ""},
			{"FreeRDP", "sudo apt install -y freerdp3-x11 || sudo apt install -y freerdp2-x11",
				tr("较新的系统（Debian 13、Ubuntu 24.04、deepin 25）叫 freerdp3-x11，较旧的（Debian 12、Ubuntu 22.04）叫 freerdp2-x11，命令会依次尝试。")},
			flatpak}
	case "fedora":
		return []rdpHint{
			{remmina, "sudo dnf install -y remmina remmina-plugins-rdp", ""},
			{"FreeRDP", "sudo dnf install -y freerdp", ""}, flatpak}
	case "rhel": // RHEL / Rocky / Alma / CentOS Stream 9: freerdp is in AppStream, remmina in EPEL
		return []rdpHint{
			{remmina, "sudo dnf install -y epel-release && sudo dnf install -y remmina remmina-plugins-rdp",
				tr("Remmina 在 EPEL 源里，需要先启用 EPEL；如果仍提示缺少依赖，请按 EPEL 的说明启用 CRB 源。")},
			{"FreeRDP", "sudo dnf install -y freerdp", tr("RHEL 9 系的系统源里自带 FreeRDP 2；RHEL 10 系里没有，请改用 Remmina 或 Flatpak。")},
			flatpak}
	case "suse": // Leap 15.6, Tumbleweed
		return []rdpHint{
			{remmina, "sudo zypper install remmina remmina-plugin-rdp", ""},
			{"FreeRDP", "sudo zypper install freerdp", ""}, flatpak}
	case "arch":
		return []rdpHint{
			{remmina, "sudo pacman -S remmina freerdp", tr("Remmina 的 RDP 功能来自 freerdp（可选依赖），要一起安装。")},
			{"FreeRDP", "sudo pacman -S freerdp", ""}, flatpak}
	case "alpine": // there is no separate RDP plugin package: remmina links FreeRDP itself
		return []rdpHint{
			{remmina, "apk add remmina", tr("需要 root 权限：用 root 运行，或在命令前加 sudo / doas。Alpine 的 remmina 已包含 RDP 支持。")},
			{"FreeRDP", "apk add freerdp", ""}, flatpak}
	}
	return []rdpHint{flatpak,
		{tr("用发行版自带的软件包管理器"), "", tr("搜索并安装 remmina（带 RDP 插件）或 freerdp。")}}
}

// rdpHelpDialog is the window that says how to install a remote desktop client.
type rdpHelpDialog struct {
	sv     store.Server
	why    string
	family string
	name   string
	hints  []rdpHint
}

func (a *App) showRDPHelp(sv store.Server, why string) {
	fam, name := distroFamily()
	a.rdpHelp = &rdpHelpDialog{sv: sv, why: why, family: fam, name: name, hints: rdpInstallHints(fam)}
}

func (a *App) rdpHelpWindow(c *ui.Context, tk *Tokens, w float32) {
	d := a.rdpHelp
	w, h := safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.rdpHelp = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("rdphelp")).Width(min(560, w-32)).MaxHeight(min(620, h-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(10).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, tr("需要安装远程桌面客户端")).FontWeight(650).FontSize(15)
				msg := tr("这台电脑上没有找到可以连接 Windows 远程桌面（RDP）的程序。装好 Remmina 或 FreeRDP 之后，点「重新检测并连接」即可。")
				if d.why != "" {
					msg = d.why
				}
				ui.Text(c, msg).TextColor(tk.Muted).FontSize(12.5).LineHeight(1.5)
				sys := d.name
				if sys == "" {
					sys = tr("未知的 Linux 发行版")
				}
				ui.Text(c, fmt.Sprintf(tr("检测到的系统：%s"), sys)).FontSize(11.5).TextColor(tk.Faint)
				ui.Scroll(c).MaxHeight(max(min(400, h-250), 80)).Children(func() {
					ui.Column(c).Gap(10).Children(func() {
						for i, h := range d.hints {
							h := h
							ui.Column(c.Key(fmt.Sprintf("hint%d", i))).Gap(4).Children(func() {
								ui.Text(c, h.Title).FontWeight(600).FontSize(12.5)
								if h.Cmd != "" {
									ui.Row(c).Gap(6).AlignItems(ui.Start).Padding(6, 8).Radius(8).Background(tk.Sunken).Children(func() {
										ui.Text(c, h.Cmd).Font(fontMono).FontSize(11.5).Grow(1).MinWidth(0).Selectable()
										if a.iconButton(c, tk, iCopy, "", tr("复制命令"), false, 0).Clicked() {
											c.WriteClipboard(h.Cmd)
											c.Toast(tr("已复制命令"))
										}
									})
								}
								if h.Note != "" {
									ui.Text(c, h.Note).FontSize(11.5).TextColor(tk.Muted)
								}
							})
						}
					})
				})
				ui.Text(c, tr("包名以你所用发行版的软件源为准，不同版本可能略有差别。命令需要管理员权限，请在终端里运行。")).FontSize(11).TextColor(tk.Faint)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("关闭"), nil).Clicked() {
						a.rdpHelp = nil
					}
					if accentButton(c, tk, tr("重新检测并连接"), iRefresh).Clicked() {
						sv := d.sv
						a.rdpHelp = nil
						a.openRDP(sv)
					}
				})
			})
		})
	})
}
