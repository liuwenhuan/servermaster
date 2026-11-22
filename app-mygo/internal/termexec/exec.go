// Package termexec runs a command in an interactive terminal that a person is looking at and tells, reliably, when it
// has ended, with what exit code and what output. It does not know the terminal widget or SSH: the host feeds it the
// bytes the terminal received (FeedOutput) and the bytes written to it (FeedInput), and gives it a Pane to type into.
//
// The end is found by marker lines the shell itself prints (wrap.go); the design is in spec/design/terminal-exec.md.
package termexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Pane is the terminal as the executor sees it.
type Pane interface {
	// Write types bytes into the terminal as if the user typed them.
	Write(p []byte) error
	// Screen returns the last n lines of what the terminal shows (screen and scrollback), as text.
	Screen(n int) (string, error)
}

// Timing holds the waits of the executor; tests shorten them.
type Timing struct {
	StartTimeout   time.Duration // no begin marker after this long: the terminal is not at a shell prompt
	InterruptGrace time.Duration // after Ctrl+C, how long an end marker may still come
	Quiet          time.Duration // after Ctrl+C and the grace, how long without output counts as ended
}

// DefaultTiming is what the application uses.
var DefaultTiming = Timing{StartTimeout: 5 * time.Second, InterruptGrace: 1500 * time.Millisecond, Quiet: 400 * time.Millisecond}

// Status of a run.
type Status string

const (
	Running     Status = "running"
	Done        Status = "done" // the end marker came: ExitCode is valid
	Interrupted Status = "interrupted"
	Closed      Status = "closed" // the terminal closed or disconnected
)

// Busy reasons (BusyError.Reason).
const (
	BusyRunning    = "running"      // an assistant command is still running
	BusyFullscreen = "fullscreen"   // vim, less, top, tmux …
	BusyUserInput  = "user_input"   // the user has typed something on the prompt line
	BusyNotPrompt  = "not_prompt"   // the last line of the screen does not look like a shell prompt
	BusyClosed     = "closed"       // the terminal is gone
	BusyNoRun      = "nothing_runs" // Interrupt: no assistant command is running
)

// BusyError says why a command was not sent; nothing was written to the terminal.
type BusyError struct {
	Reason string
	Detail string
}

func (e *BusyError) Error() string {
	s := "terminal_busy: " + e.Reason
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

// Request is one command to run.
type Request struct {
	Command string
	Shell   Shell // Auto detects
	OS      string
	Force   bool // send although the screen does not look like a prompt
}

// Options of NewManager.
type Options struct {
	Timing Timing
	// OnChange is called (without locks held) when a run starts, gets its begin marker, ends, or the terminal's state
	// that the interface shows changes.
	OnChange func()
	// Limit is the largest output returned in one piece (head and tail are kept); 0 means 12 KiB.
	Limit int
	// Tmux is set when the terminal runs inside a tmux session kept on the server across dropped connections: its
	// commands are followed through the session (tmux.go), not through what the terminal receives.
	Tmux Tmux
}

const (
	defaultLimit = 12 << 10
	headKeep     = 64 << 10
	tailKeep     = 256 << 10
)

// Manager runs commands in one terminal, one at a time.
type Manager struct {
	pane Pane
	tm   Timing
	cb   func()
	lim  int

	tmux  Tmux
	retry time.Duration // tmuxRetry

	mu        sync.Mutex
	inTmux    bool          // the terminal runs in tmux (the last Tmux.State said so; assumed until then)
	tmuxAlt   bool          // a full-screen program is on in the tmux pane (the last Tmux.State)
	untapped  chan struct{} // closed once the tap of the last run is removed
	active    *Run
	closed    bool
	down      bool // the connection dropped and the terminal is reconnecting (SetConnected)
	alt       bool
	altTail   []byte
	userDirty bool
	own       []byte
	lastShell Shell
	seq       int
	last      *Run
}

// NewManager makes the executor of one terminal.
func NewManager(p Pane, o Options) *Manager {
	if o.Timing == (Timing{}) {
		o.Timing = DefaultTiming
	}
	if o.Limit <= 0 {
		o.Limit = defaultLimit
	}
	return &Manager{pane: p, tm: o.Timing, cb: o.OnChange, lim: o.Limit, tmux: o.Tmux, retry: tmuxRetry, inTmux: o.Tmux != nil}
}

// State is what the interface shows about a terminal.
type State struct {
	Closed     bool
	Fullscreen bool
	UserTyping bool
	Active     *Run // the command of the assistant that runs now
}

// State returns the current state.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return State{Closed: m.closed, Fullscreen: m.fullscreen(), UserTyping: m.userDirty, Active: m.active}
}

// fullscreen says whether a full-screen program is on (m.mu held). In tmux the terminal is always on the alternate
// screen (tmux draws there), so the pane's own state counts.
func (m *Manager) fullscreen() bool {
	if m.tapped() {
		return m.tmuxAlt
	}
	return m.alt
}

// Active is the run in progress, nil when none.
func (m *Manager) Active() *Run { m.mu.Lock(); defer m.mu.Unlock(); return m.active }

// Last is the latest run, finished or not.
func (m *Manager) Last() *Run { m.mu.Lock(); defer m.mu.Unlock(); return m.last }

// StartTimeout is how long a command may go without its begin marker before it counts as not started.
func (m *Manager) StartTimeout() time.Duration { return m.tm.StartTimeout }

// Screen reads the last n lines of the terminal.
func (m *Manager) Screen(n int) (string, error) { return m.pane.Screen(n) }

func (m *Manager) changed() {
	if m.cb != nil {
		m.cb()
	}
}

// FeedOutput gives the manager what the terminal received from the shell.
func (m *Manager) FeedOutput(p []byte) {
	if len(p) == 0 {
		return
	}
	m.mu.Lock()
	m.trackAlt(p)
	var ch bool
	if r := m.active; r != nil && !r.viaTap {
		ch = r.feed(p)
	}
	m.mu.Unlock()
	if ch {
		m.changed()
	}
}

var altOn = [][]byte{[]byte("\x1b[?1049h"), []byte("\x1b[?1047h"), []byte("\x1b[?47h")}
var altOff = [][]byte{[]byte("\x1b[?1049l"), []byte("\x1b[?1047l"), []byte("\x1b[?47l")}

// trackAlt follows the alternate screen full-screen programs switch to; the tail of the last piece is kept so a
// sequence cut between two pieces is found.
func (m *Manager) trackAlt(p []byte) {
	data := append(m.altTail, p...)
	lastOn, lastOff := -1, -1
	for _, s := range altOn {
		lastOn = max(lastOn, bytes.LastIndex(data, s))
	}
	for _, s := range altOff {
		lastOff = max(lastOff, bytes.LastIndex(data, s))
	}
	switch {
	case lastOn > lastOff:
		m.alt = true
	case lastOff > lastOn:
		m.alt = false
	}
	keep := min(len(data), 8)
	m.altTail = append([]byte(nil), data[len(data)-keep:]...)
}

// FeedInput gives the manager what was written to the terminal (what the user typed and what Write sent). The bytes
// the manager wrote itself are recognised and do not count as the user's.
func (m *Manager) FeedInput(p []byte) {
	if len(p) == 0 {
		return
	}
	m.mu.Lock()
	// our own bytes first
	if n := commonPrefix(m.own, p); n > 0 && n == min(len(m.own), len(p)) {
		m.own = m.own[n:]
		p = p[n:]
	}
	var ch bool
	if len(p) > 0 {
		was := m.userDirty
		m.scanUser(p)
		ch = was != m.userDirty
	}
	m.mu.Unlock()
	if ch {
		m.changed()
	}
}

func commonPrefix(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// scanUser follows the line the user is typing: printable text makes it dirty, Enter, Ctrl+C and Ctrl+U clean it.
func (m *Manager) scanUser(p []byte) {
	for i := 0; i < len(p); i++ {
		b := p[i]
		switch {
		case b == 0x1b:
			if i+1 < len(p) && (p[i+1] == '[' || p[i+1] == 'O') {
				j := i + 2
				for j < len(p) && (p[j] < 0x40 || p[j] > 0x7e) {
					j++
				}
				i = j
			} else {
				i++ // Alt+key
			}
		case b == '\r' || b == '\n' || b == 0x15:
			m.userDirty = false
		case b == 0x03:
			m.userDirty = false
			if r := m.active; r != nil {
				r.intrAt = time.Now()
			}
		case b == '\b' || b == 0x7f:
		case b >= 0x20 || b == '\t':
			m.userDirty = true
		}
	}
}

// Close says the terminal is gone: a running command ends as Closed.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	r := m.active
	var ch bool
	if r != nil {
		r.finish(Closed)
		ch = true
	}
	m.mu.Unlock()
	if ch {
		m.changed()
	}
}

// SetConnected says whether the connection under the terminal is up. When it drops, a running command ends as Closed
// (its output stops where the connection did) and none is sent until it is back; the alternate screen of a program
// that ran in the old shell is forgotten. A command in a tmux session goes on there and is followed on once the
// connection is back.
func (m *Manager) SetConnected(up bool) {
	m.mu.Lock()
	m.down = !up
	if !up {
		m.alt, m.altTail, m.userDirty = false, nil, false
		if r := m.active; r != nil && !r.viaTap {
			r.finish(Closed)
		}
	}
	m.mu.Unlock()
	m.changed()
}

// Start checks that the terminal can take a command, types the wrapped line and returns the run to wait on.
func (m *Manager) Start(req Request) (*Run, error) {
	shell := req.Shell
	prompt, err := m.prompt()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if be := m.busy(req, prompt); be != nil {
		m.mu.Unlock()
		return nil, be
	}
	if shell == "" || shell == Auto {
		shell = m.lastShell
		if shell == "" {
			shell = DetectShell(req.OS, prompt)
		}
	}
	m.mu.Unlock()
	cmd, err := Prepare(shell, req.Command)
	if err != nil {
		return nil, err
	}
	nonce := NewNonce()
	line, err := Wrap(shell, nonce, cmd)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	viaTap := m.tapped()
	m.mu.Unlock()
	if viaTap {
		if err := m.tap(nonce); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	if m.active != nil || m.closed { // lost a race with another call
		m.mu.Unlock()
		if viaTap {
			go m.untap(nonce)
		}
		return nil, &BusyError{BusyRunning, "another command was started at the same time"}
	}
	m.seq++
	r := &Run{m: m, ID: fmt.Sprintf("r%d", m.seq), Command: req.Command, Shell: shell, nonce: nonce, started: time.Now(),
		beg: []byte(beginMark(nonce)), end: []byte(endPrefix(nonce)), done: make(chan struct{}), status: Running, viaTap: viaTap}
	r.lastOut = r.started
	m.active, m.last = r, r
	data := []byte(line + "\r")
	m.own = append(m.own[:0], data...)
	if viaTap {
		untapped := make(chan struct{})
		m.untapped = untapped
		go m.follow(r, untapped) // it removes the tap however the run ends, a failed write included
	}
	m.mu.Unlock()
	if err := m.pane.Write(data); err != nil {
		m.mu.Lock()
		r.finish(Closed)
		m.mu.Unlock()
		m.changed()
		return nil, &BusyError{BusyClosed, err.Error()}
	}
	go r.monitor()
	m.changed()
	return r, nil
}

// prompt is the last non-empty line of the screen. Right after a command ended the shell has printed the end marker
// but perhaps not yet the next prompt (a quick second call, a slow link): the screen then still ends with the marker
// line, so for a moment after an end the prompt is waited for instead of being refused as "not a prompt".
// In tmux the pane is read through the session, which also tells whether a full-screen program is on.
func (m *Manager) prompt() (string, error) {
	poll := 25 * time.Millisecond
	if m.tmux != nil {
		poll = 150 * time.Millisecond // each look is a round trip
	}
	p, err := m.screenLine()
	if err != nil || PromptLike(p) || p == "" {
		return p, err
	}
	m.mu.Lock()
	recent := m.last != nil && !m.last.ended.IsZero() && time.Since(m.last.ended) < promptSettle*5
	m.mu.Unlock()
	if !recent {
		return p, nil
	}
	for until := time.Now().Add(promptSettle); time.Now().Before(until); {
		time.Sleep(poll)
		if p, err = m.screenLine(); err != nil || PromptLike(p) {
			return p, err
		}
	}
	return p, nil
}

// screenLine is the last non-empty line the terminal shows.
func (m *Manager) screenLine() (string, error) {
	if m.tmux != nil {
		st, err := m.tmuxState()
		if err != nil {
			return "", &BusyError{BusyClosed, "the terminal's tmux session cannot be read: " + err.Error()}
		}
		if st.Starting {
			return "", &BusyError{BusyNotPrompt, "the terminal's tmux session has not started yet (or it has ended): try again in a moment"}
		}
		if st.InTmux {
			return lastLine(st.Screen), nil
		}
	}
	if s, err := m.pane.Screen(4); err == nil {
		return lastLine(s), nil
	}
	return "", nil
}

// promptSettle is how long a prompt is waited for after the end of a run.
const promptSettle = 700 * time.Millisecond

// busy says why a command cannot be sent now (m.mu held); nil when it can.
func (m *Manager) busy(req Request, prompt string) *BusyError {
	switch {
	case m.closed:
		return &BusyError{BusyClosed, "the terminal is closed or disconnected"}
	case m.active != nil:
		return &BusyError{BusyRunning, "the previous command (" + m.active.ID + ") has not ended: use terminal.wait or terminal.interrupt"}
	case m.down:
		return &BusyError{BusyClosed, "the terminal's connection dropped and it is reconnecting; try again once it is connected"}
	case m.fullscreen():
		return &BusyError{BusyFullscreen, "a full-screen program (editor, pager, top, tmux) is open in the terminal; ask the user to leave it"}
	case m.userDirty:
		return &BusyError{BusyUserInput, "the user has typed something at the prompt that was not sent; ask them to press Enter or clear the line"}
	case !req.Force && prompt != "" && !PromptLike(prompt):
		return &BusyError{BusyNotPrompt, fmt.Sprintf("the last line of the terminal does not look like a shell prompt (%q): a program may be waiting for input; ask the user, or call again with force=true if it really is a shell", clip(prompt, 80))}
	}
	return nil
}

// Check says whether Start would take the command now, without sending anything: a BusyError, or ErrBadCommand
// for a command that cannot be sent. It lets a caller refuse before it asks the user to approve.
func (m *Manager) Check(req Request) error {
	prompt, err := m.prompt()
	if err != nil {
		return err
	}
	m.mu.Lock()
	be := m.busy(req, prompt)
	shell := req.Shell
	if shell == "" || shell == Auto {
		if shell = m.lastShell; shell == "" {
			shell = DetectShell(req.OS, prompt)
		}
	}
	m.mu.Unlock()
	if be != nil {
		return be
	}
	_, err = Prepare(shell, req.Command)
	return err
}

// Interrupt presses Ctrl+C for the command the assistant started. It does not touch anything else in the terminal.
func (m *Manager) Interrupt() (*Run, error) {
	m.mu.Lock()
	r := m.active
	if r == nil {
		m.mu.Unlock()
		return nil, &BusyError{BusyNoRun, "no command started by the assistant is running"}
	}
	if m.down { // Ctrl+C would not arrive, and a command in tmux would be counted as stopped while it goes on
		m.mu.Unlock()
		return r, &BusyError{BusyClosed, "the terminal's connection dropped and it is reconnecting; the command goes on in tmux: try again once it is connected"}
	}
	r.intrAt = time.Now()
	m.own = append(m.own, 0x03)
	m.mu.Unlock()
	if err := m.pane.Write([]byte{0x03}); err != nil {
		return r, err
	}
	return r, nil
}

// Type writes text for the assistant (an answer to a prompt of the running command): it is not the user's input.
func (m *Manager) Type(text string) error {
	m.mu.Lock()
	m.own = append(m.own, text...)
	m.mu.Unlock()
	return m.pane.Write([]byte(text))
}

// PromptLike says whether a screen line looks like a shell prompt: it ends in $ # % > ❯ » ➜ (and spaces).
func PromptLike(line string) bool {
	l := strings.TrimRight(line, " \t ")
	if l == "" {
		return false
	}
	switch r := []rune(l)[len([]rune(l))-1]; r {
	case '$', '#', '%', '>', '❯', '»', '➜', '→', '›', '∴':
		return true
	}
	return false
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n \t"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimRight(lines[i], " \t\r"); t != "" {
			return t
		}
	}
	return ""
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Run is one command the assistant started.
type Run struct {
	m       *Manager
	ID      string
	Command string
	Shell   Shell
	nonce   string
	viaTap  bool // the output comes from the tmux session's tap, not from what the terminal receives
	beg     []byte
	end     []byte
	started time.Time
	done    chan struct{}

	// guarded by m.mu
	begun    bool
	hold     []byte // bytes that may be the start of a marker
	pre      []byte // what came before the begin marker (the tail), for a run that never started
	out      bounded
	status   Status
	code     int
	hasCode  bool
	ended    time.Time
	lastOut  time.Time
	intrAt   time.Time
	reported int64 // absolute offset of what has been returned
}

// bounded keeps the first headKeep and the last tailKeep bytes of a stream and counts the rest.
type bounded struct {
	head, tail []byte
	total      int64
}

func (b *bounded) add(p []byte) {
	b.total += int64(len(p))
	if room := headKeep - len(b.head); room > 0 && len(b.tail) == 0 {
		n := min(room, len(p))
		b.head = append(b.head, p[:n]...)
		p = p[n:]
	}
	if len(p) == 0 {
		return
	}
	b.tail = append(b.tail, p...)
	if len(b.tail) > 2*tailKeep {
		b.tail = append([]byte(nil), b.tail[len(b.tail)-tailKeep:]...)
	}
}

// since returns the retained bytes from the absolute offset on, and how many bytes from there were not retained.
func (b *bounded) since(off int64) (data []byte, omitted int64) {
	tailStart := b.total - int64(len(b.tail))
	if off < int64(len(b.head)) {
		data = append(data, b.head[off:]...)
		off = int64(len(b.head))
	}
	if off < tailStart {
		omitted = tailStart - off
		off = tailStart
	}
	if len(b.tail) > 0 {
		data = append(data, b.tail[off-tailStart:]...)
	}
	return data, omitted
}

// feed processes a piece of terminal output (m.mu held) and reports whether something the interface shows changed.
func (r *Run) feed(p []byte) bool {
	if r.status != Running {
		return false
	}
	r.lastOut = time.Now()
	changed := false
	data := append(r.hold, p...)
	r.hold = nil
	if !r.begun {
		i := bytes.Index(data, r.beg)
		if i < 0 {
			keep := partialSuffix(data, r.beg)
			r.pre = appendTail(r.pre, data[:len(data)-len(keep)], 2048)
			r.hold = keep
			return false
		}
		j := i + len(r.beg)
		nl := bytes.IndexByte(data[j:], '\n')
		if nl < 0 {
			r.pre = appendTail(r.pre, data[:i], 2048)
			r.hold = append([]byte(nil), data[i:]...)
			return false
		}
		r.begun, changed = true, true
		r.m.lastShell = r.Shell
		data = data[j+nl+1:]
	}
	for len(data) > 0 {
		i := bytes.Index(data, r.end)
		if i < 0 {
			keep := partialSuffix(data, r.end)
			r.out.add(data[:len(data)-len(keep)])
			r.hold = keep
			return changed
		}
		// the end marker: digits (maybe a minus), then __
		rest := data[i+len(r.end):]
		k := 0
		if k < len(rest) && rest[k] == '-' {
			k++
		}
		for k < len(rest) && rest[k] >= '0' && rest[k] <= '9' {
			k++
		}
		if len(rest) < k+2 {
			if complete(rest, k) {
				// not a marker of ours (garbage after the prefix): it is output
				r.out.add(data[:i+len(r.end)])
				data = rest
				continue
			}
			r.out.add(data[:i])
			r.hold = append([]byte(nil), data[i:]...)
			return changed
		}
		if k == 0 || (k == 1 && rest[0] == '-') || rest[k] != '_' || rest[k+1] != '_' {
			r.out.add(data[:i+len(r.end)])
			data = rest
			continue
		}
		code, _ := strconv.Atoi(string(rest[:k]))
		r.out.add(data[:i])
		r.code, r.hasCode = code, true
		r.finish(Done)
		return true
	}
	return changed
}

// complete says whether rest (shorter than k+2) already cannot become a valid marker end.
func complete(rest []byte, k int) bool {
	if k < len(rest) {
		return rest[k] != '_'
	}
	return false
}

func appendTail(dst, add []byte, n int) []byte {
	dst = append(dst, add...)
	if len(dst) > n {
		dst = append([]byte(nil), dst[len(dst)-n:]...)
	}
	return dst
}

// partialSuffix returns the longest end of data that is the beginning of pat (it may become a marker with the next
// piece); nil when there is none.
func partialSuffix(data, pat []byte) []byte {
	for k := min(len(pat)-1, len(data)); k > 0; k-- {
		if bytes.HasSuffix(data, pat[:k]) {
			return append([]byte(nil), data[len(data)-k:]...)
		}
	}
	return nil
}

// finish ends the run (m.mu held).
func (r *Run) finish(st Status) {
	if r.status != Running {
		return
	}
	r.status = st
	r.ended = time.Now()
	if !r.begun {
		r.m.lastShell = "" // the shell did not take it: do not trust the guess next time
	}
	if r.m.active == r {
		r.m.active = nil
	}
	r.m.own = nil
	close(r.done)
}

// monitor watches the timers that no output triggers: the begin marker that does not come, the interrupt that leaves
// no end marker.
func (r *Run) monitor() {
	tk := time.NewTicker(25 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-tk.C:
		}
		now := time.Now()
		r.m.mu.Lock()
		var ch bool
		if r.status == Running && !r.intrAt.IsZero() && now.Sub(r.intrAt) >= r.m.tm.InterruptGrace && now.Sub(r.lastOut) >= r.m.tm.Quiet {
			r.finish(Interrupted)
			ch = true
		}
		r.m.mu.Unlock()
		if ch {
			r.m.changed()
			return
		}
	}
}

// Snapshot is what a caller gets back.
type Snapshot struct {
	ID        string
	Command   string
	Status    Status
	Started   bool // the begin marker came: the shell took the command
	ExitCode  int
	HasExit   bool
	Signal    string // the signal the exit code stands for
	Output    string // new output since the previous Take
	Omitted   int64  // bytes of output that are not shown (too much)
	Truncated bool
	Elapsed   time.Duration
	Hint      string // for a run that did not start: what the terminal showed
}

// Wait waits until the run ends, d passes or ctx ends, and returns what is new (Take).
func (r *Run) Wait(ctx context.Context, d time.Duration) Snapshot {
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-r.done:
		case <-t.C:
		case <-ctx.Done():
		}
	}
	return r.Take()
}

// Done is closed when the run ended.
func (r *Run) Done() <-chan struct{} { return r.done }

// Take returns the output since the previous Take (or the start) and the status.
func (r *Run) Take() Snapshot { return r.snapshot(true) }

// Peek is Take without moving the position (for the interface).
func (r *Run) Peek() Snapshot { return r.snapshot(false) }

func (r *Run) snapshot(advance bool) Snapshot {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	s := Snapshot{ID: r.ID, Command: r.Command, Status: r.status, Started: r.begun, ExitCode: r.code, HasExit: r.hasCode}
	end := time.Now()
	if r.status != Running {
		end = r.ended
	}
	s.Elapsed = end.Sub(r.started)
	if r.hasCode {
		s.Signal = SignalName(r.code)
	}
	raw, omitted := r.out.since(r.reported)
	final := r.status != Running
	if r.status == Done {
		// the line break the wrapper printed in front of the end marker is not the command's
		raw = bytes.TrimSuffix(bytes.TrimSuffix(raw, []byte("\n")), []byte("\r"))
	}
	// A cut-off escape sequence or character at the end of a running command's output waits for the next piece.
	text, rest := Clean(raw, final)
	s.Omitted = omitted
	out, cut := Limit(text, r.m.lim)
	s.Output = out
	if cut > 0 || omitted > 0 {
		s.Truncated = true
		s.Omitted += int64(cut)
	}
	if !r.begun {
		s.Hint = Hint(r.pre)
	}
	if advance {
		if final {
			r.reported = r.out.total
		} else {
			r.reported = r.out.total - int64(len(rest))
		}
	}
	return s
}

// Hint is the last lines the terminal showed before a begin marker that did not come, cleaned.
func Hint(pre []byte) string {
	t, _ := Clean(pre, true)
	return LastLines(t, 6)
}

// Elapsed is the time since the run began.
func (r *Run) Elapsed() time.Duration {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	if r.status != Running {
		return r.ended.Sub(r.started)
	}
	return time.Since(r.started)
}

// ErrTimeout is not used by Wait (a wait that times out returns a Running snapshot); callers may use it.
var ErrTimeout = errors.New("still running")

// Tail is the last n lines of the output so far, cleaned (for the interface; it does not move the position).
func (r *Run) Tail(n int) string {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	raw, _ := r.out.since(max(0, r.out.total-64<<10))
	text, _ := Clean(raw, true)
	return LastLines(text, n)
}
