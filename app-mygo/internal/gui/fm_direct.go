package gui

// The copy method question of the file window (spec/design/file-manager.md「服务器直连」): a copy between two servers
// asks how to send it. Streaming through this computer is the default and always possible; "server direct" is offered
// when fs.direct_check says the source can send it itself, and only after the user agrees, for this copy, that an SSH
// agent with the destination's key is forwarded to the source.

import (
	"context"
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// fmCopyAsk is the open copy method question.
type fmCopyAsk struct {
	srcHost, dstHost string // host ids
	srcName, dstName string
	count            int
	dstDir           string
	mode             string // "stream" or "direct"
	consent          bool
	checking         bool
	avail            bool
	why, tool        string
	ok               func(direct bool)
}

// fmDirectCache keeps a check for a while (the dialog is opened again for the next copy between the same two hosts).
type fmDirectResult struct {
	at        time.Time
	avail     bool
	why, tool string
}

const fmDirectTTL = 2 * time.Minute

// askCopyMode opens the question; ok runs on the UI thread with the choice.
func (fw *fmWin) askCopyMode(src, dst *fmPane, count int, ok func(direct bool)) {
	a := fw.app
	q := &fmCopyAsk{srcHost: src.host, dstHost: dst.host, srcName: a.fmAlias(src.host), dstName: a.fmAlias(dst.host), count: count,
		dstDir: dst.path, mode: "stream", ok: ok}
	fw.copyAsk = q
	key := src.host + "\x00" + dst.host
	if r, hit := fw.directCache[key]; hit && time.Since(r.at) < fmDirectTTL {
		q.avail, q.why, q.tool = r.avail, r.why, r.tool
		return
	}
	q.checking = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		out, err := a.fmCall(ctx, actions.Caller{Source: "gui"}, "fs.direct_check", map[string]any{"server": q.srcName, "to_server": q.dstName})
		r := fmDirectResult{at: time.Now()}
		if err != nil {
			r.why = fmt.Sprintf(tr("检查失败：%s"), fmErrText(err))
		} else {
			r.avail, _ = out["available"].(bool)
			r.why, _ = out["reason"].(string)
			r.tool, _ = out["tool"].(string)
		}
		fw.update(func() {
			if fw.directCache == nil {
				fw.directCache = map[string]fmDirectResult{}
			}
			if err == nil {
				fw.directCache[key] = r
			}
			q.checking, q.avail, q.why, q.tool = false, r.avail, r.why, r.tool
		})
	}()
}

// copyModeDialog draws the question.
func (fw *fmWin) copyModeDialog(c *ui.Context, tk *Tokens, w float32) {
	q := fw.copyAsk
	done := func(direct bool) {
		fw.copyAsk = nil
		if q.ok != nil {
			q.ok(direct)
		}
	}
	ready := q.mode == "stream" || q.avail && q.consent
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			fw.copyAsk = nil
			return
		}
		if back.OverlayShortcut(0, ui.KeyEnter) && ready {
			done(q.mode == "direct")
			return
		}
		back.Children(func() {
			fw.claimBack(c)
			fw.app.dialogSurface(ui.Column(c.Key("fm-copymode")).Width(min(480, w-32)).Radius(14), tk).Border(1, tk.Line).Padding(18).Gap(12).
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				ui.Text(c, fmt.Sprintf(tr("复制到 %s"), q.dstName)).FontWeight(650).FontSize(15)
				what := fmt.Sprintf(tr("%d 项"), q.count)
				ui.Text(c, fmt.Sprintf(tr("从 %s 复制 %s 到 %s 的 %s"), q.srcName, what, q.dstName, q.dstDir)).FontSize(12.5).Wrap().Selectable()
				fw.copyModeOption(c, tk, q, "stream", tr("经本机中转（默认）"),
					tr("数据经这台电脑的内存直接转发，不写入本机磁盘；两台主机之间不需要能互相连通。"), true)
				sub := ""
				switch {
				case q.checking:
					sub = fmt.Sprintf(tr("正在检查 %s 能否直接连到 %s…"), q.srcName, q.dstName)
				case q.avail:
					sub = fmt.Sprintf(tr("%s 用 %s 直接发给 %s，数据不经过本机，通常更快。"), q.srcName, q.tool, q.dstName)
				default:
					sub = q.why
				}
				fw.copyModeOption(c, tk, q, "direct", tr("服务器直连（更快）"), sub, q.avail && !q.checking)
				if q.mode == "direct" && q.avail {
					ui.Column(c.Key("fm-cm-consent")).Gap(8).Padding(10, 12, 10, 12).Radius(10).Background(tk.Sunken).Children(func() {
						ui.Checkbox(c.Key("fm-cm-agree"), &q.consent, fmt.Sprintf(tr("本次传输临时把 SSH agent 转发给 %s"), q.srcName)).FontSize(12.5)
						ui.Row(c).Gap(6).AlignItems(ui.Start).Children(func() {
							ui.Icon(c, iInfo).FontSize(13).TextColor(tk.Warn).Margin(2, 0, 0, 0)
							ui.Text(c, fmt.Sprintf(tr("传输期间 %s 上的 root 可以借用转发的 agent 登录 %s。转发的只有 %s 这一把密钥，最多使用 2 次，传输结束立即关闭。不信任 %s 时请用「经本机中转」。"),
								q.srcName, q.dstName, q.dstName, q.srcName)).FontSize(12).TextColor(tk.Muted).Wrap().Grow(1).Basis(0)
						})
					})
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					if smallButton(c, tk, tr("取消"), nil).Clicked() {
						fw.copyAsk = nil
					}
					b := accentButton(c, tk, tr("复制"), nil)
					if !ready {
						b.Disabled(true).Opacity(0.5)
					}
					if b.Clicked() && ready {
						done(q.mode == "direct")
					}
				})
			})
		})
	})
}

// copyModeOption is one choice: a radio with a line under it; a choice that cannot be made is greyed with the reason.
func (fw *fmWin) copyModeOption(c *ui.Context, tk *Tokens, q *fmCopyAsk, mode, label, sub string, enabled bool) {
	box := ui.Row(c.Key("fm-cm-"+mode)).Gap(10).Padding(10, 12, 10, 12).Radius(10).Border(1, tk.Line).AlignItems(ui.Start)
	if q.mode == mode {
		box.Border(1, tk.Accent).Background(tk.AccentWeak)
	}
	if !enabled {
		box.Opacity(0.6)
	}
	box.Children(func() {
		r := ui.Radio(c.Key("fm-cm-r-"+mode), &q.mode, mode, "").Margin(1, 0, 0, 0)
		if !enabled {
			r.Disabled(true)
			if q.mode == mode {
				q.mode = "stream"
			}
		}
		ui.Column(c).Gap(3).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, label).FontWeight(600).FontSize(13)
			col := tk.Muted
			if !enabled && !q.checking && mode == "direct" {
				col = tk.Warn
			}
			if sub != "" {
				ui.Text(c, sub).FontSize(12).TextColor(col).Wrap()
			}
		})
	})
	if enabled && box.Clicked() {
		q.mode = mode
	}
}
