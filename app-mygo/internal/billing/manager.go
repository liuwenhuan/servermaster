package billing

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// Setting keys (table setting).
const (
	KeyBase     = "billing.base"     // base currency, default DefaultBase
	KeyRates    = "billing.rates"    // JSON object {"USD":7.12}; units of base per unit of the currency
	KeyNotified = "billing.notified" // JSON object serverID -> ["2026-11-19:7", ...]
)

// DefaultBase is the base currency when none is configured.
const DefaultBase = "CNY"

// Config is the currency configuration of the billing views.
type Config struct {
	Base  string             `json:"base"`
	Rates map[string]float64 `json:"rates"`
}

// Manager reads and writes billing state in the store. Now is replaceable in tests.
type Manager struct {
	Store *store.Store
	Now   func() time.Time
	// HTTP gives the client the exchange rates are fetched with (the core passes the proxy-aware one); nil uses a
	// plain client. FxSources are the rate sources: nil means none and no network (main.go sets DefaultFxSources;
	// tests leave it nil or point it at a fake server).
	HTTP      func() *http.Client
	FxSources []FxSource
	fxMu      sync.Mutex
}

// NewManager returns a Manager using the wall clock.
func NewManager(st *store.Store) *Manager { return &Manager{Store: st, Now: time.Now} }

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Config loads the base currency and the manual exchange rates (the automatic ones are in RateTable).
func (m *Manager) Config(ctx context.Context) Config {
	c := Config{Base: strings.ToUpper(strings.TrimSpace(m.Store.Setting(ctx, KeyBase, DefaultBase))), Rates: map[string]float64{}}
	if c.Base == "" {
		c.Base = DefaultBase
	}
	_ = json.Unmarshal([]byte(m.Store.Setting(ctx, KeyRates, "{}")), &c.Rates)
	if c.Rates == nil {
		c.Rates = map[string]float64{}
	}
	return c
}

// SaveConfig stores the base currency and the rate table (currency codes are upper-cased, non-positive rates dropped).
func (m *Manager) SaveConfig(ctx context.Context, c Config) error {
	rates := map[string]float64{}
	for k, v := range c.Rates {
		if k = strings.ToUpper(strings.TrimSpace(k)); k != "" && v > 0 {
			rates[k] = v
		}
	}
	b, _ := json.Marshal(rates)
	base := strings.ToUpper(strings.TrimSpace(c.Base))
	if base == "" {
		base = DefaultBase
	}
	if err := m.Store.SetSetting(ctx, KeyBase, base); err != nil {
		return err
	}
	return m.Store.SetSetting(ctx, KeyRates, string(b))
}

// Reminder is a due notification: the UI shows Text() and opens RenewURL (or the server detail when empty) on click.
type Reminder struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	NextDue  string `json:"next_due"`
	RenewURL string `json:"renew_url"`
	DaysLeft int    `json:"days_left"`
	Tier     int    `json:"tier"` // the remind_days value that fired
}

// Text is the notification text, e.g. "hk-1 还有 3 天到期".
func (r Reminder) Text() string { return DueText(r.Name, r.DaysLeft) }

func (m *Manager) loadNotified(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	_ = json.Unmarshal([]byte(m.Store.Setting(ctx, KeyNotified, "{}")), &out)
	if out == nil {
		out = map[string][]string{}
	}
	return out
}

// Check is the periodic job (at start and then hourly): it advances the due date of auto-renew servers, finds the
// reminders that are owed, records them as notified (so a restart never repeats them) and returns them, soonest first.
// Records of due dates that no longer exist (after a renewal or a deleted server) are dropped.
func (m *Manager) Check(ctx context.Context) ([]Reminder, error) {
	rows, err := m.Store.AllBilling(ctx)
	if err != nil {
		return nil, err
	}
	servers, err := m.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]store.Server{}
	for _, s := range servers {
		byID[s.ID] = s
	}
	today := m.now()
	notified := m.loadNotified(ctx)
	next := map[string][]string{}
	var out []Reminder
	for id, b := range rows {
		sv, ok := byID[id]
		if !ok {
			continue
		}
		if b.AutoRenew {
			nd, err := Advance(b.NextDue, b.CycleMonths, true, today)
			if err == nil && nd != b.NextDue {
				b.NextDue = nd
				if err := m.Store.SaveBilling(ctx, b); err != nil {
					return nil, err
				}
			}
		}
		have := map[string]bool{}
		for _, k := range notified[id] {
			if strings.HasPrefix(k, b.NextDue+":") {
				have[k] = true
				next[id] = append(next[id], k)
			}
		}
		fire, mark, ok, err := Due(b.NextDue, b.AutoRenew, b.RemindDays, today, have)
		if err != nil || !ok {
			continue
		}
		for _, n := range mark {
			next[id] = append(next[id], NotifyKey(b.NextDue, n))
		}
		left, _ := DaysLeft(b.NextDue, today)
		out = append(out, Reminder{ServerID: id, Name: sv.Alias, NextDue: b.NextDue, RenewURL: sv.RenewURL, DaysLeft: left, Tier: fire})
	}
	js, _ := json.Marshal(next)
	if err := m.Store.SetSetting(ctx, KeyNotified, string(js)); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DaysLeft != out[j].DaysLeft {
			return out[i].DaysLeft < out[j].DaysLeft
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Group names of Row.Group, in display order.
const (
	GroupExpired = "expired" // past due and not auto-renewing
	GroupWeek    = "7d"      // due within 7 days (including today)
	GroupMonth   = "30d"     // due in 8..30 days
	GroupLater   = "later"
	GroupNoDue   = "nodue" // no (valid) due date: counted in the totals, never reminded
)

// Row is one server in the billing sidebar.
type Row struct {
	ServerID    string  `json:"server_id"`
	Name        string  `json:"name"`
	Price       float64 `json:"price"`
	Currency    string  `json:"currency"`
	CycleMonths int     `json:"cycle_months"`
	NextDue     string  `json:"next_due"`
	DaysLeft    int     `json:"days_left"`
	AutoRenew   bool    `json:"auto_renew"`
	RenewURL    string  `json:"renew_url"`
	Group       string  `json:"group"`
	Monthly     float64 `json:"monthly"`     // in the base currency, valid when HasMonthly
	HasMonthly  bool    `json:"has_monthly"` // false for one-off prices and currencies without a rate
}

// Report is the data of the billing sidebar and the header entry "本月 ¥xx".
type Report struct {
	Base       string          `json:"base"`
	Rows       []Row           `json:"rows"`        // sorted by group, then due date
	Summary    Summary         `json:"summary"`     // monthly total, yearly estimate, one-offs, currencies missing a rate
	Missing    []string        `json:"missing"`     // same as Summary.Missing, for the UI hint
	ByCurrency []CurrencyTotal `json:"by_currency"` // the costs per original currency (ByCurrency)
	Rates      []RateInfo      `json:"rates"`       // the rates used, of the currencies of the rows, sorted by code
	Fx         FxStatus        `json:"fx"`          // where the automatic rates stand
}

func groupOf(daysLeft int, auto bool) string {
	switch {
	case daysLeft < 0 && !auto:
		return GroupExpired
	case daysLeft <= 7:
		return GroupWeek
	case daysLeft <= 30:
		return GroupMonth
	}
	return GroupLater
}

// Report builds the billing overview. Auto-renew servers whose date has passed are shown with their advanced date
// (Check persists the advance; the view does not need to wait for it).
func (m *Manager) Report(ctx context.Context) (Report, error) {
	rows, err := m.Store.AllBilling(ctx)
	if err != nil {
		return Report{}, err
	}
	servers, err := m.Store.Servers(ctx)
	if err != nil {
		return Report{}, err
	}
	cfg, info, fx := m.RateTable(ctx)
	rates := make(map[string]float64, len(info))
	for k, r := range info {
		rates[k] = r.Rate
	}
	today := m.now()
	var rep Report
	rep.Fx = fx
	rep.Base = cfg.Base
	var items []Item
	for _, sv := range servers {
		b, ok := rows[sv.ID]
		if !ok {
			continue
		}
		due, err := Advance(b.NextDue, b.CycleMonths, b.AutoRenew, today)
		if err != nil {
			due = b.NextDue
		}
		row := Row{ServerID: sv.ID, Name: sv.Alias, Price: b.Price, Currency: b.Currency, CycleMonths: b.CycleMonths,
			AutoRenew: b.AutoRenew, RenewURL: sv.RenewURL, Group: GroupNoDue}
		// A server with a price but no due date still costs money: it is in the totals, in its own group.
		if left, err := DaysLeft(due, today); err == nil {
			row.NextDue, row.DaysLeft, row.Group = due, left, groupOf(left, b.AutoRenew)
		}
		rep.Rows = append(rep.Rows, row)
		items = append(items, Item{ID: sv.ID, Price: b.Price, Currency: b.Currency, CycleMonths: b.CycleMonths})
	}
	rep.Summary = Convert(cfg.Base, rates, items)
	rep.Missing = rep.Summary.Missing
	rep.ByCurrency = ByCurrency(cfg.Base, rates, items)
	for i, t := range rep.ByCurrency {
		if r, ok := info[t.Currency]; ok {
			rep.ByCurrency[i].Origin = r.Origin
			rep.Rates = append(rep.Rates, r)
		}
	}
	sort.Slice(rep.Rates, func(i, j int) bool { return rep.Rates[i].Currency < rep.Rates[j].Currency })
	order := map[string]int{GroupExpired: 0, GroupWeek: 1, GroupMonth: 2, GroupLater: 3, GroupNoDue: 4}
	for i := range rep.Rows {
		if v, ok := rep.Summary.Monthly[rep.Rows[i].ServerID]; ok {
			rep.Rows[i].Monthly, rep.Rows[i].HasMonthly = v, true
		}
	}
	sort.SliceStable(rep.Rows, func(i, j int) bool {
		a, b := rep.Rows[i], rep.Rows[j]
		if order[a.Group] != order[b.Group] {
			return order[a.Group] < order[b.Group]
		}
		if a.NextDue != b.NextDue {
			return a.NextDue < b.NextDue
		}
		return a.Name < b.Name
	})
	return rep, nil
}

// CycleName is the Chinese name of a billing cycle.
func CycleName(months int) string {
	switch months {
	case 0:
		return i18n.Tr("一次性")
	case 1:
		return i18n.Tr("月付")
	case 3:
		return i18n.Tr("季付")
	case 6:
		return i18n.Tr("半年付")
	case 12:
		return i18n.Tr("年付")
	}
	return fmt.Sprintf(i18n.Tr("%d 个月"), months)
}

// CSV renders the report as CSV (UTF-8 with a BOM so spreadsheets detect it): name, price, currency, cycle,
// next due, days left, auto renew, monthly in base.
func CSV(rep Report) string {
	var sb strings.Builder
	sb.WriteString("\xef\xbb\xbf")
	w := csv.NewWriter(&sb)
	_ = w.Write([]string{i18n.Tr("服务器"), i18n.Tr("价格"), i18n.Tr("币种"), i18n.Tr("周期"), i18n.Tr("下次到期"), i18n.Tr("剩余天数"), i18n.Tr("自动续费"), i18n.Tr("月均（") + rep.Base + i18n.Tr("）")})
	for _, r := range rep.Rows {
		monthly := ""
		if r.HasMonthly {
			monthly = fmt.Sprintf("%.2f", r.Monthly)
		}
		auto := i18n.Tr("否")
		if r.AutoRenew {
			auto = i18n.Tr("是")
		}
		left := fmt.Sprint(r.DaysLeft)
		if r.NextDue == "" {
			left = ""
		}
		_ = w.Write([]string{r.Name, fmt.Sprintf("%.2f", r.Price), r.Currency, CycleName(r.CycleMonths), r.NextDue, left, auto, monthly})
	}
	w.Flush()
	return sb.String()
}
