package termui

import (
	"encoding/base64"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestKeyBytes(t *testing.T) {
	cases := []struct {
		name string
		m    Mods
		want string
	}{
		{"esc", Mods{}, "\x1b"},
		{"tab", Mods{}, "\t"},
		{"up", Mods{}, "\x1b[A"},
		{"down", Mods{}, "\x1b[B"},
		{"right", Mods{}, "\x1b[C"},
		{"left", Mods{}, "\x1b[D"},
		{"home", Mods{}, "\x1b[H"},
		{"end", Mods{}, "\x1b[F"},
		{"pgup", Mods{}, "\x1b[5~"},
		{"pgdn", Mods{}, "\x1b[6~"},
		{"c", Mods{Ctrl: true}, "\x03"},
		{"C", Mods{Ctrl: true}, "\x03"},
		{"d", Mods{Ctrl: true}, "\x04"},
		{"z", Mods{Ctrl: true}, "\x1a"},
		{"\\", Mods{Ctrl: true}, "\x1c"},
		{"x", Mods{Alt: true}, "\x1bx"},
		{"esc", Mods{Alt: true}, "\x1b\x1b"},
		{"up", Mods{Ctrl: true}, "\x1b[1;5A"},
		{"left", Mods{Alt: true}, "\x1b[1;3D"},
		{"pgdn", Mods{Ctrl: true, Alt: true}, "\x1b[6;7~"},
		{"|", Mods{}, "|"},
		{"~", Mods{Ctrl: true}, "~"},
		{"中", Mods{}, "中"},
	}
	for _, c := range cases {
		if got := string(KeyBytes(c.name, c.m)); got != c.want {
			t.Errorf("KeyBytes(%q,%+v) = %q, want %q", c.name, c.m, got, c.want)
		}
	}
}

func TestLatch(t *testing.T) {
	var l Latch
	l.Toggle("ctrl")
	if !l.State().Ctrl {
		t.Fatal("ctrl not latched")
	}
	if got := string(l.Typed("c")); got != "\x03" {
		t.Fatalf("typed c under ctrl = %q", got)
	}
	if l.State().Ctrl {
		t.Fatal("ctrl stayed latched after a key")
	}
	l.Toggle("ctrl")
	l.Toggle("ctrl")
	if l.State().Ctrl {
		t.Fatal("second tap must release")
	}
	l.Toggle("alt")
	if got := string(l.Typed("ls")); got != "ls" || !l.State().Alt { // several characters (an IME) keep the latch
		t.Fatalf("multi-char input: %q latch %+v", got, l.State())
	}
	if got := string(l.Key("tab")); got != "\x1b\t" || l.State().Alt {
		t.Fatalf("alt+tab = %q", got)
	}
	var nilLatch *Latch
	if string(nilLatch.Typed("a")) != "a" {
		t.Fatal("nil latch")
	}
}

func TestScrollback(t *testing.T) {
	s := NewScrollback(0)
	s.Feed([]byte("\x1b[1;32mroot@h\x1b[0m:~# ls\r\nfile1  file2\r\n\x1b]0;title\x07root@h:~# "))
	if got, want := s.Text(), "root@h:~# ls\nfile1  file2\nroot@h:~#"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	s = NewScrollback(0)
	s.Feed([]byte("abc\rX"))
	s.Feed([]byte("\b\bY\x1b[K\r\n"))
	if got := s.Text(); got != "Y" && got != "Y\n" {
		t.Fatalf("overwrite: %q", got)
	}
	// readline redraw: the line is erased and written again
	s = NewScrollback(0)
	s.Feed([]byte("$ ls -l"))
	s.Feed([]byte("\x1b[2D\x1b[K"))
	if got := s.Text(); got != "$ ls" {
		t.Fatalf("erase: %q", got)
	}
	// a Chinese character cut between two reads, and wide cells
	s = NewScrollback(0)
	b := []byte("中文\r\n")
	s.Feed(b[:1])
	s.Feed(b[1:])
	if got := s.Text(); got != "中文\n" {
		t.Fatalf("utf8 split: %q", got)
	}
	// clear screen
	s.Feed([]byte("junk\x1b[2J\x1b[Hnew"))
	if got := s.Text(); got != "new" {
		t.Fatalf("clear: %q", got)
	}
	// the limit
	s = NewScrollback(3)
	s.Feed([]byte("1\n2\n3\n4\n5"))
	if got := s.Text(); got != "3\n4\n5" {
		t.Fatalf("limit: %q", got)
	}
}

type fakeConn struct {
	mu      sync.Mutex
	in      chan []byte
	written []byte
	resizes [][2]int
	closed  bool
}

func newFakeConn() *fakeConn { return &fakeConn{in: make(chan []byte, 64)} }
func (f *fakeConn) Read(p []byte) (int, error) {
	b, ok := <-f.in
	if !ok {
		return 0, io.EOF
	}
	return copy(p, b), nil
}
func (f *fakeConn) Write(p []byte) (int, error) {
	f.mu.Lock()
	f.written = append(f.written, p...)
	f.mu.Unlock()
	return len(p), nil
}
func (f *fakeConn) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.in)
	}
	return nil
}
func (f *fakeConn) Resize(c, r int) error {
	f.mu.Lock()
	f.resizes = append(f.resizes, [2]int{c, r})
	f.mu.Unlock()
	return nil
}
func (f *fakeConn) got() string { f.mu.Lock(); defer f.mu.Unlock(); return string(f.written) }

type fakePage struct {
	mu   sync.Mutex
	js   []string
	text []byte
}

func (p *fakePage) Eval(js string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.js = append(p.js, js)
	if strings.HasPrefix(js, "__t.w('") {
		b, _ := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(js, "__t.w('"), "')"))
		p.text = append(p.text, b...)
	}
	return nil
}
func (p *fakePage) output() string { p.mu.Lock(); defer p.mu.Unlock(); return string(p.text) }
func (p *fakePage) last() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.js) == 0 {
		return ""
	}
	return p.js[len(p.js)-1]
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestSessionBridge(t *testing.T) {
	conn, page := newFakeConn(), &fakePage{}
	var title string
	var exit = make(chan int, 1)
	var opened []string
	var mu sync.Mutex
	s := NewSession(conn, page, SessionOptions{
		OnTitle:  func(s string) { mu.Lock(); title = s; mu.Unlock() },
		OnExit:   func(c int) { exit <- c },
		OpenLink: func(u string) bool { mu.Lock(); opened = append(opened, u); mu.Unlock(); return true },
	})
	defer s.Close()
	br := TermBridge{}

	// output before the page is ready waits, then arrives whole and in order
	conn.in <- []byte("hello ")
	conn.in <- []byte("世界\r\n")
	waitFor(t, "scrollback", func() bool { return strings.Contains(s.Text(), "世界") })
	if page.output() != "" {
		t.Fatal("output reached a page that was not ready")
	}
	br.Ready(s.ID, 80, 24)
	waitFor(t, "output", func() bool { return page.output() == "hello 世界\r\n" })
	if got := s.Text(); got != "hello 世界\n" {
		t.Fatalf("Text = %q", got)
	}

	// input and the key row
	br.Input(s.ID, "ls\r")
	s.Send([]byte("x"))
	s.Key("up")
	if got := conn.got(); got != "ls\rx\x1b[A" {
		t.Fatalf("written %q", got)
	}
	var l Latch
	s.SetLatch(&l)
	l.Toggle("ctrl")
	br.Input(s.ID, "c")
	if got := conn.got(); !strings.HasSuffix(got, "\x03") {
		t.Fatalf("Ctrl then typed c wrote %q", got)
	}

	// resize is gated: a burst becomes one size, and an unchanged size is not sent again
	waitFor(t, "first size", func() bool { conn.mu.Lock(); defer conn.mu.Unlock(); return len(conn.resizes) >= 1 })
	for i := 0; i < 10; i++ {
		br.Resize(s.ID, 80, 10+i)
	}
	waitFor(t, "resize", func() bool { conn.mu.Lock(); defer conn.mu.Unlock(); return len(conn.resizes) >= 2 })
	conn.mu.Lock()
	r := append([][2]int(nil), conn.resizes...)
	conn.mu.Unlock()
	if len(r) != 2 || r[0] != [2]int{80, 24} || r[1] != [2]int{80, 19} {
		t.Fatalf("resizes = %v", r)
	}
	br.Resize(s.ID, 80, 19)
	time.Sleep(2 * resizeWait)
	conn.mu.Lock()
	n := len(conn.resizes)
	conn.mu.Unlock()
	if n != 2 {
		t.Fatalf("an unchanged size was sent again: %d", n)
	}

	// title, selection, links (web links only)
	br.Title(s.ID, "vim")
	br.Selection(s.ID, "picked")
	br.Link(s.ID, "https://example.com/a")
	br.Link(s.ID, "javascript:alert(1)")
	br.Link(s.ID, "file:///etc/passwd")
	mu.Lock()
	if title != "vim" || len(opened) != 1 || opened[0] != "https://example.com/a" {
		t.Fatalf("title %q links %v", title, opened)
	}
	mu.Unlock()
	if s.Selection() != "picked" {
		t.Fatal("selection")
	}

	// page-side helpers
	s.Paste("a\"b\n")
	if got := page.last(); got != `__t.paste("a\"b\n")` {
		t.Fatalf("paste js %q", got)
	}
	s.SetFont("JetBrains Mono, monospace", 15)
	if got := page.last(); !strings.HasPrefix(got, `__t.font("\"JetBrains Mono\", monospace,`) || !strings.HasSuffix(got, ",15)") {
		t.Fatalf("font js %q", got)
	}

	// the shell ends: OnExit once
	conn.in <- []byte("bye")
	close(conn.in)
	conn.mu.Lock()
	conn.closed = true
	conn.mu.Unlock()
	select {
	case <-exit:
	case <-time.After(3 * time.Second):
		t.Fatal("no exit")
	}
}

func TestBridgeUnknownID(t *testing.T) {
	br := TermBridge{}
	br.Input("nope", "x") // must not panic
	br.Resize("nope", 1, 1)
	br.Ready("nope", 1, 1)
}

func TestBuildPage(t *testing.T) {
	cfg := PageConfig{ID: "abc", Background: "#101010", Foreground: "#eee", Cursor: "#0af", FontFamily: "JetBrains Mono, monospace", FontSize: 14}
	cfg.Palette[2] = "#00ff00"
	h := BuildPage(cfg)
	for _, want := range []string{`id:"abc"`, "scrollback:10000", "user-scalable=no", `\"JetBrains Mono\"`, "Noto Sans CJK SC", `"green":"#00ff00"`, "size:14", "#101010", "FitAddon"} {
		if !strings.Contains(h, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(h, "{{") && strings.Contains(h[:200], "{{") {
		t.Error("unreplaced placeholder at the top")
	}
	if len(h) > 400<<10 {
		t.Errorf("page is %d bytes", len(h))
	}
}

// TestDumpPage writes the page for a browser (VPSM_PAGE_OUT=/path/page.html), with a stand-in for the bridge that logs
// the calls the page makes to window.__calls. Used to look at the page in a desktop browser.
func TestDumpPage(t *testing.T) {
	out := os.Getenv("VPSM_PAGE_OUT")
	if out == "" {
		t.Skip("VPSM_PAGE_OUT not set")
	}
	cfg := PageConfig{ID: "demo", Background: "#11111b", Foreground: "#cdd6f4", Cursor: "#89b4fa", FontFamily: "JetBrains Mono, monospace", FontSize: 12}
	cfg.Palette[2], cfg.Palette[4] = "#a6e3a1", "#89b4fa"
	h := BuildPage(cfg)
	stub := `<script>window.__calls=[];window.mygo={call:function(){window.__calls.push([].slice.call(arguments));return Promise.resolve();}};</script>`
	h = strings.Replace(h, "<body>", "<body>"+stub, 1)
	if err := os.WriteFile(out, []byte(h), 0o644); err != nil {
		t.Fatal(err)
	}
}
