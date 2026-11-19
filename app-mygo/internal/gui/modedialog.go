package gui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// modeDialog is the question the mode button asks: the management password, the one-time note that there is none yet,
// or the confirmation that switching to 查看 closes the terminals and conversations.
func (a *App) modeDialog(c *ui.Context, tk *Tokens, w float32) {
	m := a.modeAsk
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.modeAsk = nil
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("mode-ask")).Width(min(400, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				switch m.kind {
				case "password":
					a.modePasswordAsk(c, tk, m)
				case "hint":
					a.modeHintAsk(c, tk)
				default:
					a.modeCloseAsk(c, tk)
				}
			})
		})
	})
}

func (a *App) modePasswordAsk(c *ui.Context, tk *Tokens, m *modeAsk) {
	ui.Text(c, tr("切换到管理模式")).FontWeight(650).FontSize(15)
	ui.Text(c, tr("请输入管理密码。")).TextColor(tk.Muted).FontSize(12.5)
	in := ui.TextInput(c.Key("mode-pw"), &m.pw).Password().Placeholder(tr("管理密码")).FillWidth()
	submit := in.Submitted()
	errorBox(c, tk, m.err)
	ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
		if smallButton(c, tk, tr("取消"), nil).Clicked() {
			a.modeAsk = nil
		}
		if accentButton(c, tk, tr("切换"), nil).Clicked() || submit {
			ok, wait := a.checkManagePassword(m.pw)
			switch {
			case ok:
				a.enterManage()
			case wait > 0:
				m.err = fmt.Sprintf(tr("输错太多次，请 %d 秒后再试"), int(wait/time.Second)+1)
				m.pw = ""
			default:
				m.err, m.pw = tr("管理密码不对"), ""
			}
		}
	})
}

func (a *App) modeHintAsk(c *ui.Context, tk *Tokens) {
	ui.Text(c, tr("切换到管理模式")).FontWeight(650).FontSize(15)
	ui.Text(c, tr("现在还没有设置管理密码，任何人都可以切换。可以在「设置 › 外观 › 管理模式」里设置管理密码：之后从查看模式切换到管理模式要输入它，导出配置时也会用它加密。")).TextColor(tk.Muted).FontSize(12.5)
	ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
		if smallButton(c, tk, tr("直接切换"), nil).Clicked() {
			a.saveSetting(actions.KeyModeHint, "true")
			a.enterManage()
		}
		if accentButton(c, tk, tr("去设置密码"), nil).Clicked() {
			a.saveSetting(actions.KeyModeHint, "true")
			a.enterManage()
			a.openSettings("外观")
		}
	})
}

func (a *App) modeCloseAsk(c *ui.Context, tk *Tokens) {
	ui.Text(c, tr("切换到查看模式")).FontWeight(650).FontSize(15)
	ui.Text(c, fmt.Sprintf(tr("切换后会关闭所有终端、助手对话、文件窗口和正在运行的测试与指令（共 %d 项），之后只能查看。"), a.liveSessions())).TextColor(tk.Muted).FontSize(12.5)
	ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
		if smallButton(c, tk, tr("取消"), nil).Clicked() {
			a.modeAsk = nil
		}
		if accentButton(c, tk, tr("关闭并切换"), nil).Clicked() {
			a.enterView()
		}
	})
}
