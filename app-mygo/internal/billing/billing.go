// Package billing implements the cost side of ServerMaster (F7): monthly conversion with manual exchange rates,
// due dates and auto-renew advancing, and renewal reminders with persistent de-duplication.
// The pure functions are pinned by shared/testdata/billing/cases.jsonl; Manager adds the store-backed parts.
package billing

import (
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"math"
	"sort"
	"time"
)

// Round2 rounds half up to two decimals: floor(x*100+0.5)/100 (the same float operations in every client).
func Round2(x float64) float64 { return math.Floor(x*100+0.5) / 100 }

// Item is one priced server for Convert.
type Item struct {
	ID          string
	Price       float64
	Currency    string
	CycleMonths int // 0 = one-off
}

// Summary is the result of Convert.
type Summary struct {
	Monthly      map[string]float64 // id -> monthly cost in the base currency; one-off and unconvertible items are absent
	MonthlyTotal float64            // sum of Monthly (rounded once, from unrounded parts)
	Yearly       float64            // MonthlyTotal*12 (from the unrounded sum)
	OneOffTotal  float64            // converted one-off prices
	Missing      []string           // currencies without a rate (sorted); their items are excluded
}

// Convert converts every item to its monthly cost in base using the manual rates (units of base per unit of the
// currency; base itself is always 1). Items whose currency has no rate are left out and listed in Missing.
func Convert(base string, rates map[string]float64, items []Item) Summary {
	s := Summary{Monthly: map[string]float64{}}
	var total, oneOff float64
	missing := map[string]bool{}
	for _, it := range items {
		r, ok := rates[it.Currency]
		if it.Currency == base {
			r, ok = 1, true
		}
		if !ok {
			missing[it.Currency] = true
			continue
		}
		if it.CycleMonths <= 0 {
			oneOff += it.Price * r
			continue
		}
		m := it.Price * r / float64(it.CycleMonths)
		total += m
		s.Monthly[it.ID] = Round2(m)
	}
	s.MonthlyTotal, s.Yearly, s.OneOffTotal = Round2(total), Round2(total*12), Round2(oneOff)
	for c := range missing {
		s.Missing = append(s.Missing, c)
	}
	sort.Strings(s.Missing)
	return s
}

const dateLayout = "2006-01-02"

// civil returns the calendar date of t in t's own location as a UTC midnight.
func civil(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// ParseDate parses a YYYY-MM-DD due date.
func ParseDate(s string) (time.Time, error) {
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("due date %q: %w", s, err)
	}
	return t, nil
}

// DaysLeft is next_due minus today in calendar days (today is read in its own, i.e. the local, time zone).
func DaysLeft(nextDue string, today time.Time) (int, error) {
	d, err := ParseDate(nextDue)
	if err != nil {
		return 0, err
	}
	return int(d.Sub(civil(today)).Hours() / 24), nil
}

// AddMonths adds k months to d, clamping the day to the target month's last day.
func AddMonths(d time.Time, k int) time.Time {
	total := d.Year()*12 + int(d.Month()) - 1 + k
	y, m := total/12, total%12+1
	last := time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(y, time.Month(m), min(d.Day(), last), 0, 0, 0, 0, time.UTC)
}

// Advance returns the due date after auto-renewal: when autoRenew is set, the cycle is recurring and nextDue is not
// after today, the first nextDue+k*cycle (always counted from the stored date, so month ends do not drift) later
// than today. In every other case nextDue is returned unchanged.
func Advance(nextDue string, cycleMonths int, autoRenew bool, today time.Time) (string, error) {
	d, err := ParseDate(nextDue)
	if err != nil {
		return "", err
	}
	t := civil(today)
	if !autoRenew || cycleMonths <= 0 || d.After(t) {
		return nextDue, nil
	}
	for k := 1; ; k++ {
		if n := AddMonths(d, k*cycleMonths); n.After(t) {
			return n.Format(dateLayout), nil
		}
	}
}

// NotifyKey identifies "reminder tier n for the due date nextDue"; a renewal changes nextDue, so old keys become inert.
func NotifyKey(nextDue string, n int) string { return fmt.Sprintf("%s:%d", nextDue, n) }

// Due decides which reminder, if any, is owed now. Auto-renew servers never fire. Satisfied tiers are the distinct
// values N of remindDays with days_left <= N whose key is not in notified. fire is the smallest (tightest) satisfied
// tier; mark lists all satisfied tiers ascending: the caller records every one of them as notified so looser tiers
// do not fire later. ok is false when nothing is owed.
func Due(nextDue string, autoRenew bool, remindDays []int, today time.Time, notified map[string]bool) (fire int, mark []int, ok bool, err error) {
	if autoRenew {
		return 0, nil, false, nil
	}
	left, err := DaysLeft(nextDue, today)
	if err != nil {
		return 0, nil, false, err
	}
	seen := map[int]bool{}
	for _, n := range remindDays {
		if seen[n] || left > n || notified[NotifyKey(nextDue, n)] {
			continue
		}
		seen[n] = true
		mark = append(mark, n)
	}
	if len(mark) == 0 {
		return 0, nil, false, nil
	}
	sort.Ints(mark)
	return mark[0], mark, true, nil
}

// DueText is the notification wording for a server with the given days left.
func DueText(name string, daysLeft int) string {
	switch {
	case daysLeft > 0:
		return fmt.Sprintf(i18n.Tr("%s 还有 %d 天到期"), name, daysLeft)
	case daysLeft == 0:
		return name + i18n.Tr(" 今天到期")
	}
	return fmt.Sprintf(i18n.Tr("%s 已过期 %d 天"), name, -daysLeft)
}
