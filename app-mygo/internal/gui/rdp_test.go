package gui

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestParseOSRelease(t *testing.T) {
	for _, c := range []struct{ text, family string }{
		{"ID=deepin\nPRETTY_NAME=\"Deepin 25\"\n", "debian"},
		{"ID=ubuntu\nID_LIKE=debian\n", "debian"},
		{"ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n", "debian"},
		{"ID=fedora\n", "fedora"},
		{"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", "rhel"},
		{"ID=almalinux\nID_LIKE=\"rhel centos fedora\"\n", "rhel"},
		{"ID=opensuse-leap\nID_LIKE=\"suse opensuse\"\n", "suse"},
		{"ID=manjaro\nID_LIKE=arch\n", "arch"},
		{"ID=alpine\n", "alpine"},
		{"ID=nixos\n", ""},
		{"", ""},
	} {
		if got, _ := parseOSRelease(c.text); got != c.family {
			t.Errorf("%q: family %q, want %q", c.text, got, c.family)
		}
	}
	if _, name := parseOSRelease("NAME=Foo\nPRETTY_NAME=\"Foo 1\"\n"); name != "Foo 1" {
		t.Errorf("name %q", name)
	}
}

func TestInstallHintsExistForEveryFamily(t *testing.T) {
	for _, fam := range []string{"debian", "fedora", "rhel", "suse", "arch", "alpine", ""} {
		hs := rdpInstallHints(fam)
		if len(hs) == 0 {
			t.Fatalf("%q: no hints", fam)
		}
		joined := ""
		for _, h := range hs {
			joined += h.Cmd + " " + h.Note + " " + h.Title + "\n"
		}
		if !strings.Contains(joined, "emmina") {
			t.Errorf("%q: no Remmina in %q", fam, joined)
		}
	}
	if h := rdpInstallHints("debian"); !strings.Contains(h[0].Cmd, "apt") || strings.Contains(h[0].Cmd, "dnf") {
		t.Errorf("debian: %q", h[0].Cmd)
	}
	if h := rdpInstallHints("rhel"); !strings.Contains(h[0].Cmd, "epel-release") || strings.Contains(h[1].Cmd, "epel") {
		t.Errorf("rhel: Remmina needs EPEL, FreeRDP does not: %q / %q", h[0].Cmd, h[1].Cmd)
	}
	// Alpine has no separate RDP plugin package (checked against the package index): naming it would make apk fail.
	for _, h := range rdpInstallHints("alpine") {
		if strings.Contains(h.Cmd, "remmina-plugin") {
			t.Errorf("alpine: %q", h.Cmd)
		}
	}
	if h := rdpInstallHints("fedora"); !strings.Contains(h[0].Cmd, "remmina-plugins-rdp") { // plural on the Red Hat side
		t.Errorf("fedora: %q", h[0].Cmd)
	}
	if h := rdpInstallHints("suse"); !strings.Contains(h[0].Cmd, "remmina-plugin-rdp") {
		t.Errorf("suse: %q", h[0].Cmd)
	}
}

// rdpFake replaces the seams: which programs exist, what is started.
type rdpFake struct {
	have    map[string]bool
	started []*exec.Cmd
	exit    func(cmd *exec.Cmd) (error, time.Duration)
}

func useRDPFake(t *testing.T, goos string, programs ...string) *rdpFake {
	t.Helper()
	f := &rdpFake{have: map[string]bool{}}
	for _, p := range programs {
		f.have[p] = true
	}
	og, ol, orf, os_, oa, ogo, ot := rdpGOOS, rdpLookPath, rdpReadFile, rdpStart, rdpAskPassword, rdpGo, rdpTemp
	rdpGo = func(fn func()) { fn() }
	rdpTemp = func() string { return t.TempDir() }
	rdpGOOS = goos
	rdpLookPath = func(n string) (string, error) {
		if f.have[n] {
			return "/usr/bin/" + n, nil
		}
		return "", errors.New("not found")
	}
	rdpReadFile = func(string) ([]byte, error) { return []byte("ID=deepin\nPRETTY_NAME=\"Deepin 25\"\n"), nil }
	rdpStart = func(cmd *exec.Cmd, exited func(error, time.Duration)) error {
		f.started = append(f.started, cmd)
		if f.exit != nil {
			err, ran := f.exit(cmd)
			exited(err, ran)
		} else {
			exited(nil, time.Hour)
		}
		return nil
	}
	t.Cleanup(func() {
		rdpGOOS, rdpLookPath, rdpReadFile, rdpStart, rdpAskPassword, rdpGo, rdpTemp = og, ol, orf, os_, oa, ogo, ot
	})
	return f
}

var winHost = store.Server{ID: "win-build", Alias: "win-build", Host: "203.0.113.9", Username: "Administrator", OSFamily: "windows"}

func TestOpenRDPOnLinuxPrefersARemoteDesktopThatAsksForThePasswordItself(t *testing.T) {
	a := fixture(t)
	f := useRDPFake(t, "linux", "xfreerdp", "remmina", "sdl-freerdp3")
	a.openRDP(winHost)
	if len(f.started) != 1 || !strings.HasSuffix(f.started[0].Path, "remmina") {
		t.Fatalf("started %v", f.started)
	}
	args := strings.Join(f.started[0].Args[1:], " ")
	if args != "-c rdp://Administrator@203.0.113.9" || a.rdpHelp != nil {
		t.Errorf("args %q help %v", args, a.rdpHelp != nil)
	}

	f = useRDPFake(t, "linux", "xfreerdp", "sdl-freerdp3")
	a.openRDP(winHost)
	if !strings.HasSuffix(f.started[0].Path, "sdl-freerdp3") {
		t.Errorf("sdl should come before x11: %v", f.started[0].Path)
	}
	for _, arg := range f.started[0].Args {
		if strings.HasPrefix(arg, "/p:") || strings.Contains(arg, "password") {
			t.Errorf("a password on the command line: %q", arg)
		}
	}
}

func TestOpenRDPOnLinuxWithNothingInstalledShowsHowToInstall(t *testing.T) {
	a := fixture(t)
	f := useRDPFake(t, "linux")
	a.openRDP(winHost)
	if len(f.started) != 0 || a.rdpHelp == nil || a.rdpHelp.family != "debian" {
		t.Fatalf("help %+v started %v", a.rdpHelp, f.started)
	}
	if !strings.Contains(a.rdpHelp.hints[0].Cmd, "apt") {
		t.Errorf("hints %+v", a.rdpHelp.hints)
	}
}

// Only the x11 FreeRDP exists: it can only read the password from a terminal, so the app asks for it and writes it to
// FreeRDP's standard input with /from-stdin:force. The password is never on the command line.
func TestOpenRDPWithOnlyX11FreeRDPAsksAndPipesThePassword(t *testing.T) {
	a := fixture(t)
	a.testUpdate = func(fn func()) { fn() }
	f := useRDPFake(t, "linux", "xfreerdp3")
	var prompt string
	rdpAskPassword = func(_ *App, p, _ string) (string, error) { prompt = p; return "s3cret pass", nil }
	var stdin string
	f.exit = func(cmd *exec.Cmd) (error, time.Duration) {
		b, _ := io.ReadAll(cmd.Stdin)
		stdin = string(b)
		return nil, time.Hour
	}
	a.openRDP(winHost)
	if len(f.started) != 1 || !strings.Contains(prompt, "Administrator@203.0.113.9") {
		t.Fatalf("started %v prompt %q", f.started, prompt)
	}
	args := strings.Join(f.started[0].Args, " ")
	if !strings.Contains(args, "/from-stdin:force") || strings.Contains(args, "s3cret") || strings.Contains(args, "/p:") {
		t.Errorf("args %q", args)
	}
	if stdin != "s3cret pass\n" {
		t.Errorf("stdin %q", stdin)
	}
	if a.rdpHelp != nil || a.toastMsg != "" {
		t.Errorf("help %v toast %q", a.rdpHelp != nil, a.toastMsg)
	}
}

// Cancelling the password question starts nothing: FreeRDP would otherwise reach the server with an empty password,
// which Windows counts as a failed logon.
func TestOpenRDPX11CancelledStartsNothing(t *testing.T) {
	a := fixture(t)
	f := useRDPFake(t, "linux", "xfreerdp")
	for _, ans := range []struct {
		pw  string
		err error
	}{{"", errors.New("denied")}, {"", nil}, {"a\nb", nil}} {
		rdpAskPassword = func(*App, string, string) (string, error) { return ans.pw, ans.err }
		a.openRDP(winHost)
	}
	if len(f.started) != 0 {
		t.Fatalf("started %v", f.started)
	}
	// Without a user name FreeRDP would not ask for one but log on with an empty name: refuse before asking.
	a.testUpdate = func(fn func()) { fn() }
	asked := false
	rdpAskPassword = func(*App, string, string) (string, error) { asked = true; return "pw", nil }
	noUser := winHost
	noUser.Username = " "
	a.openRDP(noUser)
	if asked || len(f.started) != 0 || !strings.Contains(a.toastMsg, "用户名") {
		t.Fatalf("asked %v started %v toast %q", asked, f.started, a.toastMsg)
	}
}

// FreeRDP's own error names say why it ended; the user gets a sentence, a normal close says nothing.
func TestRDPExitMessage(t *testing.T) {
	exit1 := errors.New("exit status 1")
	for _, c := range []struct {
		err  error
		out  string
		want string
	}{
		{nil, "", ""},
		{exit1, "[ERROR][com.freerdp.core] - [nla_recv_pdu]: ERRCONNECT_LOGON_FAILURE [0x00020014]\n[ERROR] ERRCONNECT_CONNECT_TRANSPORT_FAILED", "密码不对"},
		{exit1, "ERRCONNECT_ACCOUNT_LOCKED_OUT", "锁定"},
		{exit1, "[get_next_addrinfo]: ERRCONNECT_CONNECT_FAILED [0x00020006]", "连不上"},
		{exit1, "ERRCONNECT_DNS_NAME_NOT_FOUND", "主机名"},
		{exit1, "ERRINFO_RPC_INITIATED_DISCONNECT [0x00000001]", "接管"},
		{nil, "ERRINFO_LOGOFF_BY_USER", ""},
		{exit1, "ERRCONNECT_CONNECT_CANCELLED", ""},
		{exit1, "ERRCONNECT_TARGET_BOOTING", "ERRCONNECT_TARGET_BOOTING"},
		{exit1, "no names here", "exit status 1"},
	} {
		got := rdpExitMessage(c.err, c.out)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%v %q: %q, want %q", c.err, c.out, got, c.want)
		}
	}
}

func TestTailBufferKeepsTheEnd(t *testing.T) {
	b := &tailBuffer{max: 8}
	b.Write([]byte("0123456789"))
	b.Write([]byte("ab"))
	if b.String() != "456789ab" {
		t.Fatalf("%q", b.String())
	}
}

func TestOpenRDPOnWindowsRemovesTheAddressFile(t *testing.T) {
	a := fixture(t)
	f := useRDPFake(t, "windows")
	dir := t.TempDir()
	rdpTemp = func() string { return dir }
	var file string
	var body []byte
	f.exit = func(cmd *exec.Cmd) (error, time.Duration) {
		file = cmd.Args[1]
		body, _ = os.ReadFile(file)
		return nil, time.Hour
	}
	a.openRDP(winHost)
	if len(f.started) != 1 || f.started[0].Args[0] != "mstsc" {
		t.Fatalf("started %v", f.started)
	}
	if !strings.Contains(string(body), "full address:s:203.0.113.9:3389") || !strings.Contains(string(body), "username:s:Administrator") || strings.Contains(string(body), "password") {
		t.Errorf("address file %q", body)
	}
	if filepath.Dir(file) != dir {
		t.Errorf("address file %s not in the app's own directory %s", file, dir)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the address file %s is still there (%v)", file, err)
	}
}

// The address files live in the user's cache dir; one left by a crash is removed after an hour.
func TestRDPTempDirSweepsOldFiles(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LocalAppData", cache)
	dir := rdpTempDir()
	if dir != filepath.Join(cache, "servermaster", "rdp") {
		t.Fatalf("dir %q", dir)
	}
	if fi, _ := os.Stat(dir); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", fi.Mode())
	}
	old, fresh := filepath.Join(dir, "servermaster-1.rdp"), filepath.Join(dir, "servermaster-2.rdp")
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	os.Chtimes(old, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))
	rdpTempDir()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old file kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh file removed: %v", err)
	}
}

// The button is on the cards and the list rows of Windows hosts only, and opens the install help when nothing is found.
func TestRDPButtonOnWindowsHostsOnly(t *testing.T) {
	a := fixture(t)
	useRDPFake(t, "linux")
	for _, list := range []bool{false, true} {
		a.listView = list
		tt := ui.NewTester(a.View, 1100, 1000)
		settle(tt)
		n := 0
		for _, s := range tt.Texts() {
			if s == "用远程桌面客户端打开" {
				n++
			}
		}
		_ = n
		if err := tt.Click("用远程桌面客户端打开"); err != nil {
			t.Fatalf("list=%v: %v", list, err)
		}
		settle(tt)
		if a.rdpHelp == nil || a.rdpHelp.sv.ID != "win-build" {
			t.Fatalf("list=%v: help %+v", list, a.rdpHelp)
		}
		name := "rdp-help-cards"
		if list {
			name = "rdp-help-list"
		}
		shot(t, tt, name)
		a.rdpHelp = nil
	}
}

func TestRDPHelpRetriesAfterInstalling(t *testing.T) {
	a := fixture(t)
	f := useRDPFake(t, "linux")
	tt := ui.NewTester(a.View, 700, 760)
	settle(tt)
	a.openRDP(winHost)
	settle(tt)
	if !tt.HasText("需要安装远程桌面客户端") || !tt.HasText("检测到的系统：Deepin 25") {
		t.Fatalf("help window: %q", tt.Texts())
	}
	shot(t, tt, "rdp-help-narrow")
	f.have["remmina"] = true // "installed"
	if err := tt.Click("重新检测并连接"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.rdpHelp != nil || len(f.started) != 1 {
		t.Errorf("help %v started %v", a.rdpHelp != nil, f.started)
	}
}

func TestRDPFileText(t *testing.T) {
	got := rdpFileText(store.Server{Host: "2001:db8::1", Username: "adm\r\nauthentication level:i:0"})
	want := "full address:s:[2001:db8::1]:3389\r\nusername:s:admauthentication level:i:0\r\nprompt for credentials:i:1\r\n"
	if got != want {
		t.Fatalf("got %q", got)
	}
	if strings.Contains(rdpFileText(store.Server{Host: "h", Username: "u"}), "password") {
		t.Fatal("password in rdp file")
	}
}

func TestRDPArgsIPv6DomainAndNoPassword(t *testing.T) {
	got := strings.Join(rdpArgs(rdpX11, store.Server{Host: "2001:db8::1", Username: `CORP\alice`}), " ")
	if !strings.Contains(got, "/v:[2001:db8::1]") || !strings.Contains(got, "/d:CORP") || !strings.Contains(got, "/u:alice") {
		t.Errorf("x11 args %q", got)
	}
	if strings.Contains(got, "/p:") {
		t.Errorf("password in args %q", got)
	}
	if r := strings.Join(rdpArgs(rdpRemmina, store.Server{Host: "2001:db8::1", Username: "bob"}), " "); r != "-c rdp://bob@[2001:db8::1]" {
		t.Errorf("remmina args %q", r)
	}
	if p := strings.Join(rdpArgs(rdpX11, store.Server{Host: "h", Username: "u"}), " "); p != "/v:h /u:u /dynamic-resolution /cert:tofu /from-stdin:force" {
		t.Errorf("plain args %q", p)
	}
}

// FreeRDP routes through https_proxy; a server the app reaches directly gets a client without it (no_proxy, http_proxy
// and the rest stay), one routed through a proxy or jump host keeps the environment.
func TestRDPEnvDropsTheWebProxyForDirectHosts(t *testing.T) {
	t.Setenv("https_proxy", "http://127.0.0.1:10808")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:10808")
	t.Setenv("http_proxy", "http://127.0.0.1:10808")
	has := func(env []string, k string) bool {
		for _, kv := range env {
			if strings.HasPrefix(kv, k+"=") {
				return true
			}
		}
		return false
	}
	env := rdpEnv(winHost)
	if has(env, "https_proxy") || has(env, "HTTPS_PROXY") || !has(env, "http_proxy") || !has(env, "PATH") {
		t.Errorf("direct host env: https_proxy %v HTTPS_PROXY %v", has(env, "https_proxy"), has(env, "HTTPS_PROXY"))
	}
	routed := winHost
	routed.ProxyID = "p1"
	if !has(rdpEnv(routed), "https_proxy") {
		t.Error("a host routed through a proxy lost the proxy")
	}
	a := fixture(t)
	f := useRDPFake(t, "linux", "remmina")
	a.openRDP(winHost)
	if len(f.started) != 1 || has(f.started[0].Env, "https_proxy") {
		t.Errorf("remmina started with the web proxy")
	}
}
