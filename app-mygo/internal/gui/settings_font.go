package gui

import (
	"github.com/egoist/mygo/ui"
)

// fontBlock is the 字体 card of the appearance page: size (steps, with a preview), the interface font and the
// monospaced font. Controls sit under their titles, not beside them, so the card fits at the narrowest window
// and at the largest size.
func (a *App) fontBlock(c *ui.Context, tk *Tokens) {
	a.block(c, tk, tr("字体"), func() {
		if smallButton(c, tk, tr("恢复默认"), nil).Clicked() {
			a.resetFonts()
		}
	}, func() {
		cur := a.textScale
		if cur <= 0 {
			cur = 1
		}
		fontRow(c, tk, "fsize", tr("字体大小"), tr("整个界面按比例放大或缩小，最大 130%"), func() {
			idx := nearestTextScaleLevel(cur)
			ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
				for i, l := range textScaleLevels {
					if chip(c, tk, "fs"+l.label, tr(l.label), i == idx).Clicked() {
						a.setTextScale(l.v)
					}
				}
				ui.Text(c, textScalePercent(cur)).TextColor(tk.Muted).FontSize(12.5)
			})
		})
		fontRow(c, tk, "fprev", tr("预览"), "", func() {
			ui.Column(c).Padding(10, 12).Gap(3).Radius(8).Background(tk.Sunken).Children(func() {
				ui.Text(c, tr("服务器运行正常")+" · Server is healthy 0123456789").FontSize(13).MaxLines(2)
				ui.Text(c, "root@host:~# uptime 12:30").Font(fontMono).FontSize(12).TextColor(tk.Muted).MaxLines(2)
			})
		})
		fontRow(c, tk, "fui", tr("界面字体"), tr("中文等文字缺字时自动换用默认字体"), func() {
			a.fontPicker(c, tk, false)
		})
		fontRow(c, tk, "fmono", tr("等宽字体"), tr("终端、命令和代码处使用，只列等宽字体"), func() {
			a.fontPicker(c, tk, true)
		})
	})
}

// fontRow is a setting row with its control under the title.
func fontRow(c *ui.Context, tk *Tokens, key, title, hint string, body func()) {
	ui.Column(c.Key(key)).Padding(9, 12).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		ui.Column(c).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(13)
			if hint != "" {
				ui.Text(c, hint).FontSize(11.5).TextColor(tk.Muted)
			}
		})
		body()
	})
}

// fontPicker is the combo box of families, "系统默认" first.
func (a *App) fontPicker(c *ui.Context, tk *Tokens, mono bool) {
	def := tr("系统默认")
	if mono {
		def = tr("默认等宽字体")
	}
	cur := curFontUI
	if mono {
		cur = curMono
	}
	opts := append([]string{def}, fontChoices(mono)...)
	sel := def
	if cur != "" {
		sel = cur
	}
	i := 0
	if mono {
		i = 1
	}
	// Refill the box when what it shows changed elsewhere: the language (the default's label), "restore defaults",
	// or a change made by the assistant. Text being typed is left alone: it changes neither.
	pick, sync := &a.settings.fontSel[i], &a.settings.fontSync[i]
	if *pick == "" || *sync != [2]string{def, cur} {
		*pick = sel
		*sync = [2]string{def, cur}
	}
	cb := ui.Combobox(c, pick, opts).MaxWidth(320).MinWidth(0)
	if cb.Changed() {
		v := *pick
		if v == def {
			v = ""
		}
		if v == "" || fontFamilyExists(v, mono) { // typed text that is no family changes nothing
			a.setFontFamily(mono, v)
		}
	}
}
