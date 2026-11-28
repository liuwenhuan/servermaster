package gui

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// The clipboard in a terminal that runs in a tmux session, against a real sshd with tmux on it: SM_LIVE_SSHD=host:port
// with SM_LIVE_KEY (a private key file) or SM_LIVE_PASSWORD, and SM_LIVE_USER (default $USER). Skipped without.
// The terminal is wired as the app wires it, with the command the app runs (sshx.KeepCommand).

// recConn records what the server sent.
type recConn struct {
	*sshx.Shell
	mu  sync.Mutex
	got []byte
}

func (c *recConn) Read(p []byte) (int, error) {
	n, err := c.Shell.Read(p)
	c.mu.Lock()
	c.got = append(c.got, p[:n]...)
	c.mu.Unlock()
	return n, err
}

func (c *recConn) seen() string { c.mu.Lock(); defer c.mu.Unlock(); return string(c.got) }

type clipTrust struct{}

func (clipTrust) Known(string) string               { return "" }
func (clipTrust) Trust(string, string, string) bool { return true }

type clipRig struct {
	t    *testing.T
	a    *App
	term *terminal.Terminal
	rec  *recConn
	tt   *ui.Tester
	tab  *termTab
	pool *sshx.Pool
	tg   sshx.Target
	name string
}

func newClipRig(t *testing.T) *clipRig {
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
	r := &clipRig{t: t, a: fixture(t), pool: sshx.NewPool(clipTrust{}), name: sshx.KeepPrefix + "clip" + strconv.Itoa(os.Getpid())}
	r.tg = sshx.Target{ID: "clip", Host: host, Port: port, User: user}
	if password != "" {
		r.tg.Auth, r.tg.Password = sshx.AuthPassword, password
	} else {
		key, err := os.ReadFile(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		r.tg.Auth, r.tg.Key = sshx.AuthKey, key
	}
	t.Cleanup(r.pool.Close)
	t.Cleanup(func() { r.exec("tmux kill-session -t " + r.name) })
	cl, err := r.pool.Client(context.Background(), r.tg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.exec("command -v tmux"), "tmux") {
		t.Skip("tmux is not installed on the server")
	}
	cmd, _ := sshx.KeepCommand(r.name, sshx.KeepOptions{NoTmux: "no tmux"})
	sh, err := sshx.OpenShellCmd(cl, 100, 30, "xterm-256color", cmd)
	if err != nil {
		t.Fatal(err)
	}
	r.rec = &recConn{Shell: sh}
	r.a.maximized = func() bool { return true }
	tw := &TermWindow{app: r.a, docked: true}
	tab := &termTab{id: 1, serverID: "tokyo-web-01", title: "clip", keep: r.name, started: time.Now()}
	mgr := termexec.NewManager(tabPane{tab}, termexec.Options{})
	conn := &teeConn{rwc: r.rec, m: mgr}
	conn.rightClick = tw.rightClickMenu(tab) // as connect wires a tab in a tmux session
	tab.setRaw(conn.sendRaw)
	r.term, err = terminal.New(terminal.Options{Conn: conn, Font: termFont(), Theme: termTheme(&dark)})
	if err != nil {
		t.Skipf("terminal library not available: %v", err)
	}
	tab.setTerm(r.term)
	t.Cleanup(func() { r.term.Close() })
	old := clipRead // the system clipboard needs the window's thread, which a headless test has not: the tester's stands in
	clipRead = func() string { return r.tt.Clipboard() }
	t.Cleanup(func() { clipRead = old })
	tw.tabs, tw.active = []*termTab{tab}, 0
	r.a.terms = tw
	r.tab = tab
	r.tt = ui.NewTester(r.a.View, 1600, 800)
	settle(r.tt)
	r.until("the prompt", func() bool { return strings.Contains(r.pane(), "$") || strings.Contains(r.pane(), "#") })
	return r
}

func (r *clipRig) exec(cmd string) string {
	res, err := r.pool.Exec(context.Background(), r.tg, cmd, nil, nil)
	if err != nil {
		return "exec error: " + err.Error()
	}
	return string(res.Stdout)
}

// pane is what tmux shows in the session.
func (r *clipRig) pane() string { return r.exec("tmux capture-pane -p -t '=" + r.name + ":'") }

func (r *clipRig) until(what string, cond func() bool) {
	r.t.Helper()
	ch := updates[r.a]
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); {
		select {
		case fn := <-ch:
			fn()
		case <-time.After(80 * time.Millisecond):
		}
		r.tt.Frame()
		if cond() {
			return
		}
	}
	r.t.Fatalf("timed out waiting for %s; pane:\n%s", what, r.pane())
}

// grid is the terminal's element in the window (it has the label "Terminal").
func (r *clipRig) grid() ui.Rect {
	b, ok := r.tt.Find("Terminal")
	if !ok {
		r.t.Fatalf("the terminal is not on screen: %q", r.tt.Texts())
	}
	return b
}

// cell is the middle of a cell of the grid.
func (r *clipRig) cell(col, row int) (float32, float32) {
	cols, rows := r.term.Size()
	b := r.grid()
	return b.X + (float32(col)+0.5)*b.W/float32(cols), b.Y + (float32(row)+0.5)*b.H/float32(rows)
}

// say types a line at the shell and waits for its output; it returns the row of the output.
func (r *clipRig) say(word string) int {
	r.term.Send([]byte("echo " + word + "\r"))
	r.until("the output of echo "+word, func() bool { return strings.Count(r.pane(), word) >= 2 })
	for i, l := range strings.Split(r.pane(), "\n") {
		if l == word {
			return i
		}
	}
	r.t.Fatalf("no line %q in\n%s", word, r.pane())
	return -1
}

func (r *clipRig) drag(x0, y0, x1, y1 float32) {
	r.tt.Press(x0, y0)
	r.tt.Frame()
	r.tt.Move((x0+x1)/2, (y0+y1)/2)
	r.tt.Frame()
	r.tt.Move(x1, y1)
	r.tt.Frame()
	r.tt.Release(x1, y1)
}

// What a text selected with the mouse in tmux (which takes the mouse) does on its way to this computer's clipboard:
// the server's tmux and its settings, whether tmux sent the terminal an OSC 52 at all, and what the clipboard holds.
// It fails only when tmux did send the copy (OSC 52) and the clipboard did not get it; a tmux that sends nothing skips.
func TestTmuxCopyReachesTheLocalClipboard(t *testing.T) {
	r := newClipRig(t)
	row := r.say("HELLOCOPYTEXT")
	r.tt.SetClipboard("")
	x0, y := r.cell(0, row)
	x1, _ := r.cell(14, row) // past the last letter: the selection is all of the word, whatever the cell's middle
	r.drag(x0, y, x1, y)
	ok := false
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); time.Sleep(100 * time.Millisecond) {
		r.tt.Frame()
		if strings.TrimSpace(r.tt.Clipboard()) == "HELLOCOPYTEXT" {
			ok = true
			break
		}
	}
	seen := r.rec.seen()
	i := strings.Index(seen, "\x1b]52;")
	osc := "tmux sent NO OSC 52 to the terminal"
	if i >= 0 {
		osc = "tmux sent OSC 52: " + strings.NewReplacer("\x1b", "ESC", "\a", "BEL").Replace(seen[i:min(len(seen), i+50)])
	}
	t.Logf("server: %s | set-clipboard: %s | client: %s", strings.TrimSpace(r.exec("tmux -V")),
		strings.TrimSpace(strings.TrimPrefix(r.exec("tmux show-options -s set-clipboard"), "set-clipboard")),
		strings.TrimSpace(r.exec("tmux list-clients -F '#{client_termname} features=#{client_termfeatures}'")))
	t.Logf("tmux's own buffer: %q | local clipboard: %q | %s", strings.TrimSpace(r.exec("tmux show-buffer")), r.tt.Clipboard(), osc)
	switch {
	case ok:
	case i < 0:
		// Not ours: tmux never sent the terminal the copy. (tmux 3.6a built against ncurses 6.5 does not: it calls
		// tiparm, which refuses the string parameters of the Ms capability, and logs "could not expand Ms".)
		t.Skipf("the server's tmux sent no OSC 52, so there was nothing for ServerMaster to put on the clipboard")
	default:
		t.Fatalf("tmux sent OSC 52 and the selection still did not reach the local clipboard")
	}
}

// A secondary click in a terminal in a tmux session (which takes the mouse) opens ServerMaster's menu at the click
// with Paste (from this computer's clipboard) and the way on to tmux's own menu; tmux's menu does not open by itself.
func TestTmuxRightClickOpensTheMenu(t *testing.T) {
	r := newClipRig(t)
	r.tt.SetClipboard("FROM-THE-LOCAL-CLIPBOARD")
	x, y := r.cell(10, 5)
	r.tt.RightClickAt(x, y)
	r.until("the menu", func() bool { return len(r.tt.Menu()) > 0 })
	menu := r.tt.Menu()
	if len(menu) != 3 || menu[0] != "粘贴" || menu[1] != "-" || menu[2] != "tmux 菜单…" {
		t.Fatalf("the menu is %q", menu)
	}
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(r.rec.seen(), "Horizontal Split") {
		t.Fatalf("tmux's own menu opened too")
	}
	shot(t, r.tt, "term-tmux-menu")
	if err := r.tt.ChooseMenuItem("粘贴"); err != nil {
		t.Fatal(err)
	}
	r.until("the pasted text", func() bool { return strings.Contains(r.pane(), "FROM-THE-LOCAL-CLIPBOARD") })
	if r.tt.Menu() != nil {
		t.Fatalf("the menu stays open: %q", r.tt.Menu())
	}
	if strings.Contains(r.rec.seen(), "Horizontal Split") {
		t.Fatal("tmux's menu opened after Paste")
	}
}

// 粘贴 pastes several lines as one paste (none runs), and is disabled while the clipboard holds no text.
func TestTmuxRightClickMenuPasteEdges(t *testing.T) {
	r := newClipRig(t)
	x, y := r.cell(10, 5)
	r.tt.SetClipboard("")
	r.tt.RightClickAt(x, y)
	r.until("the menu", func() bool { return len(r.tt.Menu()) > 0 })
	if err := r.tt.ChooseMenuItem("粘贴"); err == nil {
		t.Fatal("Paste can be chosen with an empty clipboard")
	}
	r.tt.Key(0, ui.KeyEscape)
	r.until("the menu closed", func() bool { return r.tt.Menu() == nil })

	r.tt.SetClipboard("line one\nline two")
	r.tt.RightClickAt(x, y)
	r.until("the menu", func() bool { return len(r.tt.Menu()) > 0 })
	if err := r.tt.ChooseMenuItem("粘贴"); err != nil {
		t.Fatal(err)
	}
	r.until("both lines", func() bool { return strings.Contains(r.pane(), "line one") && strings.Contains(r.pane(), "line two") })
	if p := r.pane(); strings.Contains(p, "command not found") || strings.Contains(p, "找不到命令") {
		t.Fatalf("a pasted line ran:\n%s", p)
	}
}

// 「tmux 菜单…」 gives the click to tmux, whose own menu opens.
func TestTmuxRightClickMenuGoesOnToTmux(t *testing.T) {
	r := newClipRig(t)
	x, y := r.cell(10, 5)
	r.tt.SetClipboard("x")
	r.tt.RightClickAt(x, y)
	r.until("the menu", func() bool { return len(r.tt.Menu()) > 0 })
	time.Sleep(300 * time.Millisecond)
	before := len(r.rec.seen())
	if strings.Contains(r.rec.seen(), "Horizontal Split") {
		t.Fatal("tmux's menu opened before it was asked for")
	}
	if err := r.tt.ChooseMenuItem("tmux 菜单…"); err != nil {
		t.Fatal(err)
	}
	// tmux draws its menu over the client's screen, not in the pane: it is in what the server sent the terminal
	r.until("tmux's own menu", func() bool { return strings.Contains(r.rec.seen()[before:], "Horizontal Split") })
	if r.tt.Menu() != nil {
		t.Fatalf("our menu stays open: %q", r.tt.Menu())
	}
}

// The left click, typing and the keyboard paste still go to tmux and the shell, and open no menu.
func TestTmuxOtherInputIsUntouched(t *testing.T) {
	r := newClipRig(t)
	x, y := r.cell(10, 5)
	r.tt.ClickAt(x, y)
	time.Sleep(300 * time.Millisecond)
	r.tt.Frame()
	if r.tt.Menu() != nil {
		t.Fatalf("a left click opened a menu: %q", r.tt.Menu())
	}
	r.tt.SetClipboard("KEYPASTE")
	r.tt.Key(ui.Ctrl|ui.Shift, ui.KeyV)
	r.until("the keyboard paste", func() bool { return strings.Contains(r.pane(), "KEYPASTE") })
	r.term.Send([]byte("\x15"))
	r.say("TYPED-OK")
}
