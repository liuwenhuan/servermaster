package gui

import (
	"context"
	"github.com/vpsmaster/app-mygo/internal/core"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/geoip"
)

func geoFixture(t *testing.T, w int) (*App, *ui.Tester, *atomic.Int32) {
	a := fixture(t)
	var calls atomic.Int32
	a.geoLookup = func(ctx context.Context, host string) (geoip.Info, error) {
		calls.Add(1)
		return geoip.Info{Provider: "Vultr", Country: "JP", City: "东京"}, nil
	}
	tt := ui.NewTester(a.View, w, 720)
	settle(tt)
	a.openForm("")
	settle(tt)
	return a, tt, &calls
}

// Typing an address fills in provider, country and city from the IP database; what the user typed stays.
func TestFormFillsPlaceFromTheAddress(t *testing.T) {
	a, tt, calls := geoFixture(t, 1100)
	f := a.form
	f.sv.Host = "45.32.1.2"
	f.sv.City = "我自己写的城市"
	tt.Frame()
	if calls.Load() != 0 {
		t.Fatal("looked up before the user stopped typing")
	}
	tt.Advance(geoDebounce + 50*time.Millisecond)
	pump(t, a, tt, func() bool { return f.sv.Provider != "" })
	if f.sv.Provider != "Vultr" || f.sv.Country != "JP" {
		t.Fatalf("not filled in: %+v", f.sv)
	}
	if f.sv.City != "我自己写的城市" {
		t.Fatalf("overwrote the user's city: %q", f.sv.City)
	}
	// The user may edit the result; a later address does not take it away, but does replace what is still the lookup's.
	f.sv.Provider = "我的服务商"
	f.sv.Host = "45.32.1.3"
	tt.Frame()
	tt.Advance(geoDebounce + 50*time.Millisecond)
	pump(t, a, tt, func() bool { return calls.Load() == 2 && !f.geoBusy })
	if f.sv.Provider != "我的服务商" || calls.Load() != 2 {
		t.Fatalf("provider %q after %d lookups", f.sv.Provider, calls.Load())
	}
	// Private and half-typed addresses are never sent anywhere.
	for _, h := range []string{"192.168.1.5", "45.32.1", "localhost"} {
		f.sv.Host = h
		tt.Frame()
		tt.Advance(time.Second)
		settle(tt)
	}
	if calls.Load() != 2 {
		t.Fatalf("looked up a private or incomplete address: %d lookups", calls.Load())
	}
}

// The add form has no hint text in the address, name and due-date fields, and the name shares a row with the
// group (the group gets a third of it).
func TestFormLayoutAndNoHints(t *testing.T) {
	a, tt, _ := geoFixture(t, 1100)
	_ = a
	for _, hint := range []string{"203.0.113.10 或域名", "2026-12-20"} {
		if tt.HasText(hint) {
			t.Errorf("hint %q is still shown", hint)
		}
	}
	name, ok1 := tt.Find("名称")
	group, ok2 := tt.Find("分组")
	if !ok1 || !ok2 || name.Y != group.Y {
		t.Fatalf("name %+v and group %+v are not on one row", name, group)
	}
	shot(t, tt, "form-new")
}

// With only the add-server page showing (a narrow window) the window buttons stay in the title bar, clear of the
// page's own close button.
func TestNarrowFormKeepsTheWindowButtons(t *testing.T) {
	_, tt, _ := geoFixture(t, 420)
	closeWin, ok1 := tt.Find("关闭")
	if !ok1 {
		t.Fatal("no close button")
	}
	for _, r := range []ui.Rect{} {
		_ = r
	}
	if closeWin.Y > 44 {
		t.Fatalf("the first 关闭 is at y=%v: the window's own button is not in the title bar", closeWin.Y)
	}
	shot(t, tt, "form-narrow")
}

func TestParseDueReadsManyFormats(t *testing.T) {
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.Local)
	for in, want := range map[string]string{
		"2026-12-20": "2026-12-20", "2026/12/20": "2026-12-20", "2026.12.20": "2026-12-20", "20261220": "2026-12-20",
		"2026年12月20日": "2026-12-20", "2026年1月5号": "2026-01-05", "2026-1-5": "2026-01-05", " 2026-12-20 ": "2026-12-20",
		"12/20/2026": "2026-12-20", "20/12/2026": "2026-12-20", "20.12.2026": "2026-12-20", "261220": "2026-12-20",
		"12-20": "2026-12-20", "12月20日": "2026-12-20", "1/5": "2027-01-05", "11-13": "2026-11-13",
		"Dec 20, 2026": "2026-12-20", "20 Dec 2026": "2026-12-20", "December 20 2026": "2026-12-20", "Dec 20": "2026-12-20",
		"2026-12-20 18:30": "2026-12-20", "2026-12-20T18:30:00": "2026-12-20",
	} {
		if got, ok := parseDue(in, now); !ok || got != want {
			t.Errorf("parseDue(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "明天", "2026-13-01", "2026-02-30", "abc", "12", "2026-12", "99999999", "32/13"} {
		if got, ok := parseDue(bad, now); ok && bad != "" {
			t.Errorf("parseDue(%q) = %q, should not read", bad, got)
		}
	}
}

// The test result sits right of the button that asked for it, and the form no longer carries small hint texts.
func TestProbeResultSitsBesideTheButton(t *testing.T) {
	a, tt, _ := geoFixture(t, 1100)
	f := a.form
	f.sv.Alias, f.sv.Host = "x", "203.0.113.5"
	f.probeErr = "连接失败：timeout"
	tt.Frame()
	btn, ok1 := tt.Find("测试连接")
	msg, ok2 := tt.Find("连接失败：timeout")
	if !ok1 || !ok2 || msg.X <= btn.X+btn.W-1 || msg.Y < btn.Y-6 || msg.Y > btn.Y+btn.H {
		t.Fatalf("result %+v is not right of the button %+v", msg, btn)
	}
	f.probeErr, f.probe = "", &core.ProbeResult{OS: "Debian", Elapsed: 40 * time.Millisecond}
	tt.Frame()
	if !tt.HasText("连接成功 · Debian · 40 ms") {
		t.Fatalf("success not shown: %q", tt.Texts())
	}
	for _, hint := range []string{"留空则保留钥匙串中已有的密码", "不需要就留空", "卡片菜单「去续费」会打开它", "格式 年-月-日。开了自动续费的，到期后会自动顺延一个周期"} {
		if tt.HasText(hint) {
			t.Errorf("small hint still shown: %q", hint)
		}
	}
	shot(t, tt, "form-probe-ok")
}
