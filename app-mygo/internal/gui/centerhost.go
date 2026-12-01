package gui

import (
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

// dockedHost is the one host the panel beside the overview is about: the docked terminal's tab, the assistant of one
// server, the detail page, the agent log, a test run of one host. Several hosts, or all of them, are no host.
func (a *App) dockedHost() string {
	if t := a.terms; t != nil && t.docked && !t.hidden && t.active >= 0 && t.active < len(t.tabs) {
		return t.tabs[t.active].serverID
	}
	if p := a.ai; p != nil && p.scope.Kind != assistant.ScopeAll && len(p.scope.IDs) == 1 {
		return p.scope.IDs[0]
	}
	if a.detail != "" {
		return a.detail
	}
	if l := a.agt.log; l != nil {
		return l.id
	}
	if t := a.test; t != nil && len(t.ids) == 1 {
		return t.ids[0]
	}
	return ""
}

// splitDragging says whether the user is dragging a divider between the overview and a docked panel.
func (a *App) splitDragging() bool {
	if k := a.psz.drag; k == "grip-ai" || k == "grip-sheet" {
		return true
	}
	return a.terms != nil && a.terms.split
}

// centerHost is the host whose card or row is kept in the middle: the one beside the panel, else the one host that is
// selected (the one a card's terminal or assistant button just selected).
func (a *App) centerHost() string {
	if id := a.dockedHost(); id != "" {
		return id
	}
	if ids := a.selectedIDs(); len(ids) == 1 {
		return ids[0]
	}
	return ""
}

// centerSettle is how long after the last change of the overview's size the host stays centered: a reflow (cards
// changing columns, a scrollbar appearing, a panel sliding in) is not finished in the frame that starts it. It is a
// time, not a count of frames: the frames stop when nothing moves, and the user's next scroll must not be pulled back.
const centerSettle = 300 * time.Millisecond

// centerTarget names the host whose card or row stays in the middle of the overview in this frame: while the
// overview's size changes (a divider dragged, the window resized in either direction, a panel shown, swapped or
// hidden) and a few frames after. Outside those frames it is "": the user scrolls where they like.
func (a *App) centerTarget(mw, wh float32) string {
	vw, vh := a.ovView.W, a.ovView.H // where the list was scrolling in the last frame
	changed := (a.lastMainW != 0 && mw != a.lastMainW) || (a.lastWinH != 0 && wh != a.lastWinH) ||
		(a.lastOvW != 0 && (vw != a.lastOvW || vh != a.lastOvH))
	a.lastMainW, a.lastWinH, a.lastOvW, a.lastOvH = mw, wh, vw, vh
	// The panel swapped in place for another host's (a terminal or assistant opened from another card while one is
	// open): the width stays the same, the host beside it is new.
	if d := a.dockedHost(); d != a.lastDocked {
		a.lastDocked = d
		changed = changed || d != ""
	}
	if changed || a.splitDragging() {
		a.centerUntil = a.frameNow().Add(centerSettle)
	} else if !a.frameNow().Before(a.centerUntil) {
		return ""
	}
	return a.centerHost()
}

// keepCentered lines the element of host id up in the middle of the overview's scroll area when it is the target of
// this frame. The scroll container moves once the frame is laid out, so the card is never seen off its place.
func (a *App) keepCentered(el ui.Element, id string) {
	if a.centerID != "" && a.centerID == id {
		el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollCenter})
	}
}

// reconnectLimit is how long a reconnect may run before the card stops saying 正在重连 and shows the failure.
const reconnectLimit = 20 * time.Second

// reconState is a reconnect asked for from a card: the poll count it waits to pass and when it started.
type reconState struct {
	base  uint64
	since time.Time
}

// reconnect drops the server's connection and polls it again, at once. The card says 正在重连 until a poll that began
// after the click has finished.
func (a *App) reconnect(c *ui.Context, id string) {
	if a.reconnecting(id) {
		return
	}
	if a.recon == nil {
		a.recon = map[string]*reconState{}
	}
	busy := false
	if a.reconnectFn != nil {
		busy = a.reconnectFn(id)
	} else {
		a.Core.Pool.Drop(id)
		busy = a.Core.Monitor.Polling(id)
		a.Core.Monitor.Refresh(id)
	}
	base := a.snap(id).Polls
	if busy {
		base++ // the poll running now began before the click: its result says nothing about the new connection
	}
	a.recon[id] = &reconState{base: base, since: a.frameNow()}
	time.AfterFunc(reconnectLimit+50*time.Millisecond, c.Invalidate)
}

// reconnecting reports whether the server is being reconnected. A reconnect that outlasts reconnectLimit ends there.
func (a *App) reconnecting(id string) bool {
	r := a.recon[id]
	if r == nil {
		return false
	}
	if a.frameNow().Sub(r.since) > reconnectLimit {
		delete(a.recon, id)
		return false
	}
	return true
}

// reconnectSeen ends the wait of a server whose poll has finished (it came up, or failed with the reason the card shows).
func (a *App) reconnectSeen(id string, s monitor.Snapshot) {
	if r := a.recon[id]; r != nil && s.Polls > r.base {
		delete(a.recon, id)
	}
}

// reconnectPill is the "正在重连…" mark of a list row: a small spinner and the words.
func (a *App) reconnectPill(c *ui.Context, tk *Tokens) {
	ui.Row(c.Key("reconnecting")).Gap(5).AlignItems(ui.Center).MinWidth(0).Shrink(1).Children(func() {
		runIndicator(c, tk)
		ui.Text(c, tr("正在重连…")).FontSize(11).FontWeight(600).TextColor(tk.Warn).SingleLine().Shrink(1).MinWidth(0)
	})
}

// frameNow is the time of the frame being built (the window's clock, which tests may move).
func (a *App) frameNow() time.Time {
	if a.fnow.IsZero() {
		return time.Now()
	}
	return a.fnow
}
