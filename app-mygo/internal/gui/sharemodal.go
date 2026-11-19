package gui

import (
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/share"
)

// shareState is the share dialog for one server's test report. The preview is rendered with the
// shared share package, so what is previewed is exactly what is copied or saved.
type shareState struct {
	id     string
	title  string
	rep    share.TestReport
	opts   share.Options
	fmtIdx int // 0 md, 1 txt
	err    string
}

func (a *App) openShare(p *testPanel, id string) {
	b := a.svc.tests
	if b == nil {
		return
	}
	rep, err := b.Report(id)
	s := &shareState{id: id, rep: rep, opts: share.Options{
		Format: "md", Latency: true, Route: true, Speed: true, Bench: false,
		HideIP: true, HideLAN: true, Alias: false, Mask: true,
	}}
	if sv, ok := a.Core.Server(id); ok {
		s.title = sv.Alias + tr(" · 网络测试")
	}
	if err != nil {
		s.err = tr("读取测试结果失败：") + shortErr(err.Error())
	}
	a.shr = s
}

func (s *shareState) text() string {
	s.opts.Format = []string{"md", "txt"}[s.fmtIdx]
	return share.Test(s.rep, s.opts)
}

func (s *shareState) fileName() string {
	ext := []string{"md", "txt"}[s.fmtIdx]
	name := s.rep.Server.Alias
	if s.opts.Alias {
		name = tr("服务器A")
	}
	return fmt.Sprintf(tr("%s-网络测试-%s.%s"), name, time.Now().Format("20060102"), ext)
}

// pickSaveExt asks where to save a file with the given extension; tests answer through saveDialog.
func (a *App) pickSaveExt(title, name, ext string, done func(path string)) {
	if a.saveDialog != nil {
		done(a.saveDialog(name))
		return
	}
	go func() {
		p, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.Win, Title: title, DefaultPath: name,
			Filters: []mygo.FileFilter{{Name: ext, Extensions: []string{ext}}}})
		if err != nil {
			p = ""
		}
		a.update(func() { done(p) })
	}()
}

// shareModal is the dialog above everything: options on the left (above on a narrow window), preview beside.
func (a *App) shareModal(c *ui.Context, tk *Tokens, w, h float32) {
	s := a.shr
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		back.Children(func() {
			wide := w >= 640
			panel := a.dialogSurface(ui.Column(c.Key("share")).Width(min(760, w-32)).Height(min(h-32, 640)).Radius(14), tk).Border(1, tk.Line).Clip().
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).
				Transition(popIn())
			panel.Children(func() {
				ui.Row(c).Height(48).Padding(0, 8, 0, 14).Gap(6).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, tr("分享结果")).FontWeight(650).FontSize(14)
						ui.Text(c, s.title).FontSize(11.5).TextColor(tk.Muted).SingleLine()
					})
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.shr = nil
					}
				})
				ui.Scroll(c).Grow(1).Basis(0).Children(func() {
					var body ui.Element
					if wide {
						body = ui.Row(c).Padding(14).Gap(16).AlignItems(ui.Start)
					} else {
						body = ui.Column(c).Padding(14).Gap(14)
					}
					body.Children(func() {
						opts := ui.Column(c.Key("opts")).Gap(14).Shrink(0)
						if wide {
							opts.Width(220)
						}
						opts.Children(func() { a.shareOptions(c, tk, s) })
						pv := ui.Column(c.Key("pv")).Gap(6).Grow(1).Basis(0).MinWidth(0)
						pv.Children(func() {
							text := s.text()
							lines := 1
							for _, r := range text {
								if r == '\n' {
									lines++
								}
							}
							ui.Row(c).Children(func() {
								ui.Text(c, tr("预览")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).Grow(1)
								ui.Textf(c, tr("%d 行 · %d 字"), lines, len([]rune(text))).FontSize(11.5).TextColor(tk.Faint)
							})
							box := ui.ScrollBoth(c).Height(min(340, max(160, h-300))).Radius(8).Background(tk.Sunken).Border(1, tk.Line)
							box.Children(func() {
								ui.Text(c.Key("preview"), text).Font(fontMono).FontSize(11.5).NoWrap().Padding(10).Selectable()
							})
						})
					})
				})
				ui.Row(c).Padding(10, 14).Gap(8).Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
					if s.err != "" {
						ui.Text(c, s.err).FontSize(12).TextColor(tk.Bad).Grow(1).MinWidth(0)
						return
					}
					if ui.Button(c, tr("保存为文件")).Clicked() {
						a.pickSaveExt(tr("保存测试结果"), s.fileName(), []string{"md", "txt"}[s.fmtIdx], func(path string) {
							if path == "" {
								return
							}
							if err := os.WriteFile(path, []byte(s.text()), 0o600); err != nil {
								s.err = tr("保存失败：") + shortErr(err.Error())
								return
							}
							a.toastMsg = tr("已保存到 ") + path
						})
					}
					ui.Spacer(c)
					label := tr("复制 Markdown")
					if s.fmtIdx == 1 {
						label = tr("复制文本")
					}
					if ui.PrimaryButton(c, label).Clicked() {
						c.WriteClipboard(s.text())
						c.Toast(tr("已复制"))
					}
				})
			})
			if panel.PressedOutside() || back.OverlayShortcut(0, ui.KeyEscape) {
				a.shr = nil
			}
		})
	})
}

func (a *App) shareOptions(c *ui.Context, tk *Tokens, s *shareState) {
	section(c, tk, tr("格式"), func() {
		ui.Segmented(c, &s.fmtIdx, "Markdown", tr("纯文本")).FillEqually()
		hint := tr("适合论坛、GitHub、Notion")
		if s.fmtIdx == 1 {
			hint = tr("适合直接贴进聊天软件")
		}
		ui.Text(c, hint).FontSize(11.5).TextColor(tk.Faint)
	})
	section(c, tk, tr("包含"), func() {
		ui.Column(c).Gap(6).Children(func() {
			checkRowSmall(c, tk, "s-lat", tr("延迟与丢包"), &s.opts.Latency)
			checkRowSmall(c, tk, "s-route", tr("回程路由（三网）"), &s.opts.Route)
			checkRowSmall(c, tk, "s-speed", tr("带宽测速"), &s.opts.Speed)
			checkRowSmall(c, tk, "s-bench", tr("性能基准"), &s.opts.Bench)
		})
	})
	section(c, tk, tr("隐私"), func() {
		ui.Column(c).Gap(6).Children(func() {
			checkRowSmall(c, tk, "s-ip", tr("隐藏服务器 IP"), &s.opts.HideIP)
			checkRowSmall(c, tk, "s-lan", tr("隐藏内网跳点"), &s.opts.HideLAN)
			checkRowSmall(c, tk, "s-alias", tr("用代号代替服务器名称"), &s.opts.Alias)
		})
	})
	ui.Row(c).Gap(8).Padding(8, 10).Radius(8).Background(tk.Sunken.Alpha(0.6)).AlignItems(ui.Start).Children(func() {
		ui.Icon(c, iLink).FontSize(14).TextColor(tk.Faint).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Row(c).Gap(6).Children(func() {
				ui.Text(c, tr("生成公开链接")).FontSize(12).FontWeight(600)
				ui.Text(c, tr("即将支持")).FontSize(10.5).Padding(0, 6).Radius(999).Background(tk.Sunken).TextColor(tk.Faint)
			})
			ui.Text(c, tr("上传后生成可转发的网页链接，可设置有效期并随时撤销。")).FontSize(11).TextColor(tk.Faint)
		})
	})
}
