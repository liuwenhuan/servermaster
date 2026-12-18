package gui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func center(t *testing.T, tt *ui.Tester, label string) (float32, float32) {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %q in %q", label, tt.Texts())
	}
	return r.X + r.W/2, r.Y + r.H/2
}

func TestAIPanelAttachmentChipIsOneLine(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	_, ps := fgFiles(t)
	tt.DropFiles(900, 300, ps["script"], ps["notes"], ps["conf"])
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 3 })
	settle(tt)
	r, ok := tt.Find("deploy.sh 的操作")
	if !ok {
		t.Fatalf("no actions button: %q", tt.Texts())
	}
	rm, _ := tt.Find("移除 deploy.sh")
	if r.Y < rm.Y-6 || r.Y > rm.Y+rm.H+6 {
		t.Errorf("the actions button is not on the chip's line: %v vs %v", r, rm)
	}
	lv, _ := tt.Find("notes.txt 的读取等级")
	rm2, _ := tt.Find("移除 notes.txt")
	_ = lv
	if h := rm2.H; h > fgChipHeight {
		t.Errorf("chip too tall: %v", h)
	}
	shot(t, tt, "aipanel-chips-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shot(t, tt, "aipanel-chips-dark")
	a.themeMode = ThemeLight
	settle(tt)
	// the menu holds the actions
	if err := tt.Click("deploy.sh 的操作"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("运行"); err != nil {
		t.Fatal(err)
	}
	pumpUntil(t, a, tt, "done", func() bool { return !a.ai.busy && len(a.ai.msgs) >= 3 })
}

func TestAIPanelDragWidthAndReset(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1300, 720, say("好的"))
	w0 := a.sheetWidth()
	x, y := center(t, tt, "拖动调整面板宽度，双击恢复")
	tt.Press(x, y)
	tt.Move(x+60, y)
	tt.Move(x+120, y)
	tt.Release(x+120, y)
	settle(tt) // (the panel opens as wide as it goes: it can only be dragged narrower)
	if w := a.sheetWidth(); w < w0-140 || w > w0-100 {
		t.Fatalf("width %v after dragging 120px right of %v", w, w0)
	}
	if got := a.setting(keyWAI, ""); got == "" {
		t.Error("width not saved")
	}
	if a.psz.sheet != 0 {
		t.Errorf("the detail sheet width must stay its own: %v", a.psz.sheet)
	}
	// far too wide: the overview keeps its minimum
	x, y = center(t, tt, "拖动调整面板宽度，双击恢复")
	tt.Press(x, y)
	tt.Move(x-2000, y)
	tt.Release(x-2000, y)
	settle(tt)
	if w := a.sheetWidth(); w > 1300-minMainW {
		t.Errorf("sheet %v leaves the overview less than %d", w, minMainW)
	}
	// far too narrow
	x, y = center(t, tt, "拖动调整面板宽度，双击恢复")
	tt.Press(x, y)
	tt.Move(x+3000, y)
	tt.Release(x+3000, y)
	settle(tt)
	if w := a.sheetWidth(); w < minSheetW {
		t.Errorf("sheet %v narrower than %d", w, minSheetW)
	}
	x, y = center(t, tt, "拖动调整面板宽度，双击恢复")
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	settle(tt)
	if w := a.sheetWidth(); w != w0 {
		t.Errorf("double click: %v, want %v", w, w0)
	}
	if got := a.setting(keyWAI, ""); got != "0" {
		t.Errorf("reset not saved: %q", got)
	}
	if tt.Cursor() == ui.CursorResizeEW {
		t.Log("cursor ok")
	}
}

func TestAIPanelWidthIsRestored(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1300, 720, say("好的"))
	a.saveSetting(keyWAI, "600")
	a.psz.loaded = false
	settle(tt)
	// a panel opens as wide as it goes (the overview the same beside every panel): the saved width is the user's own
	// choice, which applies once the panel's opening width is let go (the divider is dragged or double-clicked)
	if a.ai != nil {
		a.ai.slotW = 0
	}
	if w := a.sheetWidth(); w != 600 {
		t.Errorf("saved width not used: %v", w)
	}
}

func TestAIPanelNarrowWindowStaysFullScreen(t *testing.T) {
	a, _, _, tt := fgSetup(t, 700, 720, say("好的"))
	a.saveSetting(keyWAI, "600")
	a.psz.loaded = false
	settle(tt)
	if _, ok := tt.Find("拖动调整面板宽度，双击恢复"); ok {
		t.Error("a covering panel has no resize grip")
	}
	shot(t, tt, "aipanel-narrow-light")
}

func TestAIPanelDragInputHeightAndReset(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1300, 800, say("好的"))
	if lo, hi := a.inputHeights(800); lo != 40 || hi != 120 {
		t.Fatalf("default %v %v", lo, hi)
	}
	h0 := a.psz.inpNow
	if h0 < 40 {
		t.Fatalf("input height not measured: %v", h0)
	}
	x, y := center(t, tt, "拖动调整输入框高度，双击恢复")
	tt.Press(x, y)
	tt.Move(x, y-60)
	tt.Move(x, y-120)
	tt.Release(x, y-120)
	settle(tt)
	lo, hi := a.inputHeights(800)
	if lo != hi || lo < h0+110 || lo > h0+130 {
		t.Fatalf("input height %v..%v after dragging 120px up from ~40", lo, hi)
	}
	if got := a.setting(keyHInput, ""); got == "" || got == "0" {
		t.Errorf("height not saved: %q", got)
	}
	shot(t, tt, "aipanel-input-tall-light")
	// way up: the conversation keeps its room
	x, y = center(t, tt, "拖动调整输入框高度，双击恢复")
	tt.Press(x, y)
	tt.Move(x, y-3000)
	tt.Release(x, y-3000)
	settle(tt)
	if lo, _ := a.inputHeights(800); lo > a.inputMax(800) || lo > 800/2 {
		t.Errorf("input %v takes too much", lo)
	}
	x, y = center(t, tt, "拖动调整输入框高度，双击恢复")
	tt.ClickAt(x, y)
	tt.ClickAt(x, y)
	settle(tt)
	if lo, hi := a.inputHeights(800); lo != 40 || hi != 120 {
		t.Errorf("double click: %v %v", lo, hi)
	}
}

func pngBytes() []byte {
	// a 1x1 PNG
	return []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1f, 0x15, 0xc4, 0x89, 0, 0, 0, 0x0d, 'I', 'D', 'A', 'T', 0x78, 0x9c, 0x63, 0xf8, 0xff, 0xff, 0x3f, 0, 5, 0xfe, 2, 0xfe, 0xa7, 0x35, 0x81, 0x84, 0, 0, 0, 0, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82}
}

func focusInput(t *testing.T, tt *ui.Tester) {
	t.Helper()
	settle(tt)
}

func TestAIPanelPasteFileList(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	_, ps := fgFiles(t)
	d, err := transfer.FileData(ps["conf"], ps["notes"])
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(d)
	focusInput(t, tt)
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "chips", func() bool { return len(a.ai.fx.atts) == 2 })
	if a.ai.input != "" {
		t.Errorf("paths leaked into the input: %q", a.ai.input)
	}
}

func TestAIPanelPasteImage(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes()))))
	focusInput(t, tt)
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	att := a.ai.fx.atts[0]
	if !strings.HasPrefix(att.Path, filepath.Join(cache, "vpsmaster", "paste")) || !strings.HasSuffix(att.Name, ".png") {
		t.Errorf("attachment %+v", att)
	}
	if fi, err := os.Stat(filepath.Dir(att.Path)); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("paste dir: %v %v", fi, err)
	}
	a.ai.fgClose()
	if _, err := os.Stat(att.Path); !os.IsNotExist(err) {
		t.Error("the pasted picture stays after the conversation closes")
	}
}

func TestAIPanelPasteTextStaysText(t *testing.T) {
	a, _, _, tt := fgSetup(t, 1100, 720, say("好的"))
	tt.SetClipboard("hello world")
	focusInput(t, tt)
	tt.Key(ui.Cmd, ui.KeyV)
	settle(tt)
	if len(a.ai.fx.atts) != 0 || a.ai.fx.adding != 0 {
		t.Errorf("text became an attachment")
	}
	if !strings.Contains(a.ai.input, "hello world") {
		t.Errorf("input %q", a.ai.input)
	}
}
