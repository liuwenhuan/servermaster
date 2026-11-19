package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// listPad is the padding the list has at its two sides.
const listPad = 28

// cardFlow lays the groups out one under the other: each group has its header (name, count, a hairline and "选择本组")
// and under it a grid of its cards, as many columns as fit. There is no frame around a group.
func (a *App) cardFlow(c *ui.Context, tk *Tokens, groups []string, vis map[string][]store.Server, w float32) {
	inner := a.mainWidth(w) - listPad
	cols := cardColumns(inner)
	idx := 0
	for _, g := range groups {
		rows := vis[g]
		if a.sectioned() { // 不分组: one grid, no header
			a.groupHeader(c.Key("gh-"+g), tk, g, rows)
		}
		if len(rows) == 0 {
			ui.Text(c.Key("empty-"+g), tr("空分组")).FontSize(12).TextColor(tk.Faint).Padding(6, 2)
			continue
		}
		grid := ui.Grid(c.Key("grid-" + g)).Columns(cols).Gap(layout.CardGap)
		if a.bodies != nil {
			a.bodies[g] = grid.Bounds() // a lifted section is dropped anywhere on it, beside its cards too
		}
		grid.Children(func() {
			for _, s := range rows {
				a.card(c.Key(s.ID), tk, s, idx)
				idx++
			}
		})
	}
}
