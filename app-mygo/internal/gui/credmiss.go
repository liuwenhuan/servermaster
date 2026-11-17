package gui

import (
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// A server with no password or private key is not offline: nothing is tried against it until the credential is
// added, it is not counted as online or offline, and the overview's 需要处理 list names what is missing.

// credMissingText is the short name of what a NoCred server lacks.
func credMissingText(sn monitor.Snapshot) string {
	if sn.Cred == "key" {
		return tr("缺少私钥")
	}
	return tr("缺少密码")
}

// credPill is the small badge of a list row; clicking it opens the form on the credential.
func (a *App) credPill(c *ui.Context, tk *Tokens, s store.Server, sn monitor.Snapshot) {
	b := ui.ButtonBase(c.Key("cred-"+s.ID)).Row().AlignItems(ui.Center).Gap(4).Padding(1, 7).Radius(999).Background(tk.WarnWeak).
		Cursor(ui.CursorPointer).Shrink(0).Tooltip(tr("去填写")).Label(credMissingText(sn) + tr("，去填写"))
	b.Children(func() {
		ui.Icon(c, iLock).FontSize(11).TextColor(tk.Warn).Shrink(0)
		ui.Text(c, credMissingText(sn)).FontSize(11).FontWeight(600).TextColor(tk.Warn).SingleLine()
	})
	if b.Clicked() {
		a.openFormCred(s.ID)
	}
}

// credNotice is the block of a card and of the detail page: what is missing, why nothing is tried, and the way to
// fill it in.
func (a *App) credNotice(c *ui.Context, tk *Tokens, s store.Server, sn monitor.Snapshot) {
	ui.Row(c.Key("cred-note-" + s.ID)).Gap(8).Padding(10).Radius(8).Background(tk.WarnWeak).Children(func() {
		ui.Icon(c, iLock).FontSize(14).TextColor(tk.Warn).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, credMissingText(sn)).FontSize(12.5).TextColor(tk.Warn).FontWeight(600)
			why := tr("没有密码可用来登录，所以没有尝试连接。")
			if sn.Cred == "key" {
				why = tr("没有可用的私钥，所以没有尝试连接。")
			}
			ui.Text(c, why).FontSize(11).TextColor(tk.Muted).MaxLines(3)
		})
		if ui.Button(c.Key("cred-fill-"+s.ID), tr("去填写")).Height(26).Shrink(0).Clicked() {
			a.openFormCred(s.ID)
		}
	})
}
