package gui

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// seedJob records a finished two-server job: one ok, one failed.
func seedJob(t *testing.T, a *App) {
	t.Helper()
	rec, err := jobs.NewRecorder(context.Background(), a.Core.Store,
		store.Job{ID: "job-1", Kind: "command", Title: "systemctl restart nginx", Command: "systemctl restart nginx"},
		[]string{"tokyo-web-01", "fra-db-01"})
	if err != nil {
		t.Fatal(err)
	}
	rec.Observe(jobs.Event{Kind: jobs.EvStatus, ServerID: "tokyo-web-01", Status: jobs.OK, Duration: 2 * time.Second, Output: []byte("ok\n")})
	rec.Observe(jobs.Event{Kind: jobs.EvStatus, ServerID: "fra-db-01", Status: jobs.Failed, ExitCode: 5, Duration: time.Second, Output: []byte("Unit nginx.service not found.\n")})
	rec.Observe(jobs.Event{Kind: jobs.EvDone})
}

func TestHistoryListDetailRerun(t *testing.T) {
	a := fixture(t)
	seedJob(t, a)
	for _, size := range [][2]int{{1100, 720}, {420, 760}} {
		a.openSettings("执行记录")
		tt := ui.NewTester(a.View, size[0], size[1])
		settle(tt)
		if !tt.HasText("systemctl restart nginx") || !tt.HasText("1 失败") {
			t.Fatalf("list: %q", tt.Texts())
		}
		shot(t, tt, "history-list-"+map[bool]string{true: "wide", false: "narrow"}[size[0] > 800])
		if err := tt.Click("systemctl restart nginx"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if !tt.HasText("Unit nginx.service not found.") || !tt.HasText("重跑失败的 1 台") {
			t.Fatalf("detail: %q", tt.Texts())
		}
		shot(t, tt, "history-detail-"+map[bool]string{true: "wide", false: "narrow"}[size[0] > 800])
		if err := tt.Click("重跑失败的 1 台"); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if a.settings != nil || a.batch == nil || len(a.batch.targets) != 1 || a.batch.targets[0] != "fra-db-01" || a.batch.custom != "systemctl restart nginx" {
			t.Fatalf("rerun: settings=%v batch=%+v", a.settings, a.batch)
		}
		a.batch = nil
	}
}

func TestBatchRunIsRecorded(t *testing.T) {
	a := fixture(t)
	a.openBatch([]string{"tokyo-web-01"})
	a.batch.tplIdx, a.batch.custom, a.batch.canary = len(a.batch.tpls), "uptime", false
	a.startBatch(a.batch)
	if a.batch.jobID == "" {
		t.Fatal("no job id")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := a.Core.Store.ListJobs(context.Background(), 10, 0)
		if len(list) == 1 && list[0].Total == 1 && list[0].Cancelled+list[0].Failed+list[0].OK+list[0].Skipped == 1 {
			if list[0].Command != "uptime" {
				t.Fatalf("command %q", list[0].Command)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	list, _ := a.Core.Store.ListJobs(context.Background(), 10, 0)
	t.Fatalf("job not finished: %+v", list)
}
