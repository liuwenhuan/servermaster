package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Automatic exchange rates: the rates of the currencies the servers are billed in are fetched from free, key-less HTTPS
// sources and cached in the settings table (KeyFxCache). A manual rate (KeyRates) of a currency overrides the fetched
// one. See spec/design/billing-fx.md.

// Setting keys of the automatic rates.
const (
	KeyFxAuto  = "billing.fx_auto"  // "true" (default) or "false": fetch rates and use them where no manual rate is set
	KeyFxCache = "billing.fx_cache" // JSON FxCache: the last fetched rates, their source and time
)

// FxMaxAge is how old fetched rates may get before they are fetched again (the sources update once a day).
const FxMaxAge = 12 * time.Hour

// fxRetryAfter keeps a failed fetch from being retried at every start or refresh of the window.
const fxRetryAfter = 30 * time.Minute

// Rate origins of RateInfo.Origin.
const (
	OriginManual = "manual"
	OriginAuto   = "auto"
)

// FxSource is a rate source. URL has one %s for the base currency. Both shipped sources answer "1 base = x currency"
// with a JSON object "rates" (Frankfurter: base/date; ExchangeRate-API: result/base_code/time_last_update_unix).
type FxSource struct {
	ID   string
	Name string // shown as the data source
	URL  string
}

// DefaultFxSources are the real sources, injected by the app (main.go) into Manager.FxSources; tried in order; the second one fills what the first could not give (it has more currencies).
var DefaultFxSources = []FxSource{
	{ID: "frankfurter", Name: "Frankfurter (ECB)", URL: "https://api.frankfurter.dev/v1/latest?base=%s"},
	{ID: "er-api", Name: "ExchangeRate-API", URL: "https://open.er-api.com/v6/latest/%s"},
}

// FxCache is what KeyFxCache holds.
type FxCache struct {
	Base      string             `json:"base"`
	Rates     map[string]float64 `json:"rates"` // units of Base per unit of the currency, like Config.Rates
	From      map[string]string  `json:"from"`  // currency -> FxSource.ID
	FetchedAt int64              `json:"fetched_at,omitempty"`
	Date      string             `json:"date,omitempty"` // the data date the first source reported
	TriedAt   int64              `json:"tried_at,omitempty"`
	Err       string             `json:"error,omitempty"` // the last attempt failed (the rates are older ones)
}

// RateInfo is the rate a currency is converted with.
type RateInfo struct {
	Currency  string  `json:"currency"`
	Rate      float64 `json:"rate"`                 // units of the base currency per unit of Currency
	Origin    string  `json:"origin"`               // OriginManual or OriginAuto
	Source    string  `json:"source,omitempty"`     // name of the source (auto)
	UpdatedAt int64   `json:"updated_at,omitempty"` // unix time of the fetch (auto)
}

// FxStatus says where the automatic rates stand.
type FxStatus struct {
	Auto      bool     `json:"auto"`
	Sources   []string `json:"sources,omitempty"` // names of the sources the cached rates came from
	FetchedAt int64    `json:"fetched_at,omitempty"`
	Date      string   `json:"date,omitempty"`
	Err       string   `json:"error,omitempty"`
	TriedAt   int64    `json:"tried_at,omitempty"`
}

// SourceText is "Frankfurter (ECB)、ExchangeRate-API" or "".
func (s FxStatus) SourceText() string { return strings.Join(s.Sources, i18n.Tr("、")) }

func sourceName(srcs []FxSource, id string) string {
	for _, s := range srcs {
		if s.ID == id {
			return s.Name
		}
	}
	return id
}

// sources are the rate sources the manager may ask: none unless injected (the app sets DefaultFxSources at start;
// tests leave it empty or point it at a fake server), so nothing reaches the network by default.
func (m *Manager) sources() []FxSource { return m.FxSources }

func (m *Manager) client() *http.Client {
	if m.HTTP != nil {
		return m.HTTP()
	}
	return &http.Client{Timeout: 15 * time.Second}
}

// AutoRates says whether rates are fetched automatically (default on).
func (m *Manager) AutoRates(ctx context.Context) bool {
	return m.Store.Setting(ctx, KeyFxAuto, "true") != "false"
}

// SetAutoRates turns the automatic rates on or off.
func (m *Manager) SetAutoRates(ctx context.Context, on bool) error {
	return m.Store.SetSetting(ctx, KeyFxAuto, fmt.Sprint(on))
}

// FxCache returns the cached fetch (an empty one when there is none).
func (m *Manager) FxCache(ctx context.Context) FxCache {
	var c FxCache
	_ = json.Unmarshal([]byte(m.Store.Setting(ctx, KeyFxCache, "{}")), &c)
	if c.Rates == nil {
		c.Rates = map[string]float64{}
	}
	if c.From == nil {
		c.From = map[string]string{}
	}
	return c
}

func (m *Manager) saveFxCache(ctx context.Context, c FxCache) error {
	b, _ := json.Marshal(c)
	return m.Store.SetSetting(ctx, KeyFxCache, string(b))
}

// rebase expresses the cached rates in base; ok is false when the cache cannot (it has no rate of base).
func (c FxCache) rebase(base string) (map[string]float64, bool) {
	if c.Base == base {
		return c.Rates, len(c.Rates) > 0
	}
	r, ok := c.Rates[base]
	if !ok || r <= 0 {
		return nil, false
	}
	out := map[string]float64{c.Base: 1 / r}
	for k, v := range c.Rates {
		if k != base {
			out[k] = v / r
		}
	}
	return out, true
}

// needed lists the currencies of the billing rows other than base, sorted.
func (m *Manager) needed(ctx context.Context, base string) []string {
	rows, err := m.Store.AllBilling(ctx)
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, b := range rows {
		if c := strings.ToUpper(strings.TrimSpace(b.Currency)); c != "" && c != base {
			set[c] = true
		}
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// RateTable returns the rates conversion uses: manual rates first, then (when automatic rates are on) the cached
// fetched ones, and the status of the automatic rates.
func (m *Manager) RateTable(ctx context.Context) (Config, map[string]RateInfo, FxStatus) {
	cfg := m.Config(ctx)
	info := map[string]RateInfo{}
	st := FxStatus{Auto: m.AutoRates(ctx)}
	if st.Auto {
		c := m.FxCache(ctx)
		st.Date, st.Err, st.TriedAt = c.Date, c.Err, c.TriedAt
		if rates, ok := c.rebase(cfg.Base); ok {
			st.FetchedAt = c.FetchedAt
			used := map[string]bool{}
			for k, v := range rates {
				if k == cfg.Base || v <= 0 || math.IsInf(v, 0) || math.IsNaN(v) {
					continue
				}
				src := sourceName(m.sources(), c.From[k])
				info[k] = RateInfo{Currency: k, Rate: v, Origin: OriginAuto, Source: src, UpdatedAt: c.FetchedAt}
				used[src] = true
			}
			for _, s := range m.sources() { // in source order
				if used[s.Name] {
					st.Sources = append(st.Sources, s.Name)
					delete(used, s.Name)
				}
			}
			for s := range used {
				st.Sources = append(st.Sources, s)
			}
		}
	}
	for k, v := range cfg.Rates {
		if k != cfg.Base {
			info[k] = RateInfo{Currency: k, Rate: v, Origin: OriginManual}
		}
	}
	return cfg, info, st
}

// EffectiveRates is the rate map Convert takes (manual over automatic).
func (m *Manager) EffectiveRates(ctx context.Context) (string, map[string]float64) {
	cfg, info, _ := m.RateTable(ctx)
	out := make(map[string]float64, len(info))
	for k, r := range info {
		out[k] = r.Rate
	}
	return cfg.Base, out
}

// FxStale says the automatic rates should be fetched now: they are on, some currency of the servers has no manual rate,
// and the cache is older than FxMaxAge, in another base it cannot be converted from, or lacks such a currency. A fetch
// that failed less than fxRetryAfter ago is not retried yet.
func (m *Manager) FxStale(ctx context.Context) bool {
	if !m.AutoRates(ctx) || len(m.sources()) == 0 {
		return false
	}
	cfg := m.Config(ctx)
	var want []string
	for _, c := range m.needed(ctx, cfg.Base) {
		if _, manual := cfg.Rates[c]; !manual {
			want = append(want, c)
		}
	}
	if len(want) == 0 {
		return false
	}
	c := m.FxCache(ctx)
	now := m.now()
	if c.Err != "" && now.Sub(time.Unix(c.TriedAt, 0)) < fxRetryAfter {
		return false
	}
	if now.Sub(time.Unix(c.FetchedAt, 0)) > FxMaxAge {
		return true
	}
	rates, ok := c.rebase(cfg.Base)
	if !ok {
		return true
	}
	for _, w := range want {
		if _, ok := rates[w]; !ok {
			// A currency neither source has would be asked for every time: only when the last fetch is an hour old.
			return now.Sub(time.Unix(c.FetchedAt, 0)) > time.Hour
		}
	}
	return false
}

// RefreshIfStale fetches the rates when FxStale says so. fetched reports whether a fetch was made.
func (m *Manager) RefreshIfStale(ctx context.Context) (fetched bool, err error) {
	m.fxMu.Lock()
	defer m.fxMu.Unlock()
	if !m.FxStale(ctx) {
		return false, nil
	}
	_, err = m.refresh(ctx)
	return true, err
}

// RefreshRates fetches the rates now (also when automatic rates are off: it is what 立即更新 does) and caches them.
// When every source fails the old rates stay and the error is recorded in the cache and returned.
func (m *Manager) RefreshRates(ctx context.Context) (FxCache, error) {
	m.fxMu.Lock()
	defer m.fxMu.Unlock()
	return m.refresh(ctx)
}

func (m *Manager) refresh(ctx context.Context) (FxCache, error) {
	if len(m.sources()) == 0 {
		return m.FxCache(ctx), errors.New(i18n.Tr("没有配置汇率源"))
	}
	base := m.Config(ctx).Base
	want := m.needed(ctx, base)
	now := m.now()
	next := FxCache{Base: base, Rates: map[string]float64{}, From: map[string]string{}, TriedAt: now.Unix()}
	var errs []string
	for i, src := range m.sources() {
		if i > 0 && len(errs) == 0 && covers(next.Rates, want) {
			break // the first source had everything
		}
		rates, date, err := m.fetch(ctx, src, base)
		if err != nil {
			errs = append(errs, src.Name+": "+err.Error())
			continue
		}
		for k, v := range rates {
			if _, ok := next.Rates[k]; !ok {
				next.Rates[k], next.From[k] = v, src.ID
			}
		}
		if next.Date == "" {
			next.Date = date
		}
	}
	if len(next.Rates) == 0 {
		old := m.FxCache(ctx)
		old.TriedAt = now.Unix()
		old.Err = strings.Join(errs, "; ")
		if old.Err == "" {
			old.Err = "no rates"
		}
		if err := m.saveFxCache(ctx, old); err != nil {
			return old, err
		}
		return old, fmt.Errorf(i18n.Tr("获取汇率失败：%s"), old.Err)
	}
	next.FetchedAt = now.Unix()
	return next, m.saveFxCache(ctx, next)
}

func covers(rates map[string]float64, want []string) bool {
	for _, w := range want {
		if _, ok := rates[w]; !ok {
			return false
		}
	}
	return true
}

// fxReply is the union of the two shipped reply formats.
type fxReply struct {
	Result     string             `json:"result"`     // ExchangeRate-API: "success" / "error"
	ErrorType  string             `json:"error-type"` // ExchangeRate-API
	Message    string             `json:"message"`    // Frankfurter errors
	Base       string             `json:"base"`       // Frankfurter
	BaseCode   string             `json:"base_code"`  // ExchangeRate-API
	Date       string             `json:"date"`       // Frankfurter
	UpdateUnix int64              `json:"time_last_update_unix"`
	Rates      map[string]float64 `json:"rates"` // units of the currency per unit of base
}

// fetch asks one source and returns units of base per unit of each currency.
func (m *Manager) fetch(ctx context.Context, src FxSource, base string) (map[string]float64, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(src.URL, base), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "", err
	}
	var r fxReply
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, "", fmt.Errorf("HTTP %d: not a rate reply", resp.StatusCode)
	}
	switch {
	case resp.StatusCode != http.StatusOK:
		msg := r.Message
		if msg == "" {
			msg = r.ErrorType
		}
		return nil, "", fmt.Errorf("HTTP %d %s", resp.StatusCode, msg)
	case r.Result == "error":
		return nil, "", fmt.Errorf("error %s", r.ErrorType)
	}
	if got := r.Base + r.BaseCode; got != "" && !strings.EqualFold(got, base) {
		return nil, "", fmt.Errorf("answered for %s instead of %s", got, base)
	}
	out := map[string]float64{}
	for k, v := range r.Rates {
		k = strings.ToUpper(k)
		if v > 0 && !math.IsInf(v, 0) && k != base && len(k) == 3 {
			out[k] = 1 / v
		}
	}
	if len(out) == 0 {
		return nil, "", errors.New("no rates in the reply")
	}
	date := r.Date
	if date == "" && r.UpdateUnix > 0 {
		date = time.Unix(r.UpdateUnix, 0).UTC().Format(dateLayout)
	}
	return out, date, nil
}

// CurrencyTotal is the cost of the servers billed in one currency.
type CurrencyTotal struct {
	Currency    string  `json:"currency"`
	Servers     int     `json:"servers"`
	Monthly     float64 `json:"monthly"`                // recurring cost per month, in Currency
	OneOff      float64 `json:"one_off,omitempty"`      // one-off prices, in Currency
	HasRate     bool    `json:"has_rate"`               // false: left out of the totals
	Rate        float64 `json:"rate,omitempty"`         // units of base per unit of Currency
	MonthlyBase float64 `json:"monthly_base,omitempty"` // Monthly in the base currency
	Origin      string  `json:"origin,omitempty"`       // rate origin; empty for the base currency
}

// ByCurrency sums items per currency: the base currency first, then by monthly cost in base, then the ones without a
// rate by code.
func ByCurrency(base string, rates map[string]float64, items []Item) []CurrencyTotal {
	acc := map[string]*CurrencyTotal{}
	var order []string
	for _, it := range items {
		t := acc[it.Currency]
		if t == nil {
			t = &CurrencyTotal{Currency: it.Currency}
			acc[it.Currency] = t
			order = append(order, it.Currency)
		}
		t.Servers++
		if it.CycleMonths <= 0 {
			t.OneOff += it.Price
		} else {
			t.Monthly += it.Price / float64(it.CycleMonths)
		}
	}
	out := make([]CurrencyTotal, 0, len(order))
	for _, c := range order {
		t := acc[c]
		r, ok := rates[c]
		if c == base {
			r, ok = 1, true
		}
		t.HasRate = ok
		if ok {
			t.Rate, t.MonthlyBase = r, Round2(t.Monthly*r)
		}
		t.Monthly, t.OneOff = Round2(t.Monthly), Round2(t.OneOff)
		out = append(out, *t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Currency == base) != (b.Currency == base) {
			return a.Currency == base
		}
		if a.HasRate != b.HasRate {
			return a.HasRate
		}
		if a.MonthlyBase != b.MonthlyBase {
			return a.MonthlyBase > b.MonthlyBase
		}
		return a.Currency < b.Currency
	})
	return out
}
