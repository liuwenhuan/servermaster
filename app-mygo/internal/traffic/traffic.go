// Package traffic implements monthly traffic accounting (F4): accumulating network counters into billing periods,
// the billing modes, month-end prediction, threshold notifications, manual calibration and vnstat readings.
// The pure functions are pinned by shared/testdata/traffic/cases.jsonl; Tracker adds the store-backed parts.
package traffic

import (
	"math"
	"sort"
	"time"
)

// Billing modes (store.Billing.TrafficMode).
const (
	ModeBoth = "both" // rx + tx
	ModeOut  = "out"  // tx only
	ModeMax  = "max"  // the larger of rx and tx
)

// Used applies the billing mode to a period's total rx and tx.
func Used(mode string, rx, tx int64) int64 {
	switch mode {
	case ModeOut:
		return tx
	case ModeMax:
		return max(rx, tx)
	}
	return rx + tx
}

func daysIn(y int, m time.Month) int { return time.Date(y, m+1, 0, 0, 0, 0, 0, time.UTC).Day() }

// periodDay returns the day on which the period of month (y, m) opens: the billing day, or the month's last day.
func periodDay(y int, m time.Month, billingDay int) int {
	if billingDay < 1 {
		billingDay = 1
	}
	return min(billingDay, daysIn(y, m))
}

// PeriodStart is 00:00 (in at's location) of the day the billing period containing at began.
func PeriodStart(at time.Time, billingDay int) time.Time {
	y, m, d := at.Date()
	if d < periodDay(y, m, billingDay) {
		// previous month; time.Date normalises month 0 to December of the previous year
		prev := time.Date(y, m-1, 1, 0, 0, 0, 0, time.UTC)
		y, m = prev.Year(), prev.Month()
	}
	return time.Date(y, m, periodDay(y, m, billingDay), 0, 0, 0, 0, at.Location())
}

// PeriodEnd is the (exclusive) end of the period that opened at start.
func PeriodEnd(start time.Time, billingDay int) time.Time {
	next := time.Date(start.Year(), start.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return time.Date(next.Year(), next.Month(), periodDay(next.Year(), next.Month(), billingDay), 0, 0, 0, 0, start.Location())
}

// Counter is the last reading of one interface.
type Counter struct {
	BootID string
	RX, TX int64
}

// Delta returns the traffic since prev. prev == nil (interface seen for the first time) counts nothing. A different
// boot id means the counters restarted from zero, so the increment is the current value; the same holds when a counter
// went backwards within one boot (reset or wrap). rx and tx are judged separately.
func Delta(prev *Counter, cur Counter) (drx, dtx int64) {
	if prev == nil {
		return 0, 0
	}
	one := func(p, c int64) int64 {
		if prev.BootID != cur.BootID || c < p {
			return c
		}
		return c - p
	}
	return one(prev.RX, cur.RX), one(prev.TX, cur.TX)
}

// Predict estimates the period total at its end: used / elapsed fraction, rounded to whole bytes. ok is false when
// nothing was used yet, the period has just started, or less than an hour of it remains.
func Predict(used int64, billingDay int, now time.Time) (projected int64, ok bool) {
	start := PeriodStart(now, billingDay)
	end := PeriodEnd(start, billingDay)
	total, elapsed := end.Sub(start).Seconds(), now.Sub(start).Seconds()
	if used <= 0 || elapsed <= 0 || end.Sub(now) < time.Hour {
		return 0, false
	}
	return int64(math.Floor(float64(used)/(elapsed/total) + 0.5)), true
}

// Crossed decides which usage threshold notification is owed. Tier T (a percentage) is crossed when
// used*100 >= quota*T. fire is the highest crossed tier not yet notified; mark lists all such tiers ascending, which
// the caller records as notified. ok is false when nothing is owed or there is no quota.
func Crossed(quota, used int64, tiers []int, notified map[int]bool) (fire int, mark []int, ok bool) {
	if quota <= 0 {
		return 0, nil, false
	}
	seen := map[int]bool{}
	for _, t := range tiers {
		if seen[t] || notified[t] || used*100 < quota*int64(t) {
			continue
		}
		seen[t] = true
		mark = append(mark, t)
	}
	if len(mark) == 0 {
		return 0, nil, false
	}
	sort.Ints(mark)
	return mark[len(mark)-1], mark, true
}

// Calibrate turns the provider's "used" figure (in the billing mode's metric) into period totals, keeping the
// current rx:tx proportion. out sets tx and keeps rx; both and max scale; with no data everything goes to tx.
func Calibrate(mode string, rx, tx, used int64) (newRX, newTX int64) {
	round := func(x float64) int64 { return int64(math.Floor(x + 0.5)) }
	switch mode {
	case ModeOut:
		return rx, used
	case ModeMax:
		m := max(rx, tx)
		if m == 0 {
			return 0, used
		}
		f := float64(used)
		return round(float64(rx) * f / float64(m)), round(float64(tx) * f / float64(m))
	}
	s := rx + tx
	if s == 0 {
		return 0, used
	}
	r := round(float64(rx) * float64(used) / float64(s))
	return r, used - r
}
