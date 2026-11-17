package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/billing"
	"github.com/vpsmaster/app-mygo/internal/duedate"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// keyBillRemindDefault is the default reminder days of new billing rows (the GUI's billing settings page).
const keyBillRemindDefault = "billing.remind_default"

// gbyte: providers quote decimal units, as the billing form does.
const gbyte = 1e9

func init() {
	register(billingActions)
	RegisterNotOpen(keyBillRemindDefault, "edited with billing.config_set (remind_days)")
	RegisterNotOpen(billing.KeyBase, "edited with billing.config_set (base)")
	RegisterNotOpen(billing.KeyRates, "edited with billing.config_set (rates)")
	RegisterNotOpen(billing.KeyNotified, "internal state: which reminders were already sent")
	RegisterNotOpen(billing.KeyFxCache, "internal cache of the fetched exchange rates; see billing.rates / billing.rates_refresh")
	// Fetching rates sends only the base currency code to a public rate service (through the app's proxy setting) and
	// changes no user data, so the assistant may turn it on or off.
	RegisterSetting(Setting{Key: billing.KeyFxAuto, Label: i18n.Tr("自动获取汇率"), Type: Bool, Default: "true", AIWritable: true,
		Desc: "Fetch exchange rates automatically (every 12 hours, Frankfurter/ECB with ExchangeRate-API as fallback) for currencies without a manual rate."})
}

// bsRatesView is the rate table of billing.rates and billing.config_get.
func bsRatesView(ctx context.Context, e *Env) map[string]any {
	base, rates, st := e.Core.BillingRates(ctx)
	d := map[string]any{"base": base, "rates": rates, "auto_rates": st.Auto, "sources": st.Sources}
	if st.FetchedAt > 0 {
		d["fetched_at"] = time.Unix(st.FetchedAt, 0).Format(time.RFC3339)
	}
	if st.Date != "" {
		d["data_date"] = st.Date
	}
	if st.Err != "" {
		d["last_error"] = st.Err
	}
	return d
}

// bsServer finds a server by id or alias (case-insensitive); it is an error when none or several match.
func bsServer(ctx context.Context, e *Env, ref string) (store.Server, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return store.Server{}, errors.New("server is required")
	}
	if s, ok := e.Core.Server(ref); ok {
		return s, nil
	}
	list, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return store.Server{}, err
	}
	var hit []store.Server
	for _, s := range list {
		if strings.EqualFold(s.Alias, ref) {
			hit = append(hit, s)
		}
	}
	switch len(hit) {
	case 0:
		return store.Server{}, fmt.Errorf("no server %q", ref)
	case 1:
		return hit[0], nil
	}
	return store.Server{}, fmt.Errorf("%d servers are called %q: use the id", len(hit), ref)
}

func bsServerParam() Param {
	return Param{Name: "server", Type: String, Desc: "Server alias (or id).", Required: true}
}

// bsDays reads "7,3,1" (or "7 3 1") into reminder days.
func bsDays(s string) ([]int, error) {
	var out []int
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '，' || r == '、' }) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > 365 {
			return nil, fmt.Errorf("remind_days: %q is not a number of days (0-365)", f)
		}
		out = append(out, n)
	}
	return out, nil
}

func bsBillingView(b store.Billing) map[string]any {
	return map[string]any{
		"server_id": b.ServerID, "price": b.Price, "currency": b.Currency, "cycle_months": b.CycleMonths,
		"next_due": b.NextDue, "auto_renew": b.AutoRenew, "remind_days": b.RemindDays,
		"traffic_quota_gb": float64(b.TrafficQuota) / gbyte, "traffic_mode": b.TrafficMode, "billing_day": b.BillingDay,
	}
}

func billingActions() []Action {
	return []Action{
		{
			Domain: "billing", Op: "get", Risk: risk.Low,
			Summary: "Show the billing and traffic-plan data of one server (price, cycle, next due date, auto-renew, quota) and its monthly cost in the base currency.",
			Params:  []Param{bsServerParam()},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看 %s 的账单"), a.Str("server"))
			},
			Covers: []string{"BillingGet", "BillingSummary"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				sv, err := bsServer(ctx, e, a.Str("server"))
				if err != nil {
					return Result{}, err
				}
				b, ok, err := e.Core.BillingGet(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				if !ok {
					return Result{Summary: sv.Alias + ": " + i18n.Tr("还没有账单信息"), Data: map[string]any{"server": sv.Alias, "configured": false}}, nil
				}
				sum, err := e.Core.BillingSummary(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				d := bsBillingView(b)
				d["server"], d["configured"], d["summary"] = sv.Alias, true, sum
				return Result{Summary: fmt.Sprintf("%s: %g %s / %s", sv.Alias, b.Price, b.Currency, billing.CycleName(b.CycleMonths)), Data: d}, nil
			},
		},
		{
			Domain: "billing", Op: "report", Risk: risk.Low,
			Summary:  "Billing overview of all servers: rows grouped by how soon they are due, the monthly total and yearly estimate in the base currency, the monthly cost per original currency (by_currency) with the rate used, and currencies that lack an exchange rate.",
			Describe: func(Args) string { return i18n.Tr("查看账单总览") },
			Covers:   []string{"BillingReport"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				rep, err := e.Core.BillingReport(ctx)
				if err != nil {
					return Result{}, err
				}
				return Result{Summary: fmt.Sprintf("%d servers, monthly %.2f %s, yearly %.2f %s", len(rep.Rows), rep.Summary.MonthlyTotal, rep.Base, rep.Summary.Yearly, rep.Base),
					Data: map[string]any{
						"base": rep.Base, "rows": rep.Rows, "monthly_total": rep.Summary.MonthlyTotal, "yearly": rep.Summary.Yearly,
						"one_off_total": rep.Summary.OneOffTotal, "missing_rates": rep.Missing,
						"by_currency": rep.ByCurrency, "rates": rep.Rates, "fx": rep.Fx,
					}}, nil
			},
		},
		{
			Domain: "billing", Op: "set", Risk: risk.Medium,
			Summary: "Create or update the billing and traffic-plan data of a server. Only the given fields change. next_due accepts 2026-12-20, 2026/12/20, 20261220, 12/20, Dec 20 2026, 2026年12月20日 ...; an empty string clears it.",
			Params: []Param{
				bsServerParam(),
				{Name: "price", Type: Number, Desc: "Price per cycle."},
				{Name: "currency", Type: String, Desc: "Currency code such as CNY, USD (default: the base currency for a new row)."},
				{Name: "cycle_months", Type: Int, Desc: "Billing cycle in months: 1, 3, 6, 12 ...; 0 is a one-off price."},
				{Name: "next_due", Type: String, Desc: "Next due date in any common writing; empty clears it."},
				{Name: "auto_renew", Type: Bool, Desc: "The provider renews automatically, so the due date advances by itself."},
				{Name: "remind_days", Type: String, Desc: "Days before the due date to remind, comma separated, e.g. \"7,3,1\"."},
				{Name: "traffic_quota_gb", Type: Number, Desc: "Monthly traffic quota in GB (decimal, 1 GB = 1e9 bytes); 0 means unlimited."},
				{Name: "traffic_mode", Type: Enum, Enum: []string{"both", "out", "max"}, Desc: "Which traffic counts against the quota: both directions, outgoing only, or the larger direction."},
				{Name: "billing_day", Type: Int, Desc: "Day of the month (1-31) when the traffic quota resets."},
			},
			Describe: func(a Args) string {
				var parts []string
				for _, k := range []string{"price", "currency", "cycle_months", "next_due", "auto_renew", "remind_days", "traffic_quota_gb", "traffic_mode", "billing_day"} {
					if a.Has(k) {
						parts = append(parts, fmt.Sprintf("%s=%v", k, a[k]))
					}
				}
				return fmt.Sprintf(i18n.Tr("修改 %s 的账单：%s"), a.Str("server"), strings.Join(parts, "，"))
			},
			Covers: []string{"BillingSave"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				sv, err := bsServer(ctx, e, a.Str("server"))
				if err != nil {
					return Result{}, err
				}
				b, ok, err := e.Core.BillingGet(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				if !ok {
					b = store.Billing{ServerID: sv.ID, CycleMonths: 1, Currency: e.Core.BillingConfig(ctx).Base}
				}
				if a.Has("price") {
					b.Price = a.Num("price")
				}
				if a.Has("currency") {
					b.Currency = a.Str("currency")
				}
				if a.Has("cycle_months") {
					b.CycleMonths = a.Int("cycle_months")
				}
				if a.Has("next_due") {
					if s := strings.TrimSpace(a.Str("next_due")); s == "" {
						b.NextDue = ""
					} else {
						d, ok := duedate.Parse(s, time.Now())
						if !ok {
							return Result{}, fmt.Errorf("cannot read the due date %q; write it like %s", s, duedate.Example(time.Now()))
						}
						b.NextDue = d
					}
				}
				if a.Has("auto_renew") {
					b.AutoRenew = a.Bool("auto_renew")
				}
				if a.Has("remind_days") {
					if b.RemindDays, err = bsDays(a.Str("remind_days")); err != nil {
						return Result{}, err
					}
				}
				if a.Has("traffic_quota_gb") {
					gb := a.Num("traffic_quota_gb")
					if gb < 0 || math.IsNaN(gb) {
						return Result{}, errors.New("traffic_quota_gb must not be negative")
					}
					b.TrafficQuota = int64(math.Round(gb * gbyte))
				}
				if a.Has("traffic_mode") {
					b.TrafficMode = a.Str("traffic_mode")
				}
				if a.Has("billing_day") {
					b.BillingDay = a.Int("billing_day")
				}
				if err := e.Core.BillingSave(ctx, b); err != nil {
					return Result{}, err
				}
				saved, _, err := e.Core.BillingGet(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.Reload(ctx)
				}
				d := bsBillingView(saved)
				d["server"] = sv.Alias
				return Result{Summary: sv.Alias + ": " + i18n.Tr("账单已保存"), Data: d}, nil
			},
		},
		{
			Domain: "billing", Op: "delete", Risk: risk.High,
			Summary: "Delete the billing and traffic-plan data of a server (the recorded traffic history stays).",
			Params:  []Param{bsServerParam()},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除 %s 的账单信息"), a.Str("server"))
			},
			Covers: []string{"BillingDelete"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				sv, err := bsServer(ctx, e, a.Str("server"))
				if err != nil {
					return Result{}, err
				}
				if err := e.Core.BillingDelete(ctx, sv.ID); err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.Reload(ctx)
				}
				return Result{Summary: sv.Alias + ": " + i18n.Tr("账单信息已删除")}, nil
			},
		},
		{
			Domain: "billing", Op: "config_get", Risk: risk.Low,
			Summary:  "Show the base currency, the manual exchange rates (units of base per unit of the currency; they override fetched ones), whether rates are fetched automatically, and the default reminder days of new billing rows.",
			Describe: func(Args) string { return i18n.Tr("查看账单币种与汇率设置") },
			Covers:   []string{"BillingConfig"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				cfg := e.Core.BillingConfig(ctx)
				return Result{Summary: "base " + cfg.Base, Data: map[string]any{"base": cfg.Base, "rates": cfg.Rates, "auto_rates": e.Core.Billing.AutoRates(ctx), "remind_days": bsRemindDefault(ctx, e)}}, nil
			},
		},
		{
			Domain: "billing", Op: "config_set", Risk: risk.Medium,
			Summary: "Change the base currency, the manual exchange rates, automatic rates or the default reminder days. Only given fields change; rates is merged into the existing table (a rate of 0 removes a currency, which then uses the fetched rate).",
			Params: []Param{
				{Name: "base", Type: String, Desc: "Base currency code, e.g. CNY."},
				{Name: "rates", Type: Object, Desc: "Manual rates, currency code to rate, e.g. {\"USD\": 7.1}: units of base per unit of that currency. They override fetched rates."},
				{Name: "auto_rates", Type: Bool, Desc: "Fetch exchange rates automatically for currencies without a manual rate."},
				{Name: "remind_days", Type: String, Desc: "Default reminder days for new rows, comma separated, e.g. \"7,3,1\"."},
			},
			Describe: func(a Args) string {
				var parts []string
				for _, k := range []string{"base", "rates", "auto_rates", "remind_days"} {
					if a.Has(k) {
						b, _ := json.Marshal(a[k])
						parts = append(parts, k+"="+string(b))
					}
				}
				return i18n.Tr("修改账单币种/汇率设置：") + strings.Join(parts, "，")
			},
			Covers: []string{"SaveBillingConfig", "SetBillingAutoRates"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				cfg := e.Core.BillingConfig(ctx)
				if a.Has("base") {
					cfg.Base = a.Str("base")
				}
				if a.Has("rates") {
					for k, v := range a.Obj("rates") {
						f, ok := v.(float64)
						if !ok || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
							return Result{}, fmt.Errorf("rates.%s must be a non-negative number", k)
						}
						k = strings.ToUpper(strings.TrimSpace(k))
						if f == 0 {
							delete(cfg.Rates, k)
						} else {
							cfg.Rates[k] = f
						}
					}
				}
				var days []int
				if a.Has("remind_days") {
					var err error
					if days, err = bsDays(a.Str("remind_days")); err != nil {
						return Result{}, err
					}
					if len(days) == 0 {
						return Result{}, errors.New("remind_days must name at least one day")
					}
					sort.Sort(sort.Reverse(sort.IntSlice(days)))
				}
				if err := e.Core.SaveBillingConfig(ctx, cfg); err != nil {
					return Result{}, err
				}
				if a.Has("auto_rates") {
					if err := e.Core.SetBillingAutoRates(ctx, a.Bool("auto_rates")); err != nil {
						return Result{}, err
					}
				}
				if days != nil {
					js, _ := json.Marshal(days)
					if err := e.Core.Store.SetSetting(ctx, keyBillRemindDefault, string(js)); err != nil {
						return Result{}, err
					}
				}
				if e.Host != nil {
					_ = e.Host.Reload(ctx)
					_ = e.Host.ReloadSettings(ctx)
				}
				cfg = e.Core.BillingConfig(ctx)
				return Result{Summary: i18n.Tr("账单设置已保存"), Data: map[string]any{"base": cfg.Base, "rates": cfg.Rates, "auto_rates": e.Core.Billing.AutoRates(ctx), "remind_days": bsRemindDefault(ctx, e)}}, nil
			},
		},
		{
			Domain: "billing", Op: "rates", Risk: risk.Low,
			Summary:  "Show the exchange rate each currency is converted to the base currency with: origin manual (set by the user, overrides) or auto (fetched), the data source, and when the automatic rates were fetched.",
			Describe: func(Args) string { return i18n.Tr("查看汇率") },
			Covers:   []string{"BillingRates"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				d := bsRatesView(ctx, e)
				rates, _ := d["rates"].([]billing.RateInfo)
				return Result{Summary: fmt.Sprintf("%d rates to %s", len(rates), d["base"]), Data: d}, nil
			},
		},
		{
			// Low: it only refreshes a cache of public data (what the background does every 12 hours by itself); no user
			// data or setting changes, and the request carries only the base currency code.
			Domain: "billing", Op: "rates_refresh", Risk: risk.Low,
			Summary:  "Fetch the exchange rates now from the public rate sources (Frankfurter/ECB, then ExchangeRate-API) through the app's proxy setting. Manual rates still override them. On failure the previous rates stay.",
			Describe: func(Args) string { return i18n.Tr("立即更新汇率") },
			Covers:   []string{"BillingRefreshRates"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				_, err := e.Core.BillingRefreshRates(ctx)
				if err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.Reload(ctx)
				}
				d := bsRatesView(ctx, e)
				if d["auto_rates"] == false {
					d["note"] = "automatic rates are off (billing.fx_auto), so the fetched rates are not used"
				}
				return Result{Summary: i18n.Tr("汇率已更新"), Data: d}, nil
			},
		},
	}
}

func bsRemindDefault(ctx context.Context, e *Env) []int {
	var d []int
	if json.Unmarshal([]byte(e.Core.Store.Setting(ctx, keyBillRemindDefault, "")), &d) == nil && len(d) > 0 {
		return d
	}
	return []int{7, 3, 1}
}
