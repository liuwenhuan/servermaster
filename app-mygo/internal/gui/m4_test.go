package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// opened collects URLs the app asked the system to open.
func captureURLs(a *App) func() []string {
	ch := make(chan string, 8)
	a.openURL = func(u string) error { ch <- u; return nil }
	return func() []string {
		var out []string
		for {
			select {
			case u := <-ch:
				out = append(out, u)
			case <-time.After(200 * time.Millisecond):
				return out
			}
		}
	}
}

func TestBillingSidebar(t *testing.T) {
	a, _, fb, _ := m34App(t)
	urls := captureURLs(a)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	wantTexts(t, tt, "费用 · 本月 ¥193.84")
	if err := tt.Click("费用 · 本月 ¥193.84"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.bill == nil {
		t.Fatal("the title-bar entry did not open the billing sidebar")
	}
	wantTexts(t, tt, "费用与续费", "1 EUR = 7.74 · 1 USD = 7.12 CNY", "每月合计", "全年预计", "¥193.84", "¥2,326.08",
		"已过期", "7 天内", "30 天内", "之后", "已过期 4 天", "还有 3 天", "自动续费", "$6/月", "缺少 JPY 的汇率，这些服务器没有计入合计。",
		"提醒与汇率", "导出 CSV")
	shot(t, tt, "m4-billing-light")

	// Renew opens the provider's page.
	if err := tt.Click("续费 tokyo-web-01"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Fatalf("renew opened %v", got)
	}
	// A server without a renewal page opens its detail.
	if err := tt.Click("续费 la-backup"); err != nil {
		t.Fatal(err)
	}
	if a.detail != "la-backup" {
		t.Errorf("detail %q", a.detail)
	}
	a.openBilling()
	settle(tt)

	// CSV export through the save dialog.
	out := filepath.Join(t.TempDir(), "b.csv")
	a.saveDialog = func(name string) string {
		if !strings.HasSuffix(name, ".csv") {
			t.Errorf("name %q", name)
		}
		return out
	}
	if err := tt.Click("导出 CSV"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(b), "tokyo-web-01") {
		t.Errorf("csv %q err %v", b, err)
	}

	// Without any rate the totals note it; switching the base changes the label.
	fb.mu.Lock()
	fb.st.Base = "USD"
	fb.mu.Unlock()
	a.refreshBilling()
	tt.Frame()
	wantTexts(t, tt, "本月 $193.84")

	// Dark and narrow.
	tt.SetDark(true)
	a.themeMode = ThemeDark
	tt.SetSize(400, 800)
	settle(tt)
	shot(t, tt, "m4-billing-narrow-dark")
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	if a.bill != nil {
		t.Error("back should close the sidebar")
	}
}

func TestBillingRenewWithoutURLOpensDetail(t *testing.T) {
	a, _, _, _ := m34App(t)
	captureURLs(a)
	a.renew("hk-cn2-gia", "")
	if a.detail != "hk-cn2-gia" {
		t.Errorf("detail %q", a.detail)
	}
}

func TestBillingSettingsPage(t *testing.T) {
	a, _, fb, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openSettings("费用")
	settle(tt)
	wantTexts(t, tt, "费用与提醒", "基准币种与汇率", "基准币种", "到期提醒", "流量提醒", "添加汇率", "14 天", "7 天", "80%", "95%")
	shot(t, tt, "m4-settings-billing")
	bs := a.settings.bil
	bs.rates = append(bs.rates, rateRow{cur: "jpy", v: 0.047})
	settle(tt) // the new row moves the chips; clicks use the last laid-out frame
	if err := tt.Click("14 天"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("100%"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.saved) == 0 {
		t.Fatal("settings were not saved")
	}
	last := fb.saved[len(fb.saved)-1]
	if last.Rates["JPY"] != 0.047 || last.Rates["USD"] != 7.12 || last.Base != "CNY" {
		t.Errorf("rates %+v", last)
	}
	if len(last.RemindDays) != 4 || last.RemindDays[0] != 14 {
		t.Errorf("remind %v", last.RemindDays)
	}
	if len(last.TrafficWarns) != 3 || last.TrafficWarns[2] != 100 {
		t.Errorf("warns %v", last.TrafficWarns)
	}
}

func TestServerFormBillingGroupSavesRow(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 2200)
	a.openForm("")
	settle(tt)
	wantTexts(t, tt, "费用（可选）", "价格", "币种", "周期", "下次到期日", "自动续费", "提前提醒", "流量额度（可选）", "每月额度", "计费口径", "计费日",
		"7 天", "月", "季", "半年", "年", "一次性", "进出合计", "GB", "TB")
	shot(t, tt, "m4-form-billing")

	f := a.form
	f.sv.Alias, f.sv.Host = "new-box", "198.51.100.7"
	f.bill.price, f.bill.cur, f.bill.cycleIdx = 49.99, "USD", 3
	f.bill.due = "2026-12-31"
	f.bill.remind[14] = true
	f.bill.quota, f.bill.unitIdx, f.bill.billDay, f.bill.modeIdx = 2, 1, 15, 1
	a.saveForm(f)
	pumpUntil(t, a, tt, "save", func() bool { return a.form == nil })
	all, err := a.Core.Store.AllBilling(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var row store.Billing
	for id, b := range all {
		if strings.HasPrefix(id, "new-box") {
			row = b
		}
	}
	if row.ServerID == "" {
		t.Fatalf("no billing row for the new server: %+v", all)
	}
	if row.Price != 49.99 || row.Currency != "USD" || row.CycleMonths != 12 || row.NextDue != "2026-12-31" || row.AutoRenew {
		t.Errorf("row %+v", row)
	}
	if row.TrafficQuota != 2*tbyte || row.TrafficMode != "out" || row.BillingDay != 15 {
		t.Errorf("traffic fields %+v", row)
	}
	if len(row.RemindDays) != 4 || row.RemindDays[0] != 14 {
		t.Errorf("remind %v", row.RemindDays)
	}

	// Editing loads the stored values back.
	a.openForm(row.ServerID)
	if b := a.form.bill; b.price != 49.99 || b.cur != "USD" || b.cycleIdx != 3 || b.due != "2026-12-31" || b.quota != 2 || b.unitIdx != 1 || b.billDay != 15 || b.modeIdx != 1 {
		t.Errorf("edit form %+v", b)
	}
}

func TestServerFormBillingValidation(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 900)
	a.openForm("")
	settle(tt)
	f := a.form
	f.sv.Alias, f.sv.Host = "bad-date", "198.51.100.8"
	f.bill.price, f.bill.due = 5, "2026-13-45"
	a.saveForm(f)
	if !strings.Contains(f.err, "无法识别到期日") || !strings.Contains(f.err, "推荐写成") {
		t.Errorf("err %q", f.err)
	}
	f.bill.due, f.bill.billDay = "2026-12-01", 40
	a.saveForm(f)
	if !strings.Contains(f.err, "计费日") {
		t.Errorf("err %q", f.err)
	}
	// A form with nothing filled in writes no billing row.
	f.bill = &billForm{cur: "CNY", billDay: 1, remind: map[int]bool{}}
	f.err = ""
	a.saveForm(f)
	pumpUntil(t, a, tt, "save", func() bool { return a.form == nil })
	all, _ := a.Core.Store.AllBilling(t.Context())
	for id := range all {
		if strings.HasPrefix(id, "bad-date") {
			t.Errorf("an empty group created a row: %+v", all[id])
		}
	}
}

func TestCardTrafficBarAndDuePill(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1000)
	settle(tt)
	// The fixtures are dated relative to today (m34fakes_test.go: fra-db-01 in 20 days, hk-cn2-gia in 38).
	in := func(days int) string { return time.Now().AddDate(0, 0, days).Format("01/02") }
	wantTexts(t, tt, "本月流量 78%", "本月流量 41%", "3 天后到期", "已过期 4 天", in(20)+" 到期 · 自动续费", in(38)+" 到期")
	// No quota: the card keeps its uptime instead of a bar.
	noTexts(t, tt, "本月流量 0%")
	shot(t, tt, "m4-cards-traffic-light")
	tt.SetDark(true)
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "m4-cards-traffic-dark")
	// The warning pill renews.
	urls := captureURLs(a)
	if err := tt.Click("3 天后到期"); err != nil {
		t.Fatal(err)
	}
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Errorf("pill opened %v", got)
	}
	// Narrow window.
	tt.SetDark(false)
	a.themeMode = ThemeLight
	tt.SetSize(400, 900)
	settle(tt)
	shot(t, tt, "m4-cards-traffic-narrow")
}

func TestDetailTrafficCardAndCalibration(t *testing.T) {
	a, _, _, ftr := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openDetail("hk-cn2-gia")
	settle(tt)
	wantTexts(t, tt, "本月流量", "来源 vnstat", "780 GB", "按当前速度月底会超出额度", "每月", "进出合计",
		"校准：填入服务商面板显示的本月已用量", "费用与到期", "下次到期")
	shot(t, tt, "m4-detail-traffic")
	a.cal.val = 500
	tt.Frame()
	if err := tt.Click("校准"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	ftr.mu.Lock()
	calls := append([]int64(nil), ftr.calls...)
	ftr.mu.Unlock()
	if len(calls) != 1 || calls[0] != 500*gbyte {
		t.Fatalf("calibrate calls %v", calls)
	}
	tt.Frame()
	wantTexts(t, tt, "500 GB")
	if !strings.Contains(sourceLabel(a.trafficCache["hk-cn2-gia"]), "手动校准") {
		t.Errorf("source %q", sourceLabel(a.trafficCache["hk-cn2-gia"]))
	}
	// Counter source carries the caveat.
	a.openDetail("tokyo-web-01")
	settle(tt)
	wantTexts(t, tt, "来源 网卡计数器 · 软件未运行时可能漏计", "只算出站", "月底预计 600 GB（60%）")
	// A server without a quota explains how to set one.
	a.openDetail("fra-db-01")
	settle(tt)
	wantTexts(t, tt, "还没有设置每月额度。在编辑页的「费用」里填写后，这里会显示百分比和月底预测。")
	shot(t, tt, "m4-detail-traffic-dark-narrow-prep")
	// Calibration failure is shown.
	ftr.mu.Lock()
	ftr.err = errFake
	ftr.mu.Unlock()
	a.cal.val = 3
	tt.Frame()
	tt.Click("校准")
	tt.Frame()
	wantTexts(t, tt, "fake failure")
}

func TestNotificationClickBehaviour(t *testing.T) {
	a, _, _, _ := m34App(t)
	urls := captureURLs(a)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	a.onNotifyClick(core.Notice{Kind: "billing", ServerID: "tokyo-web-01", URL: "https://example.com/renew"})
	if got := urls(); len(got) != 1 || got[0] != "https://example.com/renew" {
		t.Errorf("due click opened %v", got)
	}
	if a.detail != "" {
		t.Error("the detail should not open when there is a renewal page")
	}
	a.onNotifyClick(core.Notice{Kind: "billing", ServerID: "hk-cn2-gia"}) // no renewal URL
	if a.detail != "hk-cn2-gia" {
		t.Errorf("detail %q", a.detail)
	}
	a.closeDetail()
	a.onNotifyClick(core.Notice{Kind: "traffic", ServerID: "tokyo-web-01"}) // traffic never goes to the renew page
	if got := urls(); len(got) != 0 {
		t.Errorf("traffic click opened %v", got)
	}
	if a.detail != "tokyo-web-01" {
		t.Errorf("detail %q", a.detail)
	}
	// The scheduler entry point shows the notification (test hook records the title).
	notes = nil
	a.Notify(core.Notice{Kind: "billing", ServerID: "tokyo-web-01", Title: "续费提醒", Text: "tokyo-web-01 还有 3 天到期", URL: "https://example.com/renew"})
	if len(notes) != 1 || notes[0] != "tokyo-web-01 还有 3 天到期" {
		t.Errorf("notes %v", notes)
	}
}

func TestAssistantTrafficAndBilling(t *testing.T) {
	a, _, _, _ := m34App(t)
	ex := guiExec{a}
	v, err := ex.Traffic(t.Context(), "hk-cn2-gia")
	if err != nil {
		t.Fatal(err)
	}
	m := v.(map[string]any)
	if m["used_bytes"] != 780*gbyte || m["source"] != "vnstat" || m["projected_bytes"] != 1300*gbyte {
		t.Errorf("traffic %v", m)
	}
	v, err = ex.Billing(t.Context(), "tokyo-web-01")
	if err != nil {
		t.Fatal(err)
	}
	m = v.(map[string]any)
	if m["price"] != 6.0 || m["currency"] != "USD" || m["days_left"] != 3 || m["auto_renew"] != false {
		t.Errorf("billing %v", m)
	}
	for k := range m {
		if strings.Contains(k, "url") {
			t.Errorf("billing leaks %q", k)
		}
	}
}
