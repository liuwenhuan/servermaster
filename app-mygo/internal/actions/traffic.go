package actions

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/traffic"
)

func init() {
	register(trafficActions)
	RegisterNotOpen(traffic.KeyTiers, "edited with traffic.tiers_set")
	RegisterNotOpen(traffic.KeyNotified, "internal state: which traffic alerts were already sent")
}

func trafficActions() []Action {
	return []Action{
		{
			Domain: "traffic", Op: "status", Risk: risk.Low,
			Summary: "Traffic used in the current billing period against the quota, with a month-end projection. Without a server: every server that has traffic data or a quota.",
			Params:  []Param{{Name: "server", Type: String, Desc: "Server alias (or id); omit for all servers."}},
			Describe: func(a Args) string {
				if s := a.Str("server"); s != "" {
					return fmt.Sprintf(i18n.Tr("查看 %s 的流量"), s)
				}
				return i18n.Tr("查看所有服务器的流量")
			},
			Covers: []string{"TrafficStatus", "TrafficStatuses"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				if a.Str("server") != "" {
					sv, err := bsServer(ctx, e, a.Str("server"))
					if err != nil {
						return Result{}, err
					}
					st, err := e.Core.TrafficStatus(ctx, sv.ID)
					if err != nil {
						return Result{}, err
					}
					return Result{Summary: bsTrafficLine(sv.Alias, st), Data: bsTrafficView(sv.Alias, st)}, nil
				}
				all, err := e.Core.TrafficStatuses(ctx)
				if err != nil {
					return Result{}, err
				}
				var out []map[string]any
				for id, st := range all {
					name := id
					if sv, ok := e.Core.Server(id); ok {
						name = sv.Alias
					}
					out = append(out, bsTrafficView(name, st))
				}
				sort.Slice(out, func(i, j int) bool { return out[i]["server"].(string) < out[j]["server"].(string) })
				return Result{Summary: fmt.Sprintf("%d servers with traffic data", len(out)), Data: map[string]any{"servers": out}}, nil
			},
		},
		{
			Domain: "traffic", Op: "calibrate", Risk: risk.Medium,
			Summary: "Overwrite the traffic used so far in the current period with the number the provider's panel shows (in GB, decimal; in the server's billing mode).",
			Params: []Param{
				{Name: "server", Type: String, Desc: "Server alias (or id).", Required: true},
				{Name: "used_gb", Type: Number, Desc: "Traffic used this period in GB (1 GB = 1e9 bytes), as the provider shows it.", Required: true},
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把 %s 本周期已用流量校准为 %g GB"), a.Str("server"), a.Num("used_gb"))
			},
			Covers: []string{"TrafficCalibrate"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				sv, err := bsServer(ctx, e, a.Str("server"))
				if err != nil {
					return Result{}, err
				}
				gb := a.Num("used_gb")
				if gb < 0 || math.IsNaN(gb) || math.IsInf(gb, 0) {
					return Result{}, errors.New("used_gb must be a non-negative number")
				}
				if err := e.Core.TrafficCalibrate(ctx, sv.ID, int64(math.Round(gb*gbyte))); err != nil {
					return Result{}, err
				}
				st, err := e.Core.TrafficStatus(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.Reload(ctx)
				}
				return Result{Summary: bsTrafficLine(sv.Alias, st), Data: bsTrafficView(sv.Alias, st)}, nil
			},
		},
		{
			Domain: "traffic", Op: "refresh", Risk: risk.Low,
			Summary: "Read vnstat on the server now to update its traffic data (the app does this hourly). Reports whether vnstat is installed.",
			Params:  []Param{{Name: "server", Type: String, Desc: "Server alias (or id).", Required: true}},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("读取 %s 的 vnstat 流量数据"), a.Str("server"))
			},
			Covers: []string{"TrafficRefresh"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				sv, err := bsServer(ctx, e, a.Str("server"))
				if err != nil {
					return Result{}, err
				}
				ok, err := e.Core.TrafficRefresh(ctx, sv.ID)
				if err != nil {
					return Result{}, err
				}
				sum := sv.Alias + ": " + i18n.Tr("已读取 vnstat 数据")
				if !ok {
					sum = sv.Alias + ": " + i18n.Tr("服务器上没有安装 vnstat")
				}
				return Result{Summary: sum, Data: map[string]any{"server": sv.Alias, "vnstat_installed": ok}}, nil
			},
		},
		{
			Domain: "traffic", Op: "tiers_get", Risk: risk.Low,
			Summary:  "Show the usage percentages at which a traffic quota notification fires (default 80 and 95).",
			Describe: func(Args) string { return i18n.Tr("查看流量提醒阈值") },
			Covers:   []string{"TrafficTiers"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				t := e.Core.TrafficTiers(ctx)
				return Result{Summary: fmt.Sprint(t), Data: map[string]any{"tiers": t}}, nil
			},
		},
		{
			Domain: "traffic", Op: "tiers_set", Risk: risk.Medium,
			Summary: "Set the usage percentages (1-200) at which a traffic quota notification fires, e.g. [80, 95].",
			Params:  []Param{{Name: "tiers", Type: Strings, Desc: "Percentages as strings, e.g. [\"80\",\"95\"].", Required: true}},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把流量提醒阈值改为 %v"), a.Strings("tiers"))
			},
			Covers: []string{"SetTrafficTiers"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				days, err := bsDays(joinComma(a.Strings("tiers")))
				if err != nil {
					return Result{}, errors.New("tiers must be whole percentages")
				}
				seen := map[int]bool{}
				var tiers []int
				for _, n := range days {
					if n < 1 || n > 200 {
						return Result{}, fmt.Errorf("tier %d is outside 1-200", n)
					}
					if !seen[n] {
						seen[n] = true
						tiers = append(tiers, n)
					}
				}
				if len(tiers) == 0 {
					return Result{}, errors.New("give at least one percentage")
				}
				sort.Ints(tiers)
				if err := e.Core.SetTrafficTiers(ctx, tiers); err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					_ = e.Host.ReloadSettings(ctx)
				}
				got := e.Core.TrafficTiers(ctx)
				return Result{Summary: fmt.Sprint(got), Data: map[string]any{"tiers": got}}, nil
			},
		},
	}
}

func joinComma(l []string) string {
	s := ""
	for i, x := range l {
		if i > 0 {
			s += ","
		}
		s += x
	}
	return s
}

func bsTrafficLine(name string, st traffic.Status) string {
	if !st.HasData && st.Quota == 0 {
		return name + ": " + i18n.Tr("没有流量数据")
	}
	if st.Quota > 0 {
		return fmt.Sprintf("%s: %s / %s (%d%%)", name, traffic.FormatBytes(st.Used), traffic.FormatBytes(st.Quota), st.Percent)
	}
	return fmt.Sprintf("%s: %s", name, traffic.FormatBytes(st.Used))
}

func bsTrafficView(name string, st traffic.Status) map[string]any {
	m := map[string]any{
		"server": name, "period_start": st.PeriodStart, "period_end": st.PeriodEnd, "reset_in_days": st.ResetIn,
		"rx_bytes": st.RX, "tx_bytes": st.TX, "mode": st.Mode, "used_bytes": st.Used, "used": traffic.FormatBytes(st.Used),
		"quota_bytes": st.Quota, "percent": st.Percent, "has_data": st.HasData, "source": st.Source,
	}
	if st.Quota > 0 {
		m["quota"] = traffic.FormatBytes(st.Quota)
	}
	if st.HasProjected {
		m["projected_bytes"], m["projected"], m["over_quota_projected"] = st.Projected, traffic.FormatBytes(st.Projected), st.OverQuota
	}
	return m
}
