package actions

import (
	"context"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() {
	// Only how the home page is laid out: the assistant may change it.
	RegisterSetting(Setting{Key: groupby.SettingKey, Label: i18n.Tr("分组方式"),
		Desc: "How the home page groups the servers into sections and what its group picker lists: by group (the default), by country, by provider, or none (one list without sections). group.list with the same by shows the resulting categories.",
		Type: Enum, Enum: groupby.Values(), Default: string(groupby.Group), AIWritable: true})
	for _, k := range groupby.OrderKeys() {
		RegisterNotOpen(k, "order of the sections or hosts of the home page for one way of grouping (JSON list); set by dragging on the home page")
	}
}

// groupCount is a line of group.list: a group, country or provider with its number of servers and how many are online.
type groupCount struct {
	Name   string `json:"name"`
	Label  string `json:"label,omitempty"` // the shown name, when it differs (country names)
	Hosts  int    `json:"hosts"`
	Online int    `json:"online"`
	Unset  bool   `json:"unset,omitempty"` // the servers without a country / provider
}

// online says whether the monitor sees a server up (fine or with a warning), the way the home page counts it.
func online(e *Env, id string) bool {
	if e.Core.Monitor == nil {
		return false
	}
	sn, ok := e.Core.Monitor.Snapshot(id)
	return ok && (sn.Status == monitor.OK || sn.Status == monitor.Warn)
}

func runGroupList(ctx context.Context, e *Env, a Args) (Result, error) {
	by := groupby.Parse(a.Str("by"))
	servers, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return Result{}, err
	}
	count := func(name string, in func(store.Server) bool) groupCount {
		g := groupCount{Name: name}
		for _, s := range servers {
			if in(s) {
				g.Hosts++
				if online(e, s.ID) {
					g.Online++
				}
			}
		}
		return g
	}
	out := []groupCount{}
	if by == groupby.Group {
		list, err := e.Core.GroupList(ctx)
		if err != nil {
			return Result{}, err
		}
		for _, g := range list {
			out = append(out, count(g.Name, func(s store.Server) bool { return groupDisplay(s.Group) == g.Name }))
		}
		return Result{Summary: fmt.Sprintf(i18n.Tr("共 %d 个分组"), len(out)), Data: out}, nil
	}
	for _, k := range groupby.Categories(servers, by) {
		g := count(k, func(s store.Server) bool { return groupby.Key(s, by) == k })
		if l := groupby.CategoryLabel(by, k); l != k {
			g.Label = l
		}
		g.Unset = k == groupby.Unset && by.Sectioned()
		out = append(out, g)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("按%s共 %d 类"), by.Label(), len(out)), Data: out}, nil
}
