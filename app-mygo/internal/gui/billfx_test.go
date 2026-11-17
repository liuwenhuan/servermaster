package gui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// hoverTip rests the pointer on the element showing s and returns the texts that appeared (the tooltip's).
func hoverTip(t *testing.T, tt *ui.Tester, s string) []string {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("%q not shown: %q", s, tt.Texts())
	}
	before := map[string]bool{}
	for _, x := range tt.Texts() {
		before[x] = true
	}
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	settle(tt)
	var out []string
	for _, x := range tt.Texts() {
		if !before[x] {
			out = append(out, x)
		}
	}
	return out
}

func TestBillingStatusTooltipByCurrency(t *testing.T) {
	a, _, fb, _ := m34App(t)
	fb.mu.Lock()
	fb.fx = billFx{Source: "Frankfurter (ECB)", At: time.Date(2026, 11, 17, 8, 0, 0, 0, time.Local)}
	fb.mu.Unlock()
	a.refreshBilling()
	tt := ui.NewTester(a.View, 1100, 700)
	settle(tt)
	wantTexts(t, tt, "费用 · 本月 ¥193.84")

	tip := billTip(a.billSum)
	for _, w := range []string{
		"每月合计 ¥193.84（按当前汇率折算为 CNY）",
		"CNY 8.25/月",
		"USD 26.07/月 ≈ ¥185.59（1 USD = 7.12，手动）",
		"JPY 500.00/月 · 缺少汇率，未计入合计",
		"汇率：手动填写",
		"缺少 JPY 的汇率",
	} {
		if !strings.Contains(tip, w) {
			t.Errorf("tooltip lacks %q:\n%s", w, tip)
		}
	}
	// The base currency comes first, the currency without a rate last.
	if i, j := strings.Index(tip, "CNY 8.25"), strings.Index(tip, "JPY 500"); i < 0 || j < i {
		t.Errorf("order:\n%s", tip)
	}
	got := strings.Join(hoverTip(t, tt, "费用 · 本月 ¥193.84"), "\n")
	if !strings.Contains(got, "USD 26.07/月 ≈ ¥185.59") || !strings.Contains(got, "按币种：") {
		t.Errorf("hover shows %q", got)
	}
	shot(t, tt, "billfx-tooltip")

	// Automatic rates: the source and time are named.
	sum := a.billSum
	sum.Rates = []billRate{{Cur: "USD", Rate: 7.1234, Source: "Frankfurter (ECB)", At: sum.Fx.At}}
	sum.ByCur[1].Manual = false
	sum.ByCur[1].Rate = 7.1234
	tip = billTip(sum)
	if !strings.Contains(tip, "（1 USD = 7.1234，自动）") || !strings.Contains(tip, "汇率：Frankfurter (ECB) · 更新于 2026-11-17 08:00") {
		t.Errorf("auto tooltip:\n%s", tip)
	}
	sum.Fx.Err, sum.Fx.Auto = "HTTP 503", true
	if tip = billTip(sum); !strings.Contains(tip, "最近一次获取失败，使用上次的汇率") {
		t.Errorf("failed fetch tooltip:\n%s", tip)
	}

	// Narrow window: just the amount.
	tt.Move(5, 5)
	tt.SetSize(420, 700)
	settle(tt)
	wantTexts(t, tt, "¥193.84/月")
	shot(t, tt, "billfx-narrow")
}

func TestBillingSettingsAutoRates(t *testing.T) {
	a, _, fb, _ := m34App(t)
	a.testUpdate = func(fn func()) { fn() }
	fb.mu.Lock()
	fb.fx = billFx{Source: "Frankfurter (ECB)", At: time.Date(2026, 11, 17, 8, 0, 0, 0, time.Local)}
	fb.mu.Unlock()
	a.refreshBilling()
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openSettings("费用")
	settle(tt)
	wantTexts(t, tt, "自动获取汇率", "来源 Frankfurter (ECB) · 更新于 2026-11-17 08:00", "立即更新", "正在使用的汇率",
		"1 EUR = 7.74 CNY · 手动", "1 USD = 7.12 CNY · 手动", "JPY · 没有汇率，不计入合计")
	shot(t, tt, "billfx-settings")

	if err := tt.Click("立即更新"); err != nil {
		t.Fatal(err)
	}
	fxWait(t, tt, func() bool { return !a.fxBusy })
	fb.mu.Lock()
	n := fb.refreshes
	fb.mu.Unlock()
	if n != 1 {
		t.Errorf("refreshes %d", n)
	}
	wantTexts(t, tt, "汇率已更新")

	fb.mu.Lock()
	fb.fxErr = errors.New("HTTP 503 down")
	fb.mu.Unlock()
	if err := tt.Click("立即更新"); err != nil {
		t.Fatal(err)
	}
	fxWait(t, tt, func() bool { return !a.fxBusy })
	wantTexts(t, tt, "更新失败：HTTP 503 down")

	// Turning the switch off saves AutoRates.
	a.settings.bil.auto = false
	tt.Frame()
	tt.Frame()
	fb.mu.Lock()
	last := fb.saved[len(fb.saved)-1]
	fb.mu.Unlock()
	if last.AutoRates {
		t.Errorf("auto rates still on: %+v", last)
	}
	settle(tt)
	if _, ok := tt.Find("立即更新"); ok {
		t.Error("立即更新 shows with automatic rates off")
	}
}

func fxWait(t *testing.T, tt *ui.Tester, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		tt.Frame()
		if ok() {
			settle(tt)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out")
}

func TestBillingFetchesRatesWhenDue(t *testing.T) {
	a, _, fb, _ := m34App(t)
	a.testUpdate = func(fn func()) { fn() }
	fb.mu.Lock()
	fb.needFx = true
	fb.mu.Unlock()
	a.refreshBilling()
	for i := 0; i < 100 && a.fxBusy; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if fb.stale != 1 || a.billSum.Fx.Source != "Frankfurter (ECB)" || a.billSum.NeedFx {
		t.Errorf("stale calls %d fx %+v need %v", fb.stale, a.billSum.Fx, a.billSum.NeedFx)
	}
}

// TestBillingRealCoreAutoRates runs the real adapter: rates come from a fake rate service, 立即更新 goes through the
// action billing.rates_refresh, and the status bar shows the converted total.
func TestBillingRealCoreAutoRates(t *testing.T) {
	a := fixture(t)
	a.testUpdate = func(fn func()) { fn() }
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"amount":1.0,"base":"CNY","date":"2026-11-16","rates":{"USD":0.14,"EUR":0.125}}`)
	}))
	defer srv.Close()
	a.Core.Billing.FxSources = []billing.FxSource{{ID: "frankfurter", Name: "Frankfurter (ECB)", URL: srv.URL + "/latest?base=%s"}}
	a.Core.Billing.HTTP = func() *http.Client { return srv.Client() }
	due := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	for _, b := range []store.Billing{
		{ServerID: "tokyo-web-01", Price: 7, Currency: "USD", CycleMonths: 1, NextDue: due},
		{ServerID: "fra-db-01", Price: 24, Currency: "EUR", CycleMonths: 3, NextDue: due},
		{ServerID: "hk-cn2-gia", Price: 30, Currency: "CNY", CycleMonths: 1, NextDue: due},
	} {
		if err := a.Core.BillingSave(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	a.svc = newCoreServices(a.Core)
	a.svc.billing.(*coreBilling).act = a.formActionCtx
	a.refreshBilling() // due: fetched in the background
	for i := 0; i < 200 && a.fxBusy; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	// 7/0.14 + 24/0.125/3 + 30 = 50 + 64 + 30
	if a.billSum.Month != 144 || len(a.billSum.MissingFor) != 0 || a.billSum.Fx.Source != "Frankfurter (ECB)" {
		t.Fatalf("summary %+v", a.billSum)
	}
	tt := ui.NewTester(a.View, 1100, 700)
	settle(tt)
	wantTexts(t, tt, "费用 · 本月 ¥144.00")
	tip := billTip(a.billSum)
	for _, w := range []string{"USD 7.00/月 ≈ ¥50.00（1 USD = 7.1429，自动）", "EUR 8.00/月 ≈ ¥64.00（1 EUR = 8，自动）", "CNY 30.00/月", "汇率：Frankfurter (ECB) · 更新于 "} {
		if !strings.Contains(tip, w) {
			t.Errorf("tooltip lacks %q:\n%s", w, tip)
		}
	}
	// A manual EUR rate overrides; 立即更新 runs the action.
	st := a.svc.billing.Settings()
	st.Rates = map[string]float64{"EUR": 9}
	if err := a.svc.billing.SaveSettings(st); err != nil {
		t.Fatal(err)
	}
	a.refreshRates()
	for i := 0; i < 200 && a.fxBusy; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if a.fxMsg != "汇率已更新" || a.billSum.Month != 152 { // 50 + 72 + 30
		t.Errorf("after refresh: %q month %v", a.fxMsg, a.billSum.Month)
	}
	if !strings.Contains(billTip(a.billSum), "EUR 8.00/月 ≈ ¥72.00（1 EUR = 9，手动）") {
		t.Errorf("manual override tooltip:\n%s", billTip(a.billSum))
	}
}

func TestBillingNoDueDateCounted(t *testing.T) {
	a := fixture(t)
	ctx := context.Background()
	due := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	for _, b := range []store.Billing{
		{ServerID: "tokyo-web-01", Price: 30, Currency: "CNY", CycleMonths: 1, NextDue: due},
		{ServerID: "fra-db-01", Price: 5, Currency: "USD", CycleMonths: 1},
	} {
		if err := a.Core.BillingSave(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Core.SaveBillingConfig(ctx, billing.Config{Base: "CNY", Rates: map[string]float64{"USD": 7}}); err != nil {
		t.Fatal(err)
	}
	a.svc = newCoreServices(a.Core)
	a.refreshBilling()
	if a.billSum.Month != 65 {
		t.Fatalf("month %v", a.billSum.Month)
	}
	if tip := billTip(a.billSum); !strings.Contains(tip, "USD 5.00/月 ≈ ¥35.00") {
		t.Errorf("tooltip:\n%s", tip)
	}
	tt := ui.NewTester(a.View, 1100, 900)
	a.openBilling()
	settle(tt)
	wantTexts(t, tt, "费用 · 本月 ¥65.00", "未填到期日", "无日期")
	shot(t, tt, "billfx-nodue")
	if a.dueSoon("fra-db-01") {
		t.Error("a server without a due date is not due")
	}
}
