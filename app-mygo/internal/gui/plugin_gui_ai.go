package gui

import (
	"context"
	"errors"
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// The card the assistant's plug-in draft gets in the chat. plugin.submit hands the draft to the app
// (actions.PluginSubmitter) once the user approved the call; the card shows what was written (manifest summary,
// permissions, "AI 助手生成", the risk text of code that runs, the files) and the user decides here. Confirming
// installs it as installed-but-not-enabled; enabling stays in the settings. The assistant cannot press the button.

// pguiCard is what an aiPlugin message holds.
type pguiCard struct {
	Pv     pguiPreview       `json:"pv"`
	Files  map[string]string `json:"-"`               // the draft; gone after a restart (the card then expires)
	Trust  bool              `json:"trust,omitempty"` // the risk tick
	Result string            `json:"res,omitempty"`   // the id of what was imported
	Err    string            `json:"err,omitempty"`
}

// PluginDraftSubmitted implements actions.PluginSubmitter: it puts the card into the open assistant conversation.
// It returns when the card is shown, not when the user answers.
func (a *App) PluginDraftSubmitted(ctx context.Context, d actions.PluginDraft) error {
	b := a.plugAPI()
	if b == nil {
		return errors.New("plugins are not available")
	}
	pv, err := b.PluginReviewDraft(d.Files)
	if err != nil {
		return err
	}
	pv.Source = pguiSourceInfo{Kind: pguiSrcAI}
	for name := range d.Files {
		pv.Files = append(pv.Files, name)
	}
	sortStrings(pv.Files)
	shown := make(chan bool, 1)
	a.update(func() {
		p := a.ai
		if p == nil {
			shown <- false
			return
		}
		p.msgs = append(p.msgs, &aiMsg{kind: aiPlugin, id: newChatID(), pl: &pguiCard{Pv: pv, Files: d.Files}})
		p.follow = true
		p.persist()
		shown <- true
	})
	if !<-shown {
		return errors.New("there is no open assistant conversation to show the plugin in; ask the user to open the plugins page and import it")
	}
	return nil
}

// pguiDecide answers the card: install the draft, or drop it.
func (p *aiPanel) pguiDecide(m *aiMsg, ok bool) {
	defer p.persist()
	if !ok {
		m.state = "denied"
		return
	}
	card := m.pl
	if card.Pv.Dangerous && !card.Trust {
		return
	}
	b := p.app.plugAPI()
	m.state = "approved"
	var in pguiInfo
	var err error
	p.app.pguiGo(func() { in, err = b.PluginInstallDraft(card.Files, pguiAck{Risk: card.Trust, Hash: card.Pv.Hash}) }, func() {
		if err != nil {
			m.state, card.Err = "failed", err.Error()
		} else {
			m.state, card.Result = "imported", in.ID
			if pg, ok := p.app.settingsPguiPage(); ok {
				pg.reload(p.app)
			}
		}
		p.persist()
	})
}

// pguiAICard draws the card.
func (a *App) pguiAICard(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	card := m.pl
	if card == nil {
		return
	}
	pv := &card.Pv
	fg, weak := tk.Accent, tk.AccentWeak
	if pv.Dangerous {
		fg, weak = tk.Bad, tk.BadWeak
	}
	ui.Column(c.Key("pg-ai-"+m.id)).Radius(10).Border(1, fg.Alpha(0.5)).Clip().Children(func() {
		ui.Row(c).Padding(7, 10).Gap(7).AlignItems(ui.Center).Background(weak).Children(func() {
			ui.Icon(c, iShield).FontSize(14).TextColor(fg)
			ui.Text(c, tr("插件已编写完成")).FontSize(12.5).FontWeight(650).TextColor(fg).Grow(1).MinWidth(0)
			if pv.Dangerous {
				pill(c, tr("危险"), tk.Bad, tk.Panel)
			}
		})
		ui.Column(c).Padding(9, 10).Gap(8).Children(func() {
			ui.Text(c, tr("助手写好了一个插件。确认后才会安装，安装后是「待启用」，启用要你自己到设置里打开。")).FontSize(12).TextColor(tk.Muted)
			a.pguiPreviewBody(c, tk, pv, true)
		})
		ui.Column(c).Padding(0, 10, 9, 10).Gap(7).Children(func() {
			switch m.state {
			case "approved":
				status(c, tk, iCheck, tr("已确认，正在导入…"), tk.OK)
			case "imported":
				status(c, tk, iCheck, fmt.Sprintf(tr("已导入「%s」：已安装，还没有启用"), firstNonEmpty(pv.Name, pv.ID)), tk.OK)
				if accentButton(c, tk, tr("去设置里启用"), iGear).Height(28).AlignSelf(ui.Start).Clicked() {
					a.pguiGoSettings(card.Result)
				}
			case "failed":
				status(c, tk, iX, tr("导入失败"), tk.Bad)
				errorBox(c, tk, card.Err)
			case "denied":
				status(c, tk, iX, tr("已取消，没有导入"), tk.Muted)
			case "expired":
				status(c, tk, iX, tr("已过期：对话重新打开后不能再确认，请让助手重新提交"), tk.Muted)
			default:
				if pv.Dangerous {
					ui.Checkbox(c.Key("pg-ai-trust-"+m.id), &card.Trust, tr("我已了解风险并信任这个来源"))
				}
				ui.Row(c).Gap(6).Wrap().Children(func() {
					ok := !pv.Dangerous || card.Trust
					go1 := ui.PrimaryButton(c.Key("pg-ai-go-"+m.id), tr("确认导入")).Height(28).Disabled(!ok)
					if go1.Clicked() && ok {
						p.pguiDecide(m, true)
					}
					if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
						p.pguiDecide(m, false)
					}
				})
			}
		})
	})
}
