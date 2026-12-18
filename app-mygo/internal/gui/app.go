// Package gui is the mygo native interface (design: spec/design/vpsmaster-design-v5.html).
package gui

import (
	"context"
	"log"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vpsmaster/app-mygo/internal/nettest"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/geoip"
	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// ThemeMode is the user's appearance choice.
type ThemeMode int

const (
	ThemeSystem ThemeMode = iota
	ThemeLight
	ThemeDark
)

// App is the state of the main window. All fields are touched on the main thread only,
// except pending, which monitor goroutines fill and flush() drains.
type App struct {
	termPopped bool      // the user took the terminals out into a window of their own: they open that way until brought back in
	slots      []slotRef // the windows at the right, in the order they were shown (slotstack.go)
	Core       *core.Core
	Win        *mygo.Window
	bar        *barState // the bar being drawn (nil outside title bars)
	mainBar    barState

	upd      updUI         // the updater: the settings page and the update window (update.go)
	result   *resultDialog // the result window of a command that reports a result (Xray, …)
	nextChat string        // a stored assistant conversation the next panel opens
	outWrap  bool          // shell output wraps long lines (off: it scrolls sideways)
	outBig   *bigOutput
	dseries  *detailSeries   // memory and network history of the open detail
	rdpHelp  *rdpHelpDialog  // "install a remote desktop client" help of the RDP button
	delHost  *delHostDialog  // the "delete host" confirmation of the host menu
	agt      agentUI         // the host monitoring service: cached states, the history sidebar, its windows
	agent    agentAPI        // the service backend; nil uses the Core (tests put a stand-in)
	px       proxyBackend    // the proxy service; nil = none yet (proxy_gui_api.go; tests put a stand-in)
	pxg      pxgState        // the proxy page: tests, the edit window
	newGrp   *newGroupDialog // the "new group" window of the group picker
	files    fileBackend     // the assistant's file service; nil uses fgCore (files_core.go)
	fgOnce   sync.Once
	fgd      *fgDropBar    // the strip that asks what to do with files dropped on the window
	ig       *igFlow       // the import window of a dropped file (import_gui_flow.go)
	igs      igService     // the import service; nil uses the actions (tests put a stand-in)
	plug     pluginBackend // the plug-in manager; nil uses the real one when there is one (plugin_gui_api.go; tests put a stand-in)
	pg       pguiApp       // the plug-in windows: import, risk question, backup choice
	fm       fmApp         // the file windows (one per host), their transfer queues and the drop-on-card dialog (fm.go)

	geoLookup func(ctx context.Context, host string) (geoip.Info, error) // IP database; nil = geoip.Lookup

	servers []store.Server
	snaps   map[string]monitor.Snapshot
	groups  []string

	groupIdx int        // 0 = all, i = groups[i-1] (grouping by group)
	groupBy  groupby.By // how the home page groups hosts: group, country or provider (groupby.go)
	catSel   string     // the country / provider the picker shows, when catOn (grouping by country or provider)
	catOn    bool
	byOrder  map[string][]string // remembered orders of sections and hosts per way of grouping, by setting key (groupby.go)
	listView bool
	listSort map[string]listSort // per group: the column its list is sorted by
	attnOpen bool                // the 需要处理 list is expanded
	attn     attnUI              // 已处理 / 忽略 decisions of that list (attention_state.go)
	sel      map[string]bool
	menuFor  string

	detail  string        // server id of the open detail sheet
	form    *serverForm   // add/edit sheet; shown instead of the detail when set
	batch   *batchSheet   // the command panel shown (or minimized); stays alive while it runs
	batches []*batchSheet // every command panel of this session, oldest first, kept per target set (cmdhist.go)
	// batchExec replaces the SSH execution of the command panel (tests); with it set targets are not resolved.
	batchExec jobs.Exec
	settings  *settingsSheet
	ai        *aiPanel
	aiParked  map[string]*aiPanel // assistants set aside while they wait for the user (or still work), by scope key
	Secrets   core.Secrets        // the keychain: model API keys
	// newSession builds assistant sessions; nil uses the default provider (tests inject scripted models).
	newSession   func(ctx context.Context, sc assistant.Scope, term assistant.Terminal) (aiSession, aiInfo, error)
	themeMode    ThemeMode
	textScale    float32            // 字体大小倍率（fontprefs.go）
	textScaleSet bool               // 用户存过这个设置
	minZoom      float32            // the zoom the window's minimum size was last set for (fontlay_b.go)
	glass        int                // liquid glass look: glassOff, glassRegular or glassClear
	glassLast    int                // the level the quick toggle returns to
	th           monitor.Thresholds // alert thresholds (percent)
	pollSec      int                // user-chosen background poll interval; 0 = as started
	groupOrder   []string           // saved tab order
	groupExtra   []string           // groups created by the user that have no server yet
	systemDark   bool
	picked       string              // the host last clicked, or opened from its buttons: it carries a bar (markBar)
	scrollHost   string              // the host to bring to the middle of the list (hostscroll.go)
	hold         holdState           // the press on a card on a phone (reorder.go)
	barStyle     mygo.BarStyle       // the system bars' icon colour last asked for (phonebars.go)
	setBars      func(mygo.BarStyle) // tests catch the request; nil asks the system
	themeAnimAt  time.Time

	// M3/M4: network tests, billing and traffic.
	svc      guiServices
	test     *testPanel              // the visible network-test panel
	tests    map[string]*testPanel   // retained by target set, independent of the visible panel
	repsrc   []nettest.RepSourceInfo // reputation sources as the core last listed them
	repsrcAt time.Time
	ipsum    map[string]ipSummary // newest IP reputation / media result per server (host detail line)
	bill     *billPanel
	billSum  billSummary // totals for the title bar; refreshed by refreshBilling
	fxBusy   bool        // exchange rates are being fetched (立即更新, or in the background because they were due)
	fxMsg    string      // the result of the last 立即更新 (settings page)
	billErr  string
	billByID map[string]billRow

	trafficCache        map[string]trafficInfo // usage for the cards; refreshed when snapshots arrive
	netCache            map[string]netEntry    // the 三网 rows of the cards (see cardnet.go)
	netRun              map[string]bool        // hosts whose three-carrier tests are running (started from a card)
	cardNet             bool                   // the 三网 table is on (off until the user confirms it in the settings)
	safeTop, safeBottom float32                // how far the system bars (and the keyboard) cover the window: the root keeps inside them, the overlays must too
	safeLeft, safeRight float32                // the same at the sides (landscape, a cutout)
	viewMode            atomic.Bool            // 查看 mode: only looking (see mode.go); read by the assistant's goroutines too
	modeAsk             *modeAsk               // the question the mode button waits on
	modeFails           int
	modeLockedUntil     time.Time
	modeLoaded          bool
	modeForm            *modeForm // the typing in the 管理模式 block of the settings
	netConfirm          bool      // the dialog that asks before the 三网 switch is turned on
	cal                 *calState
	shr                 *shareState // the share dialog, above everything
	ext                 *extState   // external access: action registry, audit trail, control channel, questions (see extS)
	extOnce             sync.Once
	fnow                time.Time // frame time of the last build, for updates that run between frames
	toastMsg            string    // shown (once) by the next build

	terms            *TermWindow
	keptReg          keptRegistry // the tmux sessions the open terminal tabs run in (termlink.go)
	dnd              *dndState    // a card or group being dragged
	dndUntil         time.Time    // clicks are not taken until then (the drop that just ended)
	landed           map[string]bool
	rects, rectsPrev map[string]ui.Rect // card bounds, this frame and last
	heads, headPrev  map[string]ui.Rect // group header bounds (list mode)
	bodies, bodyPrev map[string]ui.Rect // bounds of a section's table or card grid, below its header (drop targets)
	wasMax           bool               // the window was maximized at the last frame
	maximized        func() bool        // tests say whether the window is maximized
	geom             winGeom            // the main window's bounds and screen; tests replace it (termdock_grow.go)
	winZoom          float32            // the interface zoom of the last frame
	minW             int                // the minimum width (layout units) last set: wider while terminals are docked
	lastMainW        float32            // the overview's width at the last frame (keeps the docked host in the middle while it changes)
	ovView           ui.Rect            // the overview's scroll area, as laid out last
	lastWinH         float32            // the window's height at the last frame
	lastOvW, lastOvH float32            // the list's size at the last frame
	lastDocked       string             // the host beside the panel at the last frame
	centerUntil      time.Time          // the host stays centered until then (the overview's size changed shortly before)
	centerID         string             // the host whose card or row is lined up in the middle of the overview this frame
	recon            map[string]*reconState
	reconnectFn      func(id string) bool // drops the connection and polls again; says whether a poll was already running (tests replace it)

	mu      sync.Mutex
	pending map[string]monitor.Snapshot
	dirty   bool

	// isDark lets tests pin the system appearance; nil uses mygo.Theme.IsDark.
	isDark func() bool
	// openURL lets tests capture URLs; nil uses mygo.Shell.OpenExternal.
	openURL func(string) error
	// testUpdate receives main-thread work from goroutines when there is no window (tests).
	testUpdate func(func())
	// openDialog/saveDialog let tests answer the native file dialogs; nil uses mygo.Dialog.
	openDialog func() string
	saveDialog func(name string) string
	// psz is what the user dragged the docked panels and the assistant's input to (panelsize.go).
	psz panelSizes
	// notify shows a system notification; nil uses mygo notifications.
	notify func(id, title, body string)
	// img is the pictures of the assistant's conversations: the open viewer, downloaded pictures (aiimg.go).
	img imgState
	// mdReveal is the session whose answer markdownView is drawing (nil elsewhere): see netImageCard.
	mdReveal mdRevealer
}

// New builds the app state. Call Load before showing the window.
func New(c *core.Core) *App {
	return &App{Core: c, svc: newCoreServices(c), th: monitor.Thresholds{CPU: thresholds.CPUWarn, Mem: thresholds.MemWarn, Disk: defaultDiskWarn}, snaps: map[string]monitor.Snapshot{}, sel: map[string]bool{}, pending: map[string]monitor.Snapshot{}}
}

// Push queues a monitor snapshot; safe from any goroutine.
func (a *App) Push(s monitor.Snapshot) {
	a.mu.Lock()
	a.pending[s.ID] = s
	a.dirty = true
	a.mu.Unlock()
}

// Pump flushes queued snapshots into the view at most every d. Runs until ctx ends.
func (a *App) Pump(ctx context.Context, d time.Duration) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.mu.Lock()
			if !a.dirty {
				a.mu.Unlock()
				continue
			}
			batch := a.pending
			a.pending, a.dirty = map[string]monitor.Snapshot{}, false
			a.mu.Unlock()
			if a.Win != nil {
				a.Win.Update(func() { a.apply(batch) })
			}
		}
	}
}

func (a *App) apply(batch map[string]monitor.Snapshot) {
	ids := make([]string, 0, len(batch))
	for id := range batch {
		ids = append(ids, id)
	}
	a.refreshTraffic(ids...)
	for id, s := range batch {
		prev, seen := a.snaps[id]
		a.snaps[id] = s
		a.reconnectSeen(id, s)
		if !seen || prev.Status == s.Status {
			continue
		}
		name := id
		if sv, ok := a.Core.Server(id); ok {
			name = sv.Alias
		}
		switch {
		case s.Status == monitor.Offline:
			a.sendNotification(id, name+tr(" 离线"), shortErr(s.Err))
		case prev.Status == monitor.Offline && (s.Status == monitor.OK || s.Status == monitor.Warn):
			a.sendNotification(id, name+tr(" 已恢复"), tr("SSH 重新连上了"))
		}
	}
}

func (a *App) sendNotification(id, title, body string) {
	if a.notify != nil {
		a.notify(id, title, body)
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{ID: "status-" + id, Title: title, Body: body})
	n.OnClick(func() {
		if a.Win != nil {
			a.Win.Update(func() { a.openDetail(id) })
			a.Win.Show()
			a.Win.Focus()
		}
	})
	go func() {
		if err := n.Show(); err != nil {
			log.Printf("notification: %v", err)
		}
	}()
}

// Load reads servers and groups from the store and starts monitoring.
func (a *App) Load(ctx context.Context) error {
	if a.svc == (guiServices{}) {
		a.svc = newCoreServices(a.Core) // main builds the App before the Core
	}
	if cb, ok := a.svc.billing.(*coreBilling); ok && cb.act == nil {
		cb.act = a.formActionCtx
	}
	a.loadPrefs()
	a.followSystemLanguage()
	a.watchNetwork()
	list, err := a.Core.Reload(ctx)
	if err != nil {
		return err
	}
	a.setServers(list)
	a.refreshBilling()
	a.refreshTraffic()
	a.syncControl() // opens the control channel for MCP and the command line when the user turned it on
	return nil
}

func (a *App) setServers(list []store.Server) {
	a.servers = list
	seen := map[string]bool{}
	var names []string
	for _, s := range list {
		g := groupOf(s)
		if !seen[g] {
			seen[g] = true
			names = append(names, g)
		}
	}
	for _, g := range a.groupExtra {
		if !seen[g] {
			seen[g] = true
			names = append(names, g)
		}
	}
	cur := a.currentGroup()
	a.groups = orderGroups(names, a.groupOrder)
	if cur != "" {
		a.groupIdx = slices.Index(a.groups, cur) + 1 // 0 (all) when the group is gone
	}
	for id := range a.sel {
		if _, ok := a.Core.Server(id); !ok {
			delete(a.sel, id)
		}
	}
}

func groupOf(s store.Server) string {
	if s.Group == "" {
		return ungrouped
	}
	return s.Group
}

func (a *App) snap(id string) monitor.Snapshot {
	if s, ok := a.snaps[id]; ok {
		return s
	}
	return monitor.Snapshot{ID: id, Status: monitor.Unknown}
}

// visible lists servers of the current group filter, grouped in display order.
func (a *App) visible() map[string][]store.Server {
	out := map[string][]store.Server{}
	cur, picked := a.catCurrent()
	for _, s := range a.orderedServers() {
		g := a.catOf(s)
		if picked && g != cur {
			continue
		}
		out[g] = append(out[g], s)
	}
	return out
}

func (a *App) dark() bool {
	switch a.themeMode {
	case ThemeLight:
		return false
	case ThemeDark:
		return true
	}
	return a.systemDark
}

func (a *App) tokens() *Tokens {
	if a.dark() {
		return &dark
	}
	return &light
}

func (a *App) open(url string) {
	f := a.openURL
	if f == nil {
		f = mygo.Shell.OpenExternal
	}
	go func() {
		if err := f(url); err != nil {
			log.Printf("open %s: %v", url, err)
		}
	}()
}

// openExternal opens a link with the device's default application and says whether it could (the actions use it).
func (a *App) openExternal(url string) error {
	f := a.openURL
	if f == nil {
		f = mygo.Shell.OpenExternal
	}
	return f(url)
}

// backHasWork says whether the main window has something the Escape / back key would close: a drag, the settings, a panel
// that is docked (a covering panel and the terminals have shortcuts of their own) or a selection.
func (a *App) backHasWork(w float32) bool {
	return a.dnd != nil && a.dnd.started && !a.dnd.cancelled || a.settings != nil || a.termsDocked() && a.isPhone() ||
		a.panelOpen() && (w >= layout.DockBreakpoint || a.isPhone()) || len(a.sel) > 0
}

// View is the main window's view.
func (a *App) View(c *ui.Context) {
	if a.isDark != nil {
		a.systemDark = a.isDark()
	} else {
		a.systemDark = mygo.Theme.IsDark()
	}
	tk := a.tokens()
	a.syncSystemBars()
	a.setUITheme(c, tk)
	a.winZoom = c.Zoom()
	if mw := a.mainMinWidth(); mw != a.minW || a.winZoom != a.minZoom {
		a.applyMinSizeFor(mw) // grows with the zoom (fontlay_b.go), and while terminals are docked (termdock_grow.go)
	}
	c.SetMenuPresentation(ui.PopoverMenus)
	w, h := c.Size()
	a.sizes().winW = w
	a.safeTop, a.safeRight, a.safeBottom, a.safeLeft = c.SafeArea()
	a.noteDockGrowth(w)
	a.fnow = c.Now()
	if a.toastMsg != "" {
		c.Toast(a.toastMsg)
		a.toastMsg = ""
	}
	if a.landed == nil {
		a.landed, a.rects, a.rectsPrev, a.heads, a.headPrev = map[string]bool{}, map[string]ui.Rect{}, map[string]ui.Rect{}, map[string]ui.Rect{}, map[string]ui.Rect{}
	}

	// On a phone Escape is the system's back: it is only taken while there is something to go back from (a settings page, a
	// selection, a drag), so that back at the overview leaves the app as it does everywhere on Android.
	if (!a.isPhone() || a.backHasWork(w)) && c.Shortcut(0, ui.KeyEscape) {
		switch {
		case a.termsDocked() && a.isPhone(): // the terminals cover the window: back sets them aside, the sessions stay
			a.terms.phoneBack()
		case a.cancelDrag():
		case a.authorWithSettings() && !a.authorBeside(w): // the writing assistant covers the settings: back to them
			a.closeAI()
		case a.settings != nil:
			a.settings = nil
		case a.panelOpen() && (w >= layout.DockBreakpoint || a.isPhone()):
			a.closePanel()
		case len(a.sel) > 0:
			clear(a.sel)
		}
	}
	if c.Shortcut(ui.Cmd, ui.KeyN) {
		a.openForm("")
	}

	max := a.isMaximized()
	wasMax := a.wasMax
	a.wasMax = max
	if t := a.terms; t != nil && max && !wasMax && !t.docked && !t.docking && t.win != nil {
		t.docking = true // the app was maximized with the terminals in a window of their own: bring them in
		a.Win.Update(t.dockWindow)
	}

	dock := a.docks(w)
	root := ui.Column(c).Fill().Background(tk.Win).Font(fontUI).FontSize(13).TextColor(tk.Fg)
	fgVeil := a.fgMainDrop(root, c, tk)
	root.Children(func() {
		a.glassBackdrop(c, tk)
		a.titleBar(c, tk, w)
		if a.settings != nil {
			a.settingsWithAuthor(c, tk, w) // the writing assistant may be docked beside them (authoring.go)
		} else {
			ui.Row(c).Grow(1).Basis(0).AlignItems(ui.Stretch).Children(func() {
				main := ui.Column(c).Grow(1).Basis(0).MinWidth(0)
				main.Children(func() { a.overview(c, tk, w) })
				if a.panelOpen() && dock {
					ui.Row(c.Key("sheetwrap")).Shrink(0).AlignItems(ui.Stretch).Children(func() {
						a.panel(c, tk, a.sheetWidth(), true)
						if !a.isPhone() {
							a.sheetGrip(c, tk) // the phone's split is always half and half
						}
					})
				}
				if a.fmBeside() {
					a.fmDockView(c, tk, w) // the file window: all but one column of cards
				}
				if a.termsBeside() {
					// The terminals share the row with the docked panel: their clamp is what the panel leaves.
					total := w
					if a.panelOpen() && dock {
						total -= a.sheetWidth()
					}
					a.terms.dockView(c, total)
				}
			})
		}
		a.statusBar(c, tk)
		if fgVeil {
			a.fgVeil(c, tk, tr("松开后选择：导入，或在助手里打开"), tr("SSH 配置、备份、指令、账单可以直接导入"))
		}
	})
	a.fgDropBarView(c, tk, w)
	a.fmDialogs(c, tk)
	if a.panelOpen() && !dock || a.authorWithSettings() && !a.authorBeside(w) {
		ui.Overlay(c, func() {
			// While the batch bar floats at the bottom, the panel ends above it instead of running under it (the bar
			// would hide the assistant's input).
			bottom := float32(statusBarHeight)
			if len(a.sel) > 0 {
				bottom += selbarReserve(w)
			}
			// the root sits inside the system bars, so the title bar and the status bar are that far in
			back := ui.Column(c).Absolute().Left(a.safeLeft).Top(a.safeTop + titleBarHeight).Right(a.safeRight).Bottom(a.safeBottom + bottom).Background(tk.Win).Clip()
			back.Children(func() {
				// The panel covers the window and its glass would show only the plain ground: the field the glass look
				// paints behind everything is laid under it too, over the whole window.
				a.glassBackdropIn(c, tk, a.safeTop+titleBarHeight, a.safeBottom+bottom)
				a.panel(c, tk, w-a.safeLeft-a.safeRight, false)
			})
			if !a.isPhone() { // a phone's back key is the window's Escape shortcut (an overlay's own is not what the system back asks for)
				back.Modal()
				if back.OverlayShortcut(0, ui.KeyEscape) {
					a.closePanel()
				}
			}
		})
	}
	if a.panelOpen() && !dock && len(a.sel) > 0 {
		// A panel that covers the window hides the list, but the selection is still there: its batch bar floats above the
		// panel, and an action closes the panel (the openers take its place) before it runs.
		ui.Overlay(c, func() {
			wrap := ui.Column(c.Key("selbar-over")).Absolute().Left(a.safeLeft).Right(a.safeRight).Bottom(a.safeBottom + statusBarHeight)
			if !a.glassOn() {
				wrap.Background(tk.Win)
			}
			wrap.Children(func() {
				a.selectionBar(c, tk, w-a.safeLeft-a.safeRight) // over a covering panel the bar spans the window
			})
		})
	}
	if a.termsDocked() && a.isPhone() {
		a.terms.phoneOverlay(c) // a phone: the terminals cover the window
	}
	sw, sh := safeSize(c) // the room a dialog has: the window less the system's bars and the keyboard
	if a.shr != nil {
		a.shareModal(c, tk, sw, sh)
	}
	if a.newGrp != nil {
		a.groupDialog(c, tk, sw)
	}
	if a.outBig != nil {
		a.outputWindow(c, tk, sw, sh)
	}
	if a.rdpHelp != nil {
		a.rdpHelpWindow(c, tk, w)
	}
	if a.netConfirm {
		a.cardNetDialog(c, tk, sw)
	}
	if a.modeAsk != nil {
		a.modeDialog(c, tk, sw)
	}
	if a.delHost != nil {
		a.delHostWindow(c, tk, sw)
	}
	if a.fm.drop != nil {
		a.fmDropWindow(c, tk, sw, sh)
	}
	if a.agt.dlg != nil {
		a.agentDialogWindow(c, tk, w, h)
	}
	if a.pxg.edit != nil {
		a.pxgEditWindow(c, tk, w, h)
	}
	if a.result != nil {
		a.resultWindow(c, tk, sw, sh)
	}
	if a.upd.dlg {
		a.updateWindow(c, tk, w, h)
	}
	if a.ig != nil {
		a.igWindow(c, tk, w, h)
	}
	a.pguiWindows(c, tk, w, h)
	a.extDialog(c, tk, w) // approval and secret questions of external callers, above everything
	a.phoneToasts(c, tk)  // a phone: above its gesture bar and keyboard
	a.dragGhost(c, tk)
	a.themeCrossfade(c, tk)
}

func (a *App) panelOpen() bool {
	return a.ai != nil || a.form != nil || a.test != nil || a.bill != nil || a.agt.log != nil || a.detail != "" || a.batch != nil && !a.batch.minimized
}

func (a *App) panel(c *ui.Context, tk *Tokens, width float32, docked bool) {
	switch {
	case a.test != nil:
		a.testSheet(c, tk, width, docked)
	case a.bill != nil:
		a.billSheet(c, tk, width, docked)
	case a.agt.log != nil:
		a.agentLogSheet(c, tk, width, docked)
	case a.ai != nil:
		a.aiSheet(c, tk, width, docked)
	case a.form != nil:
		a.formSheet(c, tk, width, docked)
	case a.batch != nil && !a.batch.minimized:
		a.batchPanel(c, tk, width, docked)
	default:
		a.detailSheet(c, tk, width, docked)
	}
}

func (a *App) closePanel() {
	switch {
	case a.authorWithSettings(): // the writing assistant over or beside the settings goes, the settings stay
		a.closeAI()
	case a.settings != nil:
		a.settings = nil
	case a.test != nil:
		a.closeTest()
	case a.bill != nil:
		a.bill = nil
	case a.agt.log != nil:
		a.agt.log = nil
	case a.ai != nil:
		a.closeAIShown()
	case a.form != nil:
		a.form = nil
	case a.batch != nil && !a.batch.minimized:
		a.closeBatch()
	default:
		a.closeDetail()
	}
}

// themeCrossfade is the accepted fallback for the circular theme reveal: the new palette
// shows at once and a veil of the old background fades out over it.
func (a *App) themeCrossfade(c *ui.Context, tk *Tokens) {
	if a.themeAnimAt.IsZero() {
		return
	}
	dur := motion.ms("themeReveal")
	el := time.Since(a.themeAnimAt)
	if el >= dur || c.Preferences().ReduceMotion {
		a.themeAnimAt = time.Time{}
		return
	}
	old := light
	if !tk.Dark {
		old = dark
	}
	ui.Overlay(c, func() {
		v := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).PassThrough()
		v.Draw(func(p *ui.Painter, r ui.Rect) {
			f := float32(time.Since(a.themeAnimAt)) / float32(dur)
			if f >= 1 {
				return
			}
			e := 1 - f
			p.Fill(r, old.Win.Alpha(e*e*motion.ThemeRevealAlpha), 0)
			p.AnimationFrame()
		})
	})
	c.After(dur - el + time.Millisecond)
}

// titleBarHeight is the height of the app's own title bar; a panel that covers the window narrow starts below it
// so the window buttons stay in sight.
const titleBarHeight = 44

// Title-bar buttons (the app's and the window's) are titleBtnSize squares, titleBarGap apart.
const (
	titleBtnSize = 30
	titleBarGap  = 2
)

func (a *App) titleBar(c *ui.Context, tk *Tokens, w float32) {
	a.mainBar.win = a.Win
	a.bar = &a.mainBar
	defer func() { a.bar = nil }()
	row := a.surface(ui.Row(c).Height(titleBarHeight).Shrink(0).Padding(0, 8, 0, 14).Gap(4), tk).
		BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).DragWindow()
	row.Children(func() {
		ui.Icon(c, iBolt).FontSize(16).TextColor(tk.Accent)
		ui.Text(c, "ServerMaster").FontWeight(650).FontSize(14).Margin(0, 0, 0, 6)
		ui.Spacer(c)
		// The buttons sit close together (titleBarGap): each is a square of titleBtnSize, its whole box the target.
		ui.Row(c).Gap(titleBarGap).Shrink(0).AlignItems(ui.Center).Children(func() {
			if a.bar.clicked(a.iconButton(c, tk, lookIcons[a.look()], "", a.lookTip(), false, 0)) {
				a.cycleLook()
			}
			if a.bar.clicked(a.ops(a.iconButton(c, tk, iGear, "", tr("设置"), a.settings != nil, 0))) {
				if a.settings != nil {
					a.settings = nil
				} else {
					a.openSettings("")
				}
			}
			if !a.isPhone() { // a phone has no window to minimize, maximize or close
				windowControls(c, tk, a.Win, tk.Muted, tk.Sunken)
			}
		})
	})
}

// iconButton is the design's .ibtn: a quiet square button with an optional label and count badge.
func (a *App) iconButton(c *ui.Context, tk *Tokens, svg *ui.SVG, label, tip string, pressed bool, badge int) ui.Element {
	return a.iconButtonTone(c, tk, svg, label, tip, pressed, badge, false)
}

// iconButtonTint is an icon-only button that turns the warning color when warn is set.
func (a *App) iconButtonTint(c *ui.Context, tk *Tokens, svg *ui.SVG, tip string, pressed, warn bool) ui.Element {
	return a.iconButtonTone(c, tk, svg, "", tip, pressed, 0, warn)
}

func (a *App) iconButtonTone(c *ui.Context, tk *Tokens, svg *ui.SVG, label, tip string, pressed bool, badge int, warn bool) ui.Element {
	return a.iconButtonCore(c, tk, svg, label, tip, pressed, badge, warn, false)
}

// iconButtonCore is iconButtonTone whose tip, with below, shows under the button (tipBelow).
func (a *App) iconButtonCore(c *ui.Context, tk *Tokens, svg *ui.SVG, label, tip string, pressed bool, badge int, warn, below bool) ui.Element {
	// A phone has no window controls to line up with, and a finger needs more than titleBtnSize.
	size := float32(titleBtnSize)
	if a.isPhone() {
		size = phoneTouchMin
	}
	b := ui.ButtonBase(c).Height(size).Padding(0, 8).Radius(7).Gap(6).Cursor(ui.CursorPointer)
	if below {
		a.tipBelow(c, tk, b, tip)
	} else {
		a.tooltip(c, tk, b, tip)
	}
	if label == "" {
		b.Width(size).Padding(0)
	}
	bg := ui.Transparent
	switch {
	case pressed:
		bg = tk.AccentWeak
	case warn:
		bg = tk.WarnWeak
	case b.Hovered():
		bg = tk.Sunken
	}
	b.Background(bg).Shrink(0).Row().AlignItems(ui.Center).Justify(ui.Center)
	b.Children(func() {
		col := tk.Muted
		if warn {
			col = tk.Warn
		}
		if pressed {
			col = tk.Accent
		}
		ui.Icon(c, svg).FontSize(16).TextColor(col)
		if label != "" {
			ui.Text(c, label).FontSize(12.5).TextColor(col)
		}
		if badge > 0 {
			ui.Textf(c, "%d", badge).FontSize(10.5).FontWeight(650).Padding(0, 5).Radius(999).
				Background(tk.Accent).TextColor(tk.AccentFg)
		}
	})
	if label == "" {
		b.Label(tip)
	}
	a.bar.drag(b)
	return b
}

// tipBelow is Tooltip shown under el, its right edge on el's: for the buttons just under the title bar at the
// right, whose tips the default placement (above, centered) put over the window's minimize / maximize / close.
func (a *App) tipBelow(c *ui.Context, tk *Tokens, el ui.Element, s string) {
	if s == "" {
		return
	}
	el.Description(s)
	ui.TooltipBase(c, el, func(tip ui.Element) {
		tip.AttachTo(el, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0)
		if a.glassOn() {
			a.glassTip(tip, tk)
		} else {
			tip.MaxWidth(320).Padding(5, 8).Radius(5).Background(tk.Fg).TextColor(tk.Win).FontSize(12).
				Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.2))
		}
		tip.Children(func() { ui.Text(c, s) })
	})
}

// sortedGroups returns group names in display order, restricted to the ones present in m.
func (a *App) sortedGroups(m map[string][]store.Server) []string {
	out := make([]string, 0, len(m))
	for _, g := range a.catList() {
		if len(m[g]) > 0 {
			out = append(out, g)
		}
	}
	extra := []string{}
	for g := range m {
		found := false
		for _, o := range out {
			if o == g {
				found = true
			}
		}
		if !found {
			extra = append(extra, g)
		}
	}
	sort.Strings(extra)
	return append(out, extra...)
}

// openAssistant shows the assistant for a scope, replacing whatever panel is open.
func (a *App) openAssistant(sc assistant.Scope) {
	if a.denyView() {
		return
	}
	key := scopeKey(sc)
	a.stowTerminals()     // the docked terminals make room: the assistant shows in their place, not beside them
	slot := a.fullDockW() // whatever it replaces, it opens as wide as the overview allows: the same overview beside every panel
	var back *aiPanel
	if a.nextChat == "" { // a stored conversation asked for by id is opened fresh
		back = a.aiParked[key]
	}
	if back != nil {
		delete(a.aiParked, key)
	}
	a.takeSlot()
	if back == nil {
		back = a.newAIPanel(sc, a.update, nil, nil)
	}
	back.slotW = slot
	a.ai = back
	a.slotPush("ai", key)
}

func (a *App) askServer(id string) {
	a.picked = id
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}})
}
