package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Ungrouped is the internal name of the group of servers that have none.
const Ungrouped = "未分组"

// Setting keys of the group state; the GUI used them before the logic moved here, so existing data keeps working.
const (
	SettingGroupOrder  = "ui.group_order"  // JSON array: the display order of the groups
	SettingGroupsExtra = "ui.groups_extra" // JSON array: groups made by the user that may have no server yet
)

// GroupInfo is one group with the number of servers in it.
type GroupInfo struct {
	Name  string `json:"name"`
	Hosts int    `json:"hosts"`
}

func (c *Core) settingList(ctx context.Context, key string) []string {
	var l []string
	_ = json.Unmarshal([]byte(c.Store.Setting(ctx, key, "[]")), &l)
	return l
}

func (c *Core) saveSettingList(ctx context.Context, key string, l []string) error {
	if l == nil {
		l = []string{}
	}
	b, _ := json.Marshal(l)
	return c.Store.SetSetting(ctx, key, string(b))
}

func groupName(s store.Server) string {
	if s.Group == "" {
		return Ungrouped
	}
	return s.Group
}

// groupState derives the groups: those of the servers (in display order), then the empty ones the user made, put in
// the user's saved order.
func (c *Core) groupState(ctx context.Context) (servers []store.Server, names, extra []string, err error) {
	servers, err = c.Store.Servers(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	extra = c.settingList(ctx, SettingGroupsExtra)
	var derived []string
	for _, s := range servers {
		if g := groupName(s); !slices.Contains(derived, g) {
			derived = append(derived, g)
		}
	}
	for _, g := range extra {
		if !slices.Contains(derived, g) {
			derived = append(derived, g)
		}
	}
	names = orderNames(derived, c.settingList(ctx, SettingGroupOrder))
	return servers, names, extra, nil
}

// orderNames sorts names by the saved order; names not in it keep their relative position at the end.
func orderNames(names, order []string) []string {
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

// GroupList returns the groups in display order with their server counts (the group of servers that have none is
// named Ungrouped).
func (c *Core) GroupList(ctx context.Context) ([]GroupInfo, error) {
	servers, names, _, err := c.groupState(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupInfo, 0, len(names))
	for _, n := range names {
		g := GroupInfo{Name: n}
		for _, s := range servers {
			if groupName(s) == n {
				g.Hosts++
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// ValidGroupName trims a name and checks it is usable for a group other than `except` (the group being renamed).
func validGroupName(name, except string, names []string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", errors.New(i18n.Tr("请填写分组名称"))
	case name == Ungrouped:
		return "", fmt.Errorf(i18n.Tr("「%s」是保留名称"), Ungrouped)
	case name != except && slices.Contains(names, name):
		return "", fmt.Errorf(i18n.Tr("已有名为「%s」的分组"), name)
	}
	return name, nil
}

func (c *Core) saveGroups(ctx context.Context, order, extra []string) error {
	if err := c.saveSettingList(ctx, SettingGroupOrder, order); err != nil {
		return err
	}
	return c.saveSettingList(ctx, SettingGroupsExtra, extra)
}

// GroupAdd adds an empty group (kept in the settings until a server joins it).
func (c *Core) GroupAdd(ctx context.Context, name string) error {
	_, names, extra, err := c.groupState(ctx)
	if err != nil {
		return err
	}
	name, err = validGroupName(name, "", names)
	if err != nil {
		return err
	}
	return c.saveGroups(ctx, append(names, name), append(extra, name))
}

// GroupRename renames a group; its servers follow. It returns the reloaded server list.
func (c *Core) GroupRename(ctx context.Context, old, name string) ([]store.Server, error) {
	servers, names, extra, err := c.groupState(ctx)
	if err != nil {
		return nil, err
	}
	if old == Ungrouped || !slices.Contains(names, old) {
		return nil, fmt.Errorf(i18n.Tr("没有名为「%s」的分组"), old)
	}
	name, err = validGroupName(name, old, names)
	if err != nil {
		return nil, err
	}
	if name == old {
		return c.Reload(ctx)
	}
	rename := func(l []string) {
		for i := range l {
			if l[i] == old {
				l[i] = name
			}
		}
	}
	rename(extra)
	rename(names)
	for _, s := range servers {
		if s.Group == old {
			s.Group = name
			if err := c.Store.SaveServer(ctx, s); err != nil {
				return nil, err
			}
		}
	}
	if err := c.saveGroups(ctx, names, extra); err != nil {
		return nil, err
	}
	return c.Reload(ctx)
}

// GroupDelete removes a group; its servers become ungrouped. It returns the reloaded server list.
func (c *Core) GroupDelete(ctx context.Context, name string) ([]store.Server, error) {
	servers, names, extra, err := c.groupState(ctx)
	if err != nil {
		return nil, err
	}
	if name == Ungrouped {
		return nil, fmt.Errorf(i18n.Tr("「%s」是保留名称"), Ungrouped)
	}
	if !slices.Contains(names, name) {
		return nil, fmt.Errorf(i18n.Tr("没有名为「%s」的分组"), name)
	}
	for _, s := range servers {
		if s.Group == name {
			s.Group = ""
			if err := c.Store.SaveServer(ctx, s); err != nil {
				return nil, err
			}
		}
	}
	extra = slices.DeleteFunc(extra, func(s string) bool { return s == name })
	names = slices.DeleteFunc(names, func(s string) bool { return s == name })
	if err := c.saveGroups(ctx, names, extra); err != nil {
		return nil, err
	}
	return c.Reload(ctx)
}

// GroupMove puts a group at position index (0 = first) of the display order; an index past the end means last.
func (c *Core) GroupMove(ctx context.Context, name string, index int) error {
	_, names, extra, err := c.groupState(ctx)
	if err != nil {
		return err
	}
	from := slices.Index(names, name)
	if from < 0 {
		return fmt.Errorf(i18n.Tr("没有名为「%s」的分组"), name)
	}
	index = max(0, min(index, len(names)-1))
	names = slices.Delete(names, from, from+1)
	names = slices.Insert(names, index, name)
	return c.saveGroups(ctx, names, extra)
}
