package duedate

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.Local)
	for in, want := range map[string]string{
		"2026-12-20": "2026-12-20", "2026/12/20": "2026-12-20", "2026.12.20": "2026-12-20", "20261220": "2026-12-20",
		"2026年12月20日": "2026-12-20", "12/20/2026": "2026-12-20", "20/12/2026": "2026-12-20", "12-20": "2026-12-20",
		"1月5日": "2027-01-05", "Dec 20 2026": "2026-12-20", "20 December 2026": "2026-12-20", "2026-12-20 08:30": "2026-12-20",
	} {
		if got, ok := Parse(in, now); !ok || got != want {
			t.Errorf("Parse(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "someday", "2026-13-40", "2026-02-30"} {
		if got, ok := Parse(bad, now); ok {
			t.Errorf("Parse(%q) = %q, should fail", bad, got)
		}
	}
}
