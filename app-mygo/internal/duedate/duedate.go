// Package duedate reads the due dates people write in all sorts of ways (shared by the billing form and the actions).
package duedate

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	dueSeps    = strings.NewReplacer("年", "-", "月", "-", "日", "", "号", "", "/", "-", ".", "-", "．", "-", "、", "-", "，", " ", ",", " ", "　", " ", "T", " ")
	dueDigits  = regexp.MustCompile(`^\d+$`)
	dueLayouts = []string{
		"Jan 2 2006", "January 2 2006", "2 Jan 2006", "2 January 2006", "Jan 2006 2", "2006 Jan 2", "2006 January 2",
		"Jan 2", "January 2", "2 Jan", "2 January",
	}
)

// Parse reads a due date written in whatever way people write it: 2026-12-20, 2026/12/20, 2026.12.20,
// 20261220, 2026年12月20日, 12/20/2026 and 20/12/2026 (the larger number is the day; with both up to 12 the
// month comes first), 12-20 or 12月20日 (the next such day), Dec 20 2026, 20 December 2026. The result is
// year-month-day. A time of day after the date is ignored.
func Parse(in string, now time.Time) (string, bool) {
	s := strings.TrimSpace(in)
	if s == "" {
		return "", false
	}
	s = dueSeps.Replace(s)
	// drop a time of day
	if i := strings.IndexAny(s, ":"); i > 0 {
		if j := strings.LastIndex(s[:i], " "); j > 0 {
			s = s[:j]
		}
	}
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "--", "-")), " ")
	s = strings.Trim(s, "- ")
	make3 := func(y, m, d int) (string, bool) {
		if y < 100 {
			y += 2000
		}
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local)
		if t.Year() != y || int(t.Month()) != m || t.Day() != d || y < 1970 || y > 2100 {
			return "", false
		}
		return t.Format("2006-01-02"), true
	}
	atoi := func(x string) (int, bool) { n, err := strconv.Atoi(x); return n, err == nil }

	if dueDigits.MatchString(s) {
		switch len(s) {
		case 8:
			y, _ := atoi(s[:4])
			m, _ := atoi(s[4:6])
			d, _ := atoi(s[6:])
			return make3(y, m, d)
		case 6:
			y, _ := atoi(s[:2])
			m, _ := atoi(s[2:4])
			d, _ := atoi(s[4:])
			return make3(y, m, d)
		}
		return "", false
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '-' || r == ' ' })
	allNum := len(parts) > 0
	nums := make([]int, len(parts))
	for i, p := range parts {
		n, ok := atoi(p)
		if !ok {
			allNum = false
			break
		}
		nums[i] = n
	}
	if allNum {
		switch len(parts) {
		case 3:
			switch {
			case len(parts[0]) == 4 || nums[0] > 31: // year first
				return make3(nums[0], nums[1], nums[2])
			case len(parts[2]) == 4 || nums[2] > 31: // year last: day-first when the first number cannot be a month
				if nums[0] > 12 {
					return make3(nums[2], nums[1], nums[0])
				}
				return make3(nums[2], nums[0], nums[1])
			}
			return make3(nums[0], nums[1], nums[2]) // yy-mm-dd
		case 2: // month and day: the next time that day comes
			y := now.Year()
			str, ok := make3(y, nums[0], nums[1])
			if !ok {
				return "", false
			}
			if t, _ := time.ParseInLocation("2006-01-02", str, time.Local); t.Before(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)) {
				return make3(y+1, nums[0], nums[1])
			}
			return str, true
		}
		return "", false
	}
	// month names
	clean := strings.NewReplacer(",", " ", ".", " ").Replace(s)
	clean = strings.Join(strings.Fields(clean), " ")
	for _, l := range dueLayouts {
		t, err := time.ParseInLocation(l, clean, time.Local)
		if err != nil {
			continue
		}
		if t.Year() == 0 { // no year written: the next such day
			t = time.Date(now.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
			if t.Before(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)) {
				t = t.AddDate(1, 0, 0)
			}
		}
		return t.Format("2006-01-02"), true
	}
	return "", false
}

// Example is the recommended way to write a date, with a date from the near future.
func Example(now time.Time) string { return now.AddDate(0, 1, 0).Format("2006-01-02") }
