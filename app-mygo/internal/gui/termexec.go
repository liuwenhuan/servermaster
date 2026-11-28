package gui

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/termexec"
)

// The assistant runs commands in the user's terminal (spec/design/terminal-exec.md). This file is the glue: the tee that
// lets the executor see what the terminal receives and what is written to it, the list of open terminals for the
// actions, and the card of a command in the conversation.

// teeConn sits between the terminal widget and the SSH shell: the executor sees every byte in both directions.
type teeConn struct {
	rwc io.ReadWriteCloser
	m   *termexec.Manager
	// rightClick, when set (a terminal in a tmux session), is called for each secondary click the widget reports to
	// the program that takes the mouse, with where it was; the report itself does not go to the server (termmouse.go).
	rightClick func(at mouseCell)
}

// sendRaw writes to the server as it is: it does not go through the filter of the secondary clicks.
func (c *teeConn) sendRaw(p []byte) { _, _ = c.rwc.Write(p) }

func (c *teeConn) Read(p []byte) (int, error) {
	n, err := c.rwc.Read(p)
	if n > 0 {
		c.m.FeedOutput(p[:n])
	}
	return n, err
}

func (c *teeConn) Write(p []byte) (int, error) {
	n := len(p)
	if c.rightClick != nil {
		rest, clicks := splitRightClicks(p)
		for _, at := range clicks {
			c.rightClick(at)
		}
		if p = rest; len(p) == 0 {
			return n, nil
		}
	}
	c.m.FeedInput(p)
	if _, err := c.rwc.Write(p); err != nil {
		return 0, err
	}
	return n, nil
}

func (c *teeConn) Close() error {
	c.m.Close()
	return c.rwc.Close()
}

// Resize passes the size on: the terminal widget looks for this method on its Conn.
func (c *teeConn) Resize(cols, rows int) error {
	if r, ok := c.rwc.(interface{ Resize(cols, rows int) error }); ok {
		return r.Resize(cols, rows)
	}
	return nil
}

// tabPane is the terminal of a tab as the executor types into it and reads it.
type tabPane struct{ tab *termTab }

func (p tabPane) Write(b []byte) error { return termHost{p.tab}.write(b) }
func (p tabPane) Screen(n int) (string, error) {
	return termHost{p.tab}.Read(n)
}

func (h termHost) write(b []byte) error {
	term := h.tab.getTerm()
	if term == nil {
		return errTermNotReady()
	}
	term.Send(b)
	return nil
}

func (t *termTab) getExec() *termexec.Manager {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.exec
}

func (t *termTab) setExec(m *termexec.Manager) {
	t.mu.Lock()
	t.exec = m
	t.mu.Unlock()
}

// termID is the id the terminal actions know the tab by.
func (t *termTab) termID() string { return "t" + strconv.Itoa(t.id) }

// assistantRunning is the command the assistant is running in the tab, nil when none (any goroutine).
func (t *termTab) assistantRunning() *termexec.Run {
	if m := t.getExec(); m != nil {
		return m.State().Active
	}
	return nil
}

// wireTerm lets the assistant of a terminal tab run commands in that terminal: it binds the session to the tab and
// turns the events of the commands into cards of the conversation.
func wireTerm(cfg *assistant.Config, term assistant.Terminal) {
	th, ok := term.(termHost)
	if !ok {
		return
	}
	tab := th.tab
	cfg.TerminalID = tab.termID()
	cfg.TermRun = func(e actions.TermRunEvent) {
		if p := tab.ai; p != nil {
			p.update(func() { p.onTermRun(e, tab.id) })
		}
	}
}

// ---- the open terminals, for the actions

var termIdx = struct {
	sync.Mutex
	tabs map[*App][]*termTab
}{tabs: map[*App][]*termTab{}}

func termIndexAdd(a *App, t *termTab) {
	termIdx.Lock()
	termIdx.tabs[a] = append(termIdx.tabs[a], t)
	termIdx.Unlock()
}

func termIndexDel(a *App, t *termTab) {
	termIdx.Lock()
	defer termIdx.Unlock()
	list := termIdx.tabs[a]
	for i, x := range list {
		if x == t {
			termIdx.tabs[a] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(termIdx.tabs[a]) == 0 {
		delete(termIdx.tabs, a)
	}
}

// termService is the actions' view of the open terminals.
type termService struct{ a *App }

func (s termService) infos() (out []actions.TerminalInfo, tabs []*termTab) {
	termIdx.Lock()
	tabs = append(tabs, termIdx.tabs[s.a]...)
	termIdx.Unlock()
	for _, t := range tabs {
		if t.getExec() == nil {
			continue // not connected yet
		}
		sv, _ := s.a.Core.Server(t.serverID)
		out = append(out, actions.TerminalInfo{ID: t.termID(), Server: sv.Alias, ServerID: t.serverID, OS: sv.OSFamily})
	}
	return out, tabs
}

func (s termService) Terminals() []actions.TerminalInfo { o, _ := s.infos(); return o }

func (s termService) Terminal(id string) (*termexec.Manager, actions.TerminalInfo, bool) {
	infos, tabs := s.infos()
	for _, t := range tabs {
		if t.termID() != id {
			continue
		}
		for _, i := range infos {
			if i.ID == id {
				return t.getExec(), i, true
			}
		}
	}
	return nil, actions.TerminalInfo{}, false
}

func errTermNotReady() error { return fmt.Errorf("%s", tr("终端还没有连上")) }

// ---- the card of a command in the conversation

// termRunCard is what the conversation shows of a command the assistant ran in a terminal.
type termRunCard struct {
	RunID    string  `json:"r"`
	TabID    int     `json:"b"`
	Server   string  `json:"s"`
	Command  string  `json:"c"`
	State    string  `json:"t"` // running done failed timeout interrupted closed not_started
	Exit     int     `json:"x,omitempty"`
	HasExit  bool    `json:"h,omitempty"`
	Signal   string  `json:"g,omitempty"`
	Preview  string  `json:"p,omitempty"`
	Elapsed  float64 `json:"e,omitempty"`
	interupt func()
}

// onTermRun applies an event of a command run in the panel's terminal (main thread).
func (p *aiPanel) onTermRun(e actions.TermRunEvent, tabID int) {
	card := &termRunCard{RunID: e.RunID, TabID: tabID, Server: e.Server, Command: e.Command, State: e.State, Exit: e.ExitCode, HasExit: e.HasExit,
		Signal: e.Signal, Preview: e.Preview, Elapsed: e.Elapsed.Seconds(), interupt: e.Interrupt}
	for i := len(p.msgs) - 1; i >= 0; i-- {
		if m := p.msgs[i]; m.kind == aiTermRun && m.trc != nil && m.trc.RunID == e.RunID && m.trc.TabID == tabID {
			if card.interupt == nil {
				card.interupt = m.trc.interupt
			}
			m.trc = card
			p.follow = true
			p.persist()
			return
		}
	}
	p.msgs = append(p.msgs, &aiMsg{kind: aiTermRun, trc: card})
	p.follow = true
	p.persist()
}

func termStateLabel(tk *Tokens, tc *termRunCard) (string, ui.Color, ui.Color) {
	switch tc.State {
	case "done":
		return tr("已结束 · 退出码 0"), tk.OK, tk.OKWeak
	case "failed":
		if tc.Signal != "" {
			return fmt.Sprintf(tr("已结束 · 退出码 %d（%s）"), tc.Exit, tc.Signal), tk.Bad, tk.BadWeak
		}
		return fmt.Sprintf(tr("已结束 · 退出码 %d"), tc.Exit), tk.Bad, tk.BadWeak
	case "timeout":
		return tr("超时 · 仍在运行"), tk.Warn, tk.WarnWeak
	case "interrupted":
		return tr("已中断"), tk.Muted, tk.Sunken
	case "closed":
		return tr("终端已关闭"), tk.Bad, tk.BadWeak
	case "not_started":
		return tr("未开始"), tk.Warn, tk.WarnWeak
	}
	return tr("运行中"), tk.Accent, tk.Sunken
}

// termRunLine draws the card: the command, its state, a folded preview of the output, and the buttons.
func (a *App) termRunLine(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	tc := m.trc
	if tc == nil {
		return
	}
	label, fg, bg := termStateLabel(tk, tc)
	running := tc.State == "running" || tc.State == "timeout"
	ui.Column(c).Gap(5).Padding(7, 10).Radius(9).Border(1, tk.Line).Children(func() {
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			switch tc.State {
			case "done":
				ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK)
			case "failed", "closed":
				ui.Icon(c, iX).FontSize(13).TextColor(tk.Bad)
			case "running":
				ui.Spinner(c).Size(13, 13)
			default:
				ui.Icon(c, iTerm).FontSize(13).TextColor(fg)
			}
			ui.Text(c, oneLineGUI(tc.Command, 200)).Font(fontMono).FontSize(11.5).FontWeight(600).SingleLine().Grow(1).Basis(0).MinWidth(0)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			pillLabel(c, label, fg, bg)
			sub := tr("在你的终端里")
			if tc.Server != "" {
				sub = tr("在终端 · ") + tc.Server
			}
			if tc.Elapsed >= 1 {
				sub += " · " + (time.Duration(tc.Elapsed) * time.Second).String()
			}
			ui.Text(c, sub).FontSize(11).TextColor(tk.Muted).SingleLine().Shrink(1).MinWidth(0)
		})
		if tc.Preview != "" {
			lines := strings.Split(strings.TrimRight(tc.Preview, "\n"), "\n")
			limit := 6
			if m.open {
				limit = 40
			}
			more := len(lines) > limit
			if more {
				lines = lines[len(lines)-limit:]
			}
			ui.Text(c, strings.Join(lines, "\n")).Font(fontMono).FontSize(11).TextColor(tk.Muted).Selectable().
				Padding(5, 7).Radius(6).Background(tk.Sunken.Alpha(0.6))
		}
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if smallButton(c, tk, tr("在终端中查看"), iTerm).Clicked() {
				a.focusTermTab(tc.TabID)
			}
			if running && tc.interupt != nil {
				if smallButton(c, tk, tr("中断"), iX).Clicked() {
					tc.interupt()
				}
			}
			if strings.Count(tc.Preview, "\n") >= 5 {
				l := tr("展开输出")
				if m.open {
					l = tr("收起输出")
				}
				if smallButton(c, tk, l, nil).Clicked() {
					m.open = !m.open
				}
			}
		})
	})
}

func oneLineGUI(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// focusTermTab brings the terminal tab with this id to the front.
func (a *App) focusTermTab(id int) {
	tw := a.terms
	if tw == nil {
		return
	}
	for i, t := range tw.tabs {
		if t.id == id {
			tw.active, tw.shown = i, 0
			if win, docked := tw.snapshot(); win != nil && !docked {
				win.Show()
				win.Focus()
			} else if a.Win != nil {
				a.Win.Focus()
			}
			if a.Win != nil {
				a.Win.Invalidate()
			}
			return
		}
	}
}

// assistantStrip is the thin bar at the bottom of a terminal while the assistant's command runs there: it says so (so
// the user does not type into it by mistake) and offers Ctrl+C. It is not there the rest of the time.
func (tw *TermWindow) assistantStrip(c *ui.Context, tk *Tokens, t *termTab) {
	r := t.assistantRunning()
	if r == nil {
		return
	}
	ui.Row(c.Key("term-ai-strip")).Shrink(0).Padding(5, 10).Gap(8).AlignItems(ui.Center).Background(tk.TermLine).Children(func() {
		ui.Spinner(c).Size(12, 12)
		ui.Text(c, tr("助手正在执行：")+oneLineGUI(r.Command, 120)).FontSize(12).Font(fontMono).TextColor(tk.TermFg).SingleLine().Grow(1).Basis(0).MinWidth(0)
		b := ui.ButtonBase(c.Key("term-ai-stop")).Height(22).Padding(0, 9).Radius(6).Row().AlignItems(ui.Center).Shrink(0).Border(1, tk.TermDim.Alpha(0.5)).
			Cursor(ui.CursorPointer).Tooltip(tr("发送 Ctrl+C，中断助手的命令")).Label(tr("中断"))
		if b.Hovered() {
			b.Background(tk.TermBg)
		}
		b.Children(func() { ui.Text(c, tr("中断")).FontSize(12).TextColor(tk.TermFg) })
		if b.Clicked() {
			if m := t.getExec(); m != nil {
				_, _ = m.Interrupt()
			}
		}
	})
}
