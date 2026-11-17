package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// The terminal domain: run a command in a terminal the user has open (and can see), wait for it to end, press Ctrl+C,
// read the screen. The machinery is internal/termexec; the design is spec/design/terminal-exec.md.

// TerminalInfo describes one open terminal.
type TerminalInfo struct {
	ID       string // what the `terminal` parameter takes
	Server   string // alias
	ServerID string
	OS       string // "linux" | "windows"
}

// TerminalService is what the app gives for the terminals that are open (Env.Terminals). Nil when the app has no
// terminal window (tests, headless).
type TerminalService interface {
	Terminals() []TerminalInfo
	Terminal(id string) (*termexec.Manager, TerminalInfo, bool)
}

// TermRunEvent is what the interface hears about a command run in a terminal: one card per RunID.
type TermRunEvent struct {
	RunID    string
	Terminal string
	Server   string
	Command  string
	// State: "running", "done" (exit 0), "failed" (exit code not 0), "timeout" (the wait ended, the command goes on),
	// "interrupted", "closed" (the terminal went away), "not_started" (the shell did not take the command).
	State    string
	ExitCode int
	HasExit  bool
	Signal   string
	Preview  string // the last lines of the output, cleaned
	Elapsed  time.Duration
	// Interrupt presses Ctrl+C for this run (set while it runs).
	Interrupt func()
}

type termCtxKey struct{}
type termRunCtxKey struct{}

// WithTerminal binds the calls made with the returned context to one terminal (the assistant inside a terminal tab
// works in its own tab and no other).
func WithTerminal(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, termCtxKey{}, id)
}

func boundTerminal(ctx context.Context) string { s, _ := ctx.Value(termCtxKey{}).(string); return s }

// WithTermRun returns a context whose terminal actions report TermRunEvent to fn (called from several goroutines).
func WithTermRun(ctx context.Context, fn func(TermRunEvent)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, termRunCtxKey{}, fn)
}

func termRunFrom(ctx context.Context) func(TermRunEvent) {
	if fn, ok := ctx.Value(termRunCtxKey{}).(func(TermRunEvent)); ok {
		return fn
	}
	return func(TermRunEvent) {}
}

const (
	termDefaultTimeout = 60
	termMaxTimeout     = 1800
)

func init() { register(terminalActions) }

var terminalStub = Action{Domain: "terminal", Op: "run", Params: []Param{{Name: "server", Type: String}}}

func terminalActions() []Action {
	target := []Param{
		{Name: "terminal", Type: String, Desc: "Id of the terminal (from terminal.list). Optional inside a terminal's own assistant (it works in that terminal) and when only one terminal is open."},
		{Name: "server", Type: String, Desc: "Alias of the server whose terminal to use, instead of an id."},
	}
	timeoutParam := Param{Name: "timeout", Type: Int, Default: termDefaultTimeout, Desc: fmt.Sprintf("Seconds to wait for the command to end (default %d, at most %d). If it has not ended by then it keeps running: you get the output so far and can call terminal.wait or terminal.interrupt.", termDefaultTimeout, termMaxTimeout)}
	return []Action{
		{
			Domain: "terminal", Op: "list",
			Summary:  "List the terminals the user has open: id, server, and state (idle, assistant_running, user_typing, fullscreen, disconnected).",
			Risk:     risk.Low,
			Describe: func(Args) string { return i18n.Tr("查看打开的终端") },
			Run:      terminalList,
		},
		{
			Domain: "terminal", Op: "run",
			Summary: "Run ONE command line in a terminal the user has open and can watch, wait for it to end and return its exit code and output (cleaned, at most about 12 KB, head and tail kept). " +
				"Unlike ops.run_command this is the user's own interactive session: the working directory, shell variables and sudo state carry over between calls. " +
				"No line breaks (use ; or &&); for a script use ops.run_command or file.run. Risk is rated like ops.run_command. Passwords never go into the command (they would show on screen): ask the user. " +
				"If it is refused with terminal_busy, the user is using the terminal (typing, a full-screen program) or the last command has not ended: say so and wait for the user, do not force it. " +
				"If the timeout passes the command keeps running (status \"running\"): call terminal.wait to wait on, terminal.interrupt to press Ctrl+C.",
			Params: append([]Param{
				{Name: "command", Type: String, Required: true, Desc: "One command line in the shell of the terminal."},
				timeoutParam,
				{Name: "shell", Type: Enum, Enum: termexec.Shells, Default: "auto", Desc: "The shell language of the terminal. auto: posix (bash, zsh, sh, dash) on Linux, PowerShell or cmd on Windows by the prompt. Say fish for fish."},
				{Name: "force", Type: Bool, Desc: "Send even though the last line of the terminal does not look like a shell prompt. The user must approve: the text goes to whatever program is in front. Use only after the user said it is a shell."},
				{Name: "reason", Type: String, Desc: "Why it is run, shown to the user in the approval."},
			}, target...),
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				lvl := classifyCommand(a.Str("command"))
				if a.Bool("force") {
					lvl = max(lvl, risk.Medium)
				}
				return lvl
			},
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("将在你的终端里执行：%s"), oneLine(a.Str("command"), 200))
				if a.Bool("force") {
					s += i18n.Tr("（终端看起来不在命令提示符处，命令文字会被输入到当前前台程序）")
				}
				if r := strings.TrimSpace(a.Str("reason")); r != "" {
					s += i18n.Tr("（原因：") + oneLine(r, 100) + "）"
				}
				return s
			},
			Prepare: terminalPrepareRun,
			Run:     terminalRun,
		},
		{
			Domain: "terminal", Op: "wait",
			Summary: "Keep waiting for the command that terminal.run started and did not see end. Returns the output that came since the last answer (not the whole output again) and, when it ended, the exit code.",
			Params:  append([]Param{timeoutParam}, target...),
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("等待终端里的命令结束")
			},
			Prepare: terminalPrepareLow,
			Run:     terminalWait,
		},
		{
			Domain: "terminal", Op: "interrupt",
			Summary:  "Press Ctrl+C in the terminal to stop the command that terminal.run started (it works only while such a command is running; it never touches what the user started). Returns how it ended.",
			Params:   target,
			Risk:     risk.Medium,
			Describe: func(Args) string { return i18n.Tr("在你的终端里按 Ctrl+C，中断助手正在执行的命令") },
			Prepare:  terminalPrepareLow,
			Run:      terminalInterrupt,
		},
		{
			Domain: "terminal", Op: "read",
			Summary: "Read the last lines of what the terminal shows (screen and scrollback), as the user sees it. Use it to see what a program is asking; to run a command use terminal.run.",
			Params: append([]Param{
				{Name: "lines", Type: Int, Default: 60, Desc: "How many lines (1-400)."},
			}, target...),
			Risk:     risk.Low,
			Describe: func(Args) string { return i18n.Tr("读取终端屏幕上的内容") },
			Prepare:  terminalPrepareLow,
			Run:      terminalRead,
		},
	}
}

// ---- finding the terminal

func terminalErr(code string, format string, a ...any) error {
	return &Error{Code: code, Err: fmt.Errorf(format, a...)}
}

func pickTerminal(ctx context.Context, e *Env, a Args) (*termexec.Manager, TerminalInfo, error) {
	if e == nil || e.Terminals == nil {
		return nil, TerminalInfo{}, terminalErr("no_terminal", "the app has no terminal window to use; the user opens a terminal on the server in the app first")
	}
	svc := e.Terminals
	id := a.Str("terminal")
	if b := boundTerminal(ctx); b != "" {
		if id != "" && id != b {
			return nil, TerminalInfo{}, fail("bad_args", ErrBadArgs, "this assistant works in its own terminal (%s) only", b)
		}
		id = b
	}
	if id == "" {
		var cands []TerminalInfo
		for _, t := range svc.Terminals() {
			if s := a.Str("server"); s == "" || t.Server == s {
				cands = append(cands, t)
			}
		}
		switch len(cands) {
		case 0:
			if s := a.Str("server"); s != "" {
				return nil, TerminalInfo{}, terminalErr("no_terminal", "no terminal is open on %q; the user opens one in the app (click the server, then Terminal) and you can then call terminal.list", s)
			}
			return nil, TerminalInfo{}, terminalErr("no_terminal", "no terminal is open; the user opens a terminal on the server in the app first (the assistant cannot open one)")
		case 1:
			id = cands[0].ID
		default:
			var ids []string
			for _, c := range cands {
				ids = append(ids, c.ID+" ("+c.Server+")")
			}
			return nil, TerminalInfo{}, fail("bad_args", ErrBadArgs, "several terminals are open: give `terminal` one of %s", strings.Join(ids, ", "))
		}
	}
	m, info, ok := svc.Terminal(id)
	if !ok {
		return nil, TerminalInfo{}, terminalErr("no_terminal", "terminal %q is not open (call terminal.list)", id)
	}
	return m, info, nil
}

// terminalPrepareLow resolves the terminal before the approval and checks that the caller may use that server.
func terminalPrepareLow(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	_, info, err := pickTerminal(ctx, e, a)
	if err != nil {
		return nil, err
	}
	return terminalAllowed(ctx, info, risk.Low)
}

func terminalPrepareRun(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	m, info, err := pickTerminal(ctx, e, a)
	if err != nil {
		return nil, err
	}
	// refuse before the user is asked to approve something that cannot be sent
	if err := m.Check(termRequest(a, info)); err != nil {
		return nil, terminalMapErr(err)
	}
	return terminalAllowed(ctx, info, risk.Low)
}

// terminalAllowed applies the token's server limits to the server of the terminal, and puts the calls of outside
// callers (MCP, CLI) at least at Medium: they type on the user's screen.
func terminalAllowed(ctx context.Context, info TerminalInfo, lvl risk.Level) (*Prepared, error) {
	c := callFrom(ctx).caller
	if IsExternal(c.Source) {
		lvl = max(lvl, risk.Medium)
		if c.Allow != nil {
			if err := c.Allow(Request{Action: terminalStub, Args: Args{"server": info.Server}, Level: lvl, Source: c.Source, Token: c.Token}); err != nil {
				return nil, &Error{Code: "not_allowed", Err: fmt.Errorf("%w: %v", ErrNotAllowed, err)}
			}
		}
	}
	return &Prepared{Level: lvl}, nil
}

func termRequest(a Args, info TerminalInfo) termexec.Request {
	return termexec.Request{Command: a.Str("command"), Shell: termexec.Shell(a.Str("shell")), OS: info.OS, Force: a.Bool("force")}
}

func terminalMapErr(err error) error {
	var b *termexec.BusyError
	switch {
	case errors.As(err, &b):
		return terminalErr("terminal_busy", "%s", err.Error())
	case errors.Is(err, termexec.ErrBadCommand):
		return fail("bad_args", ErrBadArgs, "%v", err)
	}
	return err
}

func waitSeconds(a Args) time.Duration {
	n := a.Int("timeout")
	if n <= 0 {
		n = termDefaultTimeout
	}
	return time.Duration(min(n, termMaxTimeout)) * time.Second
}

// ---- the actions

func terminalList(ctx context.Context, e *Env, a Args) (Result, error) {
	if e == nil || e.Terminals == nil {
		return Result{Summary: i18n.Tr("没有打开的终端"), Data: map[string]any{"terminals": []any{}}}, nil
	}
	rows := []map[string]any{}
	for _, t := range e.Terminals.Terminals() {
		if b := boundTerminal(ctx); b != "" && t.ID != b {
			continue
		}
		state := "idle"
		if m, _, ok := e.Terminals.Terminal(t.ID); ok {
			st := m.State()
			switch {
			case st.Closed:
				state = "disconnected"
			case st.Active != nil:
				state = "assistant_running"
			case st.Fullscreen:
				state = "fullscreen"
			case st.UserTyping:
				state = "user_typing"
			}
		}
		rows = append(rows, map[string]any{"id": t.ID, "server": t.Server, "state": state})
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%d 个打开的终端"), len(rows)), Data: map[string]any{"terminals": rows}}, nil
}

func terminalRun(ctx context.Context, e *Env, a Args) (Result, error) {
	m, info, err := pickTerminal(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	run, err := m.Start(termRequest(a, info))
	if err != nil {
		return Result{}, terminalMapErr(err)
	}
	return terminalAwait(ctx, m, info, run, waitSeconds(a))
}

func terminalWait(ctx context.Context, e *Env, a Args) (Result, error) {
	m, info, err := pickTerminal(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	run := m.Last()
	if run == nil {
		return Result{}, terminalErr("nothing_runs", "no command has been run in this terminal by the assistant")
	}
	return terminalAwait(ctx, m, info, run, waitSeconds(a))
}

func terminalInterrupt(ctx context.Context, e *Env, a Args) (Result, error) {
	m, info, err := pickTerminal(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	run, err := m.Interrupt()
	if err != nil {
		return Result{}, terminalMapErr(err)
	}
	return terminalAwait(ctx, m, info, run, 4*time.Second)
}

func terminalRead(ctx context.Context, e *Env, a Args) (Result, error) {
	m, _, err := pickTerminal(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	n := a.Int("lines")
	if n <= 0 {
		n = 60
	}
	n = min(n, 400)
	text, err := m.Screen(n)
	if err != nil {
		return Result{}, terminalErr("exec_failed", "terminal: %v", err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("读取了终端最近 %d 行"), n), Data: map[string]any{"screen": text}}, nil
}

// terminalAwait waits for the run, keeping the interface's card up to date, and turns the outcome into a Result.
func terminalAwait(ctx context.Context, m *termexec.Manager, info TerminalInfo, run *termexec.Run, d time.Duration) (Result, error) {
	emit := termRunFrom(ctx)
	ev := func(state string, s termexec.Snapshot) TermRunEvent {
		e := TermRunEvent{RunID: run.ID, Terminal: info.ID, Server: info.Server, Command: run.Command, State: state,
			ExitCode: s.ExitCode, HasExit: s.HasExit, Signal: s.Signal, Preview: run.Tail(40), Elapsed: s.Elapsed}
		if state == "running" || state == "timeout" {
			e.Interrupt = func() { _, _ = m.Interrupt() }
		}
		return e
	}
	emit(ev("running", run.Peek()))
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() { // keep the card moving while we wait
		defer close(finished)
		tk := time.NewTicker(500 * time.Millisecond)
		defer tk.Stop()
		last := ""
		for {
			select {
			case <-stop:
				return
			case <-run.Done():
				return
			case <-tk.C:
				if p := run.Tail(40); p != last {
					last = p
					emit(ev("running", run.Peek()))
				}
			}
		}
	}()
	snap := run.Wait(ctx, d)
	close(stop)
	<-finished

	status, state := string(snap.Status), "running"
	switch snap.Status {
	case termexec.Done:
		status, state = "done", "done"
		if snap.ExitCode != 0 {
			state = "failed"
		}
	case termexec.Interrupted:
		status, state = "interrupted", "interrupted"
	case termexec.Closed:
		status, state = "closed", "closed"
	default:
		if !snap.Started && snap.Elapsed >= m.StartTimeout() {
			status, state = "not_started", "not_started"
		} else {
			state = "timeout"
		}
	}
	emit(ev(state, snap))

	data := map[string]any{"run_id": run.ID, "status": status, "output": snap.Output, "elapsed_seconds": int(snap.Elapsed.Seconds())}
	if snap.HasExit {
		data["exit_code"] = snap.ExitCode
		if snap.Signal != "" {
			data["signal"] = snap.Signal
		}
	}
	if snap.Truncated {
		data["truncated"] = true
		data["omitted_bytes"] = snap.Omitted
	}
	var sum string
	switch status {
	case "done":
		sum = fmt.Sprintf(i18n.Tr("终端命令已结束，退出码 %d"), snap.ExitCode)
	case "running":
		data["note"] = "The command is still running in the terminal. Call terminal.wait to keep waiting (you get only new output) or terminal.interrupt to press Ctrl+C. Do not start another command meanwhile."
		sum = i18n.Tr("终端命令仍在运行（已停止等待）")
	case "not_started":
		data["note"] = "The shell did not take the command (no start marker came): the terminal is probably not at a shell prompt (a program or another shell is in front). `screen` shows what the terminal displays. Call terminal.interrupt to press Ctrl+C, or ask the user. If the shell is fish, pass shell=fish."
		data["screen"] = snap.Hint
		sum = i18n.Tr("终端没有接受命令（可能不在提示符处）")
	case "interrupted":
		data["note"] = "The command was interrupted with Ctrl+C; the output so far is returned."
		sum = i18n.Tr("终端命令被中断")
	case "closed":
		data["note"] = "The terminal was closed or disconnected before the command ended; the output so far is returned."
		sum = i18n.Tr("终端已关闭，命令没有返回结果")
	}
	return Result{Summary: sum, Data: data}, nil
}
