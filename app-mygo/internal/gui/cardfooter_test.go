package gui

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// termButtons counts the cards (by their 问助手（只操作这台） button; the panels have other names) whose footer shows its buttons.
func termButtons(tt *ui.Tester) int {
	n := 0
	for _, x := range tt.AccessAll() {
		if x.Name == tr("问助手（只操作这台）") && x.Role == ui.RoleButton {
			n++
		}
	}
	return n
}

func failExec(ctx context.Context, t sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
	out([]byte("boom\n"))
	return sshx.ExecResult{ExitCode: 3, Stdout: []byte("boom\n")}, nil
}

// The card footer (问助手 / 终端 / 文件传输) belongs to the card whenever its host is not in a running batch: a run
// that finished (done, failed or cancelled) must not leave the line of its result in the footer, whether its panel
// was on screen, minimized, or pushed away by another panel.
func TestCardFooterBackAfterCommandRun(t *testing.T) {
	const id = "tokyo-web-01"
	type scene struct {
		name string
		run  func(t *testing.T, a *App, tt *ui.Tester)
	}
	finish := func(t *testing.T, a *App, tt *ui.Tester, b *batchSheet) {
		pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
		settle(tt)
	}
	instant := func(a *App) {
		c := make(chan struct{})
		close(c)
		a.batchExec = gatedExec(c)
	}
	scenes := []scene{
		{"ok-panel-shown", func(t *testing.T, a *App, tt *ui.Tester) {
			instant(a)
			finish(t, a, tt, startCustom(t, a, id, "echo ok"))
		}},
		{"failed-panel-shown", func(t *testing.T, a *App, tt *ui.Tester) {
			a.batchExec = failExec
			finish(t, a, tt, startCustom(t, a, id, "false"))
		}},
		{"ok-then-another-panel-takes-the-slot", func(t *testing.T, a *App, tt *ui.Tester) {
			instant(a)
			finish(t, a, tt, startCustom(t, a, id, "echo ok"))
			a.openDetail("fra-db-01") // the finished panel is minimized, not closed
			settle(tt)
		}},
		{"minimized-then-finishes-in-background", func(t *testing.T, a *App, tt *ui.Tester) {
			release := make(chan struct{})
			a.batchExec = gatedExec(release)
			b := startCustom(t, a, id, "long")
			pumpUntil(t, a, tt, "output", func() bool { it := b.items[id]; return it != nil && it.lastLine == "step 1" })
			a.closeBatch() // minimized while it runs
			settle(tt)
			close(release)
			finish(t, a, tt, b)
		}},
		{"cancelled-in-background", func(t *testing.T, a *App, tt *ui.Tester) {
			a.batchExec = func(ctx context.Context, t sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
				<-ctx.Done()
				return sshx.ExecResult{ExitCode: -1}, ctx.Err()
			}
			b := startCustom(t, a, id, "hang")
			a.closeBatch()
			settle(tt)
			b.run.Cancel()
			finish(t, a, tt, b)
			if it := b.items[id]; it.status != jobs.Cancelled && it.status != jobs.Failed {
				t.Fatalf("status %v", it.status)
			}
		}},
	}
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			a := fixture(t)
			tt := ui.NewTester(a.View, 1100, 720)
			settle(tt)
			want := termButtons(tt)
			if want == 0 {
				t.Fatal("no card buttons to begin with")
			}
			sc.run(t, a, tt)
			if got := termButtons(tt); got != want {
				t.Fatalf("card buttons: %d, want %d (batch=%v)", got, want, a.batch != nil)
			}
		})
	}
}

// While a host is in a running batch its card shows the progress line instead of the buttons.
func TestCardFooterRunLineWhileRunning(t *testing.T) {
	a := fixture(t)
	release := make(chan struct{})
	a.batchExec = gatedExec(release)
	tt := ui.NewTester(a.View, 1100, 720)
	settle(tt)
	want := termButtons(tt)
	b := startCustom(t, a, "tokyo-web-01", "long")
	pumpUntil(t, a, tt, "output", func() bool { it := b.items["tokyo-web-01"]; return it != nil && it.lastLine == "step 1" })
	a.closeBatch()
	settle(tt)
	if got := termButtons(tt); got != want-1 {
		t.Fatalf("running: %d buttons, want %d", got, want-1)
	}
	close(release)
	pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
	settle(tt)
	if got := termButtons(tt); got != want {
		t.Fatalf("done: %d buttons, want %d", got, want)
	}
}
