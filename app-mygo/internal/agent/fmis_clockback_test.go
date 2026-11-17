package agent

import (
	"strconv"
	"testing"
)

// A system clock stepped back (now < last_sys) drops that minute's sys row and re-anchors last_sys to now,
// so sampling resumes on the new clock instead of waiting until the old time is reached again.
func TestFmisAgentClockBackDropsSysRow(t *testing.T) {
	lshForShells(t, func(t *testing.T, h *lshHost) {
		h.setConf("sys_interval_s=60\ninternet_targets=\n")
		h.agent()
		h.step(60)
		if n := len(h.lines("sys.tsv")); n != 2 {
			t.Fatalf("sys rows before step back: %d", n)
		}
		h.step(-3000) // NTP stepped the clock back
		if n := len(h.lines("sys.tsv")); n != 2 {
			t.Fatalf("a sample with an old timestamp was written: %d rows", n)
		}
		h.step(60) // anchored at the new clock: sampling resumes one interval later
		rows := h.lines("sys.tsv")
		if len(rows) != 3 {
			t.Fatalf("sys rows after resuming: %d", len(rows))
		}
		if rows[2][0] != strconv.FormatInt(h.now, 10) {
			t.Errorf("resumed row stamped %v, want %d", rows[2][0], h.now)
		}
	})
}

func TestFmisWinAgentClockBackReanchors(t *testing.T) {
	t.Parallel()
	s := newWinSim(t)
	s.setConf("internet_targets=", "sys_interval_s=60", "net_interval_s=60")
	s.agent(wT0)
	s.agent(wT0 + 60)
	s.agent(wT0 - 3000) // clock stepped back: no row, last_sys re-anchored
	if n := len(winTsvRows(s.read(s.data, "sys.tsv"))); n != 2 {
		t.Fatalf("sys rows after step back: %d", n)
	}
	s.agent(wT0 - 2940)
	rows := winTsvRows(s.read(s.data, "sys.tsv"))
	if len(rows) != 3 || rows[2][0] != strconv.FormatInt(wT0-2940, 10) {
		t.Errorf("rows after resuming: %v", rows)
	}
}
