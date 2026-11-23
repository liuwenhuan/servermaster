package termlink_test

import (
	"context"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// The kept terminal end to end against a real sshd with tmux on it (SM_LIVE_SSHD, SM_LIVE_KEY): the assistant's
// commands in a tmux terminal, a command that outlives a dropped connection, a closed tab's session found and taken
// over with its state, and a session ended from the list. It does what core does (core/keeptap.go) on the pool.

type liveKept struct {
	t    *testing.T
	pool *sshx.Pool
	tg   sshx.Target
	cur  string // the session of the tab opened last (for diag)
}

// diag is what the server shows about the session name, for a run that did not end: tmux, the shell, the pane and
// the tap files.
func (l *liveKept) diag(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := l.exec(ctx, `echo "user=$(id -un) shell=$SHELL"; command -v tmux || echo "NO TMUX"; tmux -V 2>&1; `+
		`tmux list-sessions -F "#{session_name} attached=#{session_attached}" 2>&1 | head -8; `+
		`echo "--- pane:"; tmux capture-pane -p -t "=`+name+`:" 2>&1 | grep -v '^$' | tail -12; `+
		`tmux display -p -t "=`+name+`:" "pipe=#{pane_pipe} cmd=#{pane_current_command} alt=#{alternate_on} mode=#{pane_in_mode}" 2>&1; `+
		`ls -la /tmp/sm-tap-`+name+`-* 2>&1 | head -4; df -h /tmp | tail -1`, nil)
	if err != nil {
		return "diag failed: " + err.Error()
	}
	return out
}

func (l *liveKept) exec(ctx context.Context, cmd string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	res, err := l.pool.Exec(ctx, l.tg, cmd, nil, nil)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", &exitErr{res.ExitCode, string(res.Stderr)}
	}
	return string(res.Stdout), nil
}

type exitErr struct {
	code   int
	stderr string
}

func (e *exitErr) Error() string { return "exit " + strconv.Itoa(e.code) + ": " + e.stderr }

// tmuxOf is termexec.Tmux for the session name, as the app's keptTmux is.
type tmuxOf struct {
	l    *liveKept
	name string
}

func (x tmuxOf) State(ctx context.Context) (termexec.TmuxState, error) {
	c, err := sshx.KeepStateCommand(x.name)
	out, err := x.l.exec(ctx, c, err)
	st := sshx.ParseKeepState(out)
	return termexec.TmuxState{InTmux: st.Tmux, Starting: st.Starting, Fullscreen: st.Alt, Screen: st.Screen}, err
}

func (x tmuxOf) Tap(ctx context.Context, tap string) error {
	c, err := sshx.KeepTapCommand(x.name, tap)
	_, err = x.l.exec(ctx, c, err)
	return err
}

type feedW func([]byte)

func (f feedW) Write(p []byte) (int, error) { f(append([]byte(nil), p...)); return len(p), nil }

func (x tmuxOf) Follow(ctx context.Context, tap string, from int64, feed func([]byte)) error {
	c, err := sshx.KeepFollowCommand(x.name, tap, from)
	if err != nil {
		return err
	}
	_, err = x.l.pool.ExecIO(ctx, x.l.tg, c, nil, feedW(feed))
	return err
}

func (x tmuxOf) Untap(ctx context.Context, tap string) error {
	c, err := sshx.KeepUntapCommand(x.name, tap)
	_, err = x.l.exec(ctx, c, err)
	return err
}

// shellPane is the tab's terminal: typing goes to the shell; its screen is not read in tmux.
type shellPane struct{ sh *sshx.Shell }

func (p shellPane) Write(b []byte) error       { _, err := p.sh.Write(b); return err }
func (p shellPane) Screen(int) (string, error) { return "", nil }

// tab opens a terminal tab in the kept session name and its executor.
func (l *liveKept) tab(name string) (*sshx.Shell, *termexec.Manager) {
	l.t.Helper()
	l.cur = name
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cl, err := l.pool.Client(ctx, l.tg)
	if err != nil {
		l.t.Fatal(err)
	}
	cmd, err := sshx.KeepCommand(name, sshx.KeepOptions{NoTmux: "no tmux"})
	if err != nil {
		l.t.Fatal(err)
	}
	sh, err := sshx.OpenShellCmd(cl, 100, 30, "xterm-256color", cmd)
	if err != nil {
		l.t.Fatal(err)
	}
	m := termexec.NewManager(shellPane{sh}, termexec.Options{Tmux: tmuxOf{l, name}})
	go func() { // what the terminal widget gets: the manager sees it too (tmux's drawing, or a plain shell's output)
		buf := make([]byte, 4096)
		for {
			n, err := sh.Read(buf)
			if n > 0 {
				m.FeedOutput(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return sh, m
}

// run starts cmd once the shell shows its prompt and waits for its end; one that does not start or end fails the
// test with what the server shows.
func (l *liveKept) run(m *termexec.Manager, cmd string) termexec.Snapshot {
	t := l.t
	t.Helper()
	var r *termexec.Run
	var err error
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); time.Sleep(200 * time.Millisecond) {
		if r, err = m.Start(termexec.Request{Command: cmd, OS: "linux"}); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("%s: %v\n%s", cmd, err, l.diag(l.cur))
	}
	s := r.Wait(context.Background(), 20*time.Second)
	if s.Status == termexec.Running {
		t.Fatalf("%s did not end: %+v\n%s", cmd, s, l.diag(l.cur))
	}
	return s
}

func (l *liveKept) detached() []sshx.KeptSession {
	l.t.Helper()
	out, err := l.exec(context.Background(), sshx.KeepListCommand, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	return sshx.ParseDetachedKept(out)
}

func (l *liveKept) kill(name string) {
	c, err := sshx.KillKeepCommand(name)
	_, _ = l.exec(context.Background(), c, err)
}

// newLive connects to the real sshd named by SM_LIVE_SSHD (host:port), as SM_LIVE_USER with SM_LIVE_KEY (a private key
// file) or SM_LIVE_PASSWORD; the test is skipped without them.
func newLive(t *testing.T) *liveKept {
	t.Helper()
	addr, keyPath, password := os.Getenv("SM_LIVE_SSHD"), os.Getenv("SM_LIVE_KEY"), os.Getenv("SM_LIVE_PASSWORD")
	if addr == "" || (keyPath == "" && password == "") {
		t.Skip("set SM_LIVE_SSHD and SM_LIVE_KEY (or SM_LIVE_PASSWORD, with SM_LIVE_USER) to run against a real sshd")
	}
	host, portS, _ := strings.Cut(addr, ":")
	port, _ := strconv.Atoi(portS)
	user := os.Getenv("SM_LIVE_USER")
	if user == "" {
		user = os.Getenv("USER")
	}
	tg := sshx.Target{ID: "live", Host: host, Port: port, User: user}
	if password != "" {
		tg.Auth, tg.Password = sshx.AuthPassword, password
	} else {
		key, err := os.ReadFile(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		tg.Auth, tg.Key = sshx.AuthKey, key
	}
	l := &liveKept{t: t, pool: sshx.NewPool(trustAll{}), tg: tg}
	t.Cleanup(l.pool.Close)
	return l
}

// hasTmuxQuiet is hasTmux without a log line.
func (l *liveKept) hasTmuxQuiet() bool {
	_, err := l.exec(context.Background(), "command -v tmux >/dev/null 2>&1", nil)
	return err == nil
}

// hasTmux says whether the server has tmux.
func (l *liveKept) hasTmux() bool {
	l.t.Helper()
	out, err := l.exec(context.Background(), "command -v tmux >/dev/null 2>&1 && tmux -V", nil)
	if err != nil {
		return false
	}
	l.t.Logf("server has %s", strings.TrimSpace(out))
	return true
}

// A kept terminal on a server without tmux is a plain shell (with a notice): the assistant's commands run in it as
// in any terminal. Skipped on a server that has tmux.
func TestLiveKeptWithoutTmux(t *testing.T) {
	l := newLive(t)
	if l.hasTmux() {
		t.Skip("tmux is installed on the server: this checks a server without it")
	}
	sh, m := l.tab(sshx.KeepPrefix + "plain" + strconv.Itoa(os.Getpid()))
	defer sh.Close()
	defer m.Close()
	if s := l.run(m, "echo plain-$((40+2)); false"); s.Status != termexec.Done || s.ExitCode != 1 || s.Output != "plain-42\n" {
		t.Fatalf("%+v", s)
	}
	if s := l.run(m, "cd /tmp && pwd"); s.Status != termexec.Done || s.Output != "/tmp\n" {
		t.Fatalf("%+v", s)
	}
}

type liveBuf struct {
	mu sync.Mutex
	b  []byte
}

func (b *liveBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.b = append(b.b, p...)
	return len(p), nil
}

// escapes are the terminal control sequences: CSI (with the private markers < = > ?), OSC and DCS/APC/PM/SOS strings
// (ended by BEL or ST), the two-character ones, and carriage returns. What tmux asks a terminal (device attributes,
// colours) is among them: printed raw, it would be answered by the terminal that shows the test log.
var escapes = regexp.MustCompile("\x1b\\[[0-9;:<=>?]*[ -/]*[@-~]|\x1b[\\]P^_X][^\x07\x1b]*(?:\x07|\x1b\\\\)|\x1b[ -/]*[0-~]|\r")

// text is what was received, without the terminal's escape sequences.
func (b *liveBuf) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return escapes.ReplaceAllString(string(b.b), "")
}

// A kept terminal with 自动安装 tmux on a server without tmux installs it (with the server's package manager) and
// attaches. It installs software on the server, so it runs only with SM_LIVE_INSTALL=1, and only where tmux is
// missing; tmux stays installed afterwards.
func TestLiveInstallTmux(t *testing.T) {
	l := newLive(t)
	if os.Getenv("SM_LIVE_INSTALL") != "1" {
		t.Skip("set SM_LIVE_INSTALL=1: this installs tmux on the server")
	}
	if l.hasTmux() {
		t.Skip("tmux is installed on the server already")
	}
	name := sshx.KeepPrefix + "inst" + strconv.Itoa(os.Getpid())
	defer l.kill(name)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cl, err := l.pool.Client(ctx, l.tg)
	if err != nil {
		t.Fatal(err)
	}
	cmd, err := sshx.KeepCommand(name, sshx.KeepOptions{NoTmux: "GAVE-UP-NO-TMUX", Install: &sshx.KeepInstall{
		Ask: []string{"ASK-NOTICE"}, Question: "Install tmux now?", Installing: "INSTALLING-TMUX-NOTICE", Declined: "DECLINED-NOTICE"}})
	if err != nil {
		t.Fatal(err)
	}
	sh, err := sshx.OpenShellCmd(cl, 100, 30, "xterm-256color", cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	var out liveBuf
	go func() { _, _ = io.Copy(&out, sh) }()
	tail := func() string {
		s := out.text()
		if len(s) > 1500 {
			s = "…" + s[len(s)-1500:]
		}
		return s
	}
	// it stops at the question: nothing is installed until the answer
	for until := time.Now().Add(30 * time.Second); !strings.Contains(out.text(), "[y/N]"); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatalf("no question after 30 seconds:\n%s", tail())
		}
	}
	time.Sleep(4 * time.Second)
	if l.hasTmuxQuiet() {
		t.Fatalf("tmux was installed before the answer:\n%s", tail())
	}
	if strings.Contains(out.text(), "INSTALLING-TMUX-NOTICE") {
		t.Fatalf("the install began before the answer:\n%s", tail())
	}
	if _, err := sh.Write([]byte("y\r")); err != nil {
		t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Minute); ; time.Sleep(3 * time.Second) {
		if _, err := l.exec(context.Background(), "command -v tmux >/dev/null 2>&1 && tmux has-session -t '="+name+"' 2>/dev/null", nil); err == nil {
			break
		}
		if strings.Contains(out.text(), "GAVE-UP-NO-TMUX") {
			t.Fatalf("tmux was not installed; the terminal went on with the plain shell:\n%s", tail())
		}
		if time.Now().After(until) {
			t.Fatalf("no tmux session after 5 minutes:\n%s", tail())
		}
	}
	if !strings.Contains(out.text(), "ASK-NOTICE") || !strings.Contains(out.text(), "INSTALLING-TMUX-NOTICE") {
		t.Errorf("the question or the install notice was not shown:\n%s", tail())
	}
	t.Logf("installed: %s", strings.TrimSpace(func() string { o, _ := l.exec(context.Background(), "tmux -V", nil); return o }()))
	t.Logf("what the terminal showed:\n%s", tail())
}

func TestLiveKeptSessions(t *testing.T) {
	l := newLive(t)
	if !l.hasTmux() {
		t.Skip("tmux is not installed on the server: this test needs it (TestLiveInstallTmux installs it)")
	}
	n1 := sshx.KeepPrefix + "live1" + strconv.Itoa(os.Getpid())
	n2 := sshx.KeepPrefix + "live2" + strconv.Itoa(os.Getpid())
	defer l.kill(n1)
	defer l.kill(n2)

	// the assistant's commands in the tmux terminal
	sh1, m1 := l.tab(n1)
	if s := l.run(m1, "cd /tmp && export SMX=42"); s.Status != termexec.Done || s.ExitCode != 0 {
		out, _ := l.exec(context.Background(), "tmux capture-pane -p -t '="+n1+":'; echo ---; ls -la /tmp/sm-tap-"+n1+"-* 2>&1; for f in /tmp/sm-tap-"+n1+"-*; do od -c \"$f\" | head -20; done; tmux display -p -t '="+n1+":' '#{pane_pipe} #{pane_current_command}'", nil)
		t.Fatalf("%+v\n%s", s, out)
	}
	if s := l.run(m1, "echo $SMX; pwd; false"); s.Status != termexec.Done || s.ExitCode != 1 || s.Output != "42\n/tmp\n" {
		t.Fatalf("%+v", s)
	}
	if s := l.run(m1, "seq 1 5000"); s.Status != termexec.Done || !strings.HasSuffix(s.Output, "4999\n5000\n") {
		t.Fatalf("long output: %+v", s.Status)
	}

	// a command that outlives a dropped connection: read on after the reconnect
	r, err := m1.Start(termexec.Request{Command: "sleep 3; echo after-drop", OS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	m1.SetConnected(false)
	sh1.Close()
	l.pool.Drop(l.tg.ID)
	time.Sleep(time.Second)
	if s := r.Peek(); s.Status != termexec.Running {
		t.Fatalf("the drop ended the command: %+v", s)
	}
	sh1b, _ := l.tab(n1) // the tab reconnects: attached to the same session
	m1.SetConnected(true)
	if s := r.Wait(context.Background(), 20*time.Second); s.Status != termexec.Done || s.Output != "after-drop\n" {
		t.Fatalf("after the drop: %+v", s)
	}
	m1.Close()

	// the tab is closed (the session stays) and a second one is opened and closed
	sh1b.Close()
	sh2, m2 := l.tab(n2)
	if s := l.run(m2, "cd / && true"); s.Status != termexec.Done {
		t.Fatalf("%+v", s)
	}
	m2.Close()
	sh2.Close()
	time.Sleep(500 * time.Millisecond)
	left := l.detached()
	names := map[string]sshx.KeptSession{}
	for _, s := range left {
		names[s.Name] = s
	}
	if names[n1].Path != "/tmp" || names[n2].Path != "/" || names[n1].Command == "" {
		t.Fatalf("left: %+v", left)
	}

	// the list ends one; the other is taken over with what ran in it
	l.kill(n2)
	for _, s := range l.detached() {
		if s.Name == n2 {
			t.Fatal("the ended session is still listed")
		}
	}
	sh3, m3 := l.tab(n1)
	defer sh3.Close()
	if s := l.run(m3, "echo $SMX; pwd"); s.Status != termexec.Done || s.Output != "42\n/tmp\n" {
		out, _ := l.exec(context.Background(), "tmux display -p -t '="+n1+":' 'pipe=#{pane_pipe}'; ls -la /tmp/sm-tap-"+n1+"-* 2>&1; ps -ef | grep -E 'tail -c|dd bs' | grep -v grep", nil)
		t.Fatalf("taken over: %+v\n%s", s, out)
	}
	for _, s := range l.detached() {
		if s.Name == n1 {
			t.Fatal("a session a tab is attached to is listed as left")
		}
	}
	m3.Close()
}

// What tmux asks a terminal on starting (device attributes, terminal version, colours) is not left in the text.
func TestLiveBufStripsTerminalQueries(t *testing.T) {
	var b liveBuf
	_, _ = b.Write([]byte("a\x1b[>c\x1b[>q\x1bP>|x\x1b\\\x1b]10;?\x1b\\\x1b]11;?\x07\x1b[?1049h\x1b[0;1mb\r\nc\x1b(B"))
	if got := b.text(); got != "ab\nc" {
		t.Fatalf("got %q", got)
	}
}
