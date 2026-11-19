package gui

import (
	"context"
	"fmt"
	"log"
	"math"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Dragging in the overview. A host card (or list row) is picked up: it vanishes from where it was, a copy follows the
// pointer, and where it would land is marked; let go on another host of the group and it takes that place. When every
// host of a group is selected, picking up any of them lifts the whole group (a stack of as many cards as there are
// hosts) and it is dropped on another group. Escape puts it back.

// dndState is a drag in progress.
type dndState struct {
	lead      string   // the host the pointer holds ("" when a section is dragged by its header)
	head      string   // the section dragged by its header (groupHeader's handle)
	src       string   // which handle of that section is held (the grip, the column-title row, a column name)
	group     string   // its group
	whole     bool     // the whole group is lifted
	ids       []string // the hosts lifted (lead alone, or all of the group)
	moved     float32  // how far the pointer went before it counts as a drag
	started   bool
	cancelled bool
	pos       ui.Point // the pointer, in window DIPs
	grab      ui.Point // where in the card it holds it
	size      ui.Point // the card's size
	name      string   // what the top of the stack says
}

// On a phone a swipe over the cards (rows, group headers) is a scroll. The toolkit hands a finger to an element that asks
// for drags (Dragged, DragVelocity, PointerPosition) instead of to the Scroll around it, so such an element must not ask
// until its press has been held still for holdToDrag: a finger that moves earlier pans the list (the toolkit ends the
// press then), and only a press that stays down that long is offered to the drag code. See touchHold. The toolkit presses
// 100 ms after the finger lands (a scrolling area waits for that long to tell a swipe from a press), so with 350 ms here
// the card is picked up about 450 ms after the finger landed.
const holdToDrag = 350 * time.Millisecond

// holdState follows the press on a card, row or header handle on a phone.
type holdState struct {
	id string
	at time.Time
}

// touchHold says whether the press on el may be a drag now. On a desktop it always may. On a phone it may once the press
// has lasted holdToDrag; until then the element must not read Dragged, so that a finger moving over it scrolls the list.
// key names the press (the host, or the section's handle). Frames are asked for while the press waits.
func (a *App) touchHold(c *ui.Context, el ui.Element, key string) bool {
	if !a.isPhone() {
		return true
	}
	if !el.Pressed() {
		if a.hold.id == key {
			a.hold = holdState{}
		}
		return false
	}
	if a.hold.id != key {
		a.hold = holdState{id: key, at: a.fnow}
	}
	if a.fnow.Sub(a.hold.at) >= holdToDrag {
		return true
	}
	c.Invalidate() // the build at holdToDrag turns the press into a drag the toolkit lets move
	return false
}

// dragStartDistance is how far the pointer goes before a press is a drag and not a click.
const dragStartDistance = 5

// groupSelected says whether the section (group, country, provider) has hosts and every one of them is selected.
func (a *App) groupSelected(g string) bool {
	n := 0
	for _, s := range a.servers {
		if a.catOf(s) != g {
			continue
		}
		n++
		if !a.sel[s.ID] {
			return false
		}
	}
	return n > 0
}

// dragStep runs for each card or row, while it is built: it follows a press on the element, starts the drag, ends it
// when the pointer lets go, and says whether this host is lifted (the element then draws nothing).
func (a *App) dragStep(c *ui.Context, el ui.Element, s store.Server) (lifted bool) {
	if a.viewOnly() { // the order of hosts and groups is changed by dragging
		return false
	}
	b := el.Bounds()
	a.rects[s.ID] = b
	g := a.catOf(s)
	d := a.dnd
	var dx, dy float32
	ok := false
	if a.touchHold(c, el, s.ID) {
		dx, dy, ok = el.Dragged()
	}
	if ok {
		if d == nil || d.lead != s.ID {
			if d != nil && d.started {
				return a.lifted(s.ID) // another element's drag goes on
			}
			d = &dndState{lead: s.ID, group: g}
			a.dnd = d
		}
		if !d.started {
			d.moved += float32(math.Abs(float64(dx)) + math.Abs(float64(dy)))
			if d.moved >= dragStartDistance {
				lx, ly, _ := el.PointerPosition()
				d.started, d.grab, d.size = true, ui.Point{X: lx, Y: ly}, ui.Point{X: b.W, Y: b.H}
				d.pos = ui.Point{X: b.X + lx, Y: b.Y + ly}
				d.whole = a.sectioned() && a.groupSelected(g) // 不分组 has no section to lift
				if !d.whole {
					a.adoptListSort(g)
				}
				d.name = s.Alias
				d.ids = []string{s.ID}
				if d.whole {
					d.ids = nil
					for _, o := range a.servers {
						if a.catOf(o) == g {
							d.ids = append(d.ids, o.ID)
						}
					}
					d.name = a.catLabel(g)
				}
			}
		} else {
			d.pos.X += dx
			d.pos.Y += dy
		}
		if a.dropBlocked() {
			el.Cursor(ui.CursorNoDrop)
		}
	} else if d != nil && d.lead == s.ID && !el.Pressed() {
		a.endDrag()
	}
	return a.lifted(s.ID)
}

// headDragStep follows a press on the handle of a section's header: dragging it lifts the whole section (all its
// hosts), which is dropped on another section to take its place, as with a fully selected section.
// src names the handle: a section has several (its header's grip, and in the list its column titles), and only the
// one held ends the drag when the pointer lets go.
func (a *App) headDragStep(c *ui.Context, el ui.Element, g, src string) {
	d := a.dnd
	var dx, dy float32
	ok := false
	if a.touchHold(c, el, "head:"+g+":"+src) {
		dx, dy, ok = el.Dragged()
	}
	if ok {
		if d == nil || d.head != g || d.src != src {
			if d != nil && d.started {
				return
			}
			d = &dndState{head: g, group: g, src: src}
			a.dnd = d
		}
		if d.started {
			d.pos.X += dx
			d.pos.Y += dy
			return
		}
		d.moved += float32(math.Abs(float64(dx)) + math.Abs(float64(dy)))
		if d.moved < dragStartDistance {
			return
		}
		b := el.Bounds()
		lx, ly, _ := el.PointerPosition()
		d.started, d.whole, d.name = true, true, a.catLabel(g)
		d.grab, d.size = ui.Point{X: lx, Y: ly}, ui.Point{X: b.W, Y: max(b.H, 44)}
		d.pos = ui.Point{X: b.X + lx, Y: b.Y + ly}
		for _, o := range a.servers {
			if a.catOf(o) == g {
				d.ids = append(d.ids, o.ID)
			}
		}
	} else if d != nil && d.head == g && d.src == src && !el.Pressed() {
		a.endDrag()
	}
}

func (a *App) lifted(id string) bool {
	d := a.dnd
	return d != nil && d.started && !d.cancelled && slices.Contains(d.ids, id)
}

// dragging reports whether a drag is under way (a click that ends one is not a click).
func (a *App) dragging() bool { return a.dnd != nil && a.dnd.started }

// clickOK says whether a click on a card is to be taken: not while dragging, nor right after a drop.
func (a *App) clickOK() bool { return !a.dragging() && a.fnow.After(a.dndUntil) }

func inRect(r ui.Rect, p ui.Point) bool {
	return r.W > 0 && p.X >= r.X && p.X <= r.X+r.W && p.Y >= r.Y && p.Y <= r.Y+r.H
}

// dropTarget is what the pointer of the drag is over: the host (same group, for a host being dragged) or the group (for
// a lifted group) and whether the drop would put the dragged one after it.
func (a *App) dropTarget() (host, group string, after bool) {
	d := a.dnd
	if d == nil || !d.started || d.cancelled {
		return
	}
	hit := ""
	for id, r := range a.rectsPrev {
		if id != d.lead && inRect(r, d.pos) {
			hit = id
			break
		}
	}
	var sv store.Server
	if hit != "" {
		sv, _ = a.Core.Server(hit)
	}
	if d.whole {
		cats := a.catList()
		if hit != "" && a.catOf(sv) != d.group {
			return hit, a.catOf(sv), slices.Index(cats, a.catOf(sv)) > slices.Index(cats, d.group)
		}
		if g, ok := a.sectionAt(d.pos); ok && g != d.group {
			return "", g, slices.Index(cats, g) > slices.Index(cats, d.group)
		}
		return
	}
	if hit == "" || a.catOf(sv) != d.group {
		return
	}
	var ids []string
	for _, s := range a.orderedServers() {
		if a.catOf(s) == d.group {
			ids = append(ids, s.ID)
		}
	}
	return hit, d.group, slices.Index(ids, hit) > slices.Index(ids, d.lead)
}

// dropBlocked says whether a host being dragged is over another section where it may not go: by country or provider,
// a drop there would change the host's country or provider, which dragging does not do.
func (a *App) dropBlocked() bool {
	d := a.dnd
	if d == nil || !d.started || d.cancelled || d.whole || a.byGroup() || !a.sectioned() {
		return false
	}
	for id, r := range a.rectsPrev {
		if id != d.lead && inRect(r, d.pos) {
			sv, ok := a.Core.Server(id)
			return ok && a.catOf(sv) != d.group
		}
	}
	g, ok := a.sectionAt(d.pos)
	return ok && g != d.group
}

// sectionAt is the section whose block (its header and, below it, its table or card grid, with the gap after it) is
// under p: a lifted section can be let go anywhere on another one, not only on its header line or one of its hosts.
func (a *App) sectionAt(p ui.Point) (string, bool) {
	for g, h := range a.headPrev {
		r := h
		if b, ok := a.bodyPrev[g]; ok && b.H > 0 {
			r.H = max(h.H, b.Y+b.H-h.Y) + 8 // the gap to the next header counts too
		}
		if inRect(r, p) {
			return g, true
		}
	}
	return "", false
}

// endDrag ends a drag: the pointer let go.
func (a *App) endDrag() {
	d := a.dnd
	host, group, _ := a.dropTarget()
	a.dnd = nil
	if d == nil || !d.started {
		return
	}
	a.dndUntil = a.fnow.Add(300 * time.Millisecond)
	if d.cancelled {
		return
	}
	switch {
	case d.whole && group != "":
		a.moveGroup(d.group, group)
	case !d.whole && host != "":
		a.moveHost(d.lead, host)
	default:
		return
	}
	for _, id := range d.ids {
		a.landed[id] = true // they settle in with a small animation
	}
}

// cancelDrag puts the lifted ones back (Escape); the rest of the gesture does nothing.
func (a *App) cancelDrag() bool {
	if d := a.dnd; d != nil && d.started && !d.cancelled {
		d.cancelled = true
		return true
	}
	return false
}

// moveHost puts host id where host target is in their group (after it when moving down, before it when moving up).
// By country, provider or 不分组 the order is the one remembered for that way; by group it is the servers' own.
func (a *App) moveHost(id, target string) {
	if !a.byGroup() {
		var ids []string
		for _, s := range a.orderedServers() {
			ids = append(ids, s.ID)
		}
		if moved, ok := moveBefore(ids, id, target); ok {
			a.saveOrder(groupby.HostsKey(a.groupBy), moved)
		}
		return
	}
	sv, ok := a.Core.Server(id)
	if !ok {
		return
	}
	var ids []string
	for _, s := range a.servers {
		if groupOf(s) == groupOf(sv) {
			ids = append(ids, s.ID)
		}
	}
	from, to := slices.Index(ids, id), slices.Index(ids, target)
	if from < 0 || to < 0 || from == to {
		return
	}
	ids = slices.Delete(ids, from, from+1)
	ids = slices.Insert(ids, to, id) // `to` was counted with id in the list: moving down it lands after target
	list, err := a.Core.ReorderServers(context.Background(), ids)
	if err != nil {
		log.Printf("reorder: %v", err)
		a.toastMsg = tr("保存顺序失败：") + err.Error()
		return
	}
	a.setServers(list)
}

// adoptListSort makes the order a section's list shows when sorted by a column (CPU, due date …) its order by hand,
// and turns the column sort off: a host dragged in it then lands where it is seen to land, and stays there.
func (a *App) adoptListSort(g string) {
	ls, ok := a.listSort[g]
	if !a.listView || !ok || ls.col == "" {
		return
	}
	delete(a.listSort, g)
	var rows []store.Server
	all := a.orderedServers()
	for _, s := range all {
		if a.catOf(s) == g {
			rows = append(rows, s)
		}
	}
	a.listSort[g] = ls
	shown := a.sortRows(g, rows)
	delete(a.listSort, g)
	ids := make([]string, len(shown))
	for i, s := range shown {
		ids[i] = s.ID
	}
	if a.byGroup() {
		list, err := a.Core.ReorderServers(context.Background(), ids)
		if err != nil {
			log.Printf("reorder: %v", err)
			return
		}
		a.setServers(list)
		return
	}
	// the section's places in the whole order take its hosts in the order shown
	full, k := make([]string, len(all)), 0
	for i, s := range all {
		if a.catOf(s) == g {
			full[i], k = ids[k], k+1
		} else {
			full[i] = s.ID
		}
	}
	a.saveOrder(groupby.HostsKey(a.groupBy), full)
}

// moveBefore moves id to where target is in ids: after it when moving down, before it when moving up.
func moveBefore(ids []string, id, target string) ([]string, bool) {
	from, to := slices.Index(ids, id), slices.Index(ids, target)
	if from < 0 || to < 0 || from == to {
		return ids, false
	}
	out := slices.Delete(slices.Clone(ids), from, from+1)
	return slices.Insert(out, to, id), true // `to` was counted with id in the list: moving down it lands after target
}

// moveGroup puts group g where group target is in the display order (the sections of the way in use).
func (a *App) moveGroup(g, target string) {
	if !a.byGroup() {
		if moved, ok := moveBefore(a.catList(), g, target); ok {
			a.saveOrder(groupby.SectionsKey(a.groupBy), moved)
		}
		return
	}
	from, to := slices.Index(a.groups, g), slices.Index(a.groups, target)
	if from < 0 || to < 0 || from == to {
		return
	}
	a.placeGroup(g, to)
}

// dragGhost draws what follows the pointer: the picked-up card, or a stack of cards, one per host of a lifted group
// (up to five show), tilted a little and fanned out, with the number on it.
func (a *App) dragGhost(c *ui.Context, tk *Tokens) {
	d := a.dnd
	if d == nil || !d.started || d.cancelled {
		return
	}
	n := len(d.ids)
	layers := min(n, 5)
	// A big card is shown as a compact tile, held at the same relative spot, so the stack stays easy to place.
	w, h := min(max(d.size.X, 120), 240), min(max(d.size.Y, 36), 56)
	blocked := a.dropBlocked()
	bad, _ := tk.status(string(monitor.Offline))
	gx, gy := d.grab.X*w/max(d.size.X, 1), d.grab.Y*h/max(d.size.Y, 1)
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("dnd")).Absolute().Left(d.pos.X - gx).Top(d.pos.Y - gy).Width(w).Height(h).PassThrough()
		root.Children(func() {
			for i := layers - 1; i >= 0; i-- { // the back of the stack first
				top := i == 0
				card := ui.Column(c.Key(fmt.Sprintf("dl%d", i))).Absolute().Left(float32(i)*9).Top(float32(i)*7).Width(w).Height(h).
					Radius(11).Background(tk.Panel).Border(1, tk.Line).PassThrough().Clip().
					Rotate(float32(i)*1.6 - 0.6)
				if top {
					card.BorderColor(tk.Accent).Shadow(0, 12, 28, -6, ui.RGBA(0, 0, 0, 0.35)).Rotate(-1.2)
					if blocked { // over another country / provider: it cannot go there
						card.BorderColor(bad).Border(1.5, bad)
					}
				} else {
					card.Shadow(0, 4, 10, -4, ui.RGBA(0, 0, 0, 0.25))
				}
				card.Children(func() {
					if !top {
						return
					}
					ui.Row(c).Padding(0, 14).Gap(8).AlignItems(ui.Center).Height(h).Children(func() {
						if sv, ok := a.Core.Server(d.lead); ok {
							fg, _ := tk.status(string(a.snap(sv.ID).Status))
							ui.Box(c).Size(8, 8).Radius(4).Background(fg).Shrink(0)
						}
						ui.Text(c, d.name).FontWeight(650).SingleLine().Shrink(1).MinWidth(0)
						if d.whole {
							ui.Spacer(c)
							ui.Textf(c, tr("%d 台"), n).FontSize(11.5).TextColor(tk.Muted).SingleLine().Shrink(0)
						}
					})
				})
			}
			if blocked {
				what := tr("不能拖到其他国家")
				if a.groupBy == groupby.Provider {
					what = tr("不能拖到其他服务商")
				}
				note := ui.Row(c.Key("dnd-no")).Absolute().Left(0).Top(h+8).Gap(5).AlignItems(ui.Center).Padding(3, 8).Radius(6).
					Background(bad).TextColor(tk.Win).PassThrough()
				note.Children(func() {
					ui.Icon(c, iX).FontSize(12)
					ui.Text(c, what).FontSize(12).FontWeight(600).SingleLine()
				})
			}
			if n > 1 { // the number, on the corner of the stack
				ui.Textf(c, "%d", n).Absolute().Right(-8).Top(-9).FontSize(11.5).FontWeight(700).Padding(1, 7).Radius(999).
					Background(tk.Accent).TextColor(tk.AccentFg)
			}
		})
	})
}
