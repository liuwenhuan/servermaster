package billing

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// fxServer is a fake of both rate sources: /ff/latest?base=CNY answers like Frankfurter, /er/CNY like ExchangeRate-API.
type fxServer struct {
	*httptest.Server
	mu    sync.Mutex
	down  map[string]bool // "ff", "er": answer 503
	calls map[string]int
}

func newFxServer(t *testing.T) *fxServer {
	f := &fxServer{down: map[string]bool{}, calls: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/ff/"):
			f.calls["ff"]++
			if f.down["ff"] {
				http.Error(w, `{"message":"down"}`, http.StatusServiceUnavailable)
				return
			}
			base := r.URL.Query().Get("base")
			if base != "CNY" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"message":"not found"}`)
				return
			}
			// No RUB in the ECB data.
			fmt.Fprint(w, `{"amount":1.0,"base":"CNY","date":"2026-11-16","rates":{"USD":0.15,"EUR":0.12,"JPY":24.0}}`)
		case strings.HasPrefix(r.URL.Path, "/er/"):
			f.calls["er"]++
			if f.down["er"] {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			base := strings.TrimPrefix(r.URL.Path, "/er/")
			if base != "CNY" {
				fmt.Fprint(w, `{"result":"error","error-type":"unsupported-code"}`)
				return
			}
			fmt.Fprint(w, `{"result":"success","base_code":"CNY","time_last_update_unix":1794873751,"rates":{"CNY":1,"USD":0.16,"RUB":12.5}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fxServer) sources() []FxSource {
	return []FxSource{
		{ID: "frankfurter", Name: "Frankfurter (ECB)", URL: f.URL + "/ff/latest?base=%s"},
		{ID: "er-api", Name: "ExchangeRate-API", URL: f.URL + "/er/%s"},
	}
}

func (f *fxServer) set(src string, down bool) { f.mu.Lock(); f.down[src] = down; f.mu.Unlock() }
func (f *fxServer) n(src string) int          { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[src] }

func fxSetup(t *testing.T, rows ...store.Billing) (*Manager, *fxServer, *time.Time) {
	t.Helper()
	ctx := context.Background()
	st := openStore(t)
	for _, b := range rows {
		if err := st.SaveServer(ctx, store.Server{ID: b.ServerID, Alias: b.ServerID, Host: "h", Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
		if b.NextDue == "" {
			b.NextDue = "2027-01-01"
		}
		if err := st.SaveBilling(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	srv := newFxServer(t)
	clock := time.Date(2026, 11, 17, 9, 0, 0, 0, time.Local)
	m := &Manager{Store: st, Now: func() time.Time { return clock }, FxSources: srv.sources(), HTTP: func() *http.Client { return srv.Client() }}
	return m, srv, &clock
}

func TestFxAutoAndManualOverride(t *testing.T) {
	ctx := context.Background()
	m, srv, _ := fxSetup(t,
		store.Billing{ServerID: "us", Price: 6, Currency: "USD", CycleMonths: 1},
		store.Billing{ServerID: "eu", Price: 30, Currency: "EUR", CycleMonths: 3},
		store.Billing{ServerID: "cn", Price: 120, Currency: "CNY", CycleMonths: 12},
	)
	if !m.AutoRates(ctx) {
		t.Fatal("automatic rates should default to on")
	}
	if !m.FxStale(ctx) {
		t.Fatal("never fetched: rates are due")
	}
	fetched, err := m.RefreshIfStale(ctx)
	if err != nil || !fetched {
		t.Fatalf("fetched %v err %v", fetched, err)
	}
	if srv.n("ff") != 1 || srv.n("er") != 0 {
		t.Errorf("the first source had everything: calls %v", srv.calls)
	}
	if m.FxStale(ctx) {
		t.Error("fresh rates are not due")
	}
	// A manual USD rate overrides the fetched one; EUR stays automatic.
	if err := m.SaveConfig(ctx, Config{Base: "CNY", Rates: map[string]float64{"USD": 7}}); err != nil {
		t.Fatal(err)
	}
	rep, err := m.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Missing) != 0 {
		t.Errorf("missing %v", rep.Missing)
	}
	// 6*7 + 30/0.12/3 + 120/12 = 42 + 83.333 + 10
	if rep.Summary.MonthlyTotal != 135.33 {
		t.Errorf("monthly total %v", rep.Summary.MonthlyTotal)
	}
	by := map[string]CurrencyTotal{}
	for _, c := range rep.ByCurrency {
		by[c.Currency] = c
	}
	if rep.ByCurrency[0].Currency != "CNY" || by["USD"].Monthly != 6 || by["USD"].MonthlyBase != 42 || by["USD"].Origin != OriginManual ||
		by["EUR"].Monthly != 10 || by["EUR"].MonthlyBase != 83.33 || by["EUR"].Origin != OriginAuto || by["CNY"].MonthlyBase != 10 {
		t.Errorf("by currency %+v", rep.ByCurrency)
	}
	if len(rep.Rates) != 2 || rep.Rates[0].Currency != "EUR" || rep.Rates[0].Source != "Frankfurter (ECB)" || rep.Rates[0].UpdatedAt == 0 ||
		rep.Rates[1].Currency != "USD" || rep.Rates[1].Origin != OriginManual {
		t.Errorf("rates %+v", rep.Rates)
	}
	if !rep.Fx.Auto || rep.Fx.Date != "2026-11-16" || len(rep.Fx.Sources) != 1 {
		t.Errorf("fx %+v", rep.Fx)
	}
	// Turned off, the fetched rates are not used: EUR is missing.
	if err := m.SetAutoRates(ctx, false); err != nil {
		t.Fatal(err)
	}
	rep, _ = m.Report(ctx)
	if len(rep.Missing) != 1 || rep.Missing[0] != "EUR" || m.FxStale(ctx) {
		t.Errorf("auto off: missing %v stale %v", rep.Missing, m.FxStale(ctx))
	}
}

func TestFxSecondSourceFillsAndFallsBack(t *testing.T) {
	ctx := context.Background()
	m, srv, clock := fxSetup(t,
		store.Billing{ServerID: "us", Price: 6, Currency: "USD", CycleMonths: 1},
		store.Billing{ServerID: "ru", Price: 250, Currency: "RUB", CycleMonths: 1},
	)
	if _, err := m.RefreshRates(ctx); err != nil {
		t.Fatal(err)
	}
	c := m.FxCache(ctx)
	// USD from Frankfurter (first wins), RUB only from ExchangeRate-API.
	if !near(c.Rates["USD"], 1/0.15) || c.From["USD"] != "frankfurter" || !near(c.Rates["RUB"], 1/12.5) || c.From["RUB"] != "er-api" {
		t.Errorf("cache %+v", c)
	}
	rep, _ := m.Report(ctx)
	if len(rep.Fx.Sources) != 2 || rep.Fx.Sources[0] != "Frankfurter (ECB)" || rep.Summary.MonthlyTotal != 60 { // 40 + 20
		t.Errorf("report fx %+v total %v", rep.Fx, rep.Summary.MonthlyTotal)
	}

	// The first source down: the second one alone.
	srv.set("ff", true)
	*clock = clock.Add(13 * time.Hour)
	if !m.FxStale(ctx) {
		t.Fatal("13 hours old: due")
	}
	if _, err := m.RefreshRates(ctx); err != nil {
		t.Fatal(err)
	}
	if c := m.FxCache(ctx); !near(c.Rates["USD"], 1/0.16) || c.From["USD"] != "er-api" {
		t.Errorf("fallback cache %+v", c)
	}

	// Both down: the old rates stay, the failure is recorded and not retried at once.
	srv.set("er", true)
	*clock = clock.Add(13 * time.Hour)
	_, err := m.RefreshRates(ctx)
	if err == nil {
		t.Fatal("both sources down should fail")
	}
	c = m.FxCache(ctx)
	if !near(c.Rates["USD"], 1/0.16) || c.Err == "" || !strings.Contains(c.Err, "503") {
		t.Errorf("after failure %+v", c)
	}
	rep, _ = m.Report(ctx)
	if rep.Summary.MonthlyTotal != 57.5 || rep.Fx.Err == "" || len(rep.Missing) != 0 { // 6/0.16 + 20 = 37.5 + 20
		t.Errorf("offline report total %v fx %+v missing %v", rep.Summary.MonthlyTotal, rep.Fx, rep.Missing)
	}
	if m.FxStale(ctx) {
		t.Error("a failure is not retried right away")
	}
	*clock = clock.Add(31 * time.Minute)
	if !m.FxStale(ctx) {
		t.Error("retry after 30 minutes")
	}
}

func TestFxNoRateAnywhere(t *testing.T) {
	ctx := context.Background()
	m, srv, clock := fxSetup(t,
		store.Billing{ServerID: "us", Price: 6, Currency: "USD", CycleMonths: 1},
		store.Billing{ServerID: "xx", Price: 9, Currency: "XAU", CycleMonths: 1},
	)
	srv.set("ff", true)
	srv.set("er", true)
	// Nothing cached and every source down: the manual rate is the fallback, the rest is missing.
	if _, err := m.RefreshRates(ctx); err == nil {
		t.Fatal("want an error")
	}
	if err := m.SaveConfig(ctx, Config{Base: "CNY", Rates: map[string]float64{"USD": 7.2}}); err != nil {
		t.Fatal(err)
	}
	rep, _ := m.Report(ctx)
	if len(rep.Missing) != 1 || rep.Missing[0] != "XAU" || rep.Summary.MonthlyTotal != 43.2 {
		t.Errorf("missing %v total %v", rep.Missing, rep.Summary.MonthlyTotal)
	}
	last := rep.ByCurrency[len(rep.ByCurrency)-1]
	if last.Currency != "XAU" || last.HasRate || last.Monthly != 9 {
		t.Errorf("by currency %+v", rep.ByCurrency)
	}
	// Sources back but neither has XAU: fetched, XAU still missing, and not asked again within the hour.
	srv.set("ff", false)
	srv.set("er", false)
	*clock = clock.Add(time.Hour)
	if _, err := m.RefreshRates(ctx); err != nil {
		t.Fatal(err)
	}
	if srv.n("er") == 0 {
		t.Error("a currency the first source lacks should be asked of the second")
	}
	rep, _ = m.Report(ctx)
	if len(rep.Missing) != 1 || rep.Missing[0] != "XAU" {
		t.Errorf("missing %v", rep.Missing)
	}
	if m.FxStale(ctx) {
		t.Error("an unknown currency must not refetch every time")
	}
}

func TestFxRebase(t *testing.T) {
	ctx := context.Background()
	m, _, _ := fxSetup(t, store.Billing{ServerID: "cn", Price: 70, Currency: "CNY", CycleMonths: 1})
	if err := m.SaveConfig(ctx, Config{Base: "CNY"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RefreshRates(ctx); err != nil {
		t.Fatal(err)
	}
	// The base moves to USD: the CNY-based cache still converts (1 CNY = 0.15 USD) until the next fetch.
	if err := m.SaveConfig(ctx, Config{Base: "USD"}); err != nil {
		t.Fatal(err)
	}
	rep, _ := m.Report(ctx)
	if rep.Summary.MonthlyTotal != 10.5 || len(rep.Missing) != 0 {
		t.Errorf("rebased total %v missing %v", rep.Summary.MonthlyTotal, rep.Missing)
	}
	if m.FxStale(ctx) {
		t.Error("a cache that converts to the new base is not due before its 12 hours")
	}
}

func TestByCurrencyOrder(t *testing.T) {
	got := ByCurrency("CNY", map[string]float64{"USD": 7, "EUR": 8}, []Item{
		{ID: "a", Price: 10, Currency: "EUR", CycleMonths: 1},
		{ID: "b", Price: 3, Currency: "JPY", CycleMonths: 1},
		{ID: "c", Price: 12, Currency: "USD", CycleMonths: 1},
		{ID: "d", Price: 5, Currency: "CNY", CycleMonths: 1},
		{ID: "e", Price: 50, Currency: "USD", CycleMonths: 0},
	})
	var order []string
	for _, t := range got {
		order = append(order, t.Currency)
	}
	if strings.Join(order, ",") != "CNY,USD,EUR,JPY" {
		t.Errorf("order %v", order)
	}
	if got[1].OneOff != 50 || got[1].Servers != 2 || got[1].MonthlyBase != 84 || got[3].HasRate {
		t.Errorf("%+v", got)
	}
}

func TestReportCountsServersWithoutDueDate(t *testing.T) {
	ctx := context.Background()
	m, _, _ := fxSetup(t,
		store.Billing{ServerID: "dated", Price: 10, Currency: "CNY", CycleMonths: 1},
		store.Billing{ServerID: "us", Price: 6, Currency: "USD", CycleMonths: 1},
	)
	// Clear the due date of "us" (fxSetup gives every row one).
	b, _, _ := m.Store.Billing(ctx, "us")
	b.NextDue = ""
	if err := m.Store.SaveBilling(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveConfig(ctx, Config{Base: "CNY", Rates: map[string]float64{"USD": 7}}); err != nil {
		t.Fatal(err)
	}
	rep, err := m.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary.MonthlyTotal != 52 || len(rep.Rows) != 2 || len(rep.ByCurrency) != 2 {
		t.Fatalf("total %v rows %+v by %+v", rep.Summary.MonthlyTotal, rep.Rows, rep.ByCurrency)
	}
	last := rep.Rows[1]
	if last.ServerID != "us" || last.Group != GroupNoDue || last.NextDue != "" || !last.HasMonthly || last.Monthly != 42 {
		t.Errorf("no-due row %+v", last)
	}
	if csv := CSV(rep); !strings.Contains(csv, "us,6.00,USD,月付,,,否,42.00") {
		t.Errorf("csv %q", csv)
	}
	// Never reminded.
	rs, err := m.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.ServerID == "us" {
			t.Errorf("reminder for a server without a due date: %+v", r)
		}
	}
}
