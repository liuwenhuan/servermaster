package billing

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/shared"
)

type vec struct {
	Kind        string             `json:"kind"`
	Name        string             `json:"name"`
	Base        string             `json:"base"`
	Rates       map[string]float64 `json:"rates"`
	Items       []Item2            `json:"items"`
	NextDue     string             `json:"next_due"`
	CycleMonths int                `json:"cycle_months"`
	AutoRenew   bool               `json:"auto_renew"`
	Today       string             `json:"today"`
	RemindDays  []int              `json:"remind_days"`
	Notified    []string           `json:"notified"`
	Expect      json.RawMessage    `json:"expect"`
}

// Item2 mirrors Item with the JSON names of the vectors.
type Item2 struct {
	ID          string  `json:"id"`
	Price       float64 `json:"price"`
	Currency    string  `json:"currency"`
	CycleMonths int     `json:"cycle_months"`
}

func vectors(t *testing.T) []vec {
	t.Helper()
	b, err := shared.TestData.ReadFile("testdata/billing/cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var out []vec
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var v vec
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if len(out) < 20 {
		t.Fatalf("only %d vectors", len(out))
	}
	return out
}

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		t.Fatal(err)
	}
	// midday in a non-UTC zone: only the calendar date may matter
	return time.Date(d.Year(), d.Month(), d.Day(), 13, 30, 0, 0, time.FixedZone("x", 8*3600))
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestVectors(t *testing.T) {
	counts := map[string]int{}
	for _, v := range vectors(t) {
		counts[v.Kind]++
		t.Run(v.Kind+"/"+v.Name, func(t *testing.T) {
			switch v.Kind {
			case "convert":
				var want struct {
					Monthly      map[string]*float64 `json:"monthly"`
					MonthlyTotal float64             `json:"monthly_total"`
					Yearly       float64             `json:"yearly"`
					OneOffTotal  float64             `json:"one_off_total"`
					Missing      []string            `json:"missing"`
				}
				if err := json.Unmarshal(v.Expect, &want); err != nil {
					t.Fatal(err)
				}
				var items []Item
				for _, i := range v.Items {
					items = append(items, Item(i))
				}
				got := Convert(v.Base, v.Rates, items)
				for id, w := range want.Monthly {
					g, ok := got.Monthly[id]
					if (w == nil) == ok || (w != nil && !near(g, *w)) {
						t.Errorf("monthly[%s] = %v,%v want %v", id, g, ok, w)
					}
				}
				if !near(got.MonthlyTotal, want.MonthlyTotal) || !near(got.Yearly, want.Yearly) || !near(got.OneOffTotal, want.OneOffTotal) {
					t.Errorf("totals %v %v %v want %v %v %v", got.MonthlyTotal, got.Yearly, got.OneOffTotal, want.MonthlyTotal, want.Yearly, want.OneOffTotal)
				}
				if len(got.Missing) != len(want.Missing) || (len(want.Missing) > 0 && !reflect.DeepEqual(got.Missing, want.Missing)) {
					t.Errorf("missing %v want %v", got.Missing, want.Missing)
				}
			case "due":
				var want struct {
					DaysLeft     int    `json:"days_left"`
					NextDueAfter string `json:"next_due_after"`
				}
				json.Unmarshal(v.Expect, &want)
				today := day(t, v.Today)
				left, err := DaysLeft(v.NextDue, today)
				if err != nil || left != want.DaysLeft {
					t.Errorf("days_left %d,%v want %d", left, err, want.DaysLeft)
				}
				after, err := Advance(v.NextDue, v.CycleMonths, v.AutoRenew, today)
				if err != nil || after != want.NextDueAfter {
					t.Errorf("advance %q,%v want %q", after, err, want.NextDueAfter)
				}
			case "remind":
				var want struct {
					Fire *int  `json:"fire"`
					Mark []int `json:"mark"`
				}
				json.Unmarshal(v.Expect, &want)
				notified := map[string]bool{}
				for _, k := range v.Notified {
					notified[k] = true
				}
				fire, mark, ok, err := Due(v.NextDue, v.AutoRenew, v.RemindDays, day(t, v.Today), notified)
				if err != nil {
					t.Fatal(err)
				}
				if ok != (want.Fire != nil) || (ok && fire != *want.Fire) {
					t.Errorf("fire %d,%v want %v", fire, ok, want.Fire)
				}
				if len(mark) != len(want.Mark) || (len(mark) > 0 && !reflect.DeepEqual(mark, want.Mark)) {
					t.Errorf("mark %v want %v", mark, want.Mark)
				}
			default:
				t.Fatalf("unknown kind %q", v.Kind)
			}
		})
	}
	for _, k := range []string{"convert", "due", "remind"} {
		if counts[k] == 0 {
			t.Errorf("no %s vectors", k)
		}
	}
}

func TestDueText(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{{3, "hk 还有 3 天到期"}, {1, "hk 还有 1 天到期"}, {0, "hk 今天到期"}, {-4, "hk 已过期 4 天"}} {
		if got := DueText("hk", c.n); got != c.want {
			t.Errorf("DueText(%d) = %q want %q", c.n, got, c.want)
		}
	}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestManagerCheckDedupAndRenewal(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	for _, s := range []store.Server{
		{ID: "a", Alias: "hk-1", Host: "h", Username: "u", AuthType: "agent", RenewURL: "https://example.com/renew"},
		{ID: "b", Alias: "auto-1", Host: "h", Username: "u", AuthType: "agent"},
		{ID: "c", Alias: "far", Host: "h", Username: "u", AuthType: "agent"},
	} {
		if err := st.SaveServer(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	save := func(b store.Billing) {
		t.Helper()
		if err := st.SaveBilling(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	save(store.Billing{ServerID: "a", Price: 5, Currency: "USD", CycleMonths: 1, NextDue: "2026-11-14"})
	save(store.Billing{ServerID: "b", Price: 10, Currency: "CNY", CycleMonths: 1, NextDue: "2026-11-10", AutoRenew: true})
	save(store.Billing{ServerID: "c", Price: 60, Currency: "CNY", CycleMonths: 12, NextDue: "2027-06-01"})

	clock := time.Date(2026, 11, 12, 9, 0, 0, 0, time.Local)
	m := &Manager{Store: st, Now: func() time.Time { return clock }}

	got, err := m.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ServerID != "a" || got[0].Tier != 3 || got[0].DaysLeft != 2 || got[0].RenewURL == "" || got[0].Text() != "hk-1 还有 2 天到期" {
		t.Fatalf("first check: %+v", got)
	}
	rows, _ := st.AllBilling(ctx)
	if rows["b"].NextDue != "2026-12-10" {
		t.Fatalf("auto-renew did not advance: %s", rows["b"].NextDue)
	}

	// a restart (new Manager, same store) does not repeat it
	m2 := &Manager{Store: st, Now: func() time.Time { return clock.Add(time.Hour) }}
	if got, _ = m2.Check(ctx); len(got) != 0 {
		t.Fatalf("repeated reminder after restart: %+v", got)
	}
	// next day: tier 1 fires once
	clock = clock.Add(24 * time.Hour)
	if got, _ = m.Check(ctx); len(got) != 1 || got[0].Tier != 1 || got[0].DaysLeft != 1 {
		t.Fatalf("day 2: %+v", got)
	}
	if got, _ = m.Check(ctx); len(got) != 0 {
		t.Fatalf("day 2 repeated: %+v", got)
	}
	// the user renews: new due date, reminders start over for it
	save(store.Billing{ServerID: "a", Price: 5, Currency: "USD", CycleMonths: 1, NextDue: "2026-11-25"})
	if got, _ = m.Check(ctx); len(got) != 0 {
		t.Fatalf("after renewal (12 days left): %+v", got)
	}
	clock = clock.Add(5 * 24 * time.Hour) // 7 days left
	if got, _ = m.Check(ctx); len(got) != 1 || got[0].Tier != 7 {
		t.Fatalf("after renewal: %+v", got)
	}
}

func TestReportGroupsAndCSV(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	mk := func(id, alias string, b store.Billing) {
		if err := st.SaveServer(ctx, store.Server{ID: id, Alias: alias, Host: "h", Username: "u", AuthType: "agent"}); err != nil {
			t.Fatal(err)
		}
		b.ServerID = id
		if err := st.SaveBilling(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	mk("1", "expired", store.Billing{Price: 10, Currency: "CNY", CycleMonths: 1, NextDue: "2026-11-01"})
	mk("2", "soon", store.Billing{Price: 5, Currency: "USD", CycleMonths: 1, NextDue: "2026-11-15"})
	mk("3", "month", store.Billing{Price: 12, Currency: "EUR", CycleMonths: 12, NextDue: "2026-12-05"})
	mk("4", "later", store.Billing{Price: 99, Currency: "CNY", CycleMonths: 0, NextDue: "2027-03-01"})
	mk("5", "auto", store.Billing{Price: 20, Currency: "CNY", CycleMonths: 1, NextDue: "2026-11-01", AutoRenew: true})
	m := &Manager{Store: st, Now: func() time.Time { return time.Date(2026, 11, 12, 8, 0, 0, 0, time.Local) }}
	if err := m.SaveConfig(ctx, Config{Base: "cny", Rates: map[string]float64{"usd": 7.12, "bad": 0}}); err != nil {
		t.Fatal(err)
	}
	rep, err := m.Report(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range rep.Rows {
		order = append(order, r.Name+":"+r.Group)
	}
	want := []string{"expired:expired", "soon:7d", "auto:30d", "month:30d", "later:later"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("rows %v want %v", order, want)
	}
	if rep.Base != "CNY" || !reflect.DeepEqual(rep.Missing, []string{"EUR"}) {
		t.Fatalf("base %q missing %v", rep.Base, rep.Missing)
	}
	// 10 + 5*7.12 + 20 = 65.6 per month; the EUR plan is excluded, the one-off is not monthly
	if !near(rep.Summary.MonthlyTotal, 65.6) || !near(rep.Summary.OneOffTotal, 99) {
		t.Fatalf("summary %+v", rep.Summary)
	}
	if rep.Rows[2].NextDue != "2026-12-01" || rep.Rows[2].DaysLeft != 19 {
		t.Fatalf("auto-renew row not advanced: %+v", rep.Rows[2])
	}
	csv := CSV(rep)
	if !strings.HasPrefix(csv, "\xef\xbb\xbf服务器,价格") || !strings.Contains(csv, "soon,5.00,USD,月付,2026-11-15,3,否,35.60") {
		t.Fatalf("csv:\n%s", csv)
	}
}
