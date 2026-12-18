package gui

// The file window of a host (spec/design/file-manager.md): a window of its own with two panes, the host on the left
// and this computer (or another host) on the right, copying between them through a transfer queue. Every operation on
// a server is an fs.* action called through the registry with the caller "gui": the click approves it, and the
// window asks only for what the actions rate as needing a second look (deletes, system folders, key files).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

var (
	iFile = icon(`<path d="M4 1.75h5l3.25 3.25v9.25H4z"/><path d="M9 1.75V5h3.25"/>`, ``)
	iHome = icon(`<path d="M2.5 7.5 8 2.75l5.5 4.75"/><path d="M4 6.5v7h8v-7"/>`, ``)
	iXfer = icon(`<path d="M2.5 5.5h10m-3-3 3 3-3 3"/><path d="M13.5 10.5h-10m3-3-3 3 3 3"/>`, ``)
	iArrR = icon(`<path d="M3 8h10m-4-4 4 4-4 4"/>`, ``)
	iArrL = icon(`<path d="M13 8H3m4-4L3 8l4 4"/>`, ``)
	iArrD = icon(`<path d="M8 2.5v9m-4-4 4 4 4-4"/><path d="M3 13.5h10"/>`, ``)
	iArrU = icon(`<path d="M8 11.5v-9m-4 4 4-4 4 4"/><path d="M3 13.5h10"/>`, ``)
	iEyeX = icon(`<path d="M1.5 8s2.5-4.5 6.5-4.5S14.5 8 14.5 8s-2.5 4.5-6.5 4.5S1.5 8 1.5 8z"/><path d="M2.5 13.5l11-11"/>`, ``)
	iFNew = icon(`<path d="M1.75 4.25h4.5l1.5 1.5h6.5v7.5H1.75z"/><path d="M8 7.75v3.5M6.25 9.5h3.5"/>`, ``)
)

// fmApp is what the App keeps of the file windows.
type fmApp struct {
	wins   map[string]*fmWin // by host id; a window that was closed is removed
	drop   *fmDropDialog     // the "upload to …" dialog of files dropped on a card
	nextID int
	// call runs an action; nil uses the registry (tests put a stand-in that works on folders of this machine).
	call func(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error)
	// recent is the folders uploads went to, per host (most recent first, at most 5); loaded once from the store.
	recent     map[string][]string
	recentRead bool
	// last is the folder each host's pane showed last (fm.lastdir), opened again with the window
	last     map[string]string
	lastRead bool
	// dock is the host whose file window is shown in the main window, at the right of the overview ("" when none: the
	// windows are windows of their own). popped is the user having taken the file window out into a window of its own:
	// the next ones open that way too, until one is brought back in.
	dock   string
	popped bool
	// dockW is the width the user dragged the docked file window to (0: all but the overview's narrowest). It lasts while
	// the window stays docked: what opens next starts from the full width again.
	dockW float32
}

// fmWin is the file window of one host. It exists from the first time it is opened or a drop queues an upload, and
// its OS window may be closed and opened again while the queue goes on.
type fmWin struct {
	app    *App
	hostID string
	win    *mygo.Window
	panes  [2]*fmPane
	focus  int // the pane last used (0 left, 1 right)
	narrow int // which pane a narrow window shows
	// narrowView: the last frame showed one pane at a time
	narrowView bool
	queue      fmQueue
	asks       []*fmAsk // questions waiting for the user, the first one shown
	input      *fmInput // a name being typed (new folder, rename)
	// copyAsk is the open "how to copy" question of a copy between two servers; directCache the recent checks
	copyAsk     *fmCopyAsk
	directCache map[string]fmDirectResult
	note        string // a line under the panes (an error of the last operation)
	noteAt      time.Time

	bar     barState
	minZoom float32
	mu      sync.Mutex // guards win against the goroutines of transfers
}

// fmBlocked says why a host's files cannot be opened now ("" when they can).
func (a *App) fmBlocked(id string) string {
	sn := a.snap(id)
	switch sn.Status {
	case monitor.NoCred:
		return tr("缺少登录凭据，先在「编辑连接信息」里补上")
	case monitor.Offline:
		if sn.AuthFail {
			return tr("服务器拒绝了登录，无法浏览文件")
		}
		return tr("主机离线，无法浏览文件")
	}
	return ""
}

// fmAlias is the alias of a host (the fs actions name servers by alias).
func (a *App) fmAlias(id string) string {
	if s, ok := a.Core.Server(id); ok {
		return s.Alias
	}
	return id
}

// fmGet returns the file window state of a host, making it when there is none.
func (a *App) fmGet(id string) *fmWin {
	if a.fm.wins == nil {
		a.fm.wins = map[string]*fmWin{}
	}
	fw := a.fm.wins[id]
	if fw == nil {
		fw = &fmWin{app: a, hostID: id}
		fw.panes[0] = newPane(fw, 0, id)
		fw.panes[1] = newPane(fw, 1, "")
		a.fm.wins[id] = fw
		fw.panes[0].start()
		fw.panes[1].start()
	}
	return fw
}

// openFiles opens (or brings to the front) the file window of a host.
func (a *App) openFiles(id string) {
	if a.denyView() {
		return
	}
	if why := a.fmBlocked(id); why != "" {
		a.toastMsg = why
		return
	}
	if _, ok := a.Core.Server(id); !ok {
		return
	}
	a.picked = id // the card or row of the host shows it is the one the window is of
	a.fmOpen(a.fmGet(id))
}

// fmOpen shows the file window of a host: in the main window, beside the overview (as the terminals are), unless the user
// took it out into a window of its own, there is one already, or this is a phone.
func (a *App) fmOpen(fw *fmWin) {
	if a.fm.dock == fw.hostID {
		return
	}
	if fw.hasWindow() || onPhone() || a.isPhone() || a.fm.popped {
		fw.show()
		return
	}
	a.fmDockOn(fw)
}

func (fw *fmWin) hasWindow() bool {
	fw.mu.Lock()
	defer fw.mu.Unlock()
	return fw.win != nil && !fw.win.IsDestroyed()
}

// fmDockOn shows the file window beside the overview. It takes the place of what is there (the terminals are set aside,
// the assistant is parked, the details and the other panels close), and the overview shrinks to its narrowest: one
// column of cards.
func (a *App) fmDockOn(fw *fmWin) {
	if a.fm.dock == fw.hostID {
		return
	}
	a.stowTerminals()
	a.takeSlot() // sets aside the file window docked now, if there is one
	a.fm.dock = fw.hostID
	a.fm.dockW = 0 // it opens as wide as it goes, not at a width dragged before
	a.slotPush("file", fw.hostID)
	if a.Win != nil {
		a.Win.Invalidate()
	}
}

// fmDocked is the file window shown beside the overview, nil when there is none.
func (a *App) fmDocked() *fmWin {
	if a.fm.dock == "" {
		return nil
	}
	return a.fm.wins[a.fm.dock]
}

// fmBeside says whether a file window is shown beside the overview.
func (a *App) fmBeside() bool { return !a.isPhone() && a.fmDocked() != nil }

// fmStow sets the docked file window aside for something that takes its place: it keeps its folders, its questions and
// its transfers, and comes back when what replaced it closes (slotstack.go).
func (a *App) fmStow() { a.fm.dock = "" }

// fmCloseDock closes the docked file window, and the window shown before it comes back. As when a window of its own is
// closed, what is transferring goes on and the questions waiting for an answer are answered no.
func (a *App) fmCloseDock() {
	fw := a.fmDocked()
	a.fm.dock = ""
	if fw == nil {
		return
	}
	fw.release()
	a.slotDrop("file", fw.hostID)
	a.slotBack()
	if a.Win != nil {
		a.Win.Invalidate()
	}
}

// release is what a file window that is neither docked nor in a window leaves behind: its questions are answered no,
// and it is forgotten unless it is still transferring.
func (fw *fmWin) release() {
	for _, q := range fw.asks {
		q.answer(fmNo)
	}
	fw.asks, fw.input = nil, nil
	if !fw.queue.active() {
		delete(fw.app.fm.wins, fw.hostID)
	}
}

// popOut takes the docked file window out into a window of its own.
func (fw *fmWin) popOut() {
	a := fw.app
	a.fm.popped = true
	wasDocked := a.fm.dock == fw.hostID
	if wasDocked {
		a.fm.dock = ""
		a.slotDrop("file", fw.hostID)
	}
	fw.show()
	if wasDocked {
		a.slotBack() // the place at the right is free: the window shown before comes back
	}
	if a.Win != nil {
		a.Win.Invalidate()
	}
}

// dockIn brings the file window of its own back into the main window. The window that asked closes inside its own frame,
// so the move runs on the main window's loop; the main window is shown and raised, since that is where it is now.
func (fw *fmWin) dockIn() {
	a := fw.app
	move := func() {
		fw.mu.Lock()
		w := fw.win
		fw.win = nil // closed() then knows the window was moved, not closed
		fw.mu.Unlock()
		a.fm.popped = false
		a.fmDockOn(fw)
		if w != nil && !w.IsDestroyed() {
			w.Close()
		}
		if a.Win != nil {
			a.Win.Show()
			a.Win.Focus()
		}
	}
	if a.Win == nil {
		move()
		return
	}
	a.Win.Update(move)
}

// shown says whether the file window is on screen: docked or in a window of its own.
func (fw *fmWin) shown() bool {
	fw.mu.Lock()
	w := fw.win
	fw.mu.Unlock()
	return w != nil || fw.app.fm.dock == fw.hostID
}

// show makes the OS window (when there is none) and brings it to the front.
func (fw *fmWin) show() {
	fw.mu.Lock()
	w := fw.win
	fw.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.Show()
		w.Focus()
		return
	}
	w = newWindow(mygo.WindowOptions{
		Title: fmt.Sprintf(tr("%s · 文件 · ServerMaster"), fw.app.fmAlias(fw.hostID)), Width: 1080, Height: 660, MinWidth: 420, MinHeight: 340,
		TitleBarStyle: mygo.TitleBarHidden, HideWindowButtons: true, StateKey: "fm",
		Content: ui.View(fw.view),
	})
	fw.mu.Lock()
	fw.win = w
	fw.mu.Unlock()
	if w != nil {
		SetWindowIcon(w)
		w.OnClosed(func() { fw.closed(w) })
		w.Show()
		w.Focus()
	}
}

// closed: the OS window went away. Transfers go on (the status bar shows them); questions waiting for an answer are
// answered no, so nothing waits for a window that is not there.
func (fw *fmWin) closed(w *mygo.Window) {
	fw.mu.Lock()
	if fw.win != w {
		fw.mu.Unlock()
		return
	}
	fw.win = nil
	fw.mu.Unlock()
	fw.release()
}

// update runs fn on the UI thread and redraws the file window and the main window (its status bar shows transfers).
func (fw *fmWin) update(fn func()) {
	fw.mu.Lock()
	w := fw.win
	fw.mu.Unlock()
	a := fw.app
	if w != nil && !w.IsDestroyed() {
		w.Update(func() {
			fn()
			if a.Win != nil {
				a.Win.Invalidate()
			}
		})
		return
	}
	a.update(fn)
}

// invalidate redraws the window after a change made on the UI thread.
func (fw *fmWin) invalidate() {
	fw.mu.Lock()
	w := fw.win
	fw.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.Invalidate()
		return
	}
	if fw.app.fm.dock == fw.hostID && fw.app.Win != nil {
		fw.app.Win.Invalidate()
	}
}

// fmCall runs an fs action and returns its data.
func (a *App) fmCall(ctx context.Context, c actions.Caller, name string, args map[string]any) (map[string]any, error) {
	if a.fm.call != nil {
		return a.fm.call(ctx, c, name, args)
	}
	raw, _ := json.Marshal(args)
	res, err := a.actionRegistry().Call(ctx, c, name, raw)
	m := map[string]any{}
	if res.Data != nil {
		b, _ := json.Marshal(res.Data)
		_ = json.Unmarshal(b, &m)
	}
	return m, err
}

// caller is how the window calls actions: the click approves, and what the action marks as needing a second look is
// asked in the window.
func (fw *fmWin) caller(progress func(actions.Progress)) actions.Caller {
	return fw.callerAgreed(progress, false)
}

// callerAgreed is caller for a transfer whose direct copy the user agreed to in the copy method question: that
// agreement is the approval of the agent forwarding (asked anyway when the target is risky for another reason).
func (fw *fmWin) callerAgreed(progress func(actions.Progress), direct bool) actions.Caller {
	return actions.Caller{Source: "gui", Progress: progress, Approve: func(ctx context.Context, r actions.Request) error {
		if direct && r.Action.Name() == "fs.copy" && r.Preview != nil && r.Preview.CopyMode == "direct" && r.Preview.PathRisk != "high" {
			return nil
		}
		if !fmNeedsAsk(r) {
			return nil
		}
		return fw.ask(ctx, fmAskFromRequest(r))
	}}
}

// fmNeedsAsk: deletes always; otherwise what the action marks (system folders, key files, root, authorized_keys).
// Overwrites were asked in the conflict question already.
func fmNeedsAsk(r actions.Request) bool {
	if r.Action.Name() == "fs.delete" {
		return true
	}
	return r.Preview != nil && (r.Preview.PathRisk == "high" || r.Preview.AlwaysAsk)
}

// fmErrText is a short line for an error of an fs action.
func fmErrText(err error) string {
	switch actions.Code(err) {
	case "exists":
		return tr("目标已存在同名项")
	case "not_found":
		return tr("文件或文件夹不存在")
	case "permission":
		return tr("没有权限（可以用有权限的账户登录）")
	case "cancelled":
		return tr("已取消")
	case "denied":
		return tr("没有确认，未执行")
	}
	if errors.Is(err, context.Canceled) {
		return tr("已取消")
	}
	msg := err.Error()
	for _, p := range []string{"not_permitted: ", "bad arguments: ", "this caller is not allowed to do this: "} {
		msg = strings.TrimPrefix(msg, p)
	}
	return shortErr(msg)
}

// say shows a line under the panes for a while.
func (fw *fmWin) say(msg string) {
	fw.note, fw.noteAt = msg, time.Now()
}

// fmNarrowWidth is the window width under which one pane shows at a time.
const fmNarrowWidth = 720

func (fw *fmWin) view(c *ui.Context) {
	defer fw.viewGuard()
	a := fw.app
	tk := a.tokens()
	a.setUITheme(c, tk)
	fw.mu.Lock()
	w0 := fw.win
	fw.mu.Unlock()
	syncMinSize(c, w0, 420, 340, &fw.minZoom)
	c.SetMenuPresentation(ui.PopoverMenus)
	w, _ := c.Size()
	fw.backKey(c)
	ui.Column(c).Fill().Background(tk.Win).Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() {
		a.glassBackdrop(c, tk) // the panes and bars are glass when the look is on: the backdrop is what they show
		fw.body(c, tk, w, false)
	})
	sw, sh := safeSize(c)
	fw.dialogs(c, tk, sw, sh)
}

// fmDockMin is the narrowest the docked file window goes: the main window cannot be made narrower than the overview's
// minimum plus this. It holds both panes whole (340 each, the padding and the gap between), so the two never fall back
// to one at a time and the copy buttons of the bar are always there.
const fmDockMin = fmNarrowWidth + 4 // the border of the dock and some air

// fmDockWidth is what the docked file window takes of a main window total wide: all but the overview's narrowest (one
// column of cards).
func (a *App) fmDockWidth(total float32) float32 {
	most := max(fmDockMin, total-minMainW)
	if a.fm.dockW > 0 {
		return clampF(a.fm.dockW, fmDockMin, most)
	}
	return most
}

// fullDockW is the width a panel takes at the right of the main window when it opens: all but the overview's narrowest
// (0 when the window is too narrow for a panel beside the overview, or on a phone). It is the same for the terminals, the
// assistant, the file window and the other sheets, so the overview is as wide beside each of them.
func (a *App) fullDockW() float32 {
	w := a.sizes().winW
	if w < layout.DockBreakpoint || a.isPhone() {
		return 0
	}
	return w - minMainW
}

// fmDockView is the file window beside the overview in the main window (its questions are drawn by the main view,
// fmDialogs).
func (a *App) fmDockView(c *ui.Context, tk *Tokens, total float32) {
	fw := a.fmDocked()
	if fw == nil {
		return
	}
	w := a.fmDockWidth(total)
	ui.Column(c.Key("fm-dock")).Width(w).Shrink(0).Background(tk.Win).BorderWidth(0, 0, 0, 1).BorderColor(tk.Line).
		Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() {
		defer fw.viewGuard()
		// the divider between the overview and the file window: left makes the file window wider, right narrower
		d, reset := a.grip(c, tk, "grip-fm", tr("拖动调整文件窗口宽度，双击恢复"), true, func(e ui.Element) ui.Element {
			return e.Absolute().Left(0).Top(0).Bottom(0).Width(gripSize)
		})
		switch {
		case reset:
			a.fm.dockW = 0
		case d != 0:
			a.fm.dockW = clampF(w-d, fmDockMin, max(fmDockMin, total-minMainW))
		}
		fw.body(c, tk, w-1, true)
	})
}

// fmDialogs draws the questions of the docked file window over the main window.
func (a *App) fmDialogs(c *ui.Context, tk *Tokens) {
	if fw := a.fmDocked(); fw != nil && !a.isPhone() {
		sw, sh := safeSize(c)
		fw.dialogs(c, tk, sw, sh)
	}
}

// body is what the file window shows under its title bar, w wide: in a window of its own, or beside the overview.
func (fw *fmWin) body(c *ui.Context, tk *Tokens, w float32, embedded bool) {
	if fw.note != "" && time.Since(fw.noteAt) > 8*time.Second {
		fw.note = ""
	}
	narrow := w < fmNarrowWidth
	fw.narrowView = narrow
	fw.titleBar(c, tk, w, embedded)
	if narrow {
		ui.Row(c.Key("fm-seg")).Padding(8, 12, 0, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			labels := []string{fw.panes[0].title(), fw.panes[1].title()}
			if ui.Segmented(c, &fw.narrow, labels...).FillEqually().Grow(1).Changed() {
				fw.focus = fw.narrow
			}
		})
	}
	ui.Row(c.Key("fm-panes")).Grow(1).Basis(0).MinHeight(0).Padding(10, 12, 8, 12).Gap(8).AlignItems(ui.Stretch).Children(func() {
		if narrow {
			fw.panes[fw.narrow].width = w - 24
			fw.panes[fw.narrow].view(c, tk, true)
			return
		}
		pw := (w - 24 - 8) / 2 // the divider between them is at the middle of the window, where the copy buttons of the bar are
		fw.panes[0].width, fw.panes[1].width = pw, pw
		fw.panes[0].view(c, tk, false)
		fw.panes[1].view(c, tk, false)
	})
	if narrow {
		src := fw.panes[fw.narrow]
		ui.Row(c.Key("fm-narrow-copy")).Padding(0, 12, 6, 12).Gap(8).AlignItems(ui.Center).Children(func() {
			n := len(src.chosen())
			if src.drives() || fw.panes[1-fw.narrow].drives() {
				n = 0
			}
			lbl := fmt.Sprintf(tr("复制到「%s」"), fw.panes[1-fw.narrow].title())
			b := accentButton(c, tk, lbl, iXfer)
			if n == 0 {
				b.Disabled(true).Opacity(0.5)
			}
			if b.Clicked() && n > 0 {
				fw.copySel(fw.narrow)
			}
			ui.Spacer(c)
		})
	}
	if fw.note != "" {
		ui.Row(c.Key("fm-note")).Padding(0, 12, 6, 12).Children(func() {
			ui.Text(c, fw.note).FontSize(12).TextColor(tk.Bad).MaxLines(2).Selectable().Transition(popIn())
		})
	}
	fw.queueView(c, tk, w)
}

// titleBar is the bar at the top of the file window: the host, the copy buttons at the middle of the window (where the
// divider between the panes is: one at each side of it), and at the right end the button that takes the window out of the
// main window or brings it back in, with the close button (the window's own buttons, in a window).
func (fw *fmWin) titleBar(c *ui.Context, tk *Tokens, w float32, embedded bool) {
	a := fw.app
	bar := ui.Row(c.Key("fm-bar")).Height(40).Shrink(0).Padding(0, 8, 0, 8).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(tk.Line)
	if !embedded {
		bar.DragWindow()
	}
	a.surface(bar, tk)
	fw.mu.Lock()
	fw.bar.win = fw.win
	win := fw.win
	fw.mu.Unlock()
	if !embedded {
		a.bar = &fw.bar
	}
	middle := w >= fmNarrowWidth
	bar.Children(func() {
		// the two ends have the same share of what is left, so what is between them stays at the middle of the bar
		left := ui.Row(c.Key("fm-bar-l")).Gap(8).AlignItems(ui.Center).MinWidth(0)
		if middle {
			left.Grow(1).Basis(0)
		} else {
			left.Grow(1)
		}
		left.Children(func() {
			if onPhone() { // a phone has no window to minimize or close: the arrow does what the back key does
				if a.iconButton(c, tk, iLeft, "", tr("返回"), false, 0).Clicked() {
					fw.back()
				}
			}
			ui.Icon(c, iFolder).FontSize(16).TextColor(tk.Accent).Margin(0, 0, 0, 6)
			ui.Text(c, a.fmAlias(fw.hostID)).FontWeight(650).SingleLine().Shrink(1).MinWidth(0)
			ui.Text(c, tr("文件")).TextColor(tk.Muted).SingleLine().Shrink(0)
		})
		if middle {
			fw.copyButtons(c, tk)
		}
		right := ui.Row(c.Key("fm-bar-r")).Gap(titleBarGap).AlignItems(ui.Center).Justify(ui.End).Shrink(0)
		if middle {
			right.Grow(1).Basis(0)
		}
		right.Children(func() {
			switch {
			case onPhone():
			case embedded:
				fw.popOutButton(c, tk)
				if fw.closeDockButton(c, tk).Clicked() {
					a.fmCloseDock()
				}
			default:
				fw.dockInButton(c, tk)
				if win != nil {
					windowControls(c, tk, win, tk.Muted, tk.Sunken)
				}
			}
		})
	})
	a.bar = nil
}

// barButton is an icon button of the file window's bar.
func (fw *fmWin) barButton(c *ui.Context, tk *Tokens, svg *ui.SVG, tip string) ui.Element {
	b := ui.ButtonBase(c).Size(titleBtnSize, titleBtnSize).Radius(6).Center().Cursor(ui.CursorPointer).Tooltip(tip).Label(tip)
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() { ui.Icon(c, svg).FontSize(14).TextColor(tk.Muted) })
	return b
}

func (fw *fmWin) popOutButton(c *ui.Context, tk *Tokens) {
	if fw.barButton(c, tk, iExternal, tr("弹出为独立窗口")).Clicked() {
		fw.popOut()
	}
}

func (fw *fmWin) dockInButton(c *ui.Context, tk *Tokens) {
	if fw.bar.clicked(fw.barButton(c, tk, iDockIn, tr("嵌入应用窗口"))) {
		fw.dockIn()
	}
}

func (fw *fmWin) closeDockButton(c *ui.Context, tk *Tokens) ui.Element {
	return fw.barButton(c, tk, iX, tr("关闭文件窗口"))
}

// copyButtons are the two copy buttons, one each side of the middle of the bar: the left one copies to the left pane,
// the right one to the right pane.
func (fw *fmWin) copyButtons(c *ui.Context, tk *Tokens) {
	ui.Row(c.Key("fm-copy")).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
		for _, d := range []struct {
			from int
			svg  *ui.SVG
			tip  string
		}{{1, iArrL, tr("复制到左侧")}, {0, iArrR, tr("复制到右侧")}} {
			n := len(fw.panes[d.from].chosen())
			if fw.panes[d.from].drives() || fw.panes[1-d.from].drives() {
				n = 0 // drives are not copied, and nothing is copied among them
			}
			b := ui.ButtonBase(c.Key(fmt.Sprintf("mid-%d", d.from))).Size(titleBtnSize, titleBtnSize).Radius(8).Center().Border(1, tk.Line).
				Tooltip(d.tip).Label(d.tip).Cursor(ui.CursorPointer)
			col := tk.Faint
			if n > 0 {
				col = tk.Accent
				if b.Hovered() {
					b.Background(tk.AccentWeak)
				}
			} else {
				b.Disabled(true)
			}
			b.Children(func() { ui.Icon(c, d.svg).FontSize(15).TextColor(col) })
			if b.Clicked() && n > 0 {
				fw.copySel(d.from)
			}
		}
	})
}

// --- questions

type fmAnswer int

const (
	fmNo fmAnswer = iota
	fmYes
	fmOverwrite
	fmSkip
	fmRename
)

// fmAsk is a question shown in the window: a confirmation (title, text, notes) or a name conflict.
type fmAsk struct {
	title, text string
	notes       []string
	yes         string // the label of the button that goes ahead
	danger      bool
	conflict    bool // overwrite / skip / rename
	more        int  // conflict: how many more conflicts follow (for "do the same for the rest")
	all         bool
	ch          chan fmAnswer
	done        bool
}

func (q *fmAsk) answer(v fmAnswer) {
	if q.done {
		return
	}
	q.done = true
	q.ch <- v
}

func fmAskFromRequest(r actions.Request) *fmAsk {
	q := &fmAsk{title: tr("请确认"), text: r.Describe, yes: tr("继续"), danger: true}
	if r.Action.Name() == "fs.delete" {
		q.title, q.yes = tr("确认删除"), tr("删除")
	}
	if r.Preview != nil {
		q.notes = r.Preview.Notes
	}
	return q
}

// ask shows a question and waits for the answer (from a goroutine); the call's cancel answers no.
func (fw *fmWin) ask(ctx context.Context, q *fmAsk) error {
	q.ch = make(chan fmAnswer, 1)
	fw.update(func() {
		fw.mu.Lock()
		open := fw.win != nil || fw.app.fm.wins[fw.hostID] == fw
		fw.mu.Unlock()
		if !open {
			q.answer(fmNo)
			return
		}
		fw.asks = append(fw.asks, q)
		if !fw.shown() && fw.app.Win != nil {
			fw.app.fmOpen(fw) // a question needs the window
		}
	})
	select {
	case v := <-q.ch:
		if v == fmYes {
			return nil
		}
		return actions.ErrDenied
	case <-ctx.Done():
		fw.update(func() { q.answer(fmNo) })
		return ctx.Err()
	}
}

// askNow shows a question from the UI thread; then runs with the answer.
func (fw *fmWin) askNow(q *fmAsk, then func(v fmAnswer, all bool)) {
	q.ch = make(chan fmAnswer, 1)
	fw.asks = append(fw.asks, q)
	go func() {
		v := <-q.ch
		fw.update(func() { then(v, q.all) })
	}()
}

func (fw *fmWin) dialogs(c *ui.Context, tk *Tokens, w, h float32) {
	// answered questions go
	for len(fw.asks) > 0 && fw.asks[0].done {
		fw.asks = fw.asks[1:]
	}
	if fw.input != nil {
		fw.inputDialog(c, tk, w)
		return
	}
	if fw.copyAsk != nil {
		fw.copyModeDialog(c, tk, w)
		return
	}
	if len(fw.asks) == 0 {
		return
	}
	q := fw.asks[0]
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			q.answer(fmNo)
			fw.invalidate()
			return
		}
		back.Children(func() {
			fw.claimBack(c)
			fw.app.dialogSurface(ui.Column(c.Key("fm-ask")).Width(min(440, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, q.title).FontWeight(650).FontSize(15)
				ui.Text(c, q.text).FontSize(12.5).Wrap().Selectable()
				for i, n := range q.notes {
					ui.Row(c.Key(fmt.Sprintf("n%d", i))).Gap(6).AlignItems(ui.Start).Children(func() {
						ui.Icon(c, iInfo).FontSize(13).TextColor(tk.Warn).Margin(2, 0, 0, 0)
						ui.Text(c, n).FontSize(12).TextColor(tk.Muted).Wrap().Grow(1).Basis(0)
					})
				}
				if q.conflict && q.more > 0 {
					ui.Checkbox(c, &q.all, fmt.Sprintf(tr("其余 %d 个冲突也这样处理"), q.more)).FontSize(12.5)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Wrap().Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						q.answer(fmNo)
					}
					if q.conflict {
						if smallButton(c, tk, tr("跳过"), nil).Clicked() {
							q.answer(fmSkip)
						}
						if smallButton(c, tk, tr("保留两者"), nil).Tooltip(tr("新的一份改名为「名称 (1)」")).Clicked() {
							q.answer(fmRename)
						}
						if dangerButton(c, tk, tr("覆盖"), true).Clicked() {
							q.answer(fmOverwrite)
						}
						return
					}
					if q.danger {
						if dangerButton(c, tk, q.yes, true).Clicked() {
							q.answer(fmYes)
						}
					} else if accentButton(c, tk, q.yes, nil).Clicked() {
						q.answer(fmYes)
					}
				})
			})
		})
	})
}

// fmInput is a name being typed: a new folder, or a new name.
type fmInput struct {
	title, label, value, err string
	ok                       func(name string) string // returns an error to show, "" when done
}

func (fw *fmWin) inputDialog(c *ui.Context, tk *Tokens, w float32) {
	in := fw.input
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			fw.input = nil
			return
		}
		back.Children(func() {
			fw.claimBack(c)
			fw.app.dialogSurface(ui.Column(c.Key("fm-input")).Width(min(400, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, in.title).FontWeight(650).FontSize(15)
				field := ui.TextInput(c.Key("fm-name"), &in.value).Placeholder(in.label).FillWidth().AutoFocus()
				errorBox(c, tk, in.err)
				submit := field.Submitted()
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						fw.input = nil
					}
					if accentButton(c, tk, tr("确定"), nil).Clicked() {
						submit = true
					}
				})
				if submit && fw.input == in {
					name := strings.TrimSpace(in.value)
					if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
						in.err = tr("名称不能为空，也不能含有 / 或 \\")
						return
					}
					if e := in.ok(name); e != "" {
						in.err = e
						return
					}
					fw.input = nil
				}
			})
		})
	})
}
