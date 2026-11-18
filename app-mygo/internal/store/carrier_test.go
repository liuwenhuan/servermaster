package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestCarrierSamples(t *testing.T) {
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
		for _, car := range []string{"ct", "cu", "cm"} {
			c := CarrierSample{ServerID: "a", Carrier: car, TS: now.Add(-time.Duration(40-i) * time.Minute).Unix(), Target: "t-" + car, Sent: 10, Recv: 10, AvgMS: float64(100 + i)}
			if i == 39 {
				c.Recv, c.AvgMS = 7, 120
			}
			if err := st.AddCarrierSample(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := st.CarrierSamples(ctx, "a", 30)
	if err != nil || len(got) != 90 {
		t.Fatalf("%d samples, %v: want the newest 30 of each of the three carriers", len(got), err)
	}
	first := map[string]CarrierSample{}
	for _, c := range got {
		if _, ok := first[c.Carrier]; !ok {
			first[c.Carrier] = c // newest first within a carrier
		}
	}
	if c := first["cu"]; c.AvgMS != 120 || c.Recv != 7 || c.LossPct() < 29.9 || c.LossPct() > 30.1 {
		t.Errorf("the newest sample comes first with its loss: %+v loss %v", c, c.LossPct())
	}
	if err := st.AddCarrierSample(ctx, CarrierSample{ServerID: "a", Carrier: "ct", TS: now.Add(-100 * time.Hour).Unix(), Target: "old", Sent: 10, Recv: 10, AvgMS: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.PruneCarrierSamples(ctx, now); err != nil {
		t.Fatal(err)
	}
	all, _ := st.CarrierSamples(ctx, "a", 1000)
	for _, c := range all {
		if c.Target == "old" {
			t.Fatal("a sample older than three days was kept")
		}
	}
	if (CarrierSample{}).LossPct() != 0 {
		t.Error("no pings sent: no loss")
	}
	if err := st.DeleteServer(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.CarrierSamples(ctx, "a", 10); len(left) != 0 {
		t.Errorf("%d samples left of a deleted server", len(left))
	}
}
