package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
)

func TestDetailSeriesFeedsOncePerSampleAndRestarts(t *testing.T) {
	d := &detailSeries{id: "a"}
	t0 := time.Now()
	sn := monitor.Snapshot{LastSeen: t0, MemUsed: 1, MemTotal: 4, HasRates: true, RXBps: 125000, TXBps: 250000}
	d.feed(sn)
	d.feed(sn) // same sample: no second point
	if len(d.mem) != 1 || d.mem[0] != 25 || len(d.rx) != 1 {
		t.Fatalf("%v %v", d.mem, d.rx)
	}
	sn.LastSeen = t0.Add(time.Second)
	d.feed(sn)
	if len(d.mem) != 2 || len(d.tx) != 2 {
		t.Fatal(len(d.mem))
	}
	for i := 0; i < 300; i++ {
		sn.LastSeen = sn.LastSeen.Add(time.Second)
		d.feed(sn)
	}
	if len(d.mem) != detailSeriesLen {
		t.Fatal(len(d.mem))
	}
}

func TestNiceCeil(t *testing.T) {
	for in, want := range map[float64]float64{0.5: 1, 1: 1, 1.1: 2, 3: 5, 7: 10, 23: 50, 100: 100, 101: 200} {
		if got := niceCeil(max(in, 1)); got != want && in >= 1 {
			t.Errorf("niceCeil(%v)=%v want %v", in, got, want)
		}
	}
}

func TestDetailShowsMemoryAndNetworkCharts(t *testing.T) {
	a, _, _, _ := m34App(t)
	tt := ui.NewTester(a.View, 1100, 1300)
	a.openDetail("tokyo-web-01")
	settle(tt)
	wantTexts(t, tt, "CPU · 最近采样", "内存 · 打开详情后", "网速 · 打开详情后", "↓ 下载", "↑ 上传")
	shot(t, tt, "detail-charts")
	a.openDetail("hk-cn2-gia")
	settle(tt)
	if a.dseries == nil || a.dseries.id != "hk-cn2-gia" {
		t.Fatal("history must restart for another server")
	}
}
