package gui

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// barStage is the app at one narrow size with a command panel of two hosts; phone sets the phone layout, panelW > 0 a
// docked panel dragged that narrow on a desktop window.
func barStage(t *testing.T, w, h int, phone bool, panelW float32) (*App, *ui.Tester, *batchSheet) {
	t.Helper()
	a := fixture(t)
	if phone {
		old := onPhone
		onPhone = func() bool { return true }
		t.Cleanup(func() { onPhone = old })
	}
	if panelW > 0 {
		a.sizes().sheet = panelW
	}
	a.batchExec = func(ctx context.Context, tg sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
		out([]byte("step 1\n"))
		if tg.ID == "fra-db-01" {
			return sshx.ExecResult{ExitCode: 3}, nil
		}
		<-ctx.Done()
		return sshx.ExecResult{ExitCode: -1}, ctx.Err()
	}
	tt := ui.NewTesterWith(a.View, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	a.openBatch([]string{"tokyo-web-01", "fra-db-01"})
	b := a.batch
	b.tplIdx, b.custom, b.canary, b.pauseOnFail = len(b.tpls), "long-task", false, false
	settle(tt)
	return a, tt, b
}

// barTop is below the panel's own header (its icon buttons carry some of the same names).
const barTop = 80

// buttonsFit fails when one of the named buttons lies (even partly) outside [left, right] x the window, or two buttons overlap.
func buttonsFit(t *testing.T, tt *ui.Tester, what string, left, right float32, h int, names ...string) {
	t.Helper()
	var bs []ui.AccessInfo
	for _, name := range names {
		found := false
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleButton && n.Name == name && n.Bounds.W > 0 && n.Bounds.H > 0 && n.Bounds.Y > barTop {
				bs = append(bs, n)
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no button %q on screen", what, name)
		}
	}
	for i, n := range bs {
		b := n.Bounds
		if b.X < left-0.5 || b.X+b.W > right+0.5 || b.Y < -0.5 || b.Y+b.H > float32(h)+0.5 {
			t.Errorf("%s: button %q %+v is outside [%.0f, %.0f] x [0, %d]", what, n.Name, b, left, right, h)
		}
		for _, m := range bs[i+1:] {
			c := m.Bounds
			if b.X+0.5 < c.X+c.W && c.X+0.5 < b.X+b.W && b.Y+0.5 < c.Y+c.H && c.Y+0.5 < b.Y+b.H {
				t.Errorf("%s: buttons %q %+v and %q %+v overlap", what, n.Name, b, m.Name, c)
			}
		}
	}
}

// barTouch fails when one of the named buttons is lower than a finger needs.
func barTouch(t *testing.T, tt *ui.Tester, what string, names ...string) {
	t.Helper()
	for _, name := range names {
		found := false
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleButton && n.Name == name && n.Bounds.H > 0 && n.Bounds.Y > barTop {
				found = true
				if n.Bounds.H < 38-0.5 {
					t.Errorf("%s: %q is %.1f high; a finger needs 38", what, name, n.Bounds.H)
				}
			}
		}
		if !found {
			t.Errorf("%s: no button %q", what, name)
		}
	}
}

type barSize struct {
	name   string
	w, h   int
	phone  bool
	panelW float32
}

func (s barSize) edges(a *App) (float32, float32) {
	if s.phone {
		return 0, float32(s.w)
	}
	return float32(s.w) - a.sheetWidth(), float32(s.w)
}

var barSizes = []barSize{
	{"phone 340", 340, 640, true, 0},
	{"phone 390", 390, 860, true, 0},
	{"panel 320", 1000, 700, false, 320},
}

// The button bar under the command panel (copy result, history, set up again, done) wraps instead of running past the
// window's edge, after a run was stopped by hand, and in each other state of the bar.
func TestBatchBarWrapsInNarrowPanels(t *testing.T) {
	for _, sz := range barSizes {
		t.Run(sz.name, func(t *testing.T) {
			a, tt, b := barStage(t, sz.w, sz.h, sz.phone, sz.panelW)
			left, right := sz.edges(a)
			fit := func(what string, names ...string) {
				t.Helper()
				settle(tt)
				buttonsFit(t, tt, what, left, right, sz.h, names...)
			}
			if err := tt.Click("在 2 台上执行"); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "running", func() bool { return b.phase == "running" && b.items["fra-db-01"].status == "failed" })
			fit("running", "停止")
			if sz.phone {
				barTouch(t, tt, "running", "停止")
			}

			// the reported case: stopped by hand
			if err := tt.Click("停止"); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
			fit("stopped", "复制结果", "执行历史", "重新设置", "完成")
			if sz.phone {
				barTouch(t, tt, "stopped", "复制结果", "执行历史", "重新设置", "完成")
			}

			// a run that finished by itself
			a.batchExec = func(ctx context.Context, tg sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
				return sshx.ExecResult{ExitCode: 0}, nil
			}
			b.run, b.items, b.phase = nil, nil, ""
			settle(tt)
			if err := tt.Click("在 2 台上执行"); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "done again", func() bool { return b.phase == "done" })
			fit("finished", "复制结果", "执行历史", "重新设置", "完成")
		})
	}
}

// The two question boxes of a run that waits (the canary passed, a host failed) wrap their buttons too.
func TestBatchGateAndPausedButtonsWrap(t *testing.T) {
	for _, sz := range barSizes {
		for _, phase := range []string{"gate", "paused"} {
			t.Run(sz.name+" "+phase, func(t *testing.T) {
				a, tt, b := barStage(t, sz.w, sz.h, sz.phone, sz.panelW)
				if phase == "gate" {
					b.canary = true
				} else {
					b.pauseOnFail, b.concurrency = true, 1 // one at a time: the first one fails before the second starts
				}
				a.batchExec = func(ctx context.Context, tg sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
					if phase == "paused" && tg.ID == "tokyo-web-01" {
						return sshx.ExecResult{ExitCode: 3}, nil
					}
					if phase == "paused" {
						<-ctx.Done()
					}
					return sshx.ExecResult{ExitCode: 0}, nil
				}
				if err := tt.Click("在 2 台上执行"); err != nil {
					t.Fatal(err)
				}
				pumpUntil(t, a, tt, phase, func() bool { return b.phase == phase })
				settle(tt)
				left, right := sz.edges(a)
				buttonsFit(t, tt, phase, left, right, sz.h, map[string][]string{"gate": {"继续执行", "停止"}, "paused": {"继续其余", "停止剩余"}}[phase]...)
				if sz.phone {
					barTouch(t, tt, phase, map[string]string{"gate": "继续执行", "paused": "继续其余"}[phase])
				}
			})
		}
	}
}

// The run bar (a run that is not shown) keeps its buttons inside the window too.
func TestBatchRunBarWraps(t *testing.T) {
	for _, sz := range barSizes {
		t.Run(sz.name, func(t *testing.T) {
			a, tt, b := barStage(t, sz.w, sz.h, sz.phone, sz.panelW)
			if err := tt.Click("在 2 台上执行"); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "running", func() bool { return b.phase == "running" && b.items["fra-db-01"].status == "failed" })
			b.minimized = true
			settle(tt)
			left, right := float32(0), float32(sz.w)
			buttonsFit(t, tt, "run bar, running", left, right, sz.h, "展开")
			if !tt.HasText("展开") {
				t.Fatalf("no run bar: %q", tt.Texts())
			}
			if err := tt.Click("展开"); err != nil {
				t.Fatal(err)
			}
			if err := tt.Click("停止"); err != nil {
				t.Fatal(err)
			}
			pumpUntil(t, a, tt, "done", func() bool { return b.phase == "done" })
			b.minimized, b.unseen = true, true
			settle(tt)
			buttonsFit(t, tt, "run bar, finished", left, right, sz.h, "展开", "知道了")
		})
	}
}
