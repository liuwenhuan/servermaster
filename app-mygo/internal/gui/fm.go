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
	fw := a.fmGet(id)
	fw.show()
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
	for _, q := range fw.asks {
		q.answer(fmNo)
	}
	fw.asks, fw.input = nil, nil
	if !fw.queue.active() {
		delete(fw.app.fm.wins, fw.hostID)
	}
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
	if fw.note != "" && time.Since(fw.noteAt) > 8*time.Second {
		fw.note = ""
	}
	narrow := w < fmNarrowWidth
	fw.narrowView = narrow
	fw.backKey(c)
	ui.Column(c).Fill().Background(tk.Win).Font(fontUI).FontSize(13).TextColor(tk.Fg).Children(func() {
		a.glassBackdrop(c, tk) // the panes and bars are glass when the look is on: the backdrop is what they show
		fw.titleBar(c, tk)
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
			pw := (w - 24 - 36 - 16) / 2
			fw.panes[0].width, fw.panes[1].width = pw, pw
			fw.panes[0].view(c, tk, false)
			fw.middle(c, tk)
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
	})
	sw, sh := safeSize(c)
	fw.dialogs(c, tk, sw, sh)
}

func (fw *fmWin) titleBar(c *ui.Context, tk *Tokens) {
	a := fw.app
	bar := ui.Row(c.Key("fm-bar")).Height(40).Shrink(0).Padding(0, 6, 0, 12).Gap(8).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).DragWindow()
	a.surface(bar, tk)
	fw.mu.Lock()
	fw.bar.win = fw.win
	w := fw.win
	fw.mu.Unlock()
	a.bar = &fw.bar
	bar.Children(func() {
		if onPhone() { // a phone has no window to minimize or close: the arrow does what the back key does
			if a.iconButton(c, tk, iLeft, "", tr("返回"), false, 0).Clicked() {
				fw.back()
			}
		}
		ui.Icon(c, iFolder).FontSize(16).TextColor(tk.Accent)
		ui.Text(c, a.fmAlias(fw.hostID)).FontWeight(650).SingleLine().Shrink(1).MinWidth(0)
		ui.Text(c, tr("文件")).TextColor(tk.Muted).SingleLine().Shrink(0)
		ui.Spacer(c)
		if w != nil && !onPhone() {
			windowControls(c, tk, w, tk.Muted, tk.Sunken)
		}
	})
	a.bar = nil
}

// middle is the column of copy buttons between the panes.
func (fw *fmWin) middle(c *ui.Context, tk *Tokens) {
	ui.Column(c.Key("fm-mid")).Width(36).Shrink(0).Gap(8).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		for _, d := range []struct {
			from int
			svg  *ui.SVG
			tip  string
		}{{0, iArrR, tr("复制到右侧")}, {1, iArrL, tr("复制到左侧")}} {
			n := len(fw.panes[d.from].chosen())
			if fw.panes[d.from].drives() || fw.panes[1-d.from].drives() {
				n = 0 // drives are not copied, and nothing is copied among them
			}
			b := ui.ButtonBase(c.Key(fmt.Sprintf("mid-%d", d.from))).Size(32, 32).Radius(8).Center().Border(1, tk.Line).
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
		if fw.win == nil && fw.app.Win != nil {
			fw.show() // a question needs the window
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
