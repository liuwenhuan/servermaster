package gui

import (
	"context"
	"fmt"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
	appupdate "github.com/vpsmaster/app-mygo/internal/updates"
)

// The updater in the window (spec/design/auto-update.md): the page 设置 › 关于与更新 (version, "check for updates",
// the two switches) and the update window that a background check or the button opens (release notes, install /
// later / skip, the download's progress, restart). Both read internal/updates' Status; the button and "install" go
// through the actions app.update_check and app.update_install, as the assistant's calls do.

// updUI is the window's part of the updater.
type updUI struct {
	dlg    bool   // the update window is open
	err    string // of the last button press
	busy   bool   // a check or install the window started is running
	manual bool   // the window was opened by the user's check: it also says "up to date"
}

// updSvc is the updater service, the one the actions use (tests replace actions.UpdateService).
func (a *App) updSvc() *appupdate.Service { return actions.UpdateService() }

// StartUpdates redraws the window when the updater's state changes and starts the background checks, which open the
// update window when they find a version the user did not skip. Call it once the window exists.
func (a *App) StartUpdates(ctx context.Context) {
	svc := a.updSvc()
	svc.OnChange(func() { a.update(func() {}) })
	svc.Start(ctx, func(appupdate.Status) {
		a.update(func() { a.upd.dlg, a.upd.manual = true, false })
	})
}

// updCheck is the "检查更新" button: app.update_check, then the window with what it found.
func (a *App) updCheck() {
	if a.upd.busy {
		return
	}
	a.upd.busy, a.upd.err = true, ""
	go func() {
		_, err := a.formAction("app.update_check", map[string]any{})
		a.update(func() {
			a.upd.busy = false
			if err != nil {
				a.upd.err = err.Error()
				return
			}
			st := a.updSvc().Status()
			if st.Available() || st.Ready != "" {
				a.upd.dlg, a.upd.manual = true, true
			}
		})
	}()
}

// updInstall is "安装更新": app.update_install without the restart, which the window then offers.
func (a *App) updInstall(version string) {
	if a.upd.busy {
		return
	}
	a.upd.busy, a.upd.err = true, ""
	go func() {
		_, err := a.formAction("app.update_install", map[string]any{"version": version, "restart": false})
		a.update(func() {
			a.upd.busy = false
			if err != nil {
				a.upd.err = err.Error()
			}
		})
	}()
}

// setUpdSetting stores one of the two switches. Checking goes through settings.set like the assistant's call;
// installing without asking cannot (AIWritable false), so the page writes it itself.
func (a *App) setUpdSetting(key string, on bool) {
	v := "false"
	if on {
		v = "true"
	}
	var err error
	if key == appupdate.KeyAutoCheck {
		_, err = a.formAction("settings.set", map[string]any{"key": key, "value": v})
	} else {
		err = a.Core.Store.SetSetting(context.Background(), key, v)
	}
	if err != nil {
		a.upd.err = err.Error()
		return
	}
	if key == appupdate.KeyAutoCheck && on {
		a.updSvc().Wake()
	}
}

// pageUpdate is 设置 › 关于与更新.
func (a *App) pageUpdate(c *ui.Context, tk *Tokens) {
	svc := a.updSvc()
	st := svc.Status()
	ctx := context.Background()
	pageTitle(c, tk, tr("关于与更新"), tr("新版本经过签名校验后才会安装；检查和下载都走「代理」页的网络代理设置。"))
	a.block(c, tk, "ServerMaster", nil, func() {
		rowi(c, tk, "ver", tr("当前版本"), a.updLine(st), func() {
			ui.Text(c.Key("cur"), st.Current).Font(fontMono).FontSize(13).Selectable()
		})
		rowCustom(c, tk, "check", func() {
			if st.Reason != "" {
				ui.Text(c, st.ReasonText()).FontSize(11.5).TextColor(tk.Muted)
			}
			if st.Download != "" {
				ui.Text(c.Key("dl"), st.Download).FontSize(11.5).Font(fontMono).TextColor(tk.Accent).Selectable()
			}
		}, func() {
			if st.Download != "" && smallButton(c, tk, tr("下载安装包"), iExt).Clicked() {
				a.open(st.Download)
			}
			label := tr("检查更新")
			if a.upd.busy || st.Phase == appupdate.PhaseChecking {
				label = tr("正在检查…")
			}
			if accentButton(c, tk, label, iRefresh).Clicked() {
				a.updCheck()
			}
		})
	})
	errorBox(c, tk, a.upd.err)
	a.block(c, tk, tr("自动更新"), nil, func() {
		on := svc.AutoCheck(ctx)
		rowi(c, tk, "autocheck", tr("自动检查更新"), tr("每天在后台检查一次，发现新版本时弹出更新窗口；只读取发布服务器上的一个小清单文件"), func() {
			v := on
			ui.Switch(c.Key("on"), &v).Label(tr("每天检查新版本"))
			if v != on {
				a.setUpdSetting(appupdate.KeyAutoCheck, v)
			}
		})
		if st.CanSelfUpdate {
			inst := svc.AutoInstall(ctx)
			rowi(c, tk, "autoinstall", tr("自动下载并安装更新"), tr("后台发现新版本时直接下载、校验并安装，下次启动 ServerMaster 时生效；助手不能打开这个开关"), func() {
				v := inst
				ui.Switch(c.Key("on"), &v).Label(tr("自动安装新版本"))
				if v != inst {
					a.setUpdSetting(appupdate.KeyAutoInstall, v)
				}
			})
		}
	})
}

// updLine is the line under the version: what the last check found.
func (a *App) updLine(st appupdate.Status) string {
	switch {
	case st.Ready != "":
		return fmt.Sprintf(tr("%s 已安装，重启后生效"), st.Ready)
	case st.Phase == appupdate.PhaseDownloading:
		return tr("正在下载更新…")
	case st.Available():
		return fmt.Sprintf(tr("有新版本 %s"), st.Latest)
	case !st.CheckedAt.IsZero():
		return fmt.Sprintf(tr("已是最新版本 · 上次检查 %s"), st.CheckedAt.Local().Format("2006-01-02 15:04"))
	}
	return ""
}

// updateWindow is the update window over the app.
func (a *App) updateWindow(c *ui.Context, tk *Tokens, w, h float32) {
	st := a.updSvc().Status()
	closeIt := func() { a.upd.dlg, a.upd.err = false, "" }
	if !st.Available() && st.Ready == "" && st.Phase != appupdate.PhaseDownloading && !a.upd.manual {
		closeIt()
		return
	}
	title := tr("有新版本可用")
	switch {
	case st.Ready != "":
		title = tr("更新已安装")
	case st.Phase == appupdate.PhaseDownloading:
		title = tr("正在下载更新")
	case st.Phase == appupdate.PhaseFailed:
		title = tr("更新失败")
	case !st.Available():
		title = tr("已是最新版本")
	}
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(16).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) && st.Phase != appupdate.PhaseDownloading {
			closeIt()
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("update")).Width(min(560, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Row(c).Padding(14, 14, 6, 18).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, iRefresh).FontSize(16).TextColor(tk.Accent)
					ui.Text(c, title).FontWeight(650).FontSize(15).Grow(1)
					if st.Phase != appupdate.PhaseDownloading && a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						closeIt()
					}
				})
				ui.Column(c).Padding(0, 18, 0, 18).Gap(10).Shrink(1).MinHeight(0).Children(func() {
					a.updBody(c, tk, st, h)
				})
				ui.Row(c).Padding(14, 18, 16, 18).Gap(8).AlignItems(ui.Center).Children(func() {
					a.updButtons(c, tk, st, closeIt)
				})
			})
		})
	})
}

func (a *App) updBody(c *ui.Context, tk *Tokens, st appupdate.Status, h float32) {
	switch {
	case st.Ready != "":
		ui.Text(c, fmt.Sprintf(tr("ServerMaster %s 已下载、校验并安装，重启后生效。"), st.Ready)).FontSize(13)
	case st.Available():
		ui.Text(c, fmt.Sprintf(tr("ServerMaster %s 已发布，你现在用的是 %s。"), st.Latest, st.Current)).FontSize(13)
	default:
		ui.Text(c, fmt.Sprintf(tr("ServerMaster %s 已是最新版本。"), st.Current)).FontSize(13)
	}
	if st.Phase == appupdate.PhaseDownloading {
		frac := 0.0
		label := tr("正在下载…")
		if st.Total > 0 {
			frac = float64(st.Done) / float64(st.Total)
			label = fmt.Sprintf(tr("已下载 %s / %s"), fgSize(st.Done), fgSize(st.Total))
		}
		ui.Progress(c.Key("pg"), frac).Height(6).Label(tr("更新下载进度"))
		ui.Text(c.Key("pgt"), label).FontSize(11.5).TextColor(tk.Muted)
	}
	if st.Available() && st.Ready == "" && st.Notes != "" {
		ui.Text(c, tr("更新内容")).FontSize(12).FontWeight(600).TextColor(tk.Muted)
		ui.Scroll(c.Key("notes")).MaxHeight(max(120, min(320, h-300))).Radius(10).Border(1, tk.Line).Background(tk.Sunken.Alpha(0.35)).Children(func() {
			ui.Column(c).Padding(10, 12).Children(func() { a.markdownView(c, tk, st.Notes) })
		})
	}
	if st.Available() && !st.CanSelfUpdate {
		ui.Text(c, st.ReasonText()).FontSize(12.5).TextColor(tk.Muted)
		if st.Download != "" {
			ui.Text(c.Key("dl"), st.Download).FontSize(12).Font(fontMono).TextColor(tk.Accent).Selectable()
		}
	}
	msg := a.upd.err
	if msg == "" && st.Phase == appupdate.PhaseFailed {
		msg = st.Error
	}
	errorBox(c, tk, msg)
}

func (a *App) updButtons(c *ui.Context, tk *Tokens, st appupdate.Status, closeIt func()) {
	ctx := context.Background()
	switch {
	case st.Phase == appupdate.PhaseDownloading:
		ui.Spacer(c)
		ui.Text(c, tr("下载完成前请不要关闭 ServerMaster")).FontSize(11.5).TextColor(tk.Faint)
	case st.Ready != "":
		ui.Spacer(c)
		if smallButton(c, tk, tr("稍后重启"), nil).Clicked() {
			closeIt()
		}
		if accentButton(c, tk, tr("立即重启"), iRefresh).Clicked() {
			closeIt()
			a.updSvc().Relaunch()
		}
	case st.Available() && !st.CanSelfUpdate:
		ui.Spacer(c)
		if smallButton(c, tk, tr("稍后提醒"), nil).Clicked() {
			closeIt()
		}
		if st.Download != "" && accentButton(c, tk, tr("下载安装包"), iExt).Clicked() {
			a.open(st.Download)
		}
	case st.Available():
		if smallButton(c, tk, tr("跳过这个版本"), nil).Clicked() {
			if err := a.updSvc().Skip(ctx, st.Latest); err != nil {
				a.upd.err = err.Error()
				return
			}
			closeIt()
		}
		ui.Spacer(c)
		if smallButton(c, tk, tr("稍后提醒"), nil).Clicked() {
			closeIt()
		}
		label := tr("安装更新")
		if st.Phase == appupdate.PhaseFailed {
			label = tr("重试")
		}
		if accentButton(c, tk, label, nil).Clicked() {
			a.updInstall(st.Latest)
		}
	default:
		ui.Spacer(c)
		if accentButton(c, tk, tr("好"), nil).Clicked() {
			closeIt()
		}
	}
}
