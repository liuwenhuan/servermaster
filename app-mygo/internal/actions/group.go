package actions

import (
	"context"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func init() { register(groupActions) }

// groupHosts is the number of servers in a group (0 when it does not exist).
func groupHosts(ctx context.Context, e *Env, name string) (n int, exists bool, err error) {
	list, err := e.Core.GroupList(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, g := range list {
		if g.Name == name {
			return g.Hosts, true, nil
		}
	}
	return 0, false, nil
}

func groupActions() []Action {
	return []Action{
		{
			Domain: "group", Op: "list",
			Summary: "List the server groups in display order with their number of servers (hosts) and how many are online. The group of servers that have none is named \"" + core.Ungrouped + "\". With by=country or by=provider it lists the countries (ISO codes, with label = localized name) or providers the servers have instead, the ones with none last as name \"\" (unset: true); by=none gives one line for all the servers (empty name, label 全部). The home page groups the same way when the setting " + groupby.SettingKey + " is set to that value.",
			Params: []Param{{Name: "by", Type: Enum, Enum: groupby.Values(), Default: "group",
				Desc: "What to group by: group (the default), country, provider or none."}},
			Risk: risk.Low,
			Describe: func(a Args) string {
				if b := groupby.Parse(a.Str("by")); b == groupby.None {
					return i18n.Tr("统计全部主机")
				} else if b != groupby.Group {
					return fmt.Sprintf(i18n.Tr("按%s统计主机"), b.Label())
				}
				return i18n.Tr("列出分组")
			},
			Covers: []string{"GroupList"},
			Run:    runGroupList,
		},
		{
			Domain: "group", Op: "add",
			Summary: "Create an empty group; servers join it with server.add or server.update (group).",
			Params:  []Param{{Name: "name", Type: String, Desc: "Name of the new group.", Required: true}},
			Risk:    risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("新建分组「%s」"), strings.TrimSpace(a.Str("name")))
			},
			Covers: []string{"GroupAdd"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				if err := e.Core.GroupAdd(ctx, a.Str("name")); err != nil {
					return Result{}, err
				}
				reloadHost(ctx, e)
				name := strings.TrimSpace(a.Str("name"))
				return Result{Summary: fmt.Sprintf(i18n.Tr("已新建分组「%s」"), name), Data: map[string]any{"name": name}}, nil
			},
		},
		{
			Domain: "group", Op: "rename",
			Summary: "Rename a group; its servers stay in it.",
			Params: []Param{
				{Name: "name", Type: String, Desc: "Current name of the group.", Required: true},
				{Name: "new_name", Type: String, Desc: "New name.", Required: true},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把分组「%s」改名为「%s」"), a.Str("name"), strings.TrimSpace(a.Str("new_name")))
			},
			Covers: []string{"GroupRename"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				if _, err := e.Core.GroupRename(ctx, a.Str("name"), a.Str("new_name")); err != nil {
					return Result{}, err
				}
				reloadHost(ctx, e)
				nn := strings.TrimSpace(a.Str("new_name"))
				return Result{Summary: fmt.Sprintf(i18n.Tr("分组「%s」已改名为「%s」"), a.Str("name"), nn), Data: map[string]any{"name": nn}}, nil
			},
		},
		{
			Domain: "group", Op: "delete",
			Summary: "Delete a group. Its servers are not deleted: they become ungrouped. Deleting a group that still has servers is high risk and needs confirm_name.",
			Params: []Param{
				{Name: "name", Type: String, Desc: "Name of the group.", Required: true},
				{Name: "confirm_name", Type: String, Desc: "The name again; required when the group still has servers."},
			},
			// An empty group is only a label (Medium); with servers it changes where every one of them is listed (High). The
			// count is read when the arguments are checked, which is when the user is shown the question.
			Risk: risk.High,
			RiskOf: func(a Args) risk.Level {
				if groupDeleteNeedsConfirm(a) {
					return risk.High
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除分组「%s」（其中的服务器会变为未分组）"), a.Str("name"))
			},
			Covers: []string{"GroupDelete"},
			Run:    runGroupDelete,
		},
		{
			Domain: "group", Op: "move",
			Summary: "Change the display order of a group: position 1 is first.",
			Params: []Param{
				{Name: "name", Type: String, Desc: "Name of the group.", Required: true},
				{Name: "position", Type: Int, Desc: "New place, counting from 1; a number past the end means last.", Required: true},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把分组「%s」移到第 %d 位"), a.Str("name"), a.Int("position"))
			},
			Covers: []string{"GroupMove"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				pos := max(1, a.Int("position"))
				if err := e.Core.GroupMove(ctx, a.Str("name"), pos-1); err != nil {
					return Result{}, err
				}
				reloadHost(ctx, e)
				return Result{Summary: fmt.Sprintf(i18n.Tr("分组「%s」已移到第 %d 位"), a.Str("name"), pos), Data: map[string]any{"name": a.Str("name"), "position": pos}}, nil
			},
		},
	}
}

// groupDeleteNeedsConfirm: the risk can only depend on the arguments (RiskOf has no Env), so a delete that carries
// confirm_name is the one the caller made knowing the group has servers; run checks the real count either way.
func groupDeleteNeedsConfirm(a Args) bool { return a.Has("confirm_name") }

func runGroupDelete(ctx context.Context, e *Env, a Args) (Result, error) {
	name := a.Str("name")
	n, exists, err := groupHosts(ctx, e, name)
	if err != nil {
		return Result{}, err
	}
	if !exists {
		return Result{}, fmt.Errorf(i18n.Tr("没有名为「%s」的分组"), name)
	}
	if n > 0 && a.Str("confirm_name") != name {
		return Result{}, fmt.Errorf(i18n.Tr("分组「%s」里还有 %d 台服务器，请用 confirm_name 再给一次分组名确认；它们会变为未分组"), name, n)
	}
	if _, err := e.Core.GroupDelete(ctx, name); err != nil {
		return Result{}, err
	}
	reloadHost(ctx, e)
	return Result{Summary: fmt.Sprintf(i18n.Tr("已删除分组「%s」，%d 台服务器变为未分组"), name, n), Data: map[string]any{"deleted": name, "ungrouped_hosts": n}}, nil
}
