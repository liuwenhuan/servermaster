package gui

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// chooseGroupBy picks a way of grouping from the 分组方式 picker.
func chooseGroupBy(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click("分组方式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(label); err != nil {
		t.Fatalf("choose %s: %v (menu %q)", label, err, tt.Menu())
	}
	settle(tt)
}

// groupMenu is what the group picker lists.
func groupMenu(t *testing.T, tt *ui.Tester) []string {
	t.Helper()
	if err := tt.Click("按分组筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	m := tt.Menu()
	tt.CloseMenu()
	tt.Frame()
	return m
}

// pickGroup chooses an entry of the group picker.
func pickGroup(t *testing.T, tt *ui.Tester, item string) {
	t.Helper()
	if err := tt.Click("按分组筛选"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.ChooseMenuItem(item); err != nil {
		t.Fatalf("pick %s: %v (menu %q)", item, err, tt.Menu())
	}
	settle(tt)
}

// The 分组方式 picker regroups the home page by country or provider: the group picker lists what the hosts have,
// with online/total, hosts without one under 未设置 last; a pick filters; the section headers follow; the choice is
// kept; a pick that does not exist in the new way goes back to 全部.
func TestGroupByCountryAndProvider(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	if a.curGroupBy() != groupby.Group {
		t.Fatalf("default way %q", a.groupBy)
	}
	// The way of grouping sits in front of the group picker, on the same line.
	by, ok1 := tt.Find("分组方式")
	pick, ok2 := tt.Find("按分组筛选")
	if !ok1 || !ok2 || by.X+by.W > pick.X || by.Y != pick.Y {
		t.Fatalf("pickers %+v %+v", by, pick)
	}
	if m := groupMenu(t, tt); !slices.Equal(m[:3], []string{"全部  4/5", "生产  3/3", "备份  1/2"}) {
		t.Fatalf("by group %q", m)
	}

	// Pick a group, then go to countries: no country is called 生产, so the picker goes back to 全部.
	pickGroup(t, tt, "生产  3/3")
	if tt.HasText("la-backup") {
		t.Fatal("group filter")
	}
	chooseGroupBy(t, tt, "国家")
	if _, on := a.catCurrent(); on || !tt.HasText("la-backup") {
		t.Fatal("the group picked is not a country: the picker should show all")
	}
	wantC := []string{"全部  4/5", "德国 DE  1/1", "美国 US  0/1", "日本 JP  1/1", "新加坡 SG  1/1", "中国香港 HK  1/1"}
	if m := groupMenu(t, tt); !slices.Equal(m, wantC) {
		t.Fatalf("by country %q, want %q", m, wantC)
	}
	for _, h := range []string{"德国 DE", "日本 JP", "中国香港 HK"} {
		if !tt.HasText(h) {
			t.Errorf("no section %q: %q", h, tt.Texts())
		}
	}
	if tt.HasText("生产") {
		t.Error("the group sections are still shown")
	}
	shot(t, tt, "groupby-country")
	if err := tt.Click("分组方式"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	shot(t, tt, "groupby-menu")
	tt.CloseMenu()
	tt.Frame()

	pickGroup(t, tt, "日本 JP  1/1")
	if !tt.HasText("tokyo-web-01") || tt.HasText("fra-db-01") || !tt.HasText("1/1") {
		t.Fatalf("country filter: %q", tt.Texts())
	}
	// 选择本组 selects the hosts of the section.
	if err := tt.Click("选择本组"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.sel) != 1 || !a.sel["tokyo-web-01"] {
		t.Fatalf("select the section: %v", a.sel)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Providers: win-build has none, so it is under 未设置, last.
	chooseGroupBy(t, tt, "服务商")
	wantP := []string{"全部  4/5", "DMIT  1/1", "Hetzner  1/1", "RackNerd  0/1", "Vultr  1/1", "未设置  1/1"}
	if m := groupMenu(t, tt); !slices.Equal(m, wantP) {
		t.Fatalf("by provider %q, want %q", m, wantP)
	}
	pickGroup(t, tt, "未设置  1/1")
	if !tt.HasText("win-build") || tt.HasText("tokyo-web-01") || !tt.HasText("未设置") {
		t.Fatalf("unset filter: %q", tt.Texts())
	}
	pickGroup(t, tt, "Vultr  1/1")
	a.listView = true
	settle(tt)
	if !tt.HasText("Vultr") || !tt.HasText("tokyo-web-01") || tt.HasText("win-build") {
		t.Fatalf("list view by provider: %q", tt.Texts())
	}
	shot(t, tt, "groupby-provider-list")
	a.listView = false

	// A group named like a provider stays picked across the switch.
	if err := a.moveToGroup([]string{"tokyo-web-01"}, "Vultr"); err != nil {
		t.Fatal(err)
	}
	chooseGroupBy(t, tt, "分组名")
	if k, on := a.catCurrent(); !on || k != "Vultr" {
		t.Fatalf("the pick Vultr exists as a group: got %q %v", k, on)
	}

	// The choice is kept: a new window of the app (a restart) groups the same way.
	chooseGroupBy(t, tt, "服务商")
	if v := a.setting(keyGroupBy, ""); v != "provider" {
		t.Fatalf("stored %q", v)
	}
	b := New(a.Core)
	b.isDark = func() bool { return false }
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if b.curGroupBy() != groupby.Provider {
		t.Fatalf("after a restart the way is %q", b.groupBy)
	}

	// The assistant changes it through the setting; the app reads it again.
	a.saveSetting(keyGroupBy, "country")
	a.loadPrefs()
	settle(tt)
	if a.curGroupBy() != groupby.Country || !tt.HasText("日本 JP") {
		t.Fatalf("setting not applied: %q", a.groupBy)
	}
}

// In narrow windows the two pickers and the buttons stay on one line inside the window; the way of grouping shows its
// icon alone. Light and dark.
func TestGroupByNarrow(t *testing.T) {
	a := fixture(t)
	a.setGroupBy(groupby.Country, true)
	a.pickCat("SG", true)
	for _, dark := range []bool{false, true} {
		a.themeMode = ThemeLight
		if dark {
			a.themeMode = ThemeDark
		}
		for _, w := range []int{1100, 560, 420, MinWindowWidth} {
			tt := ui.NewTester(a.View, w, 720)
			settle(tt)
			by, ok1 := tt.Find("分组方式")
			pick, ok2 := tt.Find("按分组筛选")
			add, ok3 := tt.Find("添加")
			if !ok1 || !ok2 || !ok3 {
				t.Fatalf("w=%d: parts missing %v %v %v", w, ok1, ok2, ok3)
			}
			if by.X+by.W > pick.X || pick.X+pick.W > add.X || add.X+add.W > float32(w) || add.Y > pick.Y+pick.H {
				t.Fatalf("w=%d: overlap or overflow: by %+v pick %+v add %+v", w, by, pick, add)
			}
			compact := a.mainWidth(float32(w)) < groupByCompactWidth
			if slices.Contains(tt.Texts(), "国家") == compact {
				t.Errorf("w=%d: compact %v but the label shown is %v", w, compact, !compact)
			}
			shot(t, tt, fmt.Sprintf("groupby-%d-%v", w, map[bool]string{false: "light", true: "dark"}[dark]))
		}
	}
}

// sections are the section keys shown, in order; hostsIn the hosts of one, in order.
func sections(a *App) []string { return a.sortedGroups(a.visible()) }

func hostsIn(a *App, k string) []string {
	var out []string
	for _, s := range a.visible()[k] {
		out = append(out, s.Alias)
	}
	return out
}

// editHosts changes some hosts in the store and reloads them.
func editHosts(t *testing.T, a *App, fn func(s *store.Server)) {
	t.Helper()
	ctx := context.Background()
	for _, s := range a.servers {
		fn(&s)
		if err := a.Core.Store.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.reloadServers(ctx); err != nil {
		t.Fatal(err)
	}
}

// Every way of grouping can be reordered by dragging and keeps its own order of sections and hosts, across a
// restart; by country or provider a host cannot be dragged into another section (it says so while held there);
// 不分组 shows one list without headers.
func TestGroupByDragOrders(t *testing.T) {
	a := fixture(t)
	editHosts(t, a, func(s *store.Server) {
		switch s.ID {
		case "fra-db-01":
			s.Country = "JP" // two hosts in 日本
		case "win-build":
			s.Provider = "Vultr" // two hosts at Vultr
		}
	})
	tt := ui.NewTester(a.View, 1300, 1700) // tall: every section in view
	settle(tt)

	// By country: the hosts of 日本 change places.
	chooseGroupBy(t, tt, "国家")
	if got := sections(a); !slices.Equal(got, []string{"US", "JP", "SG", "HK"}) {
		t.Fatalf("default country order %v", got)
	}
	dragTo(t, tt, "tokyo-web-01", "fra-db-01")
	if got := hostsIn(a, "JP"); !slices.Equal(got, []string{"fra-db-01", "tokyo-web-01"}) {
		t.Fatalf("JP after the drag: %v", got)
	}
	// Onto the host of another country: refused, and it says so while held there.
	f, _ := tt.Find("tokyo-web-01")
	h, _ := tt.Find("hk-cn2-gia")
	x0, y0, x1, y1 := f.X+f.W/2, f.Y+f.H/2, h.X+h.W/2, h.Y+h.H/2+20
	tt.Press(x0, y0)
	tt.Frame()
	for i := 1; i <= 6; i++ {
		k := float32(i) / 6
		tt.Move(x0+(x1-x0)*k, y0+(y1-y0)*k)
		tt.Frame()
	}
	if !a.dropBlocked() || !tt.HasText("不能拖到其他国家") {
		t.Fatalf("no refusal over another country: blocked %v", a.dropBlocked())
	}
	shot(t, tt, "groupby-drag-refused")
	tt.Release(x1, y1)
	settle(tt)
	if sv, _ := a.Core.Server("tokyo-web-01"); sv.Country != "JP" || !slices.Equal(hostsIn(a, "JP"), []string{"fra-db-01", "tokyo-web-01"}) {
		t.Fatalf("the refused drop changed something: %+v %v", sv, hostsIn(a, "JP"))
	}
	// A whole section (all its hosts selected) moves among the sections.
	a.sel["la-backup"] = true
	settle(tt)
	dragTo(t, tt, "la-backup", "hk-cn2-gia")
	if got := sections(a); !slices.Equal(got, []string{"JP", "SG", "HK", "US"}) {
		t.Fatalf("country sections after moving 美国 down: %v", got)
	}
	clear(a.sel)

	// By provider: its own order, untouched by the country one.
	chooseGroupBy(t, tt, "服务商")
	if got := hostsIn(a, "Vultr"); !slices.Equal(got, []string{"tokyo-web-01", "win-build"}) {
		t.Fatalf("Vultr starts in the default order: %v", got)
	}
	dragTo(t, tt, "win-build", "tokyo-web-01")
	if got := hostsIn(a, "Vultr"); !slices.Equal(got, []string{"win-build", "tokyo-web-01"}) {
		t.Fatalf("Vultr after the drag: %v", got)
	}

	// 不分组: one list, no headers; the drag moves a host in it.
	chooseGroupBy(t, tt, "不分组")
	if tt.HasText("选择本组") || tt.HasText("日本 JP") || tt.HasText("生产") {
		t.Fatalf("不分组 still shows section headers: %q", tt.Texts())
	}
	if m := groupMenu(t, tt); !slices.Equal(m, []string{"全部  4/5"}) {
		t.Fatalf("不分组 picker %q", m)
	}
	shot(t, tt, "groupby-none")
	dragTo(t, tt, "hk-cn2-gia", "tokyo-web-01")
	want := []string{"hk-cn2-gia", "tokyo-web-01", "fra-db-01", "la-backup", "win-build"}
	if got := hostsIn(a, ""); !slices.Equal(got, want) {
		t.Fatalf("不分组 after the drag: %v", got)
	}

	// By group: the servers' own order did not move.
	chooseGroupBy(t, tt, "分组名")
	if got := aliasesOf(a, "生产"); !slices.Equal(got, []string{"tokyo-web-01", "fra-db-01", "hk-cn2-gia"}) {
		t.Fatalf("the group order changed: %v", got)
	}

	// A restart: every way comes back with its own order; a new host goes last in its section.
	if err := a.Core.Store.SaveServer(context.Background(), store.Server{ID: "osaka", Alias: "osaka", Group: "生产", Country: "JP",
		Provider: "Vultr", Host: "127.0.0.1", Port: 1, Username: "root", AuthType: "password", Sort: 9}); err != nil {
		t.Fatal(err)
	}
	b := New(a.Core)
	b.isDark = func() bool { return false }
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.setGroupBy(groupby.Country, false)
	if got := sections(b); !slices.Equal(got, []string{"JP", "SG", "HK", "US"}) {
		t.Fatalf("country sections after a restart: %v", got)
	}
	if got := hostsIn(b, "JP"); !slices.Equal(got, []string{"fra-db-01", "tokyo-web-01", "osaka"}) {
		t.Fatalf("JP after a restart: %v", got)
	}
	b.setGroupBy(groupby.Provider, false)
	if got := hostsIn(b, "Vultr"); !slices.Equal(got, []string{"win-build", "tokyo-web-01", "osaka"}) {
		t.Fatalf("Vultr after a restart: %v", got)
	}
	b.setGroupBy(groupby.None, false)
	if got := hostsIn(b, ""); !slices.Equal(got, append(want, "osaka")) {
		t.Fatalf("不分组 after a restart: %v", got)
	}

	// Narrow and dark: the row still fits, 不分组 has no headers.
	b.themeMode = ThemeDark
	for _, w := range []int{420, MinWindowWidth} {
		nt := ui.NewTester(b.View, w, 720)
		settle(nt)
		by, ok1 := nt.Find("分组方式")
		pick, ok2 := nt.Find("按分组筛选")
		add, ok3 := nt.Find("添加")
		if !ok1 || !ok2 || !ok3 || by.X+by.W > pick.X || pick.X+pick.W > add.X || add.X+add.W > float32(w) {
			t.Fatalf("w=%d: the row does not fit: %+v %+v %+v", w, by, pick, add)
		}
		if nt.HasText("选择本组") {
			t.Fatalf("w=%d: headers in 不分组", w)
		}
		shot(t, nt, fmt.Sprintf("groupby-none-%d-dark", w))
	}
}
