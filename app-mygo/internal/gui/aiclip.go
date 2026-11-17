package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// The conversation is one selectable region: a drag can cross lines, paragraphs, code blocks and messages, and Ctrl+C
// (or Copy in its context menu) copies it as readable plain text. The framework keeps the selection (a Selectable
// container shares one selection among the paragraphs inside it); this file says how the selected parts are joined,
// mirrors the selection into the X11/Wayland primary selection, and brings pastes into the composer.

// selMeta says how a paragraph of the conversation joins the one before it in copied text.
type selMeta struct {
	sep  string // put before this paragraph ("" is a line break)
	glue string // put between this paragraph and the next instead of the next's sep (a list marker and its item)
}

// selRec collects the paragraphs' joins while the conversation is built; nil outside that build (main thread only).
var selRec map[uint64]selMeta

// selNote records how el joins the text before it, when the conversation is being built.
func selNote(el ui.Element, sep, glue string) ui.Element {
	if selRec != nil {
		selRec[el.ID()] = selMeta{sep: sep, glue: glue}
	}
	return el
}

// aiClip is a panel's clipboard state.
type aiClip struct {
	meta      map[uint64]selMeta // the joins of the last frame built
	selText   string             // the conversation's selection as of the last frame, joined
	inputSel  bool               // the composer had a selection as of the last frame
	focusText bool               // the focus was in a text input as of the last frame
	copied    int                // so many characters were copied; the next frame says so
	toast     *ui.Toast          // shown by the next frame
	insert    string             // text to put in the composer next frame
	insertAt  int                // where: insReplace, insCaret or insEnd
	focus     bool               // give the composer the focus next frame
	unpaste   string             // text pasted in the composer that the next frame takes out again
	stream    primaryMirror      // the conversation's selection
	composer  primaryMirror      // the composer's selection
}

const (
	insReplace = iota // replaces the composer's selection, as a paste does
	insCaret          // goes in at the caret and keeps the selection, as the middle button's paste
	insEnd            // goes at the end, as a paste from the conversation or a quote
)

// A pasted text this long becomes a "粘贴的文字.txt" attachment instead of filling the composer (design Q16).
const (
	pasteLongRunes = 8000
	pasteLongLines = 200
)

// appPrimary is what was last selected in the app: the middle button's paste where the system's primary selection
// cannot be read.
var appPrimary string

// primaryMirror follows one selection into the primary selection: a selection is written once it has stayed the same
// for a frame (not on every step of a drag), and once only, so two sources do not take turns.
type primaryMirror struct {
	pending, written string
}

func (m *primaryMirror) see(s string) {
	if s == "" { // cleared: the same text selected again is written again
		m.pending, m.written = "", ""
		return
	}
	if s != m.pending {
		m.pending = s
		return
	}
	if s != m.written {
		m.written, appPrimary = s, s
		primary.WritePrimary(s)
	}
}

// joinSelected turns the selected parts of the conversation into plain text: lines and paragraphs as shown, list
// items with their markers, table cells separated by tabs, a blank line between blocks and messages.
func joinSelected(parts []ui.SelectedText, meta map[uint64]selMeta) string {
	var b strings.Builder
	prev := selMeta{}
	for i, p := range parts {
		r := []rune(p.Text)
		from, to := max(0, min(p.Start, len(r))), max(0, min(p.End, len(r)))
		if from > to {
			from, to = to, from
		}
		m := meta[p.ID]
		if i > 0 {
			switch {
			case prev.glue != "":
				b.WriteString(prev.glue)
			case m.sep != "":
				b.WriteString(m.sep)
			default:
				b.WriteByte('\n')
			}
		}
		b.WriteString(string(r[from:to]))
		prev = m
	}
	return b.String()
}

// primarySel is the primary selection of X11 and Wayland: what was last selected anywhere, pasted with the middle
// button. Elsewhere there is none (ok false, writes dropped).
type primarySel interface {
	ReadPrimary() (string, bool)
	WritePrimary(s string)
}

// primary is the system's; tests replace it.
var primary primarySel = systemPrimary{}

// middlePastes reports whether the middle button pastes the primary selection here.
func middlePastes() bool { return runtime.GOOS == "linux" }

// streamSelectable makes the conversation column one selection, copied with joinSelected, with Copy, Select All and
// Quote in its context menu.
func (p *aiPanel) streamSelectable(tk *Tokens, col ui.Element) ui.Element {
	hl := tk.Accent.Alpha(0.28)
	if tk.Dark {
		hl = tk.Accent.Alpha(0.35)
	}
	return col.Selectable().SelectionColor(hl).CopyData(func(parts []ui.SelectedText) transfer.Data {
		s := joinSelected(parts, p.clip.meta)
		p.clip.copied = utf8.RuneCountInString(s)
		return transfer.TextData(s)
	}).ContextMenu(func(m *ui.Menu) {
		m.EditItems()
		m.Separator()
		if m.Item(tr("引用到输入框")).Disabled(p.clip.selText == "").Chosen() {
			p.quote(p.clip.selText)
		}
	})
}

// quote puts s at the end of the composer as a Markdown quote.
func (p *aiPanel) quote(s string) {
	var b strings.Builder
	if p.input != "" && !strings.HasSuffix(p.input, "\n") {
		b.WriteByte('\n')
	}
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		b.WriteString("> " + l + "\n")
	}
	p.clip.insert, p.clip.insertAt, p.clip.focus = b.String(), insEnd, true
}

// buildStream runs body with the paragraphs' joins recorded, then keeps them for copying.
func (p *aiPanel) buildStream(body func()) {
	old := selRec
	selRec = map[uint64]selMeta{}
	defer func() { p.clip.meta, selRec = selRec, old }()
	body()
}

// afterStream runs once the conversation is built: it shows what the clipboard code has to say, and keeps the
// selection for Ctrl+C in the composer, the quote and the primary selection.
func (p *aiPanel) afterStream(c *ui.Context, col ui.Element) {
	if n := p.clip.copied; n > 0 {
		p.clip.copied = 0
		c.AddToast(ui.Toast{ID: "ai-copied", Title: fmt.Sprintf(tr("已复制 %d 字"), n), Timeout: 1600 * time.Millisecond})
	}
	if t := p.clip.toast; t != nil {
		p.clip.toast = nil
		c.AddToast(*t)
	}
	p.clip.selText = joinSelected(col.SelectedTexts(), p.clip.meta)
	if middlePastes() {
		p.clip.stream.see(p.clip.selText)
	}
}

// composerInput is what the composer's wrapper sees: the middle button pastes the primary selection where the caret
// is (the framework has no way to find the character under the pointer).
func (p *aiPanel) composerInput(ev ui.InputEvent) {
	if ev.Kind != ui.InputPointerDown || ev.Button != 2 || !middlePastes() {
		return
	}
	s, ok := primary.ReadPrimary()
	if !ok {
		s = appPrimary
	}
	if s != "" {
		p.clip.insert, p.clip.insertAt, p.clip.focus = s, insCaret, true
	}
}

// composerKey sees keys in the composer: Ctrl+C with nothing selected there copies the conversation's selection.
func (p *aiPanel) composerKey(svc ui.Services, k ui.TextKey) bool {
	if k.Key == ui.KeyC && k.Mods == ui.Cmd && !p.clip.inputSel && p.clip.selText != "" {
		svc.WriteClipboard(p.clip.selText)
		p.clip.copied = utf8.RuneCountInString(p.clip.selText)
		return true
	}
	return false
}

// composerPaste sees a paste into the composer before it is inserted: files and pictures become attachments (aiPaste),
// a long text becomes a text attachment, and text that came with a picture offers to paste the picture instead.
func (a *App) composerPaste(p *aiPanel, svc ui.Services, text string) bool {
	if a.aiPaste(p, svc) {
		return true
	}
	return a.pasteTextAside(p, svc, text)
}

// pasteTextAside handles the text of a paste that is not plain: too long for the composer (it is attached as a file;
// true), or with a picture beside it (the text goes in; a toast offers the picture instead; false).
func (a *App) pasteTextAside(p *aiPanel, svc ui.Services, text string) bool {
	if text == "" || p.fx == nil || a.fileAPI() == nil {
		return false
	}
	if utf8.RuneCountInString(text) > pasteLongRunes || strings.Count(text, "\n")+1 > pasteLongLines {
		path, err := savePastedText(text)
		if err != nil {
			p.fx.errs = append(p.fx.errs, tr("粘贴的文字没能保存：")+err.Error())
			return true
		}
		p.fx.tmp = append(p.fx.tmp, path)
		p.fgAdd([]string{path})
		p.clip.toast = &ui.Toast{ID: "ai-paste", Title: tr("内容很长，已作为附件")}
		return true
	}
	img := svc.ReadClipboardData(transfer.PNG)
	if len(img.Items()) == 0 {
		return false
	}
	b, err := img.Read(transfer.PNG)
	if err != nil || len(b) == 0 {
		return false
	}
	p.clip.toast = &ui.Toast{ID: "ai-paste", Title: tr("已粘贴文字"), Action: tr("改为粘贴图片"), OnAction: func() {
		path, err := a.savePastedImage(b)
		if err != nil {
			p.fx.errs = append(p.fx.errs, tr("粘贴的图片没能保存：")+err.Error())
			return
		}
		p.clip.unpaste, p.clip.focus = text, true
		p.fx.tmp = append(p.fx.tmp, path)
		p.fgAdd([]string{path})
	}}
	return false
}

// savePastedText writes a long pasted text where pasted pictures go, as 粘贴的文字.txt in a folder of its own.
func savePastedText(text string) (string, error) {
	dir, err := pasteDir()
	if err != nil {
		return "", err
	}
	sweepPaste(dir, 24*time.Hour)
	sub, err := os.MkdirTemp(dir, "text-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(sub, tr("粘贴的文字")+".txt")
	return path, os.WriteFile(path, []byte(text), 0o600)
}

// streamInput sees keys while the focus is in the conversation (on its text, a card's button): Ctrl+V pastes at the
// end of the composer, as if it had the focus. A text input of a card keeps its own paste.
func (a *App) streamInput(p *aiPanel, svc ui.Services, ev ui.InputEvent) {
	paste := ev.Kind == ui.InputKeyDown && ev.Key == ui.KeyV && ev.Mods == ui.Cmd
	paste = paste || ev.Kind == ui.InputCommand && ev.Text == "paste"
	if !paste || p.clip.focusText || p.clip.focus {
		return // not a paste, one a card's text input takes, or the key and the menu's command of the same paste
	}
	p.clip.focus = true
	if a.aiPaste(p, svc) {
		return
	}
	b, err := svc.ReadClipboardData(transfer.Text).Read(transfer.Text)
	if err != nil || len(b) == 0 || a.pasteTextAside(p, svc, string(b)) {
		return
	}
	p.clip.insert, p.clip.insertAt = string(b), insEnd
}

// composerClip applies what the clipboard code asked of the composer, and mirrors its own selection into the
// primary selection.
func (p *aiPanel) composerClip(c *ui.Context, ta ui.Element) {
	p.clip.focusText = c.FocusTakesText()
	if p.clip.focus {
		p.clip.focus = false
		ta.Focus()
	}
	n := utf8.RuneCountInString(p.input)
	if s := p.clip.unpaste; s != "" {
		p.clip.unpaste = ""
		if i := strings.LastIndex(p.input, s); i >= 0 {
			at := utf8.RuneCountInString(p.input[:i])
			ta.ReplaceText(at, at+utf8.RuneCountInString(s), "")
			n -= utf8.RuneCountInString(s)
		}
	}
	if s := p.clip.insert; s != "" {
		p.clip.insert = ""
		start, end := ta.TextSelection()
		switch p.clip.insertAt {
		case insCaret:
			start = end
		case insEnd:
			start, end = n, n
		}
		ta.ReplaceText(start, end, s)
		if p.clip.insertAt == insEnd {
			e := n + utf8.RuneCountInString(s)
			ta.SetTextSelection(e, e)
		}
	}
	start, end := ta.TextSelection()
	p.clip.inputSel = start != end
	if middlePastes() && ta.Focused() && start != end {
		r := []rune(p.input)
		start, end = max(0, min(start, len(r))), max(0, min(end, len(r)))
		if start > end {
			start, end = end, start
		}
		p.clip.composer.see(string(r[start:end]))
	}
}
