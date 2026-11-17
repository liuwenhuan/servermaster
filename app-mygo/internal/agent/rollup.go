package agent

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

const (
	dayLayout = "2006-01-02"
	daySec    = int64(24 * 3600)
)

func dayStart(ts int64) int64 { return ts / daySec * daySec }

// outage is a period without internet (the "internet" target of net_down / net_up events).
type outage struct {
	start, end int64
	open       bool // not recovered yet: end is the last sample of the host
}

// outages pairs net_down with net_up events (oldest first). An open outage ends at lastSample.
func outages(events []store.AgentEventRow, lastSample int64) []outage {
	var out []outage
	open := int64(0)
	for _, e := range events {
		if e.Target != "internet" && e.Target != "" {
			continue
		}
		var d struct {
			Started   int64 `json:"started"`
			DurationS int64 `json:"duration_s"`
		}
		_ = json.Unmarshal([]byte(e.Detail), &d)
		switch e.Kind {
		case EvNetDown:
			if open == 0 {
				open = e.TS
			}
		case EvNetUp:
			start := open
			if start == 0 {
				start = d.Started
			}
			if start == 0 {
				start = e.TS - d.DurationS
			}
			end := e.TS
			if d.Started > 0 && d.DurationS > 0 {
				end = d.Started + d.DurationS
			}
			if end < start {
				end = start
			}
			out = append(out, outage{start: start, end: end})
			open = 0
		}
	}
	if open != 0 {
		out = append(out, outage{start: open, end: max(lastSample, open), open: true})
	}
	return out
}

func overlap(a0, a1, b0, b1 int64) int64 {
	lo, hi := max(a0, b0), min(a1, b1)
	if hi > lo {
		return hi - lo
	}
	return 0
}

// rollup recomputes the daily rows of the days the new data touches: the days of the new events, the days between the
// previous and the new last sample (the service recorded in them) and the days an outage touched by new events (or
// still going on) covers.
func (s *Service) rollup(ctx context.Context, serverID string, fresh []store.AgentEventRow, prevLast, lastSample, installedAt int64) error {
	dirty := map[int64]bool{}
	mark := func(from, to int64) {
		if to < from {
			from, to = to, from
		}
		for d := dayStart(from); d <= dayStart(to); d += daySec {
			dirty[d] = true
		}
	}
	freshNet := map[int64]bool{}
	for _, e := range fresh {
		mark(e.TS, e.TS)
		switch e.Kind {
		case EvNetDown, EvNetUp:
			freshNet[e.TS] = true
		case EvBoot:
			if g := bootGap(e); g > 0 {
				mark(e.TS-g, e.TS)
			}
		}
	}
	if lastSample > 0 {
		from := prevLast
		if from <= 0 || from < installedAt {
			from = installedAt
		}
		if from <= 0 || from > lastSample {
			from = lastSample
		}
		mark(from, lastSample)
	}
	netEvents, err := s.Store.AgentEventsOf(ctx, serverID, []string{EvNetDown, EvNetUp}, 0, 0)
	if err != nil {
		return err
	}
	outs := outages(netEvents, lastSample)
	for _, o := range outs {
		touched := o.open
		for ts := range freshNet {
			if ts >= o.start && ts <= o.end {
				touched = true
			}
		}
		if touched {
			mark(o.start, o.end)
		}
	}
	if len(dirty) == 0 {
		return nil
	}
	boots, err := s.Store.AgentEventsOf(ctx, serverID, []string{EvBoot}, 0, 0)
	if err != nil {
		return err
	}
	var gaps [][2]int64
	for _, b := range boots {
		if g := bootGap(b); g > 0 {
			gaps = append(gaps, [2]int64{b.TS - g, b.TS})
		}
	}
	days := make([]int64, 0, len(dirty))
	for d := range dirty {
		days = append(days, d)
	}
	sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
	rows := make([]store.AgentRollupRow, 0, len(days))
	for _, d0 := range days {
		d1 := d0 + daySec
		row := store.AgentRollupRow{Day: time.Unix(d0, 0).UTC().Format(dayLayout)}
		if installedAt > 0 && lastSample >= installedAt {
			row.OnlineSec = overlap(installedAt, lastSample, d0, d1)
			for _, g := range gaps {
				row.OnlineSec -= overlap(max(g[0], installedAt), min(g[1], lastSample), d0, d1)
			}
			row.OnlineSec = max(row.OnlineSec, 0)
		}
		for _, o := range outs {
			if o.start >= d0 && o.start < d1 {
				row.OutageCount++
			}
			row.OutageSec += overlap(o.start, o.end, d0, d1)
		}
		counts, err := s.Store.AgentEventCounts(ctx, serverID, d0, d1)
		if err != nil {
			return err
		}
		row.RouteChanges, row.Alerts, row.Boots = int64(counts[EvRouteChange]), int64(counts[EvThresholdStart]), int64(counts[EvBoot])
		rows = append(rows, row)
	}
	return s.Store.PutAgentRollup(ctx, serverID, rows)
}

// bootGap is the seconds the host was down before a boot event (detail.gap_s), 0 when unknown.
func bootGap(e store.AgentEventRow) int64 {
	var d struct {
		Gap int64 `json:"gap_s"`
	}
	if json.Unmarshal([]byte(e.Detail), &d) != nil || d.Gap < 0 {
		return 0
	}
	return d.Gap
}
