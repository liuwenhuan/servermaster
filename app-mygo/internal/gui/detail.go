package gui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// detailSheet is the single-server panel: docked at the right when wide, full window when narrow.
func (a *App) detailSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	s, ok := a.Core.Server(a.detail)
	if !ok {
		a.detail = ""
		return
	}
	sn := a.snap(s.ID)
	sheet := a.surface(ui.Column(c.Key("sheet")).Width(width).Shrink(0), tk)
	if docked {
		sheet.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line).Transition(dockIn(true))
	} else {
		sheet.Grow(1).Transition(dockIn(false))
	}
	sheet.Children(func() {
		ui.Row(c).Height(48).Padding(0, 8, 0, 6).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
			if !docked {
				if a.iconButton(c, tk, iLeft, "", tr("返回"), false, 0).Clicked() {
					a.closeDetail()
				}
			}
			fg, _ := tk.status(string(sn.Status))
			ui.Box(c).Size(8, 8).Radius(4).Background(fg).Margin(0, 4, 0, 4).AlignSelf(ui.Center)
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, s.Alias).FontWeight(650).FontSize(14).SingleLine()
				// the address is in the card right below: the header only says what the system is
				ui.Text(c, osLabel(sn, s)).FontSize(11.5).TextColor(tk.Muted).SingleLine().MinWidth(0)
			})
			// The buttons stand on the title bar's grid (its button size, gaps and divider), so each is under the one above it:
			// 关闭 under the window's close, and so on.
			ui.Row(c).Gap(titleBarGap).Shrink(0).AlignItems(ui.Center).Children(func() {
				if a.ops(a.iconButton(c, tk, iEdit, "", tr("编辑连接信息"), false, 0)).Clicked() {
					a.openForm(s.ID)
				}
				ui.Box(c).Size(1, 16).Shrink(0).Background(tk.Line).Margin(0, 4) // the title bar's divider, again
				if a.ops(a.iconButton(c, tk, iCmd, "", tr("指令"), false, 0)).Clicked() {
					a.openBatch([]string{s.ID})
				}
				if a.ops(a.iconButton(c, tk, iRoute, "", tr("网络测试"), false, 0)).Clicked() {
					a.openTests([]string{s.ID})
				}
				if docked {
					if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
						a.closeDetail()
					}
				}
			})
		})
		ui.Scroll(c).Grow(1).Basis(0).Children(func() {
			ui.Column(c).Padding(14).Gap(14).Children(func() {
				if sn.Status == monitor.NoCred {
					a.credNotice(c, tk, s, sn)
				}
				a.connStrip(c, tk, s)
				a.ipSummaryLine(c, tk, s.ID)
				a.liveChart(c, tk, sn)
				ds := a.series(sn)
				a.memChart(c, tk, sn, ds)
				a.netChart(c, tk, sn, ds)
				a.trafficCard(c, tk, s.ID)
				a.dueCard(c, tk, s.ID)
				a.facts(c, tk, sn)
				if sn.Err != "" {
					ui.Column(c).Padding(10).Radius(8).Background(tk.BadWeak).Gap(2).Children(func() {
						title := tr("最近一次采集失败")
						if sn.AuthFail {
							title = tr("服务器拒绝了登录：密码或私钥不对，或这个用户不允许这样登录")
						}
						ui.Text(c, title).FontWeight(600).TextColor(tk.Bad).FontSize(12)
						ui.Text(c, sn.Err).FontSize(11.5).TextColor(tk.Muted).Selectable()
					})
				}
				// The buttons share the line evenly: the same width each, whether there are three or four.
				ui.Row(c).FillWidth().Gap(8).Children(func() {
					if a.ops(ui.Button(c, tr("问助手")).Grow(1).Basis(0).MinWidth(0).PaddingX(6)).Clicked() {
						a.askServer(s.ID)
					}
					termLabel := tr("打开终端")
					if a.isPhone() { // three buttons share a phone's width: the short word fits where "Open terminal" was cut
						termLabel = tr("终端")
					}
					if a.ops(ui.Button(c, termLabel).Grow(1).Basis(0).MinWidth(0).PaddingX(6)).Clicked() {
						a.openTerminal(s.ID)
					}
					why := a.fmBlocked(s.ID)
					files := a.ops(ui.Button(c, tr("传文件")).Grow(1).Basis(0).MinWidth(0).PaddingX(6))
					if why != "" {
						files.Opacity(0.45).Tooltip(why)
					}
					if files.Clicked() {
						if why != "" {
							a.toastMsg = why
						} else {
							a.openFiles(s.ID)
						}
					}
					if s.OSFamily == "windows" && a.ops(ui.Button(c, tr("远程桌面")).Grow(1).Basis(0).MinWidth(0).PaddingX(6)).Clicked() {
						a.openRDP(s)
					}
				})
				if a.isPhone() {
					if a.ops(ui.Button(c, tr("用外部 SSH 应用打开")).FillWidth()).Clicked() {
						a.openExternalSSH(s)
					}
				}
			})
		})
	})
}

// hostPort is the address the app connects to; the default port is left out.
func hostPort(s store.Server) string {
	if s.Port == 0 || s.Port == 22 {
		return s.Host
	}
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// connStrip shows where the server is, in plain sight at the top of the detail: the IP (or host name), the
// login and a copy button.
func (a *App) connStrip(c *ui.Context, tk *Tokens, s store.Server) {
	ui.Row(c.Key("conn")).Padding(8, 8, 8, 12).Gap(8).Radius(8).Background(tk.Sunken).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, tr("IP 地址")).FontSize(10.5).TextColor(tk.Faint)
			ui.Text(c, hostPort(s)).Font(fontMono).FontSize(15).FontWeight(600).SingleLine().Selectable()
		})
		if s.Username != "" {
			ui.Column(c).Shrink(0).Gap(1).Children(func() {
				ui.Text(c, tr("登录用户")).FontSize(10.5).TextColor(tk.Faint)
				ui.Text(c, s.Username).Font(fontMono).FontSize(12.5).TextColor(tk.Muted).SingleLine().Selectable()
			})
		}
		if a.iconButton(c, tk, iCopy, "", tr("复制地址"), false, 0).Clicked() {
			c.WriteClipboard(hostPort(s))
		}
	})
}

func section(c *ui.Context, tk *Tokens, title string, body func()) {
	ui.Column(c.Key(title)).Gap(8).Children(func() {
		ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).LetterSpacing(0.3)
		body()
	})
}

// liveChart is the CPU line of the focused server (polled every few seconds while the sheet is open).
func (a *App) liveChart(c *ui.Context, tk *Tokens, sn monitor.Snapshot) {
	section(c, tk, tr("CPU · 最近采样"), func() {
		box := ui.Box(c).Height(75).FillWidth().Radius(8).Background(tk.Sunken)
		vals := sn.CPUHist
		th := float32(a.th.CPU) / 100
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			pr := ui.Rect{X: r.X + 34, Y: r.Y + 10, W: r.W - 44, H: r.H - 22}
			for _, g := range []float32{0, 0.5, 1} {
				y := chart.Y(pr, g)
				p.Line(pr.X, y, pr.X+pr.W, y, 1, tk.Line)
				p.Text(r.X+6, y-7, fmt.Sprintf("%d%%", int(g*100)), 10, tk.Faint)
			}
			ty := chart.Y(pr, th)
			p.StrokePath((&ui.Path{}).MoveTo(pr.X, ty).LineTo(pr.X+pr.W, ty).Dash(0, 4, 4), 1, tk.Warn.Alpha(0.7))
			if len(vals) < 2 {
				p.Text(pr.X+pr.W/2-40, pr.Y+pr.H/2-8, tr("等待第二次采样…"), 12, tk.Faint)
				return
			}
			n := monitor.HistoryLen
			xs, ys := make([]float32, len(vals)), make([]float32, len(vals))
			for i, v := range vals {
				xs[i] = float32(n-len(vals)+i) / float32(n-1)
				ys[i] = float32(min(max(v, 0), 100) / 100)
			}
			p.FillPathGradient(chart.Area(pr, xs, nil, ys, chart.CurveMonotone), ui.LinearGradient{Angle: 180,
				Stops: []ui.GradientStop{{Color: tk.Accent.Alpha(0.22), At: 0}, {Color: tk.Accent.Alpha(0), At: 1}}})
			p.StrokePath(chart.Line(pr, xs, ys, chart.CurveMonotone), 1.6, tk.Accent)
			hx, hy := chart.X(pr, xs[len(xs)-1]), chart.Y(pr, ys[len(ys)-1])
			p.FillPath((&ui.Path{}).Circle(hx, hy, 6), tk.Accent.Alpha(0.18))
			p.FillPath((&ui.Path{}).Circle(hx, hy, 3.2), tk.Accent)
		})
		ui.Row(c).Gap(16).Children(func() {
			kv := func(k, v string) {
				ui.Column(c.Key(k)).Gap(1).Children(func() {
					ui.Text(c, k).FontSize(11).TextColor(tk.Faint)
					ui.Text(c, v).FontSize(13).FontWeight(600).Font(fontMono).FontFeatures("tnum")
				})
			}
			if sn.HasRates {
				kv(tr("当前"), fmt.Sprintf("%.1f%%", sn.CPU))
			} else {
				kv(tr("当前"), "—")
			}
			kv(tr("负载"), fmt.Sprintf("%.2f %.2f %.2f", sn.Load[0], sn.Load[1], sn.Load[2]))
			if sn.NCPU > 0 {
				kv(tr("核心"), fmt.Sprintf("%d", sn.NCPU))
			}
		})
	})
}

func (a *App) facts(c *ui.Context, tk *Tokens, sn monitor.Snapshot) {
	section(c, tk, tr("系统"), func() {
		rows := [][2]string{}
		if si := sn.Sysinfo; si != nil {
			rows = append(rows,
				[2]string{tr("系统"), si.OS.Name},
				[2]string{tr("内核"), si.Kernel},
				[2]string{tr("架构"), si.Arch},
				[2]string{"CPU", fmt.Sprintf("%s × %d", strings.TrimSpace(si.CPU.Model), si.CPU.Count)},
				[2]string{tr("虚拟化"), si.Virt},
				[2]string{tr("包管理"), si.Pkg},
			)
		}
		rows = append(rows,
			[2]string{tr("内存"), fmt.Sprintf("%s / %s", bytesH(sn.MemUsed), bytesH(sn.MemTotal))},
			[2]string{tr("磁盘"), fmt.Sprintf("%s / %s", bytesH(sn.DiskUsed), bytesH(sn.DiskTotal))},
		)
		if sn.Uptime > 0 {
			rows = append(rows, [2]string{tr("运行时间"), uptime(sn.Uptime)})
		}
		if !sn.LastSeen.IsZero() {
			rows = append(rows, [2]string{tr("最近采集"), sn.LastSeen.Format("15:04:05")})
		}
		ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
			for i, r := range rows {
				if r[1] == "" {
					continue
				}
				row := ui.Row(c.Key(r[0])).Padding(7, 10).Gap(10)
				if i > 0 {
					row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
				}
				row.Children(func() {
					ui.Text(c, r[0]).Width(64).Shrink(0).FontSize(12).TextColor(tk.Muted)
					ui.Text(c, r[1]).FontSize(12).Grow(1).MinWidth(0).Selectable()
				})
			}
		})
	})
}

func bytesH(n int64) string {
	f := float64(n)
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if f < 1024 || u == "TB" {
			if u == "B" {
				return fmt.Sprintf("%.0f %s", f, u)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
		f /= 1024
	}
	return ""
}
