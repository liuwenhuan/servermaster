package gui

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// fakePrimary stands in for the X11/Wayland primary selection.
type fakePrimary struct {
	text    string
	reads   int
	written []string
}

func (f *fakePrimary) ReadPrimary() (string, bool) { f.reads++; return f.text, true }
func (f *fakePrimary) WritePrimary(s string)       { f.written = append(f.written, s) }

func usePrimary(t *testing.T) *fakePrimary {
	t.Helper()
	f := &fakePrimary{}
	old := primary
	primary = f
	t.Cleanup(func() { primary = old })
	return f
}

const clipReply = "## 检查结果\n\n负载正常，磁盘还剩 40%。\n\n- 项目一\n- 项目二\n\n```bash\nuptime\ndf -h\n```\n\n| 主机 | 状态 |\n|---|---|\n| web | 正常 |\n\n结尾段落"

// clipSetup opens the assistant and has one exchange: the user's line and a reply with every kind of block.
func clipSetup(t *testing.T) (*App, *ui.Tester) {
	t.Helper()
	a, _, _, tt := fgSetup(t, 1100, 760, say(clipReply))
	typeAndSend(t, tt, "看看状态")
	pumpUntil(t, a, tt, "reply", func() bool { return tt.HasText("结尾段落") && !a.ai.busy })
	settle(tt)
	return a, tt
}

func find(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("no %q in %q", s, tt.Texts())
	}
	return r
}

// dragSelect drags from the start of text from to the end of text to.
func dragSelect(t *testing.T, tt *ui.Tester, from, to string) {
	t.Helper()
	a, b := find(t, tt, from), find(t, tt, to)
	tt.Press(a.X+1, a.Y+a.H/2)
	tt.Frame()
	tt.Move((a.X+b.X)/2, (a.Y+b.Y)/2)
	tt.Frame()
	tt.Move(b.X+b.W-1, b.Y+b.H/2)
	tt.Frame()
	tt.Release(b.X+b.W-1, b.Y+b.H/2)
	tt.Frame()
}

func TestAIClipCopyAcrossMessagesAndBlocks(t *testing.T) {
	fp := usePrimary(t)
	a, tt := clipSetup(t)
	dragSelect(t, tt, "看看状态", "结尾段落")
	tt.SetClipboard("before")
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	want := "看看状态\n\n检查结果\n\n负载正常，磁盘还剩 40%。\n\n• 项目一\n• 项目二\n\nuptime\ndf -h\n\n主机\t状态\nweb\t正常\n\n结尾段落"
	got := tt.Clipboard()
	if got != want {
		t.Errorf("copied:\n%q\nwant:\n%q", got, want)
	}
	if toast := fmt.Sprintf("已复制 %d 字", utf8.RuneCountInString(want)); !tt.HasText(toast) {
		t.Errorf("no %q toast in %q", toast, tt.Texts())
	}
	shotPanel(t, tt, "aiclip-select-light")
	a.themeMode = ThemeDark
	a.themeAnimAt = time.Time{}
	settle(tt)
	shotPanel(t, tt, "aiclip-select-dark")
	if runtime.GOOS == "linux" {
		settle(tt)
		if len(fp.written) == 0 || fp.written[len(fp.written)-1] != want {
			t.Errorf("primary selection: %q", fp.written)
		}
	}
}

// shotPanel writes the assistant's side of the window, at twice its size, to VPSM_SHOTS.
func shotPanel(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("VPSM_SHOTS")
	if dir == "" {
		return
	}
	src := tt.Image()
	b := src.Bounds()
	x0 := b.Max.X * 62 / 100
	out := image.NewRGBA(image.Rect(0, 0, (b.Max.X-x0)*2, b.Max.Y*2))
	for y := 0; y < out.Bounds().Max.Y; y++ {
		for x := 0; x < out.Bounds().Max.X; x++ {
			out.Set(x, y, src.At(x0+x/2, y/2))
		}
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, out); err != nil {
		t.Fatal(err)
	}
}

func TestAIClipCopyWithinCodeKeepsLines(t *testing.T) {
	usePrimary(t)
	_, tt := clipSetup(t)
	r := find(t, tt, "uptime\ndf -h")
	tt.Press(r.X+1, r.Y+2)
	tt.Move(r.X+r.W-1, r.Y+r.H-2)
	tt.Frame()
	tt.Release(r.X+r.W-1, r.Y+r.H-2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	tt.Frame()
	if got := tt.Clipboard(); got != "uptime\ndf -h" {
		t.Errorf("copied %q", got)
	}
}

func TestAIClipCopyWithoutSelectionDoesNothing(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	tt.SetClipboard("unchanged")
	r := find(t, tt, "结尾段落")
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2) // a click places the caret, it selects nothing
	tt.Frame()
	msgs := len(a.ai.msgs)
	tt.Key(ui.Cmd, ui.KeyC)
	settle(tt)
	if got := tt.Clipboard(); got != "unchanged" {
		t.Errorf("Ctrl+C with nothing selected wrote %q", got)
	}
	if strings.Contains(strings.Join(tt.Texts(), "|"), "已复制") || a.ai.busy || len(a.ai.msgs) != msgs || a.ai.input != "" {
		t.Errorf("Ctrl+C with nothing selected had an effect: busy=%v msgs=%d input=%q", a.ai.busy, len(a.ai.msgs), a.ai.input)
	}
}

func TestAIClipPasteTextFromConversation(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	r := find(t, tt, "结尾段落")
	tt.ClickAt(r.X+2, r.Y+r.H/2) // the focus is on the conversation's text, not the composer
	tt.Frame()
	a.ai.input = "已有 "
	tt.Frame()
	tt.SetClipboard("粘贴的文字")
	tt.Key(ui.Cmd, ui.KeyV)
	settle(tt)
	if a.ai.input != "已有 粘贴的文字" {
		t.Fatalf("input %q", a.ai.input)
	}
	// The composer has the focus now, its caret at the end: what is typed goes after the paste.
	tt.Type("！")
	tt.Frame()
	if a.ai.input != "已有 粘贴的文字！" {
		t.Errorf("after typing: %q", a.ai.input)
	}
}

func TestAIClipPasteImageMakesChip(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b.Bytes()))))
	// In the composer.
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
	// And with the focus on the conversation.
	r := find(t, tt, "结尾段落")
	tt.ClickAt(r.X+2, r.Y+r.H/2)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "second chip", func() bool { return len(a.ai.fx.atts) == 2 })
	if a.ai.input != "" {
		t.Errorf("an image pasted text: %q", a.ai.input)
	}
	for _, f := range a.ai.fx.atts {
		if !strings.HasPrefix(f.Name, "pasted-") {
			t.Errorf("attachment %q", f.Name)
		}
	}
}

func TestAIClipMiddleButtonPastesPrimary(t *testing.T) {
	fp := usePrimary(t)
	a, tt := clipSetup(t)
	fp.text = "来自选区"
	tt.SetClipboard("剪贴板里的")
	a.ai.input = "前缀 "
	settle(tt)
	x, y := composerAt(t, tt)
	tt.PressButton(2, x, y)
	tt.ReleaseButton(2, x, y)
	settle(tt)
	if !middlePastes() {
		if fp.reads != 0 || a.ai.input != "前缀 " {
			t.Errorf("the middle button pasted off Linux: %q", a.ai.input)
		}
		return
	}
	if fp.reads != 1 {
		t.Errorf("primary read %d times", fp.reads)
	}
	if !strings.Contains(a.ai.input, "来自选区") || strings.Contains(a.ai.input, "剪贴板") {
		t.Errorf("input %q", a.ai.input)
	}
}

func TestAIClipCtrlCInComposerCopiesConversation(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	dragSelect(t, tt, "负载正常，磁盘还剩 40%。", "结尾段落")
	x, y := composerAt(t, tt)
	tt.ClickAt(x, y) // the composer, with nothing selected in it
	tt.Frame()
	tt.SetClipboard("before")
	tt.Key(ui.Cmd, ui.KeyC)
	settle(tt)
	if got := tt.Clipboard(); !strings.HasPrefix(got, "负载正常") || !strings.HasSuffix(got, "结尾段落") {
		t.Errorf("Ctrl+C in an empty composer copied %q", got)
	}
	// With text selected in the composer, Ctrl+C copies that.
	a.ai.input = "abc"
	settle(tt)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	settle(tt)
	if got := tt.Clipboard(); got != "abc" {
		t.Errorf("Ctrl+C with the composer's text selected copied %q", got)
	}
}

func TestAIClipQuoteFromContextMenu(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	a.ai.input = "看这里"
	tt.Frame()
	dragSelect(t, tt, "负载正常，磁盘还剩 40%。", "项目二")
	r := find(t, tt, "项目一")
	tt.RightClickAt(r.X+2, r.Y+r.H/2)
	tt.Frame()
	menu := strings.Join(tt.Menu(), "|")
	for _, item := range []string{"引用到输入框"} {
		if !strings.Contains(menu, item) {
			t.Fatalf("menu %q lacks %q", menu, item)
		}
	}
	if err := tt.ChooseMenuItem("引用到输入框"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if want := "看这里\n> 负载正常，磁盘还剩 40%。\n> \n> • 项目一\n> • 项目二\n"; a.ai.input != want {
		t.Errorf("quoted:\n%q\nwant\n%q", a.ai.input, want)
	}
}

func TestAIClipLongPasteBecomesAttachment(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	tt.SetClipboard(strings.Repeat("line\n", pasteLongLines+5))
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "text chip", func() bool { return len(a.ai.fx.atts) == 1 })
	if a.ai.input != "" || a.ai.fx.atts[0].Name != "粘贴的文字.txt" {
		t.Errorf("input %q, attachment %q", a.ai.input, a.ai.fx.atts[0].Name)
	}
	if !tt.HasText("内容很长，已作为附件") {
		t.Errorf("no toast in %q", tt.Texts())
	}
}

func TestAIClipTextWithImageOffersImage(t *testing.T) {
	usePrimary(t)
	a, tt := clipSetup(t)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("网页上的字")), transfer.Bytes(transfer.PNG, b.Bytes()))))
	tt.Key(ui.Cmd, ui.KeyV)
	settle(tt)
	if a.ai.input != "网页上的字" || len(a.ai.fx.atts) != 0 {
		t.Fatalf("text first: input %q, %d attachments", a.ai.input, len(a.ai.fx.atts))
	}
	if err := tt.Click("改为粘贴图片"); err != nil {
		t.Fatalf("%v; texts %q", err, tt.Texts())
	}
	pumpUntil(t, a, tt, "picture chip", func() bool { return len(a.ai.fx.atts) == 1 })
	settle(tt)
	if a.ai.input != "" {
		t.Errorf("the text stayed: %q", a.ai.input)
	}
}

func TestJoinSelected(t *testing.T) {
	meta := map[uint64]selMeta{1: {sep: "\n\n", glue: " "}, 2: {sep: "\n\n"}, 3: {sep: "\t"}}
	parts := []ui.SelectedText{{ID: 9, Text: "abc", Start: 1, End: 3}, {ID: 1, Text: "•", Start: 0, End: 1}, {ID: 2, Text: "项目", Start: 0, End: 2}, {ID: 3, Text: "x", Start: 0, End: 1}}
	if got := joinSelected(parts, meta); got != "bc\n\n• 项目\tx" {
		t.Errorf("%q", got)
	}
	if got := joinSelected([]ui.SelectedText{{ID: 2, Text: "项目", Start: 1, End: 2}}, meta); got != "目" {
		t.Errorf("a single part has no separator: %q", got)
	}
}

// composerAt is a point in the composer's text: above the paperclip, which is in the tool row at the box's bottom.
func composerAt(t *testing.T, tt *ui.Tester) (float32, float32) {
	t.Helper()
	clip := find(t, tt, "添加文件")
	return clip.X + 40, clip.Y - 16
}

// Without a model the attach button still works, so a pasted picture must too (on Windows 11 Ctrl+V of a screenshot
// did nothing while the paper clip attached the same file).
func TestAIClipPasteImageWithoutModel(t *testing.T) {
	usePrimary(t)
	a := fixture(t) // no provider: the assistant has no session
	a.files = newFGFake()
	a.openAssistant(assistant.Scope{Kind: assistant.ScopeAll})
	tt := ui.NewTester(a.View, 1100, 720)
	pumpUntil(t, a, tt, "setup error", func() bool { return a.ai.setupErr != "" })
	settle(tt)
	if a.ai.fx == nil {
		t.Skip("no attachment state without a model")
	}
	x, y := composerAt(t, tt)
	tt.ClickAt(x, y)
	tt.Frame()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, b.Bytes()))))
	tt.Key(ui.Cmd, ui.KeyV)
	pumpUntil(t, a, tt, "chip", func() bool { return len(a.ai.fx.atts) == 1 })
}
