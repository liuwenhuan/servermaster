package gui

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// iconsExtra are glyphs the design does not define but the settings and assistant need.
var (
	iUp   = icon(`<path d="m4 10 4-4 4 4"/>`, ``)
	iStop = icon(`<rect x="4" y="4" width="8" height="8" rx="1.5"/>`, ``)
)

// sheetFrame is the shared chrome of right-hand sheets: header with back (narrow) or close (docked), then the body.
func (a *App) sheetFrame(c *ui.Context, tk *Tokens, key string, width float32, docked bool, onClose func(), title func(), actions func(), body func()) {
	sheet := a.surface(ui.Column(c.Key(key)).Width(width).Shrink(0), tk)
	if docked {
		sheet.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line).Transition(dockIn(true))
	} else {
		sheet.Grow(1).Transition(dockIn(false))
	}
	sheet.Children(func() {
		ui.Row(c).Height(48).Padding(0, 8, 0, 6).Gap(6).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
			if !docked {
				if a.iconButton(c, tk, iLeft, "", tr("返回"), false, 0).Clicked() {
					onClose()
				}
			} else {
				ui.Box(c).Width(8)
			}
			title()
			ui.Spacer(c)
			// The buttons stand on the title bar's grid (its button size and gaps), so 关闭 is under the window's close
			// and the one before it under maximize.
			ui.Row(c).Gap(titleBarGap).Shrink(0).AlignItems(ui.Center).Children(func() {
				if actions != nil {
					actions()
				}
				if docked {
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						onClose()
					}
				}
			})
		})
		body()
	})
}

// block is the design's bordered group of rows with a heading.
func (a *App) block(c *ui.Context, tk *Tokens, title string, action func(), body func()) {
	a.surface(ui.Column(c.Key("blk-"+title)).Radius(12).Border(1, tk.Line), tk).Clip().Children(func() {
		ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(tk.Sunken.Alpha(0.4)).Children(func() {
			ui.Text(c, title).FontWeight(650).FontSize(12.5).Grow(1).SingleLine()
			if action != nil {
				action()
			}
		})
		body()
	})
}

// rowi is one setting row: title and hint on the left, control on the right.
func rowi(c *ui.Context, tk *Tokens, key, title, hint string, end func()) {
	rowCustom(c, tk, key, func() {
		if title != "" {
			ui.Text(c, title).FontSize(13)
		}
		if hint != "" {
			ui.Text(c, hint).FontSize(11.5).TextColor(tk.Muted)
		}
	}, end)
}

// rowCustom is rowi with a free-form left side.
func rowCustom(c *ui.Context, tk *Tokens, key string, left, end func()) {
	// The label wants 150 and the control its own width; when they do not fit in a row (a phone) the control goes under
	// the label instead of squeezing it to a letter a line.
	ui.Row(c.Key(key)).Padding(9, 12).Gap(9).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Column(c).Grow(1).Basis(150).MinWidth(0).Gap(1).Children(left)
		if end != nil {
			ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(end)
		}
	})
}

// pageTitle is a settings page heading with its description.
func pageTitle(c *ui.Context, tk *Tokens, title, desc string) {
	ui.Column(c.Key("pt-" + title)).Gap(3).Children(func() {
		ui.Text(c, title).FontSize(16).FontWeight(650)
		if desc != "" {
			ui.Text(c, desc).FontSize(12.5).TextColor(tk.Muted)
		}
	})
}

// sectionTitle heads a part of a settings page that was a page of its own (分组 on 外观, 代理 and 终端 on 网络,
// 主机监控代理 on 监控与告警): smaller than the page's title, with room above it. name is the label in the source;
// when the settings were opened by it (settingsMoved), the page scrolls to the part once.
func (a *App) sectionTitle(c *ui.Context, tk *Tokens, name, desc string) {
	el := ui.Column(c.Key("st-"+name)).Gap(3).Padding(12, 0, 0, 0).Children(func() {
		ui.Text(c, tr(name)).FontSize(14.5).FontWeight(650)
		if desc != "" {
			ui.Text(c, desc).FontSize(12.5).TextColor(tk.Muted)
		}
	})
	if s := a.settings; s != nil && s.reveal == name {
		s.reveal = ""
		el.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
	}
}

// phoneTouchMin is the least size, in DIP, of a tap target on a phone.
const phoneTouchMin = 38

// touchSize is a control's size d on this device: on a phone at least phoneTouchMin, anywhere else d unchanged.
func touchSize(d float32) float32 {
	if onPhone() && d < phoneTouchMin {
		return phoneTouchMin
	}
	return d
}

// smallButton is a quiet bordered button (design .btn.sm).
func smallButton(c *ui.Context, tk *Tokens, label string, svg *ui.SVG) ui.Element {
	b := ui.ButtonBase(c.Key("sb-"+label)).Height(touchSize(26)).Padding(0, 9).Radius(7).Row().AlignItems(ui.Center).Gap(5).Border(1, tk.Line).
		Cursor(ui.CursorPointer).Shrink(0)
	if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() {
		if svg != nil {
			ui.Icon(c, svg).FontSize(13).TextColor(tk.Muted)
		}
		ui.Text(c, label).FontSize(12.5)
	})
	return b
}

// dangerButton is smallButton in the bad color.
func dangerButton(c *ui.Context, tk *Tokens, label string, armed bool) ui.Element {
	b := ui.ButtonBase(c.Key("db-"+label)).Height(touchSize(26)).Padding(0, 9).Radius(7).Row().AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	if armed || b.Hovered() {
		b.Background(tk.BadWeak)
	}
	b.Children(func() { ui.Text(c, label).FontSize(12.5).TextColor(tk.Bad) })
	return b
}

// primaryChip is a small accent button.
func accentButton(c *ui.Context, tk *Tokens, label string, svg *ui.SVG) ui.Element {
	b := ui.ButtonBase(c.Key("ab-"+label)).Height(touchSize(26)).Padding(0, 10).Radius(7).Row().AlignItems(ui.Center).Gap(5).
		Background(tk.Accent).TextColor(tk.AccentFg).Cursor(ui.CursorPointer).Shrink(0)
	b.Children(func() {
		if svg != nil {
			ui.Icon(c, svg).FontSize(13)
		}
		ui.Text(c, label).FontSize(12.5).FontWeight(600)
	})
	return b
}

// chip is a toggle chip (design .tchip).
func chip(c *ui.Context, tk *Tokens, key, label string, on bool) ui.Element {
	b := ui.ButtonBase(c.Key("chip-"+key)).Height(touchSize(26)).Padding(0, 10).Radius(999).Row().AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
	bg, fg := ui.Transparent, tk.Muted
	if on {
		bg, fg = tk.AccentWeak, tk.Accent
		b.Border(1, tk.Accent.Alpha(0.4))
	} else {
		b.Border(1, tk.Line)
		if b.Hovered() {
			bg = tk.Sunken
		}
	}
	b.Background(bg)
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(fg).FontWeight(map[bool]int{true: 600, false: 400}[on])
	})
	return b
}

// pillTabs is a horizontally scrolling row of pill tabs; returns the clicked index or -1.
func pillTabs(c *ui.Context, tk *Tokens, labels []string, cur int) int {
	clicked := -1
	ui.ScrollHorizontal(c).Shrink(0).Padding(8, 14, 8, 14).Gap(4).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
		for i, l := range labels {
			on := i == cur
			b := ui.ButtonBase(c.Key("pt"+l)).Shrink(0).Height(touchSize(28)).Padding(0, 11).Radius(999).Row().AlignItems(ui.Center).Cursor(ui.CursorPointer)
			bg, fg := ui.Transparent, tk.Muted
			if on {
				bg, fg = tk.AccentWeak, tk.Accent
			} else if b.Hovered() {
				bg = tk.Sunken
			}
			b.Background(bg)
			b.Children(func() {
				t := ui.Text(c, l).TextColor(fg).FontSize(12.5)
				if on {
					t.FontWeight(600)
				}
			})
			if b.Clicked() {
				clicked = i
			}
		}
	})
	return clicked
}

// errorBox shows a red message, if any.
func errorBox(c *ui.Context, tk *Tokens, msg string) {
	if msg == "" {
		return
	}
	ui.Column(c).Padding(8, 10).Radius(8).Background(tk.BadWeak).Children(func() {
		ui.Text(c, msg).FontSize(12.5).TextColor(tk.Bad).Selectable()
	})
}

// fieldRow is a labelled input.
func fieldRow(c *ui.Context, tk *Tokens, label, hint string, build func()) {
	ui.Column(c.Key("f-" + label)).Gap(5).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(tk.Muted)
		build()
		if hint != "" {
			ui.Text(c, hint).FontSize(11.5).TextColor(tk.Faint)
		}
	})
}

// estTextWidth estimates how wide s is on one line at body size, in DIPs (CJK glyphs are about twice a Latin one).
func estTextWidth(s string) float32 {
	var w float32
	for _, r := range s {
		if r > 0x2e80 {
			w += 13
		} else {
			w += 7
		}
	}
	return w
}

// phoneNarrow is the window width under which the pages are laid out as on a phone.
const phoneNarrow = 640

// narrowWin reports whether the window is as narrow as a phone's.
func (a *App) narrowWin() bool {
	w := a.sizes().winW
	return w > 0 && w < phoneNarrow
}

// segmentedFit is ui.Segmented that falls back to a wrapping row of chips when the window is narrow and the segments
// (which cannot wrap, and cut their labels or run past the edge) would not fit in avail DIPs. fill makes the segments
// share the width when they do fit. key tells the chips from those of other choices on the page.
func (a *App) segmentedFit(c *ui.Context, tk *Tokens, key string, idx *int, avail float32, fill bool, labels ...string) {
	need := float32(4)
	for _, l := range labels {
		need += estTextWidth(l) + 22
	}
	if !a.narrowWin() || need <= avail {
		seg := ui.Segmented(c.Key(key), idx, labels...)
		if fill {
			seg.FillEqually()
		}
		return
	}
	ui.Row(c.Key(key)).Gap(6).Wrap().Children(func() {
		for i, l := range labels {
			if chip(c, tk, key+strconv.Itoa(i), l, *idx == i).Clicked() {
				*idx = i
			}
		}
	})
}

// plainNumber is a number typed into a plain input, without the step buttons NumberInput has: what is typed applies
// as soon as it reads as a number, and the field shows the stored value whenever it is not being edited. width is in
// DIPs; maxLen limits the characters typed (0 for no limit).
func plainNumber(c *ui.Context, value *float64, width float32, maxLen int) ui.Element {
	box := ui.Row(c).Shrink(0)
	text := ui.Local(box, "text", func() string { return "" })
	var in ui.Element
	box.Children(func() {
		in = ui.TextInput(c, text).Width(width).FontFeatures("tnum")
		if maxLen > 0 {
			in.MaxLength(maxLen)
		}
		if in.Changed() {
			s := strings.TrimSpace(*text)
			if s == "" {
				*value = 0
			} else if v, err := strconv.ParseFloat(s, 64); err == nil {
				*value = v
			}
		}
		if !in.Focused() {
			*text = strconv.FormatFloat(*value, 'f', -1, 64)
			if *value == 0 {
				*text = ""
			}
		}
	})
	return box
}
