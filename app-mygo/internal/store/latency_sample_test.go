package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestLatencySamples(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveServer(ctx, Server{ID: "a", Alias: "a", Host: "h", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i := 0; i < 40; i++ {
		l := LatencySample{ServerID: "a", TS: now.Add(-time.Duration(40-i) * time.Minute).Unix(), Sent: 10, Recv: 10, AvgMS: float64(100 + i)}
		if i == 39 {
			l.Recv, l.AvgMS = 7, 120
		}
		if err := st.AddLatencySample(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.LatencySamples(ctx, "a", 30)
	if err != nil || len(got) != 30 {
		t.Fatalf("%d samples, %v: want the newest 30", len(got), err)
	}
	if got[0].AvgMS != 120 || got[0].Recv != 7 || got[0].LossPct() < 29.9 || got[0].LossPct() > 30.1 {
		t.Errorf("the newest comes first with its loss: %+v loss %v", got[0], got[0].LossPct())
	}
	if got[29].AvgMS != float64(100+10) {
		t.Errorf("the oldest of the 30: %+v", got[29])
	}
	if err := st.AddLatencySample(ctx, LatencySample{ServerID: "a", TS: now.Add(-100 * time.Hour).Unix(), Sent: 10, Recv: 10, AvgMS: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneLatencySamples(ctx, now); err != nil {
		t.Fatal(err)
	}
	all, _ := st.LatencySamples(ctx, "a", 1000)
	for _, l := range all {
		if l.AvgMS == 1 {
			t.Fatal("a sample older than three days was kept")
		}
	}
	if (LatencySample{}).LossPct() != 0 {
		t.Error("nothing sent: no loss")
	}
	if err := st.DeleteServer(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.LatencySamples(ctx, "a", 10); len(left) != 0 {
		t.Errorf("%d samples left of a deleted server", len(left))
	}
}
