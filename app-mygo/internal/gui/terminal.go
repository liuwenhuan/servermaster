package gui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	terminal "github.com/vpsmaster/app-mygo/internal/termui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/termexec"
	"github.com/vpsmaster/app-mygo/internal/termlink"
)

// termTab is one SSH session in the floating terminal window.
type termTab struct {
	id       int
	serverID string
	title    string
	term     *terminal.Terminal
	err      string
	closing  bool // closeTab is on it
	started  time.Time
	ai       *aiPanel          // the assistant for this tab's server, created on first use
	exec     *termexec.Manager // runs the assistant's commands in this terminal (termexec.go); guarded by mu
	link     *termlink.Link    // reconnects the shell when the connection drops (termlink.go); guarded by mu
	// keep is the tmux session on the server the tab runs in (设置 › 网络 › 终端 › 保持会话), "" for a plain shell. Set when
	// the tab is made; the user may swap it for a session a closed tab left (termpick.go). Guarded by mu.
	keep       string
	adoptTried bool         // guarded by mu
	pick       *keptPick    // the sessions left on the server to choose from before connecting (termpick.go); UI thread
	rmenu      *termMenu    // the menu a secondary click opened (termmenu.go); UI thread
	raw        func([]byte) // writes to the server as it is (termmenu.go); guarded by mu

	mu sync.Mutex // guards term for the assistant's goroutine (termHost); the UI thread writes it through setTerm

	latch *terminal.Latch // the phone key row's sticky Ctrl and Alt (phoneterm.go); guarded by mu
}

// keepName is the tab's tmux session, "" for a plain shell.
func (t *termTab) keepName() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.keep
}

func (t *termTab) getTerm() *terminal.Terminal {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.term
}

func (t *termTab) setTerm(x *terminal.Terminal) {
	t.mu.Lock()
	t.term = x
	t.mu.Unlock()
}

// TermWindow is the floating multi-tab terminal window (design v5: terminals never embed in the main window).
type TermWindow struct {
	app       *App
	win       *mygo.Window
	minZoom   float32 // the zoom the window's minimum size was last set for (fontlay_b.go)
	tabs      []*termTab
	active    int
	nextID    int
	aiOpen    bool
	shown     int  // id of the tab last scrolled into view in the tab strip (a window of its own)
	closeBoth bool // the assistant's close button was clicked: the terminal and the assistant close next frame
	bar       barState

	// docked: the terminals sit in the main window, to the right of the overview, instead of in a window of their
	// own. That is what opening one does while the app is maximized. dockW is the width the user dragged it to.
	docked bool
	dockW  float32
	split  bool // the divider of the docked pane is being dragged
	// waiting: the terminals were opened with no host chosen; the next host clicked in the overview connects.
	waiting bool
	docking bool // a move of the window into the main window is queued
	// hidden: the docked terminals gave their place to an assistant (termswap.go). The sessions stay connected; the
	// status bar's 终端 list brings them back. Only the UI thread reads and writes it.
	hidden bool
	grew   *dockGrowth // the main window was widened for the docked terminals (termdock_grow.go)

	// mu guards win and docked against the goroutines of assistant turns and sessions (update, ensureAI's upd), which
	// read them while the UI thread closes or docks the window. Every write goes through setWin/setDocked; the UI
	// thread, the only writer, may read the fields directly.
	mu sync.Mutex
}

func (tw *TermWindow) setWin(w *mygo.Window) {
	tw.mu.Lock()
	tw.win = w
	tw.mu.Unlock()
}

func (tw *TermWindow) setDocked(d bool) {
	tw.mu.Lock()
	tw.docked = d
	tw.mu.Unlock()
}

// snapshot reads win and docked together, for any goroutine.
func (tw *TermWindow) snapshot() (*mygo.Window, bool) {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	return tw.win, tw.docked
}

// isMaximized says whether the main window fills the screen (tests replace it).
func (a *App) isMaximized() bool {
	if a.maximized != nil {
		return a.maximized()
	}
	return a.Win != nil && a.Win.IsMaximized()
}

// newWindow creates OS windows; tests replace it so no real window opens.
var newWindow = mygo.NewWindow

func (a *App) showTerminals() {
	if a.denyView() {
		return
	}
	if tw := a.terms; tw != nil && tw.docked && (len(tw.tabs) > 0 || tw.waiting) {
		a.terminalsTakeDock(true) // beside the overview (or set aside there): shown, in the assistant's place
		return
	}
	if a.terms != nil && a.terms.win != nil && !a.terms.win.IsDestroyed() {
		a.terms.win.Show()
		a.terms.win.Focus()
		return
	}
	if len(a.servers) > 0 && a.detail != "" {
		a.openTerminal(a.detail)
		return
	}
	if a.isPhone() {
		a.toastMsg = tr("在主机卡片或详情里点「终端」来打开")
		return // the terminals would cover the hosts: nothing to click on behind them
	}
	// No host chosen: open the terminals empty, and say to click a host.
	tw := a.terms
	if tw == nil {
		tw = &TermWindow{app: a}
		a.terms = tw
	}
	tw.waiting = true
	if tw.docked || !a.termPopped {
		tw.setDocked(true)
		a.terminalsTakeDock(true)
		if a.Win != nil {
			a.Win.Invalidate()
		}
		return
	}
	tw.ensureWindow()
	if tw.win != nil {
		tw.win.Show()
		tw.win.Focus()
	}
}

// openTerminal opens a new tab for a server, creating the window when needed.
func (a *App) openTerminal(serverID string) {
	if a.denyView() {
		return
	}
	s, ok := a.Core.Server(serverID)
	if !ok {
		return
	}
	tw := a.terms
	if tw == nil {
		tw = &TermWindow{app: a}
		a.terms = tw
	}
	floating := tw.win != nil && !tw.win.IsDestroyed()
	switch {
	case floating:
	case a.isPhone():
		tw.setDocked(true) // a phone has one screen: the terminals cover the window (phoneterm.go)
		terminal.SetWindow(a.Win)
	case tw.docked || !a.termPopped:
		tw.setDocked(true) // maximized: split the screen instead of opening a window; so with a file window docked: in its place
	default:
		tw.ensureWindow()
	}
	tw.waiting = false
	if tw.docked {
		a.terminalsTakeDock(true) // not beside a docked assistant: in its place
	}
	tw.nextID++
	tab := &termTab{id: tw.nextID, serverID: serverID, title: s.Alias, started: time.Now(), keep: a.newKeepName(serverID)}
	tw.tabs = append(tw.tabs, tab)
	termIndexAdd(a, tab)
	tw.active = len(tw.tabs) - 1
	a.slotPushTerm()
	if tw.docked {
		if a.Win != nil {
			a.Win.Invalidate()
		}
	} else if tw.win != nil {
		tw.win.Show()
		tw.win.Focus()
	}
	go tw.connect(tab)
}

// ensureWindow creates the terminal window when there is none.
func (tw *TermWindow) ensureWindow() {
	if tw.win != nil && !tw.win.IsDestroyed() {
		return
	}
	tw.setWin(newWindow(mygo.WindowOptions{
		Title: tr("终端 · ServerMaster"), Width: int(layout.TerminalWidth) + 160, Height: 520, MinWidth: 420, MinHeight: 280,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, StateKey: "terminal",
		Content: ui.View(tw.view),
	}))
	if win := tw.win; win != nil {
		SetWindowIcon(win)
		win.OnClosed(func() { tw.windowClosed(win) })
	}
}

// windowClosed is what happens when the terminal window win is closed by the user.
func (tw *TermWindow) windowClosed(win *mygo.Window) {
	if tw.win != win {
		return // it was moved into the main window (dockWindow), or replaced: the sessions go on
	}
	for _, t := range tw.tabs {
		if t.term != nil {
			t.term.Close()
		}
		t.ai.shutdown()
		tw.app.endKept(t)
		termIndexDel(tw.app, t)
	}
	tw.tabs, tw.waiting = nil, false
	tw.setWin(nil)
	if tw.app.Win != nil {
		tw.app.Win.Invalidate()
	}
}

// dockWindow moves the terminal window into the main window, as when the app is maximized while the terminals
// are in a window of their own: the sessions stay connected, only where they are shown changes.
func (tw *TermWindow) dockWindow() {
	tw.docking = false
	tw.app.terminalsTakeDock(false)
	w := tw.win
	tw.mu.Lock()
	tw.docked, tw.win = true, nil
	tw.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.Close()
	}
	if tw.app.Win != nil {
		tw.app.Win.Invalidate()
	}
}

// dockFromWindow is the button of the terminal window that brings its terminals back into the main window. The window
// that asked closes inside its own frame, so the move runs on the main window's loop, where the maximize path runs it
// too; the main window is shown and raised, since that is where the terminals are now.
func (tw *TermWindow) dockFromWindow() {
	tw.app.termPopped = false
	tw.docking = true
	app := tw.app
	var float float32 // the width the terminals have in their window: what they get beside the overview, room allowing
	if w := tw.win; w != nil && !w.IsDestroyed() {
		cw, _ := w.ContentSize()
		float = float32(cw) / app.zoom()
	}
	if app.Win == nil {
		app.terminalsTakeDock(false)
		app.growForDock(app.sizes().winW, float)
		tw.dockWindow()
		return
	}
	app.Win.Update(func() {
		app.terminalsTakeDock(false)             // a docked assistant makes room first: the growth need not count it
		app.growForDock(app.sizes().winW, float) // before they dock: the overview keeps its width
		tw.dockWindow()
		app.Win.Show()
		app.Win.Focus()
	})
}

// popOut moves the docked terminals into a window of their own; the sessions stay connected.
func (tw *TermWindow) popOut() {
	tw.app.termPopped = true // the next terminals open in a window of their own too, until one is brought back in
	tw.leaveDock()
	tw.ensureWindow()
	if tw.win != nil {
		tw.win.Show()
		tw.win.Focus()
	}
	if tw.app.Win != nil {
		tw.app.Win.Invalidate()
	}
}

func (tw *TermWindow) update(fn func()) {
	win, docked := tw.snapshot()
	if docked {
		tw.app.update(fn)
		return
	}
	if win != nil {
		win.Update(fn)
	}
	if tw.app.Win != nil {
		tw.app.Win.Invalidate()
	}
}

func (tw *TermWindow) connect(tab *termTab) {
	const cols, rows = 100, 30
	if left := tw.app.keptLeft(tab); len(left) > 0 {
		tw.update(func() { tab.pick = &keptPick{list: left} })
		return
	}
	dial := tw.app.shellDialer(tab.serverID, tab.keepName())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sh, err := dial(ctx, cols, rows)
	if err != nil {
		tw.update(func() { tab.err = err.Error() })
		return
	}
	tk := tw.app.tokens()
	// the executor of the assistant's commands sees what the terminal receives and what is written to it
	mgr := termexec.NewManager(tabPane{tab}, termexec.Options{OnChange: func() { tw.update(func() {}) }, Tmux: tw.app.keptTmuxOf(tab)})
	link := newTermLink(sh, dial, cols, rows, mgr, func() { tw.update(func() {}) })
	conn := &teeConn{rwc: link, m: mgr}
	if tab.keepName() != "" {
		conn.rightClick = tw.rightClickMenu(tab) // tmux takes the mouse: see termmouse.go
		tab.setRaw(conn.sendRaw)
	}
	term, err := terminal.New(terminal.Options{
		Conn:  conn,
		Font:  termFont(),
		Theme: termTheme(tk),
		OnTitle: func(t string) {
			tw.update(func() {
				if t != "" {
					tab.title = t
				}
			})
		},
		// the shell ended (exit): the terminal goes. A dropped connection is not that: it reconnects (termlink)
		OnExit: func(int) { tw.update(func() { tw.closeTabOf(tab) }) },
		OpenLink: func(u string) bool {
			tw.app.open(u)
			return true
		},
	})
	if err != nil {
		mgr.Close()
		link.Close()
		tw.update(func() { tab.err = tr("终端组件: ") + err.Error() })
		return
	}
	tab.setExec(mgr)
	tab.setLink(link)
	if tw.app.isPhone() {
		terminal.Attach(term, tab.latchOf())
	}
	tw.update(func() { tab.setTerm(term) })
}

func termTheme(tk *Tokens) *terminal.Theme {
	t := terminal.DarkTheme()
	t.Background, t.Foreground = tk.TermBg, tk.TermFg
	t.Cursor = tk.TermBlue
	t.Palette[2], t.Palette[10] = tk.TermGreen, tk.TermGreen
	t.Palette[4], t.Palette[12] = tk.TermBlue, tk.TermBlue
	t.Palette[3], t.Palette[11] = tk.TermYellow, tk.TermYellow
	return t
}

// closeTabOf closes the terminal tab (nothing when it is gone already: closing a terminal ends its shell, which reports
// the exit once more).
func (tw *TermWindow) closeTabOf(tab *termTab) {
	for i, t := range tw.tabs {
		if t == tab && !t.closing {
			tw.closeTab(i)
			return
		}
	}
}

func (tw *TermWindow) closeTab(i int) {
	if i < 0 || i >= len(tw.tabs) {
		return
	}
	a := tw.app
	shown := tw.docked && !tw.hidden && i == tw.active // the tab on show at the right of the main window
	serverID := tw.tabs[i].serverID
	tw.tabs[i].closing = true // closing the terminal reports its exit: that must not close it again
	if t := tw.tabs[i].term; t != nil {
		t.Close()
	}
	tw.tabs[i].ai.shutdown()
	tw.app.endKept(tw.tabs[i])
	termIndexDel(tw.app, tw.tabs[i])
	tw.tabs = append(tw.tabs[:i], tw.tabs[i+1:]...)
	if tw.active >= len(tw.tabs) {
		tw.active = len(tw.tabs) - 1
	}
	if len(tw.tabs) == 0 {
		tw.waiting, tw.hidden = false, false
		if tw.docked {
			tw.leaveDock()
		} else if tw.win != nil {
			tw.win.Close()
		}
	}
	stillThere := false
	for _, t := range tw.tabs {
		stillThere = stillThere || t.serverID == serverID
	}
	if !stillThere {
		a.slotDrop("term", serverID)
	}
	if shown {
		a.slotBack() // the window shown before this terminal comes back, not just the next tab
	}
}

func (tw *TermWindow) view(c *ui.Context) {
	tk := &dark // the terminal window is always dark, like the design
	tw.app.setUITheme(c, tk)
	syncMinSize(c, tw.win, 420, 280, &tw.minZoom)
	c.SetMenuPresentation(ui.PopoverMenus)
	w, _ := c.Size()
	ui.Column(c).Fill().Background(tk.TermBg).Font(fontUI).FontSize(12.5).TextColor(tk.TermFg).Children(func() {
		tw.content(c, tk, w, false)
	})
}

// Docked pane widths: at least dockMinW, and the overview keeps dockMainW (its minimum, and the divider).
const (
	dockMinW  = 320
	dockMainW = MinWindowWidth + dockSplitW
)

// dockWidth is the width of the docked pane in a window total wide: what the user dragged it to (by default 45%),
// kept between dockMinW and what leaves dockMainW for the overview. The clamp only decides what is shown: dockW, the
// width the user chose, is never overwritten by it. A minimized window lays out at a width of 0 or nearly (Windows
// does), and writing the clamped width back made the terminals come back from the taskbar narrower than they were;
// a window made smaller for a while gets them back as wide as they were too.
func (tw *TermWindow) dockWidth(total float32) float32 {
	want := tw.dockW
	if want == 0 {
		want = total - minMainW - dockSplitW // all the overview leaves
	}
	return max(dockMinW, min(want, total-dockMainW))
}

// dockView is the terminals beside the overview in the main window: a divider to drag, then the terminals.
func (tw *TermWindow) dockView(c *ui.Context, total float32) {
	tk := &dark
	edge := ui.Box(c.Key("term-split")).Width(dockSplitW).Shrink(0).Cursor(ui.CursorResizeEW).Background(tk.TermLine).Label(tr("拖动调整终端宽度"))
	w := tw.dockWidth(total)
	_, _, tw.split = edge.Dragged()
	if dx, _, ok := edge.Dragged(); ok && dx != 0 {
		// A drag starts from what is shown and becomes the width the user chose.
		w = max(dockMinW, min(w-dx, total-dockMainW))
		tw.dockW = w
	}
	ui.Column(c.Key("term-dock")).Width(w).Shrink(0).Background(tk.TermBg).Font(fontUI).FontSize(12.5).TextColor(tk.TermFg).Children(func() {
		tw.content(c, tk, w, true)
	})
}

// content is the tab strip and the terminal (with the assistant beside it): the whole of the terminal window, or
// the docked pane (embedded), which has no window buttons but can pop out into a window.
func (tw *TermWindow) content(c *ui.Context, tk *Tokens, w float32, embedded bool) {
	if c.Shortcut(ui.Cmd|ui.Shift, ui.KeyW) {
		tw.closeTab(tw.active)
		if tw.active < 0 || len(tw.tabs) == 0 {
			return
		}
	}
	if tw.closeBoth { // the close button of the assistant's header: the terminal on show and its assistant go
		tw.closeBoth = false
		tw.aiOpen = false
		tw.closeTab(tw.active)
		if tw.active < 0 || len(tw.tabs) == 0 {
			return
		}
	}
	if !embedded && c.Shortcut(ui.Ctrl, ui.KeyTab) && len(tw.tabs) > 1 {
		tw.active = (tw.active + 1) % len(tw.tabs)
	}
	tw.app.sizes().termW = w
	panelW := tw.app.termPanelWidth(w)
	if w < 560 {
		panelW = w // too narrow to share: the assistant covers the terminal
	}
	showAI := tw.aiOpen && tw.active >= 0 && tw.active < len(tw.tabs)
	// Beside the terminal the assistant is a column of its own, as tall as the window: the title bar belongs to the
	// terminal's column, and the window's buttons move to the top of the assistant's, the window's right edge.
	split := showAI && panelW < w
	ui.Row(c.Key("term-split-row")).Fill().AlignItems(ui.Stretch).Children(func() {
		ui.Column(c.Key("term-left")).Grow(1).Basis(0).MinWidth(0).Children(func() {
			tw.titleBar(c, tk, embedded, split, showAI)
			if !showAI || split {
				tw.body(c, tk)
			}
			if showAI && !split { // too narrow to share: it covers the terminal, under the bar
				tw.aiPanelView(c, tk, panelW, true, embedded, false)
			}
		})
		if split {
			tw.aiPanelView(c, tk, panelW, false, embedded, true)
		}
	})
}

// titleBar is the bar at the top of the terminal: its name, and at the right end the buttons (rightButtons). Beside the
// assistant (split) the buttons are at the top of the assistant's column instead, at the same place.
func (tw *TermWindow) titleBar(c *ui.Context, tk *Tokens, embedded, split, showAI bool) {
	barH := float32(38)
	if tw.app.isPhone() { // the phone's 返回 / 助手 buttons are phoneTouchMin tall: room for them and the border line
		barH = phoneTouchMin + 2
	}
	bar := ui.Row(c).Height(barH).Shrink(0).Padding(0, 8, 0, 8).Gap(2).BorderWidth(0, 0, 1, 0).BorderColor(tk.TermLine)
	if !embedded {
		bar.DragWindow()
	}
	if !embedded {
		tw.bar.win = tw.win
		tw.app.bar = &tw.bar
	}
	bar.Children(func() {
		if tw.app.isPhone() {
			if tw.app.iconButton(c, tk, iLeft, "", tr("返回"), false, 0).Clicked() {
				tw.phoneBack()
			}
		}
		if embedded {
			tw.titleLabel(c, tk) // beside the overview: one terminal at a time, the status bar's 终端 menu switches
		} else {
			tw.tabStrip(c, tk) // a window of its own: tabs, and a + that opens another of the one on show
		}
		if !split {
			tw.rightButtons(c, tk, embedded, showAI)
		}
	})
	if !embedded {
		tw.app.bar = nil
	}
}

// rightButtons are the buttons at the right end of the terminal's bar: the assistant's (it opens it, and closes it again
// when it is open: it shows pressed then), the one that takes the terminals out of the main window or back into it, and
// the close button (of the window's own buttons, in a window). While the assistant is beside the terminal they are the
// same buttons at the same place at the top of its column, so nothing moves when it opens or closes.
func (tw *TermWindow) rightButtons(c *ui.Context, tk *Tokens, embedded, showAI bool) {
	ui.Row(c.Key("term-buttons")).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
		if _, ok := tw.currentServer(); ok {
			btn := tw.app.iconButton(c, tk, iChat, tr("助手"), tr("助手（只操作当前终端的服务器）"), tw.aiOpen, 0)
			if (!embedded && tw.bar.clicked(btn)) || (embedded && btn.Clicked()) {
				tw.toggleAI()
			}
		}
		switch {
		case embedded && tw.app.isPhone():
			// a phone has no second window to pop out into: only the way to close the terminals
			if showAI {
				tw.closeBothButton(c, tk)
			} else if tw.closeButton(c, tk, tr("关闭全部终端")).Clicked() {
				for len(tw.tabs) > 0 {
					tw.closeTab(len(tw.tabs) - 1)
				}
				tw.setDocked(false)
			}
		case embedded:
			tw.popOutButton(c, tk)
			if showAI {
				tw.closeBothButton(c, tk) // the assistant is open: the close button closes it with the terminal on show
			} else if tw.closeButton(c, tk, tr("关闭全部终端")).Clicked() {
				if len(tw.tabs) == 0 {
					tw.waiting = false
					tw.leaveDock()
				}
				for len(tw.tabs) > 0 {
					tw.closeTab(len(tw.tabs) - 1)
				}
			}
		default:
			tw.dockButton(c, tk)
			windowControls(c, tk, tw.win, tk.TermDim, tk.TermLine) // closing the window closes the terminals and the assistant
		}
	})
}

// closeButton is a close button of the terminal's bar.
func (tw *TermWindow) closeButton(c *ui.Context, tk *Tokens, tip string) ui.Element {
	cl := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(6).Center().Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
	if cl.Hovered() {
		cl.Background(tk.TermLine)
	}
	cl.Children(func() { ui.Icon(c, iX).FontSize(14).TextColor(tk.TermDim) })
	return cl
}

// closeBothButton closes the terminal on show and its assistant (at the start of the next frame: this one still draws
// the assistant).
func (tw *TermWindow) closeBothButton(c *ui.Context, tk *Tokens) {
	if tw.closeButton(c, tk, tr("关闭终端和助手")).Clicked() {
		tw.closeBoth = true
		c.Invalidate()
	}
}

// popOutButton takes the docked terminals out into a window of their own.
func (tw *TermWindow) popOutButton(c *ui.Context, tk *Tokens) {
	pop := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(6).Center().Cursor(ui.CursorPointer).Tooltip(tr("弹出为独立窗口")).Label(tr("弹出为独立窗口"))
	if pop.Hovered() {
		pop.Background(tk.TermLine)
	}
	pop.Children(func() { ui.Icon(c, iExternal).FontSize(14).TextColor(tk.TermDim) })
	if pop.Clicked() {
		tw.popOut()
	}
}

// dockButton is the way back into the app window: the sessions stay connected, they are only shown beside the overview.
func (tw *TermWindow) dockButton(c *ui.Context, tk *Tokens) {
	dock := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(6).Center().Cursor(ui.CursorPointer).Tooltip(tr("嵌入应用窗口")).Label(tr("嵌入应用窗口"))
	if dock.Hovered() {
		dock.Background(tk.TermLine)
	}
	dock.Children(func() { ui.Icon(c, iDockIn).FontSize(14).TextColor(tk.TermDim) })
	if tw.bar.clicked(dock) {
		tw.dockFromWindow()
	}
}

func (tw *TermWindow) body(c *ui.Context, tk *Tokens) {
	body := ui.Column(c).Grow(1).Basis(0).MinWidth(0)
	body.Children(func() {
		if tw.active < 0 || tw.active >= len(tw.tabs) {
			ui.Column(c).Fill().Center().Children(func() {
				if tw.waiting {
					ui.Text(c, tr("点击任何一台主机，即可连接该主机")).FontSize(14).FontWeight(600)
					ui.Text(c, tr("在主机卡片或列表里点一下就行")).TextColor(tk.TermDim)
					return
				}
				ui.Text(c, tr("没有打开的终端")).TextColor(tk.TermDim)
			})
			return
		}
		t := tw.tabs[tw.active]
		switch {
		case t.err != "":
			ui.Column(c).Fill().Center().Gap(10).Padding(24).Children(func() {
				ui.Text(c, tr("无法打开终端")).FontSize(15).FontWeight(600).TextColor(tk.Bad)
				ui.Text(c, t.err).TextColor(tk.TermDim).Selectable().MaxWidth(520).TextAlign(ui.Center)
				if ui.Button(c, tr("重试")).Clicked() {
					t.err = ""
					t.started = time.Now()
					go tw.connect(t)
				}
			})
		case t.pick != nil:
			tw.keptPicker(c, tk, t)
		case t.term == nil:
			ui.Column(c).Fill().Center().Gap(10).Children(func() {
				ui.Spinner(c)
				ui.Textf(c, tr("正在连接 %s…"), t.title).TextColor(tk.TermDim)
			})
		default:
			tv := termView(c.Key(t.id), t.term).Grow(1).AutoFocus()
			tw.termMenu(c, tk, t, tv)
			if tw.app.isPhone() {
				tw.phoneKeys(c, tk, t)
			}
			tw.assistantStrip(c, tk, t)
			tw.linkStrip(c, tk, t)
		}
	})
}

// termView is the terminal's element (tests replace it: a Terminal needs a real connection).
var termView = terminal.View

// termHost lets the engine type into and read from one tab's terminal.
type termHost struct{ tab *termTab }

func (h termHost) Type(text string) error {
	term := h.tab.getTerm()
	if term == nil {
		return errors.New(tr("终端还没有连上"))
	}
	term.Send([]byte(text))
	return nil
}

func (h termHost) Read(n int) (string, error) {
	term := h.tab.getTerm()
	if term == nil {
		return "", errors.New(tr("终端还没有连上"))
	}
	lines := strings.Split(strings.TrimRight(term.Text(), "\n "), "\n")
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

// toggleAI shows or hides the assistant panel; the assistant belongs to the active tab's server.
func (tw *TermWindow) toggleAI() {
	tw.aiOpen = !tw.aiOpen
	if tw.aiOpen {
		tw.ensureAI()
	}
}

func (tw *TermWindow) ensureAI() {
	if tw.active < 0 || tw.active >= len(tw.tabs) {
		return
	}
	t := tw.tabs[tw.active]
	if t.ai != nil {
		return
	}
	upd := func(fn func()) {
		if win, _ := tw.snapshot(); win != nil {
			tw.update(fn)
		} else {
			tw.app.update(fn)
		}
	}
	host := termHost{t}
	t.ai = tw.app.newAIPanel(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{t.serverID}}, upd, host,
		func(text string) error { return host.Type(text) })
}

// aiPanelView is the assistant beside the terminal; it follows the active tab. With full it covers the whole terminal
// area (a narrow window), under the bar, which keeps its buttons: no divider then, nothing to share. With top it is the
// column at the window's right edge, as tall as the window; its header carries the bar's buttons (rightButtons) at the
// same place. The header does not say 助手: the assistant's button is pressed.
func (tw *TermWindow) aiPanelView(c *ui.Context, tk *Tokens, width float32, full, embedded, top bool) {
	if tw.active < 0 || tw.active >= len(tw.tabs) { // the bar just closed the last terminal, in this very frame
		return
	}
	tw.ensureAI()
	t := tw.tabs[tw.active]
	col := ui.Column(c.Key("tai")).Width(width).Shrink(0).Background(tk.TermBg)
	if full {
		col.Grow(1).Basis(0)
	} else {
		col.BorderWidth(0, 0, 0, 1).BorderColor(tk.TermLine)
	}
	col.Children(func() {
		if !full {
			tw.app.termGrip(c, tk, tw.app.sizes().termW)
		}
		headH := float32(40)
		if top {
			headH = 38 // the same as the terminal's bar beside it: one line across the window
		}
		head := ui.Row(c).Height(headH).Shrink(0).Padding(0, 8, 0, 14).Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.TermLine)
		windowed := top && !embedded
		if windowed { // the top of the window: it drags it, as the bar did
			head.DragWindow()
			tw.bar.win = tw.win
			tw.app.bar = &tw.bar
		}
		head.Children(func() {
			scopeChip(c, tk, t.ai)
			ui.Spacer(c)
			if top {
				tw.rightButtons(c, tk, embedded, true)
			}
		})
		if windowed {
			tw.app.bar = nil
		}
		tw.app.aiBody(c.Key(t.id), tk, t.ai)
	})
}

func (tw *TermWindow) currentServer() (string, bool) {
	if tw.active < 0 || tw.active >= len(tw.tabs) {
		return "", false
	}
	s, ok := tw.app.Core.Server(tw.tabs[tw.active].serverID)
	return s.Alias, ok
}

// titleLabel is the terminal on show: its state and name. There is no strip of tabs and no button to close the tab: the
// status bar's 终端 menu is the only way to go to another terminal.
func (tw *TermWindow) titleLabel(c *ui.Context, tk *Tokens) {
	row := ui.Row(c.Key("term-title")).Grow(1).Basis(0).MinWidth(0).Gap(6).AlignItems(ui.Center).Padding(0, 4, 0, 6)
	row.Children(func() {
		if tw.active < 0 || tw.active >= len(tw.tabs) {
			return
		}
		t := tw.tabs[tw.active]
		col := tk.TermGreen
		switch st := t.linkStatus(); {
		case t.err != "" || st == termlink.Stopped:
			col = tk.Bad
		case t.term == nil || st == termlink.Reconnecting:
			col = tk.TermYellow
		}
		if t.assistantRunning() != nil {
			ui.Spinner(c).Size(10, 10).Tooltip(tr("助手正在执行"))
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(col)
		}
		ui.Text(c, t.title).TextColor(tk.TermFg).SingleLine().Shrink(1).MinWidth(0)
	})
}

// tabStrip is the tabs of a terminal window of its own, the list of them when they do not all fit, and the + that opens
// another terminal of the host on show (a copy of that tab). Beside the overview there are no tabs (titleLabel).
func (tw *TermWindow) tabStrip(c *ui.Context, tk *Tokens) {
	ui.ScrollHorizontal(c.Key("term-tabs")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
		for i, t := range tw.tabs {
			b := tw.tabButton(c.Key(t.id), tk, i, t)
			// The strip is narrower than its tabs: bring the chosen one into view when the choice changes (a new tab, a
			// click, Ctrl+Tab, the list), but not every frame, so the user can scroll on.
			if i == tw.active && t.id != tw.shown {
				tw.shown = t.id
				b.ScrollIntoView()
			}
		}
	})
	if len(tw.tabs) > 1 {
		tw.tabList(c, tk)
	}
	if s, ok := tw.currentServer(); ok {
		add := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(6).Center().Cursor(ui.CursorPointer).Tooltip(tr("再开一个 ") + s).Label(tr("再开一个 ") + s)
		if add.Hovered() {
			add.Background(tk.TermLine)
		}
		add.Children(func() { ui.Icon(c, iPlus).FontSize(14).TextColor(tk.TermDim) })
		if tw.bar.clicked(add) {
			tw.app.openTerminal(tw.tabs[tw.active].serverID)
		}
	}
}

// tabList is the list of every tab, for when they do not all fit in the strip: it shows them all, with the state of each,
// and a choice switches to that tab.
func (tw *TermWindow) tabList(c *ui.Context, tk *Tokens) {
	b := tw.app.iconButton(c, tk, iDown, "", fmt.Sprintf(tr("全部标签（%d）"), len(tw.tabs)), false, 0)
	b.PopoverMenuButton(func(m *ui.Menu) {
		for i, t := range tw.tabs {
			state := ""
			switch st := t.linkStatus(); {
			case t.err != "" || st == termlink.Stopped:
				state = tr("已断开")
			case st == termlink.Reconnecting:
				state = tr("重连中")
			case t.term == nil:
				state = tr("连接中")
			}
			it := m.Item(t.title).Checked(i == tw.active)
			if state != "" {
				it = it.Subtitle(state)
			}
			if it.Chosen() {
				tw.active, tw.shown = i, 0 // shown 0: scroll the strip to it
			}
		}
	})
}

func (tw *TermWindow) tabButton(c *ui.Context, tk *Tokens, i int, t *termTab) ui.Element {
	on := i == tw.active
	b := ui.ButtonBase(c).Shrink(0).Height(28).Padding(0, 4, 0, 10).Radius(7).Row().AlignItems(ui.Center).Gap(6).
		Cursor(ui.CursorPointer).MaxWidth(200)
	switch {
	case on:
		b.Background(tk.TermLine)
	case b.Hovered():
		b.Background(tk.TermLine.Alpha(0.5))
	}
	b.Children(func() {
		col := tk.TermGreen
		switch st := t.linkStatus(); {
		case t.err != "" || st == termlink.Stopped:
			col = tk.Bad
		case t.term == nil || st == termlink.Reconnecting:
			col = tk.TermYellow
		}
		if t.assistantRunning() != nil {
			ui.Spinner(c).Size(10, 10).Tooltip(tr("助手正在执行"))
		} else {
			ui.Box(c).Size(6, 6).Radius(3).Background(col)
		}
		fg := tk.TermDim
		if on {
			fg = tk.TermFg
		}
		ui.Text(c, t.title).TextColor(fg).SingleLine().Shrink(1).MinWidth(0)
		x := ui.ButtonBase(c).Size(20, 20).Radius(5).Center().Label(tr("关闭标签"))
		if x.Hovered() {
			x.Background(tk.TermBg)
		}
		x.Children(func() { ui.Icon(c, iX).FontSize(11).TextColor(tk.TermDim) })
		if x.Clicked() {
			tw.closeTab(i)
		}
	})
	if b.Clicked() {
		tw.active = i
	}
	return b
}
