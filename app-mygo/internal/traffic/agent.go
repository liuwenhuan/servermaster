package traffic

import (
	"context"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// ApplyAgent sets the figures of the current and the previous billing period from what the host monitoring service
// recorded (source "agent"; the host's rows are cached in agent_traffic by agent.Service.Apply).
//
//   - The period the service was installed in: what the app had counted by itself before (the base, remembered when
//     the service is first applied) plus what the host recorded from the install hour on.
//   - Every later period: the host's records alone, whatever the app was doing.
//   - A period whose figure was calibrated by hand is left alone (manual ranks higher); vnstat and the interface
//     counters rank lower and are overwritten. The counters keep adding on top until the next reading, like vnstat's.
//
// The host books by UTC hour, so a billing day that starts at a time which is not on the hour (a +5:30 zone) can be
// off by less than an hour.
func (t *Tracker) ApplyAgent(ctx context.Context, serverID string) error {
	st, ok, err := t.Store.AgentState(ctx, serverID)
	if err != nil || !ok || st.InstalledAt <= 0 {
		return err
	}
	bd, _, _, err := t.plan(ctx, serverID)
	if err != nil {
		return err
	}
	now := t.now()
	cur := PeriodStart(now, bd)
	prev := PeriodStart(cur.AddDate(0, 0, -1), bd)
	for _, start := range []time.Time{prev, cur} {
		if st, err = t.applyAgentPeriod(ctx, st, start, bd, now); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tracker) applyAgentPeriod(ctx context.Context, st store.AgentStateRow, start time.Time, bd int, now time.Time) (store.AgentStateRow, error) {
	end := PeriodEnd(start, bd)
	period := start.Format(dateLayout)
	instHour := st.InstalledAt / 3600 * 3600
	if instHour >= end.Unix() { // installed after the period
		return st, nil
	}
	row, hasRow, err := t.Store.TrafficMonth(ctx, st.ServerID, period)
	if err != nil {
		return st, err
	}
	if hasRow && sourceRank(row.Source) > sourceRank(SourceAgent) {
		return st, nil
	}
	var baseRX, baseTX int64
	if st.InstalledAt >= start.Unix() { // the period of the install
		if st.BasePeriod != period {
			st.BasePeriod, st.BaseRX, st.BaseTX = period, row.RX, row.TX // zero when there is no row
			if err := t.Store.SaveAgentState(ctx, st); err != nil {
				return st, err
			}
		}
		baseRX, baseTX = st.BaseRX, st.BaseTX
	}
	rx, tx, err := t.Store.AgentTrafficSum(ctx, st.ServerID, max(start.Unix(), instHour), end.Unix())
	if err != nil {
		return st, err
	}
	if !hasRow && rx == 0 && tx == 0 && baseRX == 0 && baseTX == 0 {
		return st, nil
	}
	return st, t.Store.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: st.ServerID, PeriodStart: period,
		RX: baseRX + rx, TX: baseTX + tx, Source: SourceAgent, CalibratedAt: now.Unix()})
}
