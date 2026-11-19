package gui

import (
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	terminal "github.com/vpsmaster/app-mygo/internal/termui"
)

// phoneRig is the app on a 390-wide phone with one open terminal tab whose terminal is a fake (keys go to sent).
func phoneRig(t *testing.T) (a *App, tt *ui.Tester, sent *[]string, clip *string) {
	t.Helper()
	oldPhone, oldView, oldSend := onPhone, termView, termSend
	oldPaste, oldSel, oldW, oldR, oldWin := termPaste, termSelection, clipWrite, clipRead, newWindow
	t.Cleanup(func() {
		onPhone, termView, termSend, termPaste, termSelection, clipWrite, clipRead, newWindow = oldPhone, oldView, oldSend, oldPaste, oldSel, oldW, oldR, oldWin
		phoneTermSize = 0
	})
	onPhone = func() bool { return true }
	newWindow = func(mygo.WindowOptions) *mygo.Window { t.Error("a window was opened on a phone"); return nil }
	termView = func(c *ui.Context, _ *terminal.Terminal) ui.Element { return ui.Box(c) }
	sent, clip = new([]string), new(string)
	termSend = func(_ *terminal.Terminal, l *terminal.Latch, name string) {
		*sent = append(*sent, string(l.Key(name)))
	}
	termPaste = func(_ *terminal.Terminal, s string) { *sent = append(*sent, "paste:"+s) }
	termSelection = func(*terminal.Terminal) string { return "picked" }
	clipWrite = func(s string) { *clip = s }
	clipRead = func() string { return "from clipboard" }

	a, _, _ = aiApp(t)
	tw := &TermWindow{app: a, nextID: 1, docked: true}
	tw.tabs = []*termTab{{id: 1, serverID: "tokyo-web-01", title: "tokyo-web-01", term: &terminal.Terminal{}}}
	a.terms = tw
	tt = ui.NewTesterWith(a.View, 390, 780, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	settle(tt)
	return a, tt, sent, clip
}

func TestPhoneTerminalCoversWindowAndComesBack(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	if r, ok := tt.Find("拖动调整终端宽度"); ok {
		t.Fatalf("a phone must not dock the terminals beside the overview (divider at %v)", r)
	}
	if _, ok := tt.Find("Esc"); !ok {
		t.Fatalf("the key row is missing; texts: %q", tt.Texts())
	}
	if w := a.mainMinWidth(); w != MinWindowWidth {
		t.Fatalf("mainMinWidth %d on a phone", w)
	}
	// back: the overlay goes, the session stays
	if err := tt.Click("返回"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !a.terms.hidden || len(a.terms.tabs) != 1 {
		t.Fatalf("hidden=%v tabs=%d", a.terms.hidden, len(a.terms.tabs))
	}
	if _, ok := tt.Find("Esc"); ok {
		t.Fatal("the terminal still covers the window after going back")
	}
	// the status bar's 终端 list brings it back
	a.showTerminals()
	settle(tt)
	if a.terms.hidden {
		t.Fatal("still hidden after showTerminals")
	}
	if _, ok := tt.Find("Esc"); !ok {
		t.Fatalf("not back; texts: %q", tt.Texts())
	}
}

func TestPhoneKeyRow(t *testing.T) {
	a, tt, sent, clip := phoneRig(t)
	// the row scrolls sideways: bring the key into view with a finger swipe along it, as a user does
	click := func(s string) {
		t.Helper()
		esc, _ := tt.Find("Esc")
		tt.Scroll(200, esc.Y+10, -5000, 0) // back to the start
		settle(tt)
		var err error
		for i := 0; i < 40; i++ {
			if err = tt.Click(s); err == nil {
				break
			}
			tt.Scroll(200, esc.Y+10, 120, 0)
			settle(tt)
		}
		if err != nil {
			r, _ := tt.Find(s)
			t.Fatalf("click %q: %v (at %v; row at %v)", s, err, r, esc)
		}
		settle(tt)
	}
	click("Esc")
	click("↑")
	click("Tab")
	click("|")
	// sticky Ctrl: the next key is Ctrl+it, and only that one
	click("粘滞键 Ctrl")
	if !a.terms.tabs[0].latchOf().State().Ctrl {
		t.Fatal("Ctrl was not latched")
	}
	click("/")
	click("/")
	want := []string{"\x1b", "\x1b[A", "\t", "|", "/", "/"}
	// "/" under Ctrl is not a control character: it goes as itself, and the latch is released by the first
	if len(*sent) != len(want) {
		t.Fatalf("sent %q", *sent)
	}
	for i := range want {
		if (*sent)[i] != want[i] {
			t.Fatalf("sent[%d] = %q, want %q (all %q)", i, (*sent)[i], want[i], *sent)
		}
	}
	if a.terms.tabs[0].latchOf().State().Ctrl {
		t.Fatal("Ctrl stayed latched")
	}
	click("粘贴剪贴板")
	if got := (*sent)[len(*sent)-1]; got != "paste:from clipboard" {
		t.Fatalf("paste sent %q", got)
	}
	click("复制选中的文字")
	if *clip != "picked" {
		t.Fatalf("clipboard %q", *clip)
	}
	// the font size
	a.terms.phoneFont(1) // the A+ key at the row's far end calls this
	if phoneTermSize != phoneTermDefault+1 {
		t.Fatalf("size %v", phoneTermSize)
	}
	for i := 0; i < 30; i++ {
		a.terms.phoneFont(-1)
	}
	if phoneTermSize != phoneTermMin {
		t.Fatalf("size not clamped: %v", phoneTermSize)
	}
	if f := termFont(); f.Size != phoneTermMin {
		t.Fatalf("termFont size %v", f.Size)
	}
}

func TestPhoneOpenTerminalDoesNotOpenWindow(t *testing.T) {
	a, tt, _, _ := phoneRig(t)
	a.terms = nil
	a.openTerminal("tokyo-web-01")
	settle(tt)
	if a.terms == nil || !a.terms.docked || len(a.terms.tabs) != 1 {
		t.Fatalf("terms %+v", a.terms)
	}
	if a.terms.win != nil {
		t.Fatal("a window was made")
	}
}
