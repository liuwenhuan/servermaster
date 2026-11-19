package gui

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The home page groups its hosts one of four ways (the 分组方式 picker in front of the group picker): by their group
// (the default, with "new group"), by country, by provider, or not at all (one list). The group picker, the filter and
// the section headers all follow it. Each way keeps its own order of sections and of hosts, set by dragging: the
// groups keep theirs in ui.group_order and the servers' sort order; the others in ui.order_sections.<way> and
// ui.order_hosts.<way>. See spec/design/group-by.md.

const keyGroupBy = groupby.SettingKey

// groupByCompactWidth is the width of the overview under which the 分组方式 picker shows its icon alone.
const groupByCompactWidth = 640

var (
	iBuilding = icon(`<path d="M3 13.5V3.5a1 1 0 0 1 1-1h5a1 1 0 0 1 1 1v10M10 6.5h2a1 1 0 0 1 1 1v6M2 13.5h12"/><path d="M5.5 5h2M5.5 7.5h2M5.5 10h2"/>`, ``)
	iGrip     = icon(`<path d="M6 4h.01M10 4h.01M6 8h.01M10 8h.01M6 12h.01M10 12h.01" stroke-width="2.2"/>`, ``)
	iFlat     = icon(`<rect x="2.5" y="2.5" width="11" height="11" rx="2"/><path d="M5.5 6h5M5.5 8.5h5M5.5 11h3"/>`, ``)
)

// groupByIcon is the picture of a way of grouping.
func groupByIcon(b groupby.By) *ui.SVG {
	switch b {
	case groupby.Country:
		return iGlobe
	case groupby.Provider:
		return iBuilding
	case groupby.None:
		return iFlat
	}
	return iFolder
}

// byGroup says whether the hosts are grouped by their group (and not by country, provider or not at all).
func (a *App) byGroup() bool {
	return a.groupBy != groupby.Country && a.groupBy != groupby.Provider && a.groupBy != groupby.None
}

// sectioned says whether the home page is split into sections (all ways but 不分组).
func (a *App) sectioned() bool { return a.groupBy != groupby.None }

// savedOrder is a remembered order (a JSON list in the settings), read once and kept until the settings are read again.
func (a *App) savedOrder(key string) []string {
	if l, ok := a.byOrder[key]; ok {
		return l
	}
	if a.byOrder == nil {
		a.byOrder = map[string][]string{}
	}
	l := a.settingList(key)
	a.byOrder[key] = l
	return l
}

// saveOrder remembers an order.
func (a *App) saveOrder(key string, l []string) {
	if a.byOrder == nil {
		a.byOrder = map[string][]string{}
	}
	a.byOrder[key] = slices.Clone(l)
	a.saveList(key, l)
}

// orderedServers are the hosts in the order of the way in use: the servers' own order for groups, else the order
// remembered for the way, with hosts it does not know yet after them (in the servers' order).
func (a *App) orderedServers() []store.Server {
	if a.byGroup() {
		return a.servers
	}
	saved := a.savedOrder(groupby.HostsKey(a.groupBy))
	if len(saved) == 0 {
		return a.servers
	}
	ids := make([]string, len(a.servers))
	byID := make(map[string]store.Server, len(a.servers))
	for i, s := range a.servers {
		ids[i], byID[s.ID] = s.ID, s
	}
	out := make([]store.Server, 0, len(ids))
	for _, id := range groupby.Ordered(ids, saved) {
		out = append(out, byID[id])
	}
	return out
}

// curGroupBy is the way in use (never empty).
func (a *App) curGroupBy() groupby.By {
	if a.byGroup() {
		return groupby.Group
	}
	return a.groupBy
}

// catOf is the section a host is in: its group, its country code or its provider ("" when not filled in).
func (a *App) catOf(s store.Server) string {
	if a.byGroup() {
		return groupOf(s)
	}
	return groupby.Key(s, a.groupBy)
}

// catList are the sections in display order: the groups in the user's order, or the countries / providers present,
// sorted by name, with 未设置 last.
func (a *App) catList() []string {
	if a.byGroup() {
		return a.groups
	}
	cats := groupby.Categories(a.servers, a.groupBy)
	if !a.sectioned() {
		return cats
	}
	return groupby.Ordered(cats, a.savedOrder(groupby.SectionsKey(a.groupBy)))
}

// catLabel is how a section is named: the group, 日本 JP, the provider, 未设置.
func (a *App) catLabel(k string) string {
	if a.byGroup() {
		return groupLabel(k)
	}
	return groupby.CategoryLabel(a.groupBy, k)
}

// catShort is the name of a section in the group picker's button, where room is short: a country without its code.
func (a *App) catShort(k string) string {
	if a.curGroupBy() == groupby.Country && k != groupby.Unset {
		return groupby.CountryName(k)
	}
	return a.catLabel(k)
}

// catCurrent is the section the picker shows alone; ok is false for 全部 (or when the section has gone).
func (a *App) catCurrent() (string, bool) {
	if a.byGroup() {
		g := a.currentGroup()
		return g, g != ""
	}
	if a.sectioned() && a.catOn && slices.Contains(a.catList(), a.catSel) {
		return a.catSel, true
	}
	return "", false
}

// pickCat shows one section (on) or all of them.
func (a *App) pickCat(k string, on bool) {
	if a.byGroup() {
		a.groupIdx = 0
		if on {
			a.groupIdx = slices.Index(a.groups, k) + 1
		}
		return
	}
	a.catSel, a.catOn = k, on
}

// setGroupBy changes the way of grouping; the section shown stays when the new way has one of the same name, else the
// picker goes back to 全部. save keeps the choice in the settings.
func (a *App) setGroupBy(b groupby.By, save bool) {
	if b == "" {
		b = groupby.Group
	}
	if save {
		a.saveSetting(keyGroupBy, string(b))
	}
	if b == a.curGroupBy() && a.groupBy != "" {
		return
	}
	k, on := a.catCurrent()
	a.groupBy = b
	a.groupIdx, a.catSel, a.catOn = 0, "", false
	if on && slices.Contains(a.catList(), k) {
		a.pickCat(k, true)
	}
}

// groupByPicker is the button in front of the group picker that chooses the way of grouping. In a narrow window it
// shows its icon alone.
func (a *App) groupByPicker(c *ui.Context, tk *Tokens, compact bool) {
	by := a.curGroupBy()
	tip := fmt.Sprintf(tr("分组方式：%s"), by.Label())
	b := ui.ButtonBase(c.Key("group-by")).Height(30).Radius(8).Row().AlignItems(ui.Center).Gap(5).
		Background(tk.Panel).Border(1, tk.Line).Cursor(ui.CursorPointer).Shrink(0).Label(tr("分组方式"))
	if compact {
		b.Width(30).Justify(ui.Center) // the icon alone
	} else {
		b.Padding(0, 6, 0, 9)
	}
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	a.tipBelow(c, tk, b, tip)
	b.Children(func() {
		ui.Icon(c, groupByIcon(by)).FontSize(14).TextColor(tk.Muted)
		if !compact {
			ui.Text(c, by.Label()).FontSize(12.5).TextColor(tk.Muted).SingleLine()
			ui.Icon(c, iDown).FontSize(13).TextColor(tk.Faint)
		}
	})
	b.PopoverMenuButton(a.groupByItems, a.menuLook(tk))
}

// groupByItems are the ways of grouping, as menu items: the picker's menu, and on a phone a submenu of the group
// picker's (the picker's button gives way there).
func (a *App) groupByItems(m *ui.Menu) {
	by := a.curGroupBy()
	for _, o := range groupby.All {
		if o == groupby.None {
			m.Separator()
		}
		if m.Item(o.Label()).Icon(menuIcon(groupByIcon(o))).Checked(o == by).Chosen() {
			a.setGroupBy(o, true)
		}
	}
}
