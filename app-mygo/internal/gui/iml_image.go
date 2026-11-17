package gui

// The picture switch of an image chip (level L4): off by default, turned on one picture at a time after a second
// prompt, greyed out when the model takes no pictures. See spec/design/assistant-files.md, 3.3.

import (
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/llm"
)

// fgVision says whether the model of this conversation takes pictures, and which model that is. The setting
// "assistant.vision" (auto, yes, no) overrides the guess from the model name.
func (p *aiPanel) fgVision() (llm.Vision, string) {
	model := p.info.Model
	override := ""
	if p.app != nil {
		override = p.app.setting(llm.SettingVision, "")
	}
	return llm.ModelVision(model, override), model
}

// fgImageButton is the switch "let the assistant see this picture" of an image chip.
func (a *App) fgImageButton(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	vis, model := p.fgVision()
	name := fgEscName(att.Name)
	if vis == llm.VisionNo {
		why := tr("当前模型不支持图片，不能让助手看图。可以换一个支持图片的模型，或在设置里把「模型是否支持图片」改成「是」。")
		if model != "" {
			why = fmt.Sprintf(tr("当前模型（%s）不支持图片，不能让助手看图。可以换一个支持图片的模型，或在设置里把「模型是否支持图片」改成「是」。"), model)
		}
		ui.Text(c.Key("l4no"), tr("模型不看图")).FontSize(11).TextColor(tk.Faint).SingleLine().Shrink(0).Tooltip(why)
		return
	}
	on := att.Level >= fgL4
	tip := tr("让助手看这张图片（会再确认一次）。图片里的密码和地址无法脱敏")
	if on {
		tip = tr("助手现在可以看这张图片。点一下收回")
	}
	if vis == llm.VisionUnknown {
		tip += "\n" + tr("不确定当前模型是否支持图片")
	}
	b := ui.ButtonBase(c.Key("l4")).Height(20).Padding(0, 6).Radius(6).Row().AlignItems(ui.Center).Gap(3).Cursor(ui.CursorPointer).Shrink(0).
		Tooltip(tip).Label(fmt.Sprintf(tr("%s 的看图开关"), name))
	if on {
		b.Background(tk.WarnWeak)
	} else if b.Hovered() {
		b.Background(tk.Sunken)
	}
	b.Children(func() {
		col := tk.Muted
		text := tr("看图 · 关")
		if on {
			col, text = tk.Warn, tr("看图 · 开")
		}
		ui.Icon(c, fgIImage).FontSize(11).TextColor(col)
		ui.Text(c, text).FontSize(11).FontWeight(650).TextColor(col).SingleLine()
	})
	if b.Clicked() {
		if on {
			p.fgSetLevel(att.ID, fgL0, false)
		} else {
			p.fgSetLevel(att.ID, fgL4, false)
		}
	}
}

// fgAskL4 is the second prompt before a picture is shown to the model.
func (a *App) fgAskL4(c *ui.Context, tk *Tokens, p *aiPanel, att fgAttachment) {
	ui.Column(c.Key("fgl4")).Gap(6).Padding(8, 10).Radius(8).Background(tk.WarnWeak).Children(func() {
		ui.Text(c, fmt.Sprintf(tr("要让助手看图片 %s 吗？"), fgEscName(att.Name))).FontSize(12.5).FontWeight(650)
		ui.Text(c, tr("截图里可能含密码、密钥和 IP 地址，图片无法脱敏，会原样发给模型。发送前会在本机缩小图片并去掉位置、拍摄信息等元数据，每次发送都会在对话里留一行记录。")).
			FontSize(11.5).TextColor(tk.Muted).LineHeight(1.45)
		ui.Row(c).Gap(6).Children(func() {
			if accentButton(c, tk, tr("允许看这张图"), nil).Height(26).Clicked() {
				p.fgSetLevel(att.ID, fgL4, true)
			}
			if smallButton(c, tk, tr("取消"), nil).Clicked() {
				p.fx.askL4 = ""
			}
		})
	})
}
