package termui

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Session is the Go side of one web terminal: it joins an SSH connection to the page running xterm.js. Nothing here
// touches a window, so it is tested on desktops; android.go gives it the page (Page) and Bind's the Bridge.
//
// Protocol (see spec/design/phone-terminal.md):
//
//	Go to page:  Eval("__t.w('<base64 of the bytes>')")        output of the shell (chunks up to maxChunk)
//	             Eval("__t.font(<json family>,<size>)"), "__t.theme(<json>)", "__t.paste(<json text>)"
//	page to Go:  TermBridge.Ready(id, cols, rows)               the page is up (output waits until then)
//	             TermBridge.Input(id, data)                     what was typed, in order (the page sends one at a time)
//	             TermBridge.Resize(id, cols, rows)              the grid changed (fit, rotation, keyboard)
//	             TermBridge.Title(id, title) / Selection(id, text) / Link(id, url)
type Session struct {
	ID string

	conn  io.ReadWriteCloser
	page  Page
	latch *Latch
	sb    *Scrollback

	onTitle  func(string)
	onExit   func(int)
	openLink func(string) bool

	mu        sync.Mutex
	ready     bool
	out       []byte
	closed    bool
	selection string
	wake      chan struct{}
	done      chan struct{}
	size      *sizeGate
}

// Page is the script runner of the terminal's page.
type Page interface {
	Eval(js string) error
}

const (
	maxChunk   = 48 << 10
	maxPending = 2 << 20
	resizeWait = 90 * time.Millisecond
)

// SessionOptions are the callbacks a Session reports to; each may be nil.
type SessionOptions struct {
	OnTitle  func(string)
	OnExit   func(int)
	OpenLink func(string) bool
	Latch    *Latch
}

// NewSession reads the connection and sends it to page once the page says Ready.
func NewSession(conn io.ReadWriteCloser, page Page, o SessionOptions) *Session {
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	s := &Session{
		ID: hex.EncodeToString(id), conn: conn, page: page, latch: o.Latch, sb: NewScrollback(0),
		onTitle: o.OnTitle, onExit: o.OnExit, openLink: o.OpenLink,
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	s.size = newSizeGate(resizeWait, func(c, r int) {
		if rs, ok := conn.(interface{ Resize(cols, rows int) error }); ok {
			_ = rs.Resize(c, r)
		}
	})
	register(s)
	go s.readLoop()
	go s.writeLoop()
	return s
}

// SetLatch gives the session the key row's sticky modifiers, which a letter typed in the page then uses.
func (s *Session) SetLatch(l *Latch) {
	s.mu.Lock()
	s.latch = l
	s.mu.Unlock()
}

func (s *Session) getLatch() *Latch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latch
}

func (s *Session) readLoop() {
	buf := make([]byte, 16<<10)
	for {
		n, err := s.conn.Read(buf)
		if n > 0 {
			s.sb.Feed(buf[:n])
			s.mu.Lock()
			for len(s.out) > maxPending && !s.closed { // the page is behind: the shell waits, as on a slow terminal
				s.mu.Unlock()
				time.Sleep(5 * time.Millisecond)
				s.mu.Lock()
			}
			s.out = append(s.out, buf[:n]...)
			s.mu.Unlock()
			s.kick()
		}
		if err != nil {
			s.finish()
			return
		}
	}
}

func (s *Session) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Session) writeLoop() {
	for {
		select {
		case <-s.wake:
		case <-s.done:
			return
		}
		for {
			s.mu.Lock()
			if !s.ready || len(s.out) == 0 || s.closed {
				s.mu.Unlock()
				break
			}
			n := min(len(s.out), maxChunk)
			chunk := append([]byte(nil), s.out[:n]...)
			s.out = s.out[n:]
			s.mu.Unlock()
			_ = s.page.Eval("__t.w('" + base64.StdEncoding.EncodeToString(chunk) + "')")
		}
	}
}

// finish is the end of the shell's output: the exit callback runs once, after what was read reached the page.
func (s *Session) finish() {
	for i := 0; i < 200; i++ { // let the page take the last output (at most a second)
		s.mu.Lock()
		empty := len(s.out) == 0 || !s.ready || s.closed
		s.mu.Unlock()
		if empty {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.mu.Lock()
	was := s.closed
	s.mu.Unlock()
	if !was && s.onExit != nil {
		s.onExit(0)
	}
}

// Ready is the page being up; cols and rows are its first grid.
func (s *Session) Ready(cols, rows int) {
	s.mu.Lock()
	s.ready = true
	s.mu.Unlock()
	s.Resize(cols, rows)
	s.kick()
}

// Input is what was typed in the page.
func (s *Session) Input(data string) {
	if data == "" {
		return
	}
	_, _ = s.conn.Write(s.getLatch().Typed(data))
}

// Resize tells the shell the page's new grid, once the size has settled and only when it changed.
func (s *Session) Resize(cols, rows int) {
	if cols > 0 && rows > 0 {
		s.size.Set(cols, rows)
	}
}

func (s *Session) title(t string) {
	if s.onTitle != nil {
		s.onTitle(t)
	}
}

func (s *Session) setSelection(t string) {
	s.mu.Lock()
	s.selection = t
	s.mu.Unlock()
}

// Selection is the text selected in the page (as it last told).
func (s *Session) Selection() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selection
}

func (s *Session) link(u string) {
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return // the page is ours, but what it prints is the server's: only web links are opened
	}
	if s.openLink != nil {
		s.openLink(u)
	}
}

// Send types bytes into the shell (the assistant's terminal_type, the key row).
func (s *Session) Send(b []byte) {
	if len(b) > 0 {
		_, _ = s.conn.Write(b)
	}
}

// Key sends the key called name with the latched modifiers.
func (s *Session) Key(name string) {
	if l := s.getLatch(); l != nil {
		s.Send(l.Key(name))
		return
	}
	s.Send(KeyBytes(name, Mods{}))
}

// Paste hands text to the page, which sends it the way a paste goes (bracketed when the program asked for it).
func (s *Session) Paste(text string) {
	j, _ := json.Marshal(text)
	_ = s.page.Eval("__t.paste(" + string(j) + ")")
}

// Grid is the columns and rows of the page's grid (0, 0 until the page has said).
func (s *Session) Grid() (cols, rows int) { return s.size.Size() }

// SetFont changes the page's font.
func (s *Session) SetFont(family string, size float32) {
	j, _ := json.Marshal(CSSFamily(family))
	_ = s.page.Eval("__t.font(" + string(j) + "," + strconv.FormatFloat(float64(size), 'f', -1, 32) + ")")
}

// Text is the scrollback as plain text.
func (s *Session) Text() string { return s.sb.Text() }

// Close ends the session and its connection.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	close(s.done)
	s.size.Stop()
	unregister(s.ID)
	return s.conn.Close()
}

// ---- the sizes the page reports -------------------------------------------------------------------------------

// sizeGate passes the latest size on after it has not changed for wait, and not at all when it equals the last one
// passed: dragging a keyboard open makes dozens of fits, the pty needs one.
type sizeGate struct {
	mu      sync.Mutex
	wait    time.Duration
	fn      func(c, r int)
	timer   *time.Timer
	c, r    int // wanted
	lc, lr  int // last passed
	stopped bool
}

func newSizeGate(wait time.Duration, fn func(c, r int)) *sizeGate {
	return &sizeGate{wait: wait, fn: fn}
}

// Size is the latest size the page reported, settled or not.
func (g *sizeGate) Size() (c, r int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.c, g.r
}

func (g *sizeGate) Set(c, r int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.c, g.r = c, r
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(g.wait, g.fire)
}

func (g *sizeGate) fire() {
	g.mu.Lock()
	if g.stopped || (g.c == g.lc && g.r == g.lr) {
		g.mu.Unlock()
		return
	}
	g.lc, g.lr = g.c, g.r
	c, r := g.c, g.r
	g.mu.Unlock()
	g.fn(c, r)
}

func (g *sizeGate) Stop() {
	g.mu.Lock()
	g.stopped = true
	if g.timer != nil {
		g.timer.Stop()
	}
	g.mu.Unlock()
}

// ---- the bound service ------------------------------------------------------------------------------------------

var (
	regMu    sync.Mutex
	sessions = map[string]*Session{}
)

func register(s *Session)  { regMu.Lock(); sessions[s.ID] = s; regMu.Unlock() }
func unregister(id string) { regMu.Lock(); delete(sessions, id); regMu.Unlock() }
func lookup(id string) *Session {
	regMu.Lock()
	defer regMu.Unlock()
	return sessions[id]
}

// TermBridge is what the terminal page calls (bound by android.go). An unknown id (a session already closed) is
// ignored.
type TermBridge struct{}

func (TermBridge) Ready(id string, cols, rows int) {
	if s := lookup(id); s != nil {
		s.Ready(cols, rows)
	}
}

func (TermBridge) Input(id, data string) {
	if s := lookup(id); s != nil {
		s.Input(data)
	}
}

func (TermBridge) Resize(id string, cols, rows int) {
	if s := lookup(id); s != nil {
		s.Resize(cols, rows)
	}
}

func (TermBridge) Title(id, title string) {
	if s := lookup(id); s != nil {
		s.title(title)
	}
}

func (TermBridge) Selection(id, text string) {
	if s := lookup(id); s != nil {
		s.setSelection(text)
	}
}

func (TermBridge) Link(id, url string) {
	if s := lookup(id); s != nil {
		s.link(url)
	}
}
