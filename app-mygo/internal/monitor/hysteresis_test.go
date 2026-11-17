package monitor

import "testing"

// A value hovering around its threshold must not turn the warning on and off at every poll: that made the
// overview's 需要处理 banner come and go and the page jump under the pointer.
func TestWarningsHaveHysteresis(t *testing.T) {
	th := Thresholds{CPU: 70, Mem: 80, Disk: 90}
	var h hotState
	// CPU around 70: one busy sample is not a warning, two in a row are.
	h.judge(th, true, 72, 0, 0, false, false)
	if h.cpu {
		t.Fatal("one sample over the CPU threshold should not warn yet")
	}
	h.judge(th, true, 71, 0, 0, false, false)
	if !h.cpu {
		t.Fatal("two samples over the CPU threshold should warn")
	}
	// Flapping just under and over: the warning stays.
	for i, v := range []float64{68, 73, 65, 71, 61} {
		h.judge(th, true, v, 0, 0, false, false)
		if !h.cpu {
			t.Fatalf("sample %d (%.0f%%): the CPU warning flipped off", i, v)
		}
	}
	// A sample without a CPU rate keeps it as it was.
	h.judge(th, false, 0, 0, 0, false, false)
	if !h.cpu {
		t.Fatal("a sample with no rate should not clear the CPU warning")
	}
	h.judge(th, true, 55, 0, 0, false, false)
	if h.cpu {
		t.Fatal("well under the threshold the CPU warning should end")
	}

	// Memory and disk: on at the threshold, off only clearly below it.
	steps := []struct {
		mem, disk   float64
		wMem, wDisk bool
	}{
		{79, 89, false, false},
		{80, 90, true, true},
		{77, 88.5, true, true},
		{81, 91, true, true},
		{74, 87.9, false, false},
		{79, 89, false, false},
	}
	for i, s := range steps {
		h.judge(th, true, 10, s.mem, s.disk, true, true)
		if h.mem != s.wMem || h.disk != s.wDisk {
			t.Fatalf("step %d mem %.1f disk %.1f: got mem %v disk %v", i, s.mem, s.disk, h.mem, h.disk)
		}
	}
}
