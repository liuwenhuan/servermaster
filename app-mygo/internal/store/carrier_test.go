package store

import (
	"context"
	"path/filepath"
	"strings"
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

// The cards read the newest samples while the view builds, for every host: the queries walk the primary key only, never
// all of a host's three days of samples sorted (a window over them took 60 ms a host, and froze the scrolling list).
func TestCarrierSamplesSeekTheKey(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, q := range []struct {
		sql  string
		args []any
	}{{carrierKindsSQL, []any{"a"}}, {carrierNewestSQL, []any{"a", "ct", 30}}} {
		rows, err := st.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q.sql, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		for _, step := range plan {
			if strings.Contains(step, "TEMP B-TREE") || strings.HasPrefix(step, "SCAN carrier_sample") {
				t.Errorf("%q sorts or scans the samples: %q", q.sql, plan)
			}
		}
	}
	if got, err := st.CarrierSamples(ctx, "a", 0); err != nil || len(got) != 0 {
		t.Errorf("no samples asked for: %d, %v", len(got), err)
	}
}
