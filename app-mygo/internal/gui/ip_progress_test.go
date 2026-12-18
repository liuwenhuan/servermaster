package gui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// A fake action in the real registry: the gui reaches the tests through registry.Call and receives the progress
// events the action sends with actions.StepProgressFrom(ctx).
func fakeNettestAction(a *App, op string, run func(ctx context.Context, alias string) (any, error)) {
	reg := a.actionRegistry()
	reg.Unregister("nettest." + op)
	reg.Register(actions.Action{
		Domain: "nettest", Op: op, Summary: "fake", Risk: risk.Low,
		Params: []actions.Param{
			{Name: "server", Type: actions.String}, {Name: "servers", Type: actions.Strings}, {Name: "ids", Type: actions.Strings},
			{Name: "ipv", Type: actions.String}, {Name: "force", Type: actions.Bool},
		},
		Describe: func(actions.Args) string { return "fake" },
		Run: func(ctx context.Context, e *actions.Env, args actions.Args) (actions.Result, error) {
			alias := strings.TrimSpace(args.Str("server"))
			if alias == "" {
				if l := args.Strings("servers"); len(l) > 0 {
					alias = l[0]
				}
			}
			d, err := run(ctx, alias)
			return actions.Result{Summary: "fake", Data: map[string]any{alias: d}}, err
		},
	})
}

func mediaWireOut(items []nettest.MediaItem) map[string]any {
	var out []map[string]any
	for _, it := range items {
		out = append(out, map[string]any{"id": it.ID, "name": it.Name, "group": it.Group, "status": string(it.Status), "detail": it.Detail, "ms": it.Ms, "checked": it.Checked})
	}
	return map[string]any{"ip": "203.0.113.9", "ip_version": 4, "items": out}
}

func TestMediaProgressFromActionEvents(t *testing.T) {
	a, ft, _, _ := m34App(t)
	fi := newFakeIP(ft) // only for the catalog the placeholders come from; the run itself goes through the registry
	_ = fi
	items := mediaFixture(4).Items
	release := make(chan struct{})
	var mu sync.Mutex
	sent := 0
	fakeNettestAction(a, "media", func(ctx context.Context, alias string) (any, error) {
		ev := actions.StepProgressFrom(ctx)
		ev(actions.StepProgress{Done: 0, Total: len(items), Item: "start"})
		// out of order, from two goroutines: the failed ChatGPT first
		var wg sync.WaitGroup
		for k, i := range []int{3, 0} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ev(actions.StepProgress{Done: k + 1, Total: len(items), Item: items[i].Name, Data: items[i]})
				mu.Lock()
				sent++
				mu.Unlock()
			}()
		}
		wg.Wait()
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		ev(actions.StepProgress{Done: 3, Total: len(items), Data: &items[1]})
		ev(actions.StepProgress{Done: 4, Total: len(items), Data: items[2]})
		return mediaWireOut(items), nil
	})
	a.svc.ip = nil // the registry path
	// the catalog placeholders: services the run has not reported yet
	tt := openIPPanel(t, a, 1100, 2200)
	p := a.test
	if err := tt.Click("检测解锁"); err != nil {
		t.Fatal(err)
	}
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "two items", func() bool { return len(r.mItems) == 2 })
	if r.mprog != [2]int{2, 4} && r.mprog != [2]int{1, 4} {
		t.Fatalf("n/m %v", r.mprog)
	}
	wantTexts(t, tt, "检测中…", "Netflix", "完整解锁", "ChatGPT", "失败", "复制诊断信息")
	// the order of arrival does not matter; every item shows once
	if got := strings.Count(strings.Join(tt.Texts(), "|"), "Netflix"); got < 1 {
		t.Fatal("no Netflix")
	}
	close(release)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "Spotify", "该地区不可用（HK）", "重新检测解锁")
	noTexts(t, tt, "探测中…", "检测中…")
	if n := len(r.mItems); n != 4 {
		t.Fatalf("items %d", n)
	}
}

func TestRepProgressFromActionEvents(t *testing.T) {
	a, ft, _, _ := m34App(t)
	_ = ft
	rep := repFixture("clean", 4)
	release := make(chan struct{})
	fakeNettestAction(a, "reputation", func(ctx context.Context, alias string) (any, error) {
		ev := actions.StepProgressFrom(ctx)
		ev(actions.StepProgress{Done: 0, Total: len(rep.Sources), Item: "start"})
		ev(actions.StepProgress{Done: 1, Total: len(rep.Sources), Data: rep.Sources[1]})
		ev(actions.StepProgress{Done: 2, Total: len(rep.Sources), Data: rep.Sources[0]})
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return []map[string]any{{"ip": rep.IP, "version": 4, "score": rep.Score, "level": rep.Level, "kind": "idc", "sources": []any{}}}, nil
	})
	a.svc.ip = nil
	tt := openIPPanel(t, a, 1100, 2200)
	p := a.test
	if err := tt.Click("检测纯净度"); err != nil {
		t.Fatal(err)
	}
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "two sources", func() bool { return len(r.repRows) == 2 })
	wantTexts(t, tt, "检测中…", "汇总中…", "ip-api", "DNSBL")
	close(release)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "重新检测纯净度", "92")
}

// Closing the panel only hides it: the run goes on. Stopping the tests (leaving 管理 mode, or the cancel button) cancels
// the run, and events that still arrive write nothing and nothing panics.
func TestProgressStopsWhenTestsAreCancelled(t *testing.T) {
	a, _, _, _ := m34App(t)
	items := mediaFixture(4).Items
	cancelled := make(chan struct{})
	started := make(chan struct{})
	fakeNettestAction(a, "media", func(ctx context.Context, alias string) (any, error) {
		ev := actions.StepProgressFrom(ctx)
		ev(actions.StepProgress{Done: 1, Total: 4, Data: items[0]})
		close(started)
		<-ctx.Done()
		close(cancelled)
		ev(actions.StepProgress{Done: 2, Total: 4, Data: items[1]}) // late
		return nil, ctx.Err()
	})
	a.svc.ip = nil
	tt := openIPPanel(t, a, 1100, 2000)
	p := a.test
	tt.Click("检测解锁")
	<-started
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "first item", func() bool { return len(r.mItems) == 1 })
	a.closeTest()
	select {
	case <-cancelled:
		t.Fatal("closing the panel cancelled the run; it should only hide it")
	case <-time.After(300 * time.Millisecond):
	}
	a.cancelTests()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the action was not cancelled")
	}
	for i := 0; i < 5; i++ {
		pumpOnce(a, tt)
	}
	if a.test != nil || len(r.mItems) != 1 {
		t.Fatalf("a late event reached the closed panel: %d items", len(r.mItems))
	}
}

func pumpOnce(a *App, tt interface{ Frame() }) {
	ch := updates[a]
	select {
	case fn := <-ch:
		fn()
		tt.Frame()
	case <-time.After(30 * time.Millisecond):
		tt.Frame()
	}
}

// An action that sends no events: the indeterminate form stays.
func TestNoEventsKeepsIndeterminateForm(t *testing.T) {
	a, _, _, _ := m34App(t)
	items := mediaFixture(4).Items
	release := make(chan struct{})
	fakeNettestAction(a, "media", func(ctx context.Context, alias string) (any, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return mediaWireOut(items), nil
	})
	a.svc.ip = nil
	tt := openIPPanel(t, a, 1100, 2200)
	p := a.test
	tt.Click("检测解锁")
	r := p.runs["hk-cn2-gia"]
	ipWait(t, a, tt, "running", func() bool { return r.stage == kindMedia })
	wantTexts(t, tt, "检测中…", fmt.Sprintf("共 %d 项，每项最多 10 秒，多项并行探测，全部完成后一起显示结果。", len(nettest.MediaCatalog())))
	close(release)
	ipWait(t, a, tt, "done", func() bool { return p.phase == "done" })
	wantTexts(t, tt, "Netflix", "ChatGPT")
}
