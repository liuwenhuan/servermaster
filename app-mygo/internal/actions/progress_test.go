package actions

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

func TestStepProgressNoopAndSerialised(t *testing.T) {
	StepProgressFrom(context.Background())(StepProgress{Done: 1}) // never nil, does nothing
	if got := WithStepProgress(context.Background(), nil); got != context.Background() {
		t.Error("nil callback must leave ctx alone")
	}
	var inside, overlap, n atomic.Int32
	ctx := WithStepProgress(context.Background(), func(StepProgress) {
		if inside.Add(1) > 1 {
			overlap.Add(1)
		}
		n.Add(1)
		inside.Add(-1)
	})
	f := StepProgressFrom(ctx)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); f(StepProgress{Done: i}) }()
	}
	wg.Wait()
	if n.Load() != 50 || overlap.Load() != 0 {
		t.Errorf("calls %d overlapping %d", n.Load(), overlap.Load())
	}
}

func TestReputationReportsProgressPerSource(t *testing.T) {
	var mu sync.Mutex
	oldS, oldI := repRunner.Server, repRunner.IP
	t.Cleanup(func() { repRunner.Server, repRunner.IP = oldS, oldI })
	fakeRun := func(opt nettest.RepOptions) {
		for _, s := range nettest.RepSourceList() {
			opt.OnStart(nettest.RepSource{ID: s.ID, Name: s.Name})
			opt.OnSource(nettest.RepSource{ID: s.ID, Name: s.Name, Status: nettest.RepOK, Detail: "fine"})
		}
	}
	repRunner.IP = func(_ context.Context, _ *Env, ip string, opt nettest.RepOptions) (nettest.RepResult, error) {
		fakeRun(opt)
		return fakeRep(ip, 80), nil
	}
	repRunner.Server = func(_ context.Context, _ *Env, id string, opt nettest.RepOptions) ([]nettest.RepResult, error) {
		fakeRun(opt)
		return []nettest.RepResult{fakeRep("203.0.113.9", 80)}, nil
	}
	r, _ := opsTestReg(t)
	var evs []StepProgress
	ctx := WithStepProgress(context.Background(), func(p StepProgress) { mu.Lock(); evs = append(evs, p); mu.Unlock() })
	res, err := r.Call(ctx, Caller{Source: "test"}, "nettest.reputation", json.RawMessage(`{"ip":"8.8.8.8"}`))
	if err != nil || res.Summary == "" {
		t.Fatal(err)
	}
	n := len(nettest.RepSourceList())
	if len(evs) != 2*n {
		t.Fatalf("%d events, want %d", len(evs), 2*n)
	}
	last := evs[len(evs)-1]
	src, ok := last.Data.(nettest.RepSource)
	if last.Done != n || last.Total != n || !ok || src.Status != nettest.RepOK || last.Item != src.Name {
		t.Errorf("last %+v", last)
	}
	if evs[0].Data != nil || evs[0].Detail == "" || evs[0].Done != 0 {
		t.Errorf("first %+v", evs[0])
	}

	// several servers: the host is in Item and Total covers them all
	evs = nil
	if _, err := r.Call(ctx, Caller{Source: "test"}, "nettest.reputation", json.RawMessage(`{"servers":["web-1","db-1"]}`)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(evs) != 4*n || evs[0].Total != 2*n {
		t.Fatalf("%d events, first %+v", len(evs), evs[0])
	}
	hosts := map[string]bool{}
	maxDone := 0
	for _, e := range evs {
		hosts[e.Item[:strings.Index(e.Item, " ")]] = true
		maxDone = max(maxDone, e.Done)
	}
	if !hosts["web-1"] || !hosts["db-1"] || maxDone != 2*n {
		t.Errorf("hosts %v maxDone %d", hosts, maxDone)
	}

	// without a callback nothing changes
	if _, err := r.Call(context.Background(), Caller{Source: "test"}, "nettest.reputation", json.RawMessage(`{"ip":"8.8.8.8"}`)); err != nil {
		t.Fatal(err)
	}
}
