package gui

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/portable"
)

// modeForm is the typing in the 管理模式 block of 设置 › 外观.
type modeForm struct {
	cur, pw, pw2 string
	err, msg     string
	modeIdx      int
}

// modeBlock is 设置 › 外观 › 管理模式: the mode the app starts in and the management password.
func (a *App) modeBlock(c *ui.Context, tk *Tokens) {
	f := a.modeForm
	if f == nil {
		f = &modeForm{}
		a.modeForm = f
	}
	a.block(c, tk, tr("管理模式"), nil, func() {
		rowi(c, tk, "startmode", tr("启动时的模式"), tr("查看模式下只能看主机和运行状态，不能执行指令、开终端和助手、做网络测试或改任何东西"), func() {
			f.modeIdx = 0
			if a.setting(actions.KeyDefaultMode, actions.ModeManage) == actions.ModeView {
				f.modeIdx = 1
			}
			ui.Segmented(c, &f.modeIdx, tr("管理"), tr("查看"))
			if want := []string{actions.ModeManage, actions.ModeView}[f.modeIdx]; want != a.setting(actions.KeyDefaultMode, actions.ModeManage) {
				a.saveSetting(actions.KeyDefaultMode, want) // not a setting the assistant may change, so it is written here
			}
		})
		has := a.managePassword() != ""
		state := tr("未设置：任何人都可以从查看模式切换到管理模式，配置也不能导出")
		if has {
			state = tr("已设置：切换到管理模式要输入它，导出配置时自动用它加密")
		}
		rowi(c, tk, "mgrpw", tr("管理密码"), state, nil)
		if has {
			fieldRowPad(c, tk, tr("当前密码"), "", func() { ui.TextInput(c.Key("mp-cur"), &f.cur).Password() })
		}
		fieldRowPad(c, tk, tr("新密码"), fmt.Sprintf(tr("至少 %d 位"), portable.MinPasswordLen), func() { ui.TextInput(c.Key("mp-new"), &f.pw).Password() })
		fieldRowPad(c, tk, tr("再输一次"), "", func() { ui.TextInput(c.Key("mp-new2"), &f.pw2).Password() })
		rowCustom(c, tk, "mgrpw-go", func() {
			if f.msg != "" {
				ui.Text(c, f.msg).FontSize(11.5).TextColor(tk.OK)
			}
		}, func() {
			if has && smallButton(c, tk, tr("清除密码"), nil).Clicked() {
				a.clearManagePassword(f)
			}
			if accentButton(c, tk, tr("保存密码"), nil).Clicked() {
				a.saveManagePassword(f)
			}
		})
		errorBox(c, tk, f.err)
		rowi(c, tk, "mgrnote", "", tr("管理密码同时是配置导出文件的加密密码，忘记后导出的文件无法解开。它保存在系统钥匙串里。"), nil)
	})
}

// verifyCurrent checks the current management password typed in the form, when one is set.
func (a *App) verifyCurrent(f *modeForm) bool {
	if a.managePassword() == "" {
		return true
	}
	ok, wait := a.checkManagePassword(f.cur)
	switch {
	case ok:
		return true
	case wait > 0:
		f.err = fmt.Sprintf(tr("输错太多次，请 %d 秒后再试"), int(wait/time.Second)+1)
	default:
		f.err = tr("当前管理密码不对")
	}
	return false
}

// saveManagePassword sets or changes the management password.
func (a *App) saveManagePassword(f *modeForm) {
	f.err, f.msg = "", ""
	if !a.verifyCurrent(f) {
		return
	}
	switch {
	case len([]rune(f.pw)) < portable.MinPasswordLen:
		f.err = fmt.Sprintf(tr("管理密码至少 %d 位（它也加密导出的文件）"), portable.MinPasswordLen)
		return
	case f.pw != f.pw2:
		f.err = tr("两次输入的管理密码不一致")
		return
	}
	if err := a.setManagePassword(f.pw); err != nil {
		f.err = tr("保存失败：") + shortErr(err.Error())
		return
	}
	f.cur, f.pw, f.pw2 = "", "", ""
	f.msg = tr("管理密码已保存")
}

// clearManagePassword removes the management password (the current one must be given).
func (a *App) clearManagePassword(f *modeForm) {
	f.err, f.msg = "", ""
	if !a.verifyCurrent(f) {
		return
	}
	if err := a.setManagePassword(""); err != nil {
		f.err = tr("清除失败：") + shortErr(err.Error())
		return
	}
	f.cur, f.pw, f.pw2 = "", "", ""
	f.msg = tr("管理密码已清除")
}
