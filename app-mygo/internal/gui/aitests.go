package gui

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The assistant's Test, Traffic and Billing tools run on engine goroutines. They read the same
// backends the sidebar uses and return plain maps for the model (which are redacted on the way out).

// runAssistantTest runs one kind of test on a server the user has already approved in the chat.
func (a *App) runAssistantTest(ctx context.Context, id, kind string) (any, error) {
	b := a.svc.tests
	if b == nil {
		return nil, errors.New(tr("网络测试功能还没有就绪"))
	}
	cfg := a.testCfg()
	switch kind {
	case kindLatency:
		r, err := b.Latency(ctx, id, cfg.Count, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": kind, "sent": r.Sent, "lost": r.Lost, "min_ms": r.Min, "avg_ms": r.Avg, "max_ms": r.Max, "jitter_ms": r.Jitter,
			"note": tr("本机直连服务器的 SSH 端口，未经跳板机")}, nil
	case kindRoute:
		var out []map[string]any
		for _, t := range a.routeTargets() {
			r, err := b.Route(ctx, id, t, false)
			if err != nil {
				out = append(out, map[string]any{"target": t.Name, "error": shortErr(err.Error())})
				continue
			}
			kept, omitted := trimHops(r.Hops) // the trailing "* * *" hops say nothing and cost tokens
			hops := make([]map[string]any, 0, len(kept))
			for _, h := range kept {
				hops = append(hops, map[string]any{"n": h.N, "asn": h.ASN, "tag": h.Tag, "location": h.Loc, "rtt_ms": h.RTT, "private": h.Private})
			}
			rt := map[string]any{"target": t.Name, "tool": r.Tool, "verdict": r.Verdict, "hops": hops}
			if omitted > 0 {
				rt["hops_omitted"] = omitted
			}
			out = append(out, rt)
		}
		return map[string]any{"kind": kind, "routes": out}, nil
	case kindSpeed:
		if cfg.SpeedURL == "" {
			return nil, errors.New(tr("还没有设置测速地址"))
		}
		r, err := b.Speed(ctx, id, cfg.SpeedURL, cfg.SpeedSeconds, cfg.SpeedMaxMB, nil)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": kind, "down_mbps": r.Mbps, "seconds": r.Seconds, "bytes": r.Bytes}, nil
	case kindBench:
		r, err := b.Bench(ctx, id)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": kind, "cpu_single": r.CPUSingle, "cpu_multi": r.CPUMulti, "disk_seq_write_mbps": r.DiskWrite,
			"disk_seq_read_mbps": r.DiskRead, "disk_4k": r.Disk4K, "mem_mbps": r.MemMBps}, nil
	}
	return nil, fmt.Errorf(tr("不认识的测试类型 %q（可选 latency、route、speed、bench）"), kind)
}

// trafficForAssistant describes this billing period's usage; ok=false falls back to the rate averages.
func (a *App) trafficForAssistant(id string) (map[string]any, bool) {
	if a.svc.traffic == nil {
		return nil, false
	}
	ti, ok := a.svc.traffic.Traffic(id)
	if !ok {
		return nil, false
	}
	m := map[string]any{"used_bytes": ti.Used, "source": ti.Source, "mode": ti.Mode,
		"period_start": ti.Start.Format("2006-01-02"), "period_end": ti.End.Format("2006-01-02")}
	if ti.Quota > 0 {
		m["quota_bytes"], m["used_percent"] = ti.Quota, ti.pct()
	}
	if ti.Projected > 0 {
		m["projected_bytes"] = ti.Projected
	}
	return m, true
}

// billingForAssistant gives the price and due date of a server, with no links or credentials.
func (a *App) billingForAssistant(ctx context.Context, id string) (map[string]any, bool) {
	bs := a.svc.billing
	if bs == nil {
		return nil, false
	}
	sum, err := bs.Summary(time.Now())
	if err != nil {
		return nil, false
	}
	for _, r := range sum.Rows {
		if r.ServerID != id {
			continue
		}
		m := map[string]any{"price": r.Price, "currency": r.Currency, "cycle_months": r.CycleMonths,
			"auto_renew": r.Auto}
		if !r.Due.IsZero() {
			m["days_left"], m["next_due"] = r.DaysLeft, r.Due.Format("2006-01-02")
		}
		if r.Monthly > 0 {
			m["monthly_in_"+sum.Base] = r.Monthly
		}
		return m, true
	}
	return nil, false
}
