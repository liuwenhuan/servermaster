package termexec

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

var fastTiming = Timing{StartTimeout: 200 * time.Millisecond, InterruptGrace: 120 * time.Millisecond, Quiet: 60 * time.Millisecond}

// fakePane is a terminal the test drives: what is typed is recorded (and handed to onWrite), the screen is a string.
type fakePane struct {
	mu      sync.Mutex
	writes  [][]byte
	screen  string
	onWrite func(p []byte)
	err     error
}

func (f *fakePane) Write(p []byte) error {
	f.mu.Lock()
	if f.err != nil {
		f.mu.Unlock()
		return f.err
	}
	f.writes = append(f.writes, append([]byte(nil), p...))
	h := f.onWrite
	f.mu.Unlock()
	if h != nil {
		h(p)
	}
	return nil
}

func (f *fakePane) Screen(n int) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return LastLines(f.screen, n), nil
}

func (f *fakePane) setScreen(s string) { f.mu.Lock(); f.screen = s; f.mu.Unlock() }
func (f *fakePane) lastWrite() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.writes) == 0 {
		return ""
	}
	return string(f.writes[len(f.writes)-1])
}

// newMgr makes a manager over a fake pane whose writes are fed back as input (as the tee of the real terminal does).
func newMgr(t *testing.T) (*Manager, *fakePane) {
	t.Helper()
	p := &fakePane{screen: "user@host:~$ "}
	var m *Manager
	m = NewManager(p, Options{Timing: fastTiming})
	p.onWrite = func(b []byte) { m.FeedInput(b) }
	return m, p
}

var nonceInLine = regexp.MustCompile(`BEG_([0-9a-f]{16})`)

func nonceOf(t *testing.T, line string) string {
	t.Helper()
	m := nonceInLine.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("no nonce in %q", line)
	}
	return m[1]
}

// reply feeds what the shell prints for a typed wrapped line: the echo of the line, the begin marker, the output, the
// end marker and the next prompt.
func reply(m *Manager, line, output string, code string) {
	n := nonceOf2(line)
	m.FeedOutput([]byte(strings.TrimSuffix(line, "\r") + "\r\n"))
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\n"))
	if output != "" {
		m.FeedOutput([]byte(output))
	}
	m.FeedOutput([]byte("\r\n__VPSM_END_" + n + "_" + code + "__\r\nuser@host:~$ "))
}

func nonceOf2(line string) string {
	m := nonceInLine.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return m[1]
}

func TestNonceFormatAndUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		n := NewNonce()
		if !nonceRx.MatchString(n) || len(n) != 16 {
			t.Fatalf("bad nonce %q", n)
		}
		if seen[n] {
			t.Fatalf("nonce repeated: %q", n)
		}
		seen[n] = true
	}
}

func TestEchoIsNotTheEnd(t *testing.T) {
	m, p := newMgr(t)
	r, err := m.Start(Request{Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	line := p.lastWrite()
	// the terminal echoes the typed line, even wrapped at 40 columns with escape sequences in it
	echo := strings.TrimSuffix(line, "\r")
	var wrapped strings.Builder
	for i := 0; i < len(echo); i += 40 {
		wrapped.WriteString(echo[i:min(i+40, len(echo))])
		wrapped.WriteString("\x1b[0m\r\n")
	}
	m.FeedOutput([]byte(wrapped.String()))
	s := r.Wait(context.Background(), 60*time.Millisecond)
	if s.Status != Running || s.Started || s.HasExit {
		t.Fatalf("the echo ended the command: %+v", s)
	}
	n := nonceOf(t, line)
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\nhi\r\n\r\n__VPSM_END_" + n + "_0__\r\nuser@host:~$ "))
	s = r.Wait(context.Background(), time.Second)
	if s.Status != Done || s.ExitCode != 0 || s.Output != "hi\n" || !s.Started {
		t.Fatalf("got %+v", s)
	}
}

func TestMarkerSplitAtEveryByte(t *testing.T) {
	line := mustWrap(t, Posix, "0123456789abcdef", "echo x")
	stream := "echo x\r\n__VPSM_BEG_0123456789abcdef\r\nsome output\r\n\r\n__VPSM_END_0123456789abcdef_17__\r\nuser@host:~$ "
	for cut := 1; cut < len(stream); cut++ {
		m, p := newMgr(t)
		r, err := m.Start(Request{Command: "echo x"})
		if err != nil {
			t.Fatal(err)
		}
		_ = p
		_ = line
		// replace the random nonce in the stream by the real one
		n := nonceOf(t, p.lastWrite())
		st := strings.ReplaceAll(stream, "0123456789abcdef", n)
		m.FeedOutput([]byte(st[:cut]))
		m.FeedOutput([]byte(st[cut:]))
		s := r.Wait(context.Background(), time.Second)
		if s.Status != Done || s.ExitCode != 17 || s.Output != "some output\n" {
			t.Fatalf("cut at %d: %+v", cut, s)
		}
	}
	// and byte by byte
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "echo x"})
	n := nonceOf(t, p.lastWrite())
	for _, b := range []byte(strings.ReplaceAll(stream, "0123456789abcdef", n)) {
		m.FeedOutput([]byte{b})
	}
	if s := r.Wait(context.Background(), time.Second); s.Status != Done || s.ExitCode != 17 || s.Output != "some output\n" {
		t.Fatalf("byte by byte: %+v", s)
	}
}

func mustWrap(t *testing.T, sh Shell, nonce, cmd string) string {
	t.Helper()
	c, err := Prepare(sh, cmd)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Wrap(sh, nonce, c)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		code string
		want int
		sig  string
	}{{"0", 0, ""}, {"1", 1, ""}, {"127", 127, ""}, {"137", 137, "SIGKILL"}, {"143", 143, "SIGTERM"}, {"130", 130, "SIGINT"}, {"-1", -1, ""}} {
		m, p := newMgr(t)
		r, _ := m.Start(Request{Command: "x"})
		reply(m, p.lastWrite(), "out", tc.code)
		s := r.Wait(context.Background(), time.Second)
		if s.Status != Done || s.ExitCode != tc.want || s.Signal != tc.sig || s.Output != "out" {
			t.Errorf("code %s: %+v", tc.code, s)
		}
	}
}

func TestOutputThatLooksLikeMarkers(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "cat notes"})
	n := nonceOf(t, p.lastWrite())
	other := "ffffffffffffffff"
	fake := "__VPSM_END_" + other + "_0__\r\n__VPSM_END_" + "\r\n__VPSM_END_" + n + "_x__\r\n__VPSM_BEG_" + other + "\r\n__VPSM_END_" + n + "_\r\n"
	reply(m, p.lastWrite(), fake+"tail", "5")
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Done || s.ExitCode != 5 {
		t.Fatalf("%+v", s)
	}
	for _, want := range []string{"__VPSM_END_" + other + "_0__", "__VPSM_BEG_" + other, "__VPSM_END_" + n + "_x__", "tail"} {
		if !strings.Contains(s.Output, want) {
			t.Errorf("output lost %q: %q", want, s.Output)
		}
	}
}

func TestTimeoutThenMore(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "make"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\nline 1\r\nline 2\r\n"))
	s := r.Wait(context.Background(), 50*time.Millisecond)
	if s.Status != Running || s.Output != "line 1\nline 2\n" {
		t.Fatalf("first: %+v", s)
	}
	if m.Active() != r {
		t.Fatal("the run is not active")
	}
	m.FeedOutput([]byte("line 3\r\n"))
	s = r.Wait(context.Background(), 50*time.Millisecond)
	if s.Status != Running || s.Output != "line 3\n" {
		t.Fatalf("increment: %+v", s)
	}
	m.FeedOutput([]byte("last\r\n\r\n__VPSM_END_" + n + "_0__\r\n"))
	s = r.Wait(context.Background(), time.Second)
	if s.Status != Done || s.Output != "last\n" || s.ExitCode != 0 {
		t.Fatalf("end: %+v", s)
	}
	if m.Active() != nil {
		t.Fatal("still active after the end")
	}
}

func TestWaitHonoursContext(t *testing.T) {
	m, _ := newMgr(t)
	r, _ := m.Start(Request{Command: "sleep 100"})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(30 * time.Millisecond); cancel() }()
	t0 := time.Now()
	s := r.Wait(ctx, time.Minute)
	if time.Since(t0) > 2*time.Second || s.Status != Running {
		t.Fatalf("%v %+v", time.Since(t0), s)
	}
	if m.Active() != r {
		t.Fatal("cancelling the wait must not end the run")
	}
}

func TestBusyReasons(t *testing.T) {
	reason := func(err error) string {
		var b *BusyError
		if errors.As(err, &b) {
			return b.Reason
		}
		return "?"
	}
	t.Run("running", func(t *testing.T) {
		m, p := newMgr(t)
		if _, err := m.Start(Request{Command: "a"}); err != nil {
			t.Fatal(err)
		}
		before := len(p.writes)
		_, err := m.Start(Request{Command: "b"})
		if reason(err) != BusyRunning {
			t.Fatalf("%v", err)
		}
		if len(p.writes) != before {
			t.Fatal("something was typed for the refused command")
		}
	})
	t.Run("fullscreen", func(t *testing.T) {
		m, p := newMgr(t)
		m.FeedOutput([]byte("\x1b[?10"))
		m.FeedOutput([]byte("49h\x1b[Hvim"))
		_, err := m.Start(Request{Command: "ls"})
		if reason(err) != BusyFullscreen || len(p.writes) != 0 {
			t.Fatalf("%v", err)
		}
		m.FeedOutput([]byte("\x1b[?1049l"))
		if _, err := m.Start(Request{Command: "ls"}); err != nil {
			t.Fatalf("after leaving the editor: %v", err)
		}
	})
	t.Run("user input", func(t *testing.T) {
		m, p := newMgr(t)
		m.FeedInput([]byte("git sta"))
		_, err := m.Start(Request{Command: "ls", Force: true})
		if reason(err) != BusyUserInput || len(p.writes) != 0 {
			t.Fatalf("%v", err)
		}
		m.FeedInput([]byte("\x1b[D\x7f\r")) // arrows and backspace do not matter; Enter clears the line
		if _, err := m.Start(Request{Command: "ls"}); err != nil {
			t.Fatalf("after Enter: %v", err)
		}
	})
	t.Run("not prompt", func(t *testing.T) {
		m, p := newMgr(t)
		p.setScreen("Python 3.12\n>>> print(1)\n1\nContinue? [y/N]")
		_, err := m.Start(Request{Command: "ls"})
		if reason(err) != BusyNotPrompt || len(p.writes) != 0 {
			t.Fatalf("%v", err)
		}
		if _, err := m.Start(Request{Command: "ls", Force: true}); err != nil {
			t.Fatalf("force: %v", err)
		}
	})
	t.Run("closed", func(t *testing.T) {
		m, _ := newMgr(t)
		m.Close()
		_, err := m.Start(Request{Command: "ls"})
		if reason(err) != BusyClosed {
			t.Fatalf("%v", err)
		}
	})
	t.Run("write fails", func(t *testing.T) {
		m, p := newMgr(t)
		p.err = errors.New("broken pipe")
		_, err := m.Start(Request{Command: "ls"})
		if reason(err) != BusyClosed || m.Active() != nil {
			t.Fatalf("%v %v", err, m.Active())
		}
	})
}

func TestOwnWritesAreNotUserInput(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "read x"})
	if m.State().UserTyping {
		t.Fatal("our own line counts as the user typing")
	}
	// the assistant answers a prompt of the running command; the tee sees it in two pieces
	m.mu.Lock()
	m.own = append(m.own, "yes"...)
	m.mu.Unlock()
	m.FeedInput([]byte("ye"))
	m.FeedInput([]byte("s"))
	if m.State().UserTyping {
		t.Fatal("typed answer counts as the user typing")
	}
	// the user types something themselves
	m.FeedInput([]byte("q"))
	if !m.State().UserTyping {
		t.Fatal("the user's typing was not noticed")
	}
	_ = p
	_ = r
}

func TestUserInterrupt(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "sleep 100"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\npartial\r\n"))
	m.FeedInput([]byte{0x03}) // the user presses Ctrl+C
	m.FeedOutput([]byte("^C\r\nuser@host:~$ "))
	s := r.Wait(context.Background(), 2*time.Second)
	if s.Status != Interrupted || !strings.HasPrefix(s.Output, "partial\n") {
		t.Fatalf("%+v", s)
	}
	if m.Active() != nil {
		t.Fatal("still active")
	}
}

func TestInterruptThatStillEnds(t *testing.T) {
	// a program that handles SIGINT and exits: the shell goes on and prints the end marker
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "ping x"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\n"))
	if _, err := m.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if p.lastWrite() != "\x03" {
		t.Fatalf("wrote %q", p.lastWrite())
	}
	m.FeedOutput([]byte("^C\r\n--- stats ---\r\n\r\n__VPSM_END_" + n + "_130__\r\n"))
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Done || s.ExitCode != 130 || s.Signal != "SIGINT" || !strings.Contains(s.Output, "--- stats ---") {
		t.Fatalf("%+v", s)
	}
}

func TestInterruptWithNothingRunning(t *testing.T) {
	m, p := newMgr(t)
	_, err := m.Interrupt()
	var b *BusyError
	if !errors.As(err, &b) || b.Reason != BusyNoRun || len(p.writes) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestNotStartedKeepsWaiting(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "ls"})
	m.FeedOutput([]byte(">>> " + strings.TrimSuffix(p.lastWrite(), "\r") + "\r\nNameError: name 'printf' is not defined\r\n>>> "))
	time.Sleep(fastTiming.StartTimeout + 50*time.Millisecond)
	s := r.Take()
	if s.Status != Running || s.Started {
		t.Fatalf("%+v", s)
	}
	if !strings.Contains(s.Hint, "NameError") {
		t.Fatalf("no hint of what the terminal showed: %q", s.Hint)
	}
	if _, err := m.Start(Request{Command: "ls"}); err == nil {
		t.Fatal("a second command was accepted while the first has not been resolved")
	}
}

func TestTerminalClosedMidRun(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "long"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\ngot this far\r\n"))
	m.Close()
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Closed || s.Output != "got this far\n" || s.HasExit {
		t.Fatalf("%+v", s)
	}
}

func TestHugeOutputIsBounded(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "yes"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\n"))
	chunk := []byte(strings.Repeat("yyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyy\r\n", 1000))
	for i := 0; i < 100; i++ { // 6.6 MB
		m.FeedOutput(chunk)
	}
	m.FeedOutput([]byte("THE-END\r\n\r\n__VPSM_END_" + n + "_0__\r\n"))
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Done || !s.Truncated || s.Omitted < 5<<20 {
		t.Fatalf("%v %v %d", s.Status, s.Truncated, s.Omitted)
	}
	if len(s.Output) > defaultLimit+100 || !strings.HasSuffix(s.Output, "THE-END\n") || !strings.Contains(s.Output, "bytes omitted") {
		t.Fatalf("len %d, tail %q", len(s.Output), s.Output[max(0, len(s.Output)-30):])
	}
	m.mu.Lock()
	kept := len(r.out.head) + len(r.out.tail)
	m.mu.Unlock()
	if kept > headKeep+2*tailKeep {
		t.Fatalf("kept %d bytes in memory", kept)
	}
}

func TestOutputIsCleaned(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "build"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\n\x1b[32mgreen\x1b[0m text\r\nprogress 10%\rprogress 50%\rprogress 100%\r\n\x1b]0;title\x07tab\there\r\nbyte \xe4\xb8"))
	m.FeedOutput([]byte("\xad done\r\nno newline at end\r\n__VPSM_END_" + n + "_0__\r\n"))
	s := r.Wait(context.Background(), time.Second)
	want := "green text\nprogress 100%\ntab\there\nbyte 中 done\nno newline at end"
	_ = want
	if s.Status != Done {
		t.Fatalf("%+v", s)
	}
	// "no newline at end\r\n" + marker without the leading break: the marker is not preceded by an extra newline here
	if !strings.HasPrefix(s.Output, "green text\nprogress 100%\ntab\there\n") || !strings.Contains(s.Output, "中 done") {
		t.Fatalf("%q", s.Output)
	}
	if strings.ContainsAny(s.Output, "\x1b\r\a") {
		t.Fatalf("control characters left: %q", s.Output)
	}
}

func TestOutputWithoutTrailingNewline(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "printf abc"})
	reply(m, p.lastWrite(), "abc", "0")
	if s := r.Wait(context.Background(), time.Second); s.Output != "abc" {
		t.Fatalf("%q", s.Output)
	}
	r2, _ := m.Start(Request{Command: "echo abc"})
	reply(m, p.lastWrite(), "abc\r\n", "0")
	if s := r2.Wait(context.Background(), time.Second); s.Output != "abc\n" {
		t.Fatalf("%q", s.Output)
	}
	r3, _ := m.Start(Request{Command: "true"})
	reply(m, p.lastWrite(), "", "0")
	if s := r3.Wait(context.Background(), time.Second); s.Output != "" || s.Status != Done {
		t.Fatalf("%+v", s)
	}
}

func TestPromptRedrawAfterEndIsIgnored(t *testing.T) {
	m, p := newMgr(t)
	r, _ := m.Start(Request{Command: "ls"})
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\na b\r\n\r\n__VPSM_END_" + n + "_0__\r\n\x1b[?2004h\x1b]0;user@host\x07user@host:~$ \x1b[K"))
	s := r.Wait(context.Background(), time.Second)
	if s.Status != Done || s.Output != "a b\n" {
		t.Fatalf("%+v", s)
	}
	// a late piece after the end goes nowhere
	m.FeedOutput([]byte("more"))
}

func TestPromptLike(t *testing.T) {
	for _, l := range []string{"user@host:~$ ", "root@h:/# ", "PS C:\\Users\\a>", "C:\\>", "~ ❯", "host% "} {
		if !PromptLike(l) {
			t.Errorf("%q is a prompt", l)
		}
	}
	for _, l := range []string{"", ">>> print(1)", "Continue? [y/N]", "Password:", "loading..."} {
		if PromptLike(l) {
			t.Errorf("%q is not a prompt", l)
		}
	}
}

func TestStateChangesAreReported(t *testing.T) {
	var mu sync.Mutex
	n := 0
	p := &fakePane{screen: "$ "}
	m := NewManager(p, Options{Timing: fastTiming, OnChange: func() { mu.Lock(); n++; mu.Unlock() }})
	p.onWrite = func(b []byte) { m.FeedInput(b) }
	r, _ := m.Start(Request{Command: "x"})
	reply(m, p.lastWrite(), "o", "0")
	r.Wait(context.Background(), time.Second)
	mu.Lock()
	defer mu.Unlock()
	if n < 2 {
		t.Fatalf("only %d change notifications", n)
	}
}

func TestSecondCommandAfterTheFirst(t *testing.T) {
	m, p := newMgr(t)
	for i := 0; i < 3; i++ {
		r, err := m.Start(Request{Command: "echo " + string(rune('a'+i))})
		if err != nil {
			t.Fatal(err)
		}
		reply(m, p.lastWrite(), string(rune('a'+i)), "0")
		if s := r.Wait(context.Background(), time.Second); s.Output != string(rune('a'+i)) {
			t.Fatalf("%d: %+v", i, s)
		}
	}
	// the nonces differ
	seen := map[string]bool{}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.writes {
		n := nonceOf2(string(w))
		if seen[n] {
			t.Fatalf("nonce %s used twice", n)
		}
		seen[n] = true
	}
}

// Found on a real host: a second command sent right after the end marker found the screen ending with the marker line
// (the prompt was still on its way) and was refused as not_prompt.
func TestStartRightAfterAnEndWaitsForThePrompt(t *testing.T) {
	m, p := newMgr(t)
	r, err := m.Start(Request{Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	n := nonceOf(t, p.lastWrite())
	m.FeedOutput([]byte("__VPSM_BEG_" + n + "\r\nhi\r\n\r\n__VPSM_END_" + n + "_0__\r\n"))
	p.setScreen("hi\n__VPSM_END_" + n + "_0__")
	if s := r.Wait(context.Background(), time.Second); s.Status != Done {
		t.Fatalf("%+v", s)
	}
	go func() { time.Sleep(150 * time.Millisecond); p.setScreen("hi\nuser@host:~$ ") }()
	if _, err := m.Start(Request{Command: "echo again"}); err != nil {
		t.Fatalf("a command right after an end was refused: %v", err)
	}
	// long after an end a screen that is not a prompt is still refused at once
	m2, p2 := newMgr(t)
	p2.setScreen("name? ")
	st := time.Now()
	_, err = m2.Start(Request{Command: "echo x"})
	var be *BusyError
	if !errors.As(err, &be) || be.Reason != BusyNotPrompt || time.Since(st) > 300*time.Millisecond {
		t.Fatalf("not_prompt: %v after %v", err, time.Since(st))
	}
}
