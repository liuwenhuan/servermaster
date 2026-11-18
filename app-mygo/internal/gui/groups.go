package gui

import (
	"context"
	"log"
	"slices"
	"strings"
)

// ungrouped is the internal name of the group of servers that have none; groupLabel translates it for display.
const ungrouped = "未分组"

func groupLabel(g string) string {
	if g == ungrouped {
		return tr(ungrouped)
	}
	return g
}

// orderGroups sorts names by the user's saved order; names not in it keep their relative position at the end.
func orderGroups(names, order []string) []string {
	out := make([]string, 0, len(names))
	for _, o := range order {
		if slices.Contains(names, o) && !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	for _, n := range names {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func (a *App) groupCount(g string) int {
	n := 0
	for _, s := range a.servers {
		if groupOf(s) == g {
			n++
		}
	}
	return n
}

func (a *App) persistGroups() {
	a.groupOrder = slices.Clone(a.groups)
	a.saveList(keyGroupOrder, a.groups)
	a.saveList(keyGroupsExtra, a.groupExtra)
}

// syncGroups re-reads the group state the Core keeps in the settings and rebuilds a.groups from it.
func (a *App) syncGroups() {
	a.groupOrder = a.settingList(keyGroupOrder)
	a.groupExtra = a.settingList(keyGroupsExtra)
	a.setServers(a.servers)
}

// newGroup adds an empty group (kept in settings until a server joins it).
func (a *App) newGroup(name string) error {
	if a.viewOnly() {
		return errViewOnly()
	}
	if err := a.Core.GroupAdd(context.Background(), name); err != nil {
		return err
	}
	a.syncGroups()
	return nil
}

// moveToGroup puts servers into a group ("" or 未分组 = no group).
func (a *App) moveToGroup(ids []string, group string) error {
	if group == ungrouped {
		group = ""
	}
	ctx := context.Background()
	for _, id := range ids {
		sv, ok := a.Core.Server(id)
		if !ok || sv.Group == group {
			continue
		}
		sv.Group = group
		if err := a.Core.Store.SaveServer(ctx, sv); err != nil {
			return err
		}
	}
	return a.reloadServers(ctx)
}

func (a *App) reloadServers(ctx context.Context) error {
	list, err := a.Core.Reload(ctx)
	if err != nil {
		return err
	}
	a.setServers(list)
	a.persistGroups()
	return nil
}

func (a *App) renameGroup(old, name string) error {
	if a.viewOnly() {
		return errViewOnly()
	}
	list, err := a.Core.GroupRename(context.Background(), old, name)
	if err != nil {
		return err
	}
	a.groupOrder = a.settingList(keyGroupOrder)
	a.groupExtra = a.settingList(keyGroupsExtra)
	a.setServers(list)
	return nil
}

// deleteGroup removes a group; its servers become ungrouped.
func (a *App) deleteGroup(g string) error {
	if a.viewOnly() {
		return errViewOnly()
	}
	list, err := a.Core.GroupDelete(context.Background(), g)
	if err != nil {
		return err
	}
	a.groupIdx = 0
	a.groupOrder = a.settingList(keyGroupOrder)
	a.groupExtra = a.settingList(keyGroupsExtra)
	a.setServers(list)
	return nil
}

// shiftGroup moves a group up (d=-1) or down (d=1) in the tab order.
func (a *App) shiftGroup(g string, d int) {
	i := slices.Index(a.groups, g)
	j := i + d
	if i < 0 || j < 0 || j >= len(a.groups) {
		return
	}
	a.placeGroup(g, j)
}

// placeGroup moves group g to position `to` through the Core and keeps the current tab on the same group.
func (a *App) placeGroup(g string, to int) {
	cur := a.currentGroup()
	if err := a.Core.GroupMove(context.Background(), g, to); err != nil {
		log.Printf("move group: %v", err)
		return
	}
	a.syncGroups()
	if cur != "" {
		a.groupIdx = slices.Index(a.groups, cur) + 1
	}
}

// moveServers is moveToGroup with the error shown as a toast-friendly note on the app.
func (a *App) moveServers(ids []string, group string) {
	if err := a.moveToGroup(ids, group); err != nil {
		log.Printf("move to group: %v", err)
	}
}

// cleanGroup is a group name as stored: trimmed.
func (a *App) cleanGroup(name string) string { return strings.TrimSpace(name) }
