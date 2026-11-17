package actions

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func groupNames(t *testing.T, e *Env) string {
	t.Helper()
	var out []string
	for _, g := range mustCall(t, e, "group.list", `{}`).Data.([]groupCount) {
		out = append(out, g.Name)
	}
	return strings.Join(out, ",")
}

func TestGroupLifecycle(t *testing.T) {
	e, h, _ := testEnv(t)
	if got := groupNames(t, e); got != "生产,备份" {
		t.Fatalf("start %s", got)
	}
	mustCall(t, e, "group.add", `{"name":" 测试 "}`)
	if got := groupNames(t, e); got != "生产,备份,测试" {
		t.Fatalf("add %s", got)
	}
	for _, bad := range []string{`{"name":"测试"}`, `{"name":"  "}`, `{"name":"未分组"}`} {
		if _, err := call(t, e, "group.add", bad); err == nil {
			t.Fatalf("add %s accepted", bad)
		}
	}
	mustCall(t, e, "group.move", `{"name":"测试","position":1}`)
	if got := groupNames(t, e); got != "测试,生产,备份" {
		t.Fatalf("move %s", got)
	}
	mustCall(t, e, "group.move", `{"name":"测试","position":99}`)
	if got := groupNames(t, e); got != "生产,备份,测试" {
		t.Fatalf("move last %s", got)
	}
	mustCall(t, e, "server.update", `{"alias":"db-1","group":"测试"}`)
	mustCall(t, e, "group.rename", `{"name":"测试","new_name":"灰度"}`)
	s, _, _ := findServer(context.Background(), e, "db-1")
	if s.Group != "灰度" {
		t.Fatalf("server group %q", s.Group)
	}
	// 备份 is now empty but kept? it only had db-1, so it is gone; the others stay in order
	if got := groupNames(t, e); got != "生产,灰度" {
		t.Fatalf("rename %s", got)
	}
	if h.Reloads == 0 {
		t.Fatal("host not reloaded")
	}
	if _, err := call(t, e, "group.rename", `{"name":"灰度","new_name":"生产"}`); err == nil {
		t.Fatal("rename onto existing accepted")
	}
	if _, err := call(t, e, "group.rename", `{"name":"nope","new_name":"x"}`); err == nil {
		t.Fatal("rename of unknown accepted")
	}
}

func TestGroupDeleteUngroupsHosts(t *testing.T) {
	e, _, _ := testEnv(t)
	// with hosts: confirm_name is required, and the call that has it is high risk
	if _, err := call(t, e, "group.delete", `{"name":"生产"}`); err == nil {
		t.Fatal("group with hosts deleted without confirmation")
	}
	if _, err := call(t, e, "group.delete", `{"name":"生产","confirm_name":"x"}`); err == nil {
		t.Fatal("wrong confirmation accepted")
	}
	reg := Default(e)
	del, _ := reg.Get("group.delete")
	if del.Level(Args{"confirm_name": "生产"}) != risk.High || del.Level(Args{}) != risk.Medium {
		t.Fatal("risk levels of group.delete")
	}
	mustCall(t, e, "group.delete", `{"name":"生产","confirm_name":"生产"}`)
	s, _, _ := findServer(context.Background(), e, "web-1")
	if s.Group != "" {
		t.Fatalf("host not ungrouped: %q", s.Group)
	}
	if got := groupNames(t, e); got != "备份,"+core.Ungrouped {
		t.Fatalf("after delete %s", got)
	}
	// an empty group goes without a confirmation
	mustCall(t, e, "group.add", `{"name":"空"}`)
	mustCall(t, e, "group.delete", `{"name":"空"}`)
	if got := groupNames(t, e); strings.Contains(got, "空") {
		t.Fatalf("empty group left: %s", got)
	}
	if _, err := call(t, e, "group.delete", `{"name":"未分组","confirm_name":"未分组"}`); err == nil {
		t.Fatal("the ungrouped group deleted")
	}
}

func TestGroupPersistsInSettingsFormat(t *testing.T) {
	e, _, _ := testEnv(t)
	mustCall(t, e, "group.add", `{"name":"新"}`)
	mustCall(t, e, "group.move", `{"name":"新","position":1}`)
	ctx := context.Background()
	var order, extra []string
	if err := json.Unmarshal([]byte(e.Core.Store.Setting(ctx, "ui.group_order", "")), &order); err != nil || strings.Join(order, ",") != "新,生产,备份" {
		t.Fatalf("order %v %v", order, err)
	}
	if err := json.Unmarshal([]byte(e.Core.Store.Setting(ctx, "ui.groups_extra", "")), &extra); err != nil || strings.Join(extra, ",") != "新" {
		t.Fatalf("extra %v %v", extra, err)
	}
}

func TestGroupApprovalCounting(t *testing.T) {
	e, _, _ := testEnv(t)
	reg := Default(e)
	var asked int
	c := approveAll(&asked)
	run := func(name, args string) {
		t.Helper()
		if _, err := reg.Call(context.Background(), c, name, json.RawMessage(args)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	run("group.list", `{}`)
	if asked != 0 {
		t.Fatal("list asked")
	}
	run("group.add", `{"name":"g"}`)
	run("group.rename", `{"name":"g","new_name":"h"}`)
	run("group.move", `{"name":"h","position":1}`)
	run("group.delete", `{"name":"h"}`)
	if asked != 4 {
		t.Fatalf("asked %d, want 4", asked)
	}
}
