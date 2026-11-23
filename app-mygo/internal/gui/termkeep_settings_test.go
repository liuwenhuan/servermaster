package gui

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// 设置 › 网络 › 终端 has three switches (keep the session, install tmux, keep it when the tab is closed), each saved
// as it is flipped, and no rows of notes.
func TestTerminalKeepSwitches(t *testing.T) {
	a := fixture(t)
	tt := ui.NewTester(a.View, 1100, 2400)
	a.openSettings("终端")
	settle(tt)
	for _, s := range []string{"断线后保持终端会话（tmux）", "自动安装 tmux", "关闭标签页仍保持 tmux 连接",
		"断线重连需要 tmux；打开后，服务器没有 tmux 时会先请你确认，再自动安装", "关闭标签页后，下次连接会恢复会话；只有输入 exit 才会断开"} {
		if !tt.HasText(s) {
			t.Errorf("lacks %q: %q", s, tt.Texts())
		}
	}
	for _, gone := range []string{"注意", "会话何时结束"} {
		if tt.HasText(gone) {
			t.Errorf("%q is still shown", gone)
		}
	}
	for _, sw := range []struct{ label, key string }{
		{"保持会话", keyTermKeep}, {"自动安装", keyTermTmuxInstall}, {"关闭后保持", keyTermKeepOnClose},
	} {
		if a.settingBool(sw.key) {
			t.Fatalf("%s is on by default", sw.key)
		}
		if err := tt.Click(sw.label); err != nil {
			t.Fatal(err)
		}
		settle(tt)
		if !a.settingBool(sw.key) {
			t.Errorf("%s: the switch did not save", sw.key)
		}
	}
}

// A session left by a closed tab is taken over by the next tab only when no open tab has it; the latest is first.
func TestKeptRegistryTake(t *testing.T) {
	var r keptRegistry
	r.own("servermaster-mine")
	r.own("servermaster-other") // a tab whose connection dropped: detached, but still its own
	got := r.take("servermaster-mine", []string{"servermaster-other", "servermaster-left", "servermaster-older"})
	if got != "servermaster-left" {
		t.Fatalf("took %q", got)
	}
	if r.owned["servermaster-mine"] || !r.owned["servermaster-left"] {
		t.Fatalf("owned %v", r.owned)
	}
	if got := r.take("servermaster-new", []string{"servermaster-left", "servermaster-other"}); got != "servermaster-new" {
		t.Fatalf("a session of an open tab was taken: %q", got)
	}
	r.release("servermaster-left")
	if got := r.take("servermaster-new", []string{"servermaster-left"}); got != "servermaster-left" {
		t.Fatalf("a released session was not taken: %q", got)
	}
}

// keptPickApp is a maximized app (the terminals dock in the main window) whose servers have the sessions left by
// closed tabs in left; ended records the ones ended.
func keptPickApp(t *testing.T, left []sshx.KeptSession) (*App, *ui.Tester, *[]string) {
	t.Helper()
	a := fixture(t)
	a.maximized = func() bool { return true }
	a.saveBool(keyTermKeep, true)
	a.saveBool(keyTermKeepOnClose, true)
	var mu sync.Mutex
	var ended []string
	a.keptReg.list = func(context.Context, string) ([]sshx.KeptSession, error) {
		mu.Lock()
		defer mu.Unlock()
		return append([]sshx.KeptSession(nil), left...), nil
	}
	a.keptReg.end = func(_ context.Context, _, name string) error {
		mu.Lock()
		defer mu.Unlock()
		ended = append(ended, name)
		return nil
	}
	tt := ui.NewTester(a.View, 1400, 800)
	settle(tt)
	return a, tt, &ended
}

// With sessions left by closed tabs, a new terminal of the server first lists them (what runs in them, where, when
// last used): one can be ended, one taken over; a session an open tab has is not offered.
func TestKeptSessionPicker(t *testing.T) {
	now := time.Now()
	a, tt, ended := keptPickApp(t, []sshx.KeptSession{
		{Name: "servermaster-aaa", Activity: now.Add(-3 * time.Minute), Command: "top", Path: "/srv/app"},
		{Name: "servermaster-bbb", Activity: now.Add(-2 * time.Hour), Command: "bash", Path: "/root"},
		{Name: "servermaster-ccc", Activity: now.Add(-time.Hour), Command: "vim", Path: "/etc"},
	})
	a.keptReg.own("servermaster-ccc") // an open tab has it
	a.openTerminal("tokyo-web-01")
	pumpUntil(t, a, tt, "the picker", func() bool { return tt.HasText("这台服务器上有保留的终端会话") })
	tab := a.terms.tabs[0]
	for _, s := range []string{"top", "/srv/app", "最后活动：3 分钟前", "bash", "/root", "新会话"} {
		if !tt.HasText(s) {
			t.Errorf("the picker lacks %q: %q", s, tt.Texts())
		}
	}
	if tt.HasText("vim") {
		t.Error("a session an open tab has is offered")
	}
	shot(t, tt, "term-kept-picker")
	if err := tt.Click("结束"); err != nil { // the first: servermaster-aaa
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "the session ended", func() bool { return !tt.HasText("top") })
	if len(*ended) != 1 || (*ended)[0] != "servermaster-aaa" {
		t.Fatalf("ended %v", *ended)
	}
	mine := tab.keepName()
	if err := tt.Click("接回"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tab.pick != nil || tab.keepName() != "servermaster-bbb" {
		t.Fatalf("took %q, picker %v", tab.keepName(), tab.pick)
	}
	a.keptReg.mu.Lock()
	defer a.keptReg.mu.Unlock()
	if a.keptReg.owned[mine] || !a.keptReg.owned["servermaster-bbb"] {
		t.Fatalf("owned %v", a.keptReg.owned)
	}
}

// 新会话 keeps the tab's own session; ending the last one left goes on with a new session as well.
func TestKeptSessionPickerNewSession(t *testing.T) {
	a, tt, _ := keptPickApp(t, []sshx.KeptSession{{Name: "servermaster-aaa", Activity: time.Now(), Command: "bash", Path: "/"}})
	a.openTerminal("tokyo-web-01")
	pumpUntil(t, a, tt, "the picker", func() bool { return tt.HasText("新会话") })
	tab := a.terms.tabs[0]
	mine := tab.keepName()
	if err := tt.Click("新会话"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if tab.pick != nil || tab.keepName() != mine {
		t.Fatalf("keep %q (was %q), picker %v", tab.keepName(), mine, tab.pick)
	}

	a.openTerminal("tokyo-web-01") // the next tab: ending the only session left starts its own
	pumpUntil(t, a, tt, "the picker again", func() bool { return tt.HasText("新会话") })
	tab2 := a.terms.tabs[len(a.terms.tabs)-1]
	if err := tt.Click("结束"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "the picker gone", func() bool { return tab2.pick == nil })
	if tab2.keepName() == "servermaster-aaa" {
		t.Fatal("the ended session was taken")
	}
}

// Without sessions left, or with the setting off, a new tab connects at once (no picker).
func TestKeptSessionNoPicker(t *testing.T) {
	a, tt, _ := keptPickApp(t, nil)
	a.openTerminal("tokyo-web-01")
	pumpUntil(t, a, tt, "the connect", func() bool { return a.terms.tabs[0].err != "" || a.terms.tabs[0].getTerm() != nil })
	if a.terms.tabs[0].pick != nil {
		t.Fatal("a picker without sessions")
	}
	b, tt2, _ := keptPickApp(t, []sshx.KeptSession{{Name: "servermaster-aaa", Activity: time.Now()}})
	b.saveBool(keyTermKeepOnClose, false)
	b.openTerminal("tokyo-web-01")
	pumpUntil(t, b, tt2, "the connect", func() bool { return b.terms.tabs[0].err != "" || b.terms.tabs[0].getTerm() != nil })
	if b.terms.tabs[0].pick != nil {
		t.Fatal("a picker with the setting off")
	}
}

// Taking over a session that is not the last one listed: the rows after it are still drawn in that frame.
func TestKeptSessionPickerTakeFirstOfTwo(t *testing.T) {
	now := time.Now()
	a, tt, _ := keptPickApp(t, []sshx.KeptSession{
		{Name: "servermaster-aaa", Activity: now, Command: "top", Path: "/srv"},
		{Name: "servermaster-bbb", Activity: now.Add(-time.Hour), Command: "bash", Path: "/root"},
	})
	a.openTerminal("tokyo-web-01")
	pumpUntil(t, a, tt, "the picker", func() bool { return tt.HasText("这台服务器上有保留的终端会话") })
	tab := a.terms.tabs[0]
	if err := tt.Click("接回"); err != nil { // the first row
		t.Fatal(err)
	}
	settle(tt)
	if tab.pick != nil || tab.keepName() != "servermaster-aaa" {
		t.Fatalf("took %q, picker %v", tab.keepName(), tab.pick)
	}
}

// Every button of every row works, whatever the row's place in the list (rows after the clicked one are still drawn
// in that frame).
func TestKeptSessionPickerEveryRow(t *testing.T) {
	now := time.Now()
	left := []sshx.KeptSession{
		{Name: "servermaster-r0", Activity: now, Command: "c0", Path: "/p0"},
		{Name: "servermaster-r1", Activity: now.Add(-time.Minute), Command: "c1", Path: "/p1"},
		{Name: "servermaster-r2", Activity: now.Add(-2 * time.Minute), Command: "c2", Path: "/p2"},
	}
	for _, act := range []string{"接回", "结束"} {
		for i := range left {
			t.Run(fmt.Sprintf("%s-%d", act, i), func(t *testing.T) {
				a, tt, ended := keptPickApp(t, left)
				a.openTerminal("tokyo-web-01")
				pumpUntil(t, a, tt, "the picker", func() bool { return tt.HasText("/p2") })
				tab := a.terms.tabs[0]
				btn, ok1 := tt.Find(act) // the first row's: its x is every row's
				row, ok2 := tt.Find(left[i].Path)
				if !ok1 || !ok2 {
					t.Fatalf("button %v, row %v", ok1, ok2)
				}
				tt.ClickAt(btn.X+btn.W/2, row.Y+row.H/2)
				settle(tt)
				if act == "接回" {
					if tab.pick != nil || tab.keepName() != left[i].Name {
						t.Fatalf("took %q, picker %v", tab.keepName(), tab.pick)
					}
					return
				}
				pumpUntil(t, a, tt, "the row gone", func() bool { return !tt.HasText(left[i].Path) })
				if len(*ended) != 1 || (*ended)[0] != left[i].Name {
					t.Fatalf("ended %v", *ended)
				}
				for j, s := range left {
					if j != i && !tt.HasText(s.Path) {
						t.Errorf("row %d went too", j)
					}
				}
			})
		}
	}
}
