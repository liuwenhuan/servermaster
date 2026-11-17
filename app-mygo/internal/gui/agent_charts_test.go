package gui

import (
	"github.com/egoist/mygo/ui"

	"math"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// synthHistory builds the figures of the range that starts at from, the way the cache would cut them: availability
// falls with the length of the range so a switch of range is visible in the headline.
func synthHistory(from time.Time) agent.History {
	to := time.Now()
	span := to.Sub(from)
	h := agent.History{From: from, To: to, Step: agent.StepFor(span, 5*time.Minute, agent.MetricBuckets), CoarseStep: agent.StepFor(span, time.Hour, agent.CoarseBuckets),
		ThCPU: 85, ThMem: 90, ThDisk: 90, HasSys: true, HasNet: true, HasTraffic: true}
	n := int(span/h.Step) + 1
	for i := 0; i < n; i++ {
		x := float64(i) / float64(n)
		cpu := 30 + 25*math.Sin(x*9) + float64(i%7)
		h.CPU = append(h.CPU, cpu)
		h.CPUMax = append(h.CPUMax, cpu+12)
		h.Mem = append(h.Mem, 45+20*x)
		h.MemMax = append(h.MemMax, 48+20*x)
		h.Disk = append(h.Disk, 52+3*x)
		h.DiskMax = append(h.DiskMax, 52+3*x)
	}
	m := int(span/h.CoarseStep) + 1
	days := span.Hours() / 24
	h.Availability = 1 - 0.001*math.Round(days)
	h.Recorded, h.Outages, h.OutageSec = span, 1+int(days/7), int64(900*math.Round(days))
	for i := 0; i < m; i++ {
		down := int64(0)
		if i == m/2 || i == m-3 {
			down = int64(h.CoarseStep/time.Second) / 4
		}
		v := 1.0
		if down > 0 {
			v = 0.75
		}
		if i == 0 && days > 20 {
			v = -1
		}
		h.Net, h.NetDownSec = append(h.Net, v), append(h.NetDownSec, down)
		h.RX = append(h.RX, 2e6+1.5e6*math.Sin(float64(i)/3)+float64(i%5)*2e5)
		h.TX = append(h.TX, 4e5+3e5*math.Cos(float64(i)/4))
	}
	h.RXTotal, h.TXTotal = int64(days*86400*2e6), int64(days*86400*4e5)
	return h
}

// chartTexts is the text of the chart area only, for messages.
func chartTexts(tt *ui.Tester) []string {
	all := tt.Texts()
	lo, hi := 0, len(all)
	for i, s := range all {
		if s == "网络联通率" && lo == 0 {
			lo = i
		}
		if strings.HasPrefix(s, "今天 · ") && i > lo && lo > 0 {
			hi = i
			break
		}
	}
	return all[lo:hi]
}

func TestAgentLogCharts(t *testing.T) {
	a, fa, tt := logFixture(t)
	fa.hist = synthHistory
	tt.SetSize(MinWindowWidth+40, 2400)
	a.openAgentLog("tokyo-web-01")
	pumpUntil(t, a, tt, "charts", func() bool { return a.agt.log.chLoaded })
	settle(tt)
	for _, s := range []string{"网络联通率", "CPU", "内存", "硬盘", "进出流量 · Mbps", "99.30%"} {
		if !hasPrefixText(tt, s) {
			t.Errorf("missing %q in %q", s, chartTexts(tt))
		}
	}
	if hasPrefixText(tt, "该时间段没有记录") {
		t.Errorf("placeholder shown with data: %q", chartTexts(tt))
	}
	// Opening on 7 days: the charts were asked for that start, within a moment of 7 days ago.
	fa.mu.Lock()
	first := fa.hists[0]
	fa.mu.Unlock()
	if d := time.Since(first) - 7*24*time.Hour; d < -time.Minute || d > time.Minute {
		t.Errorf("charts asked from %v", first)
	}
	shot(t, tt, "agent-charts-narrow-light")

	// Another range: the figures follow, the old answer does not stay.
	if err := tt.Click("30 天"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "30 days", func() bool { return !a.agt.log.chBusy })
	settle(tt)
	if !hasPrefixText(tt, "97.00%") || hasPrefixText(tt, "99.30%") {
		t.Errorf("30 days: %q", chartTexts(tt))
	}
	if err := tt.Click("24 小时"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "24 hours", func() bool { return !a.agt.log.chBusy })
	settle(tt)
	if !hasPrefixText(tt, "99.90%") {
		t.Errorf("24 hours: %q", chartTexts(tt))
	}
	if err := tt.Click("安装以来"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "since install", func() bool { return !a.agt.log.chBusy })
	fa.mu.Lock()
	n := len(fa.hists)
	fa.mu.Unlock()
	if n != 4 {
		t.Errorf("the charts were read %d times, want once per range (4)", n)
	}

	// The list, search and paging keep working next to the charts, and the kind filter does not re-read the charts.
	if err := tt.Click("告警"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	fa.mu.Lock()
	n = len(fa.hists)
	fa.mu.Unlock()
	if n != 4 {
		t.Errorf("a kind filter re-read the charts: %d", n)
	}
	if !hasPrefixText(tt, "CPU 超过 85%") {
		t.Errorf("event list lost: %q", chartTexts(tt))
	}

	tt.SetSize(1400, 2400)
	a.themeMode = ThemeDark
	settle(tt)
	shot(t, tt, "agent-charts-wide-dark")
	tt.SetSize(MinWindowWidth+40, 2400)
	settle(tt)
	shot(t, tt, "agent-charts-narrow-dark")
	a.themeMode = ThemeLight
	tt.SetSize(1400, 2400)
	settle(tt)
	shot(t, tt, "agent-charts-wide-light")
}

// Nothing recorded in the range: every chart says so; some of the figures missing: only those say so.
func TestAgentLogChartsEmptyAndPartial(t *testing.T) {
	a, fa, tt := logFixture(t)
	a.openAgentLog("tokyo-web-01")
	pumpUntil(t, a, tt, "charts", func() bool { return a.agt.log.chLoaded })
	settle(tt)
	empty := 0
	for _, s := range tt.Texts() {
		if s == "该时间段没有记录" {
			empty++
		}
	}
	if empty != 5 {
		t.Errorf("%d empty charts, want 5: %q", empty, chartTexts(tt))
	}

	fa.hist = func(from time.Time) agent.History {
		h := synthHistory(from)
		h.HasTraffic, h.RX, h.TX = false, nil, nil
		h.HasNet = false
		return h
	}
	if err := tt.Click("30 天"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "30 days", func() bool { return !a.agt.log.chBusy })
	settle(tt)
	empty = 0
	for _, s := range tt.Texts() {
		if s == "该时间段没有记录" {
			empty++
		}
	}
	if empty != 2 || !hasPrefixText(tt, "CPU") || strings.Contains(strings.Join(tt.Texts(), "|"), "进出流量 ·") {
		t.Errorf("partial: %d empty %q", empty, chartTexts(tt))
	}
}

// While the charts are read the sidebar shows a placeholder and stays usable; an answer for an earlier range is dropped.
func TestAgentLogChartsLoadingAndStale(t *testing.T) {
	a, fa, tt := logFixture(t)
	gate := make(chan struct{})
	fa.hist = func(from time.Time) agent.History {
		if time.Since(from) < 2*24*time.Hour {
			<-gate // the 24-hour answer is slow
		}
		return synthHistory(from)
	}
	a.openAgentLog("tokyo-web-01") // 7 days
	pumpUntil(t, a, tt, "7 days", func() bool { return a.agt.log.chLoaded })
	if err := tt.Click("24 小时"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.agt.log.chBusy {
		t.Fatal("not loading")
	}
	if err := tt.Click("30 天"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "30 days", func() bool { return !a.agt.log.chBusy })
	close(gate) // the 24-hour answer arrives late
	time.Sleep(50 * time.Millisecond)
	pumpUntil(t, a, tt, "late answer handled", func() bool { return true })
	settle(tt)
	if a.agt.log.rangeIdx != 2 || time.Since(a.agt.log.hist.From) < 29*24*time.Hour {
		t.Errorf("the late answer replaced the charts: from %v", a.agt.log.hist.From)
	}
}
