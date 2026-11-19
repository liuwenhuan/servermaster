package gui

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// Shell output (a command's stdout/stderr, an error log) is laid out in columns: wrapping it at the width of a small
// window breaks tables, progress lines and long paths. outputView therefore shows it unwrapped in a box that scrolls both
// ways, with three tools above it: wrap long lines (a switch that is kept), copy, and a large window of its own.

// bigOutput is the large viewer of one output.
type bigOutput struct{ title, text string }

// cleanOutput makes raw terminal output readable: a carriage return inside a line (a progress bar redrawing itself)
// keeps only what was drawn last, and ANSI color codes go.
func cleanOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.ContainsAny(s, "\r\x1b") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if j := strings.LastIndex(strings.TrimRight(l, "\r"), "\r"); j >= 0 {
			l = l[j+1:]
		}
		lines[i] = stripANSI(strings.TrimRight(l, "\r"))
	}
	return strings.Join(lines, "\n")
}

func stripANSI(s string) string {
	if !strings.Contains(s, "\x1b[") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// outputView shows text as described above; maxH limits the height of the box (0: as tall as it is).
func (a *App) outputView(c *ui.Context, tk *Tokens, key, title, text string, maxH float32) {
	text = cleanOutput(text)
	ui.Column(c.Key("out-" + key)).Gap(4).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Justify(ui.End).Children(func() {
			ui.Switch(c, &a.outWrap).Label(tr("自动换行"))
			ui.Text(c, tr("自动换行")).FontSize(11.5).TextColor(tk.Faint)
			ui.Spacer(c)
			if a.iconButton(c, tk, iCopy, "", tr("复制全部输出"), false, 0).Clicked() {
				c.WriteClipboard(text)
				c.Toast(tr("已复制"))
			}
			if a.iconButton(c, tk, iMax, "", tr("放大查看"), false, 0).Clicked() {
				a.outBig = &bigOutput{title: title, text: text}
			}
		})
		a.outputBox(c, tk, text, maxH)
	})
}

func (a *App) outputBox(c *ui.Context, tk *Tokens, text string, maxH float32) {
	if a.outWrap {
		sc := ui.Scroll(c).Radius(8).Background(tk.Sunken)
		if maxH > 0 {
			sc.MaxHeight(maxH)
		}
		sc.Children(func() {
			ui.Text(c, text).Font(fontMono).FontSize(11.5).Padding(8, 10).Selectable().LineHeight(1.45).TextColor(tk.Fg)
		})
		return
	}
	sc := ui.ScrollBoth(c).Radius(8).Background(tk.Sunken)
	if maxH > 0 {
		sc.MaxHeight(maxH)
	}
	sc.Children(func() {
		ui.Text(c, text).Font(fontMono).FontSize(11.5).Padding(8, 10).Selectable().LineHeight(1.45).TextColor(tk.Fg).NoWrap()
	})
}

// outputWindow is the large viewer: nearly the whole window.
func (a *App) outputWindow(c *ui.Context, tk *Tokens, w, h float32) {
	d := a.outBig
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 12)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.outBig = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("outbig")).Width(w-24).Height(h-24).Radius(14), tk).Border(1, tk.Line).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Padding(12, 12, 8, 16).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, d.title).FontWeight(650).FontSize(14).Grow(1).SingleLine().MinWidth(0)
					ui.Text(c, tr("自动换行")).FontSize(11.5).TextColor(tk.Faint)
					ui.Switch(c, &a.outWrap).Label(tr("自动换行"))
					if a.iconButton(c, tk, iCopy, "", tr("复制全部输出"), false, 0).Clicked() {
						c.WriteClipboard(d.text)
						c.Toast(tr("已复制"))
					}
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.outBig = nil
					}
				})
				ui.Column(c).Grow(1).Basis(0).Padding(0, 12, 12, 12).Children(func() {
					a.outputBigBody(c, tk, d.text)
				})
			})
		})
	})
}

func (a *App) outputBigBody(c *ui.Context, tk *Tokens, text string) {
	if a.outWrap {
		ui.Scroll(c).Grow(1).Basis(0).Radius(8).Background(tk.Sunken).Children(func() {
			ui.Text(c, text).Font(fontMono).FontSize(12).Padding(10).Selectable().LineHeight(1.45).TextColor(tk.Fg)
		})
		return
	}
	ui.ScrollBoth(c).Grow(1).Basis(0).Radius(8).Background(tk.Sunken).Children(func() {
		ui.Text(c, text).Font(fontMono).FontSize(12).Padding(10).Selectable().LineHeight(1.45).TextColor(tk.Fg).NoWrap()
	})
}
