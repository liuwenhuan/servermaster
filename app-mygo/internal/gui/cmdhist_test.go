package gui

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// gatedExec prints "step 1", waits for release, then prints "all done".
func gatedExec(release <-chan struct{}) jobs.Exec {
	return func(ctx context.Context, t sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
		out([]byte("step 1\n"))
		select {
		case <-release:
		case <-ctx.Done():
			return sshx.ExecResult{ExitCode: -1}, ctx.Err()
		}
		out([]byte("all done\n"))
		return sshx.ExecResult{ExitCode: 0, Stdout: []byte("step 1\nall done\n")}, nil
	}
}

func startCustom(t *testing.T, a *App, id, cmd string) *batchSheet {
	t.Helper()
	a.openBatch([]string{id})
	b := a.batch
	b.tplIdx, b.custom = len(b.tpls), cmd
	a.startBatch(b)
	if b.run == nil || b.jobID == "" {
		t.Fatalf("not started: %q", b.err)
	}
	return b
}

// A run keeps going and keeps its output while the user looks at other hosts and panels; opening the host's command
// panel again shows it live.
func TestCmdHistRunningSurvivesLeaving(t *testing.T) {
	a := fixture(t)
	release := make(chan struct{})
	a.batchExec = gatedExec(release)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	b := startCustom(t, a, "tokyo-web-01", "long-task --tokyo")
	pumpUntil(t, a, tt, "output", func() bool { it := b.items["tokyo-web-01"]; return it != nil && it.lastLine == "step 1" })

	// away: another host's detail, then another host's command panel
	a.openDetail("fra-db-01")
	settle(tt)
	a.openBatch([]string{"fra-db-01"})
	settle(tt)
	if a.batch == b {
		t.Fatal("the other host got the running panel")
	}
	if a.barBatch() != b || !tt.HasText("long-task --tokyo") {
		t.Fatalf("the running task is not in the run bar: %q", tt.Texts())
	}
	shot(t, tt, "cmdhist-away")

	// back
	a.openBatch([]string{"tokyo-web-01"})
	settle(tt)
	if a.batch != b || !tt.HasText("执行中") || !tt.HasText("step 1") {
		t.Fatalf("came back to: batch=%p want %p; %q", a.batch, b, tt.Texts())
	}
	shot(t, tt, "cmdhist-back-running")
	close(release)
	pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
	settle(tt)
	if !tt.HasText("成功") || !tt.HasText("all done") {
		t.Fatalf("done: %q", tt.Texts())
	}
}

// A finished run is still there after the panel was closed; the history of the host lists it.
func TestCmdHistResultAfterClose(t *testing.T) {
	a := fixture(t)
	release := make(chan struct{})
	close(release)
	a.batchExec = gatedExec(release)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	b := startCustom(t, a, "tokyo-web-01", "echo finished-run")
	pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
	settle(tt)
	if err := tt.Click("完成"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.batch != nil {
		t.Fatal("panel still open after 完成")
	}
	a.openDetail("tokyo-web-01")
	settle(tt)
	if err := tt.Click("自定义指令"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.batch != b || !tt.HasText("all done") || !tt.HasText("成功") {
		t.Fatalf("reopened: %q", tt.Texts())
	}
	shot(t, tt, "cmdhist-reopened-done")
	// new command: the setup page lists the last run under 最近执行
	if err := tt.Click("重新设置"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("最近执行") || !tt.HasText("echo finished-run") {
		t.Fatalf("recent: %q", tt.Texts())
	}
	shot(t, tt, "cmdhist-setup-recent")
}

// seedHostJobs records: job-1 on tokyo (ok) and fra (failed, exit 5), job-2 on la-backup only.
func seedHostJobs(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	rec, err := jobs.NewRecorder(ctx, st, store.Job{ID: "job-1", Kind: "command", Title: "systemctl restart nginx", Command: "systemctl restart nginx"},
		[]string{"tokyo-web-01", "fra-db-01"})
	if err != nil {
		t.Fatal(err)
	}
	rec.Observe(jobs.Event{Kind: jobs.EvStatus, ServerID: "tokyo-web-01", Status: jobs.OK, Duration: 2 * time.Second, Output: []byte("restarted\n")})
	rec.Observe(jobs.Event{Kind: jobs.EvStatus, ServerID: "fra-db-01", Status: jobs.Failed, ExitCode: 5, Duration: time.Second, Output: []byte("Unit nginx.service not found.\n")})
	rec.Observe(jobs.Event{Kind: jobs.EvDone})
	rec2, err := jobs.NewRecorder(ctx, st, store.Job{ID: "job-2", Kind: "command", Title: "df -h /backup", Command: "df -h /backup", Source: "assistant"},
		[]string{"la-backup"})
	if err != nil {
		t.Fatal(err)
	}
	rec2.Observe(jobs.Event{Kind: jobs.EvStatus, ServerID: "la-backup", Status: jobs.OK, Output: []byte("/dev/sdb 1T\n")})
	rec2.Observe(jobs.Event{Kind: jobs.EvDone})
}

func openHist(t *testing.T, a *App, tt *ui.Tester, id string) {
	t.Helper()
	a.batch, a.batches = nil, nil
	a.openBatch([]string{id})
	settle(tt)
	if err := tt.Click("执行历史"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
}

// The panel's history only lists the runs of its host, with that host's result; a run opens in the panel and can be
// run again on this host.
func TestCmdHistFilteredByHost(t *testing.T) {
	a := fixture(t)
	seedHostJobs(t, a.Core.Store)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)

	openHist(t, a, tt, "hk-cn2-gia")
	if !tt.HasText("还没有执行记录") || tt.HasText("systemctl restart nginx") || tt.HasText("df -h /backup") {
		t.Fatalf("hk: %q", tt.Texts())
	}
	openHist(t, a, tt, "la-backup")
	if !tt.HasText("df -h /backup") || tt.HasText("systemctl restart nginx") {
		t.Fatalf("la: %q", tt.Texts())
	}
	openHist(t, a, tt, "tokyo-web-01")
	if !tt.HasText("systemctl restart nginx") || !tt.HasText("成功") || tt.HasText("df -h /backup") {
		t.Fatalf("tokyo: %q", tt.Texts())
	}
	openHist(t, a, tt, "fra-db-01")
	if !tt.HasText("systemctl restart nginx") || !tt.HasText("失败 · 退出码 5") {
		t.Fatalf("fra: %q", tt.Texts())
	}
	shot(t, tt, "cmdhist-list")
	if err := tt.Click("systemctl restart nginx"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("Unit nginx.service not found.") || !tt.HasText("重新执行") {
		t.Fatalf("job: %q", tt.Texts())
	}
	shot(t, tt, "cmdhist-job")
	if err := tt.Click("重新执行"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	b := a.batch
	if b == nil || b.run != nil || b.view != "" || len(b.targets) != 1 || b.targets[0] != "fra-db-01" || b.custom != "systemctl restart nginx" {
		t.Fatalf("rerun: %+v", b)
	}

	// the action reads the same filter (masked)
	list, err := a.Core.JobHistory(context.Background(), "la-backup", 10)
	if err != nil || len(list) != 1 || list[0].ID != "job-2" {
		t.Fatalf("JobHistory: %+v %v", list, err)
	}
}

// The history is in the database: a restarted app (a new store on the same file) lists it.
func TestCmdHistSurvivesRestart(t *testing.T) {
	a := fixture(t)
	seedHostJobs(t, a.Core.Store)

	st, err := store.Open(filepath.Join(fixtureDir[a], "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	b := New(c)
	b.isDark = func() bool { return false }
	b.testUpdate = func(func()) {}
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(b.View, 1100, 720)
	settle(tt)
	b.openBatch([]string{"tokyo-web-01"})
	settle(tt)
	if !tt.HasText("最近执行") || !tt.HasText("systemctl restart nginx") {
		t.Fatalf("setup after restart: %q", tt.Texts())
	}
	if err := tt.Click("执行历史"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if err := tt.Click("systemctl restart nginx"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !tt.HasText("restarted") {
		t.Fatalf("job after restart: %q", tt.Texts())
	}
}
