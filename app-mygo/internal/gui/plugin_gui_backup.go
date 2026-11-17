package gui

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The plug-in parts of 导入与导出: what an export may contain (plug-ins with their settings, custom commands) and,
// when a backup is imported, the preview that lets the user pick plug-in by plug-in and command by command.

// pguiBackup is the choice made over a backup that holds plug-ins or custom commands.
type pguiBackup struct {
	data []byte
	pw   string
	name string
	prev pguiBackupPreview

	restore map[string]*bool // by plug-in id
	cfg     map[string]*bool
	over    map[string]*bool // replace the tokens this machine already has
	cmdOn   map[string]*bool
	cmdAns  map[string]*int // by command id: index into pguiCmdAnswers
	busy    bool
	err     string
}

var pguiCmdAnswers = []string{pguiCmdOverwrite, pguiCmdSkip, pguiCmdRename}

// pguiExportDefaults: both parts are in an export unless the user takes them out.
func (a *App) pguiOpts() *pguiBackupOpts {
	if !a.pg.optsSet {
		a.pg.opts, a.pg.optsSet = pguiBackupOpts{Plugins: true, Commands: true, Secrets: true}, true
	}
	return &a.pg.opts
}

// pguiExportOptions are the rows of the export area that say what goes into the file.
func (a *App) pguiExportOptions(c *ui.Context, tk *Tokens) {
	if a.plugAPI() == nil {
		return
	}
	o := a.pguiOpts()
	rowCustom(c, tk, "pg-xo", func() {
		ui.Text(c, tr("文件里包含")).FontSize(12).FontWeight(600).TextColor(tk.Muted)
		ui.Checkbox(c.Key("pg-xo-plug"), &o.Plugins, tr("插件及其配置"))
		if o.Plugins {
			ui.Switch(c.Key("pg-xo-sec"), &o.Secrets).Label(tr("连同插件的密钥一起加密带出"))
			if o.Secrets {
				ui.Text(c, tr("密钥只在加密的导出文件里；不加密的导出不会包含插件密钥。")).FontSize(11.5).TextColor(tk.Faint)
			} else {
				ui.Text(c, tr("插件密钥不会包含，换电脑后要重新填。")).FontSize(11.5).TextColor(tk.Faint)
			}
		}
	}, nil)
}

// pguiExport writes the export file through the plug-in manager and reports true; false when there is no manager (the
// caller then exports the old way).
func (a *App) pguiExport(x *xferState, pw, path string) bool {
	b := a.plugAPI()
	if b == nil {
		return false
	}
	opts := *a.pguiOpts()
	var data []byte
	var err error
	a.pguiGo(func() {
		if data, err = b.PluginBackupExport(opts, pw); err == nil {
			err = os.WriteFile(path, data, 0o600)
		}
	}, func() {
		x.expBusy = false
		if err != nil {
			x.fileErr = tr("导出失败：") + shortErr(err.Error())
			return
		}
		x.expOpen, x.expPw, x.expPw2 = false, "", ""
		x.fileMsg = fmt.Sprintf(tr("已导出到 %s（已加密）"), path)
		switch {
		case opts.Plugins && opts.Secrets:
			x.fileMsg += tr("，含插件及其配置和密钥")
		case opts.Plugins:
			x.fileMsg += tr("，含插件及其配置，不含插件密钥")
		}
	})
	return true
}

// pguiBackupStart reads the plug-ins and commands a backup holds. When there is something to choose from it
// opens the choice and returns true; fallback runs when the backup has neither (the ordinary import then goes on).
// With no manager it returns false at once.
func (a *App) pguiBackupStart(x *xferState, data []byte, pw string, fallback func()) bool {
	b := a.plugAPI()
	if b == nil {
		return false
	}
	x.impBusy = true
	var prev pguiBackupPreview
	var err error
	a.pguiGo(func() { prev, err = b.PluginBackupPreview(data, pw) }, func() {
		x.impBusy = false
		if err != nil {
			x.fileErr = tr("导入失败：") + shortErr(err.Error()) // a wrong password keeps the file waiting
			return
		}
		if len(prev.Plugins) == 0 && len(prev.Commands) == 0 {
			fallback()
			return
		}
		bk := &pguiBackup{data: data, pw: pw, name: firstNonEmpty(x.impName, tr("备份")), prev: prev,
			restore: map[string]*bool{}, cfg: map[string]*bool{}, over: map[string]*bool{}, cmdOn: map[string]*bool{}, cmdAns: map[string]*int{}}
		for _, p := range prev.Plugins {
			r, cf := true, p.HasConfig
			bk.restore[p.ID], bk.cfg[p.ID] = &r, &cf
			ov := false
			bk.over[p.ID] = &ov
		}
		for _, cm := range prev.Commands {
			on, ans := true, 0
			if cm.Conflict && !cm.Builtin {
				on, ans = true, 1 // an existing command is kept unless the user says otherwise
			}
			bk.cmdOn[cm.ID], bk.cmdAns[cm.ID] = &on, &ans
		}
		a.pg.bk = bk
		x.impData, x.impPw = nil, ""
	})
	return true
}

// overwriteCount is how many plug-ins will have their tokens on this machine replaced.
func (b *pguiBackup) overwriteCount() int {
	n := 0
	for _, p := range b.prev.Plugins {
		if *b.restore[p.ID] && *b.cfg[p.ID] && *b.over[p.ID] && p.LocalSecrets && p.HasSecrets {
			n++
		}
	}
	return n
}

func (b *pguiBackup) selection() pguiBackupSel {
	sel := pguiBackupSel{Plugins: map[string]pguiBackupPick{}, Commands: map[string]string{}, Trusted: map[string]bool{}}
	for _, p := range b.prev.Plugins {
		if *b.restore[p.ID] {
			sel.Plugins[p.ID] = pguiBackupPick{Restore: true, Config: *b.cfg[p.ID] && (p.HasConfig || p.HasSecrets), OverwriteSecrets: *b.over[p.ID] && p.LocalSecrets && p.HasSecrets}
		}
	}
	for _, cm := range b.prev.Commands {
		if !*b.cmdOn[cm.ID] {
			continue
		}
		if cm.Conflict {
			if cm.Builtin { // a built-in is never overwritten: the two answers are "keep" and "rename"
				sel.Commands[cm.ID] = []string{pguiCmdSkip, pguiCmdRename}[*b.cmdAns[cm.ID]]
			} else {
				sel.Commands[cm.ID] = pguiCmdAnswers[*b.cmdAns[cm.ID]]
			}
		} else {
			sel.Commands[cm.ID] = "import"
		}
	}
	return sel
}

// pguiBackupApply asks about dangerous plug-ins, then restores.
func (a *App) pguiBackupApply(x *xferState, bk *pguiBackup) {
	sel := bk.selection()
	var danger []string
	for _, p := range bk.prev.Plugins {
		if p.Dangerous && *bk.restore[p.ID] {
			danger = append(danger, p.Name)
		}
	}
	run := func() { a.pguiBackupRun(x, bk, sel) }
	if len(danger) > 0 {
		a.pguiAskRisk(&pguiRisk{title: tr("恢复含第三方代码的插件？"),
			body: fmt.Sprintf(tr("备份里的这些插件会运行代码：%s。"), strings.Join(danger, tr("、"))) + "\n\n" + pguiDangerText() +
				"\n\n" + tr("恢复后它们是「待启用」，启用时还会再问一次。"),
			tick: tr("我已了解风险并信任这个备份"), yes: tr("确认恢复"), onYes: func() {
				for _, p := range bk.prev.Plugins {
					if p.Dangerous && *bk.restore[p.ID] {
						sel.Trusted[p.ID] = true
					}
				}
				run()
			}})
		return
	}
	run()
}

func (a *App) pguiBackupRun(x *xferState, bk *pguiBackup, sel pguiBackupSel) {
	b := a.plugAPI()
	bk.busy, bk.err = true, ""
	var res pguiBackupResult
	var err error
	a.pguiGo(func() { res, err = b.PluginBackupApply(bk.data, bk.pw, sel) }, func() {
		bk.busy = false
		if a.pg.bk != bk {
			return
		}
		if err != nil {
			bk.err = tr("导入失败：") + shortErr(err.Error())
			return
		}
		a.pg.bk = nil
		x.fileErr = ""
		if e := a.reloadServers(context.Background()); e != nil {
			x.fileErr = e.Error()
		}
		a.Core.CredentialsChanged()
		a.loadPrefs()
		if a.settings != nil {
			a.settings.tpl, a.settings.hist = nil, nil
			if pg, ok := a.settingsPguiPage(); ok {
				pg.reload(a)
			}
		}
		x.pending = res.Pending
		msg := res.Message
		if len(res.Warnings) > 0 {
			msg += tr("\n跳过：") + strings.Join(res.Warnings, tr("；"))
		}
		x.fileMsg = msg
	})
}

// pguiBackupBlock is the choice over a backup's plug-ins and commands, shown in the page 导入与导出.
func (a *App) pguiBackupBlock(c *ui.Context, tk *Tokens, x *xferState) {
	bk := a.pg.bk
	if bk == nil {
		return
	}
	a.block(c, tk, fmt.Sprintf(tr("选择要导入的内容 · %s"), bk.name), nil, func() {
		rowi(c, tk, "pg-bk-note", "", tr("服务器、分组、模型和设置照常按别名合并。下面是备份里的插件和自定义指令，只导入你勾选的。"), nil)
		if len(bk.prev.Plugins) > 0 {
			rowCustom(c, tk, "pg-bk-ph", func() {
				ui.Text(c, tr("插件")).FontSize(12).FontWeight(650).TextColor(tk.Muted)
			}, nil)
		}
		for _, p := range bk.prev.Plugins {
			p := p
			rowCustom(c, tk, "pg-bk-p-"+p.ID, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					name := p.Name
					if p.ConfigOnly {
						name = fmt.Sprintf(tr("%s（官方插件，仅恢复配置）"), p.Name)
					}
					ui.Checkbox(c.Key("pg-bk-r-"+p.ID), bk.restore[p.ID], name)
					ui.Text(c, "v"+p.Version).FontSize(11.5).TextColor(tk.Faint)
					if p.Dangerous {
						pill(c, tr("危险"), tk.Bad, tk.BadWeak)
					}
					if p.Installed != "" {
						pill(c, fmt.Sprintf(tr("已装 v%s"), p.Installed), tk.Muted, tk.Sunken)
					}
				})
				if p.ConfigOnly && *bk.restore[p.ID] {
					if p.HasSecrets {
						ui.Checkbox(c.Key("pg-bk-c-"+p.ID), bk.cfg[p.ID], tr("同时恢复它的密钥"))
					}
					ui.Text(c, tr("恢复后插件仍是停用状态，启用由你来做。")).FontSize(11).TextColor(tk.Faint)
				} else if p.HasConfig && *bk.restore[p.ID] {
					lbl := tr("同时恢复它的配置")
					if p.HasSecrets {
						lbl = tr("同时恢复它的配置和密钥")
					}
					ui.Checkbox(c.Key("pg-bk-c-"+p.ID), bk.cfg[p.ID], lbl)
				} else if p.HasConfig {
					ui.Text(c, tr("不恢复这个插件时，它的配置也不会恢复。")).FontSize(11).TextColor(tk.Faint)
				} else {
					ui.Text(c, tr("备份里没有它的配置。")).FontSize(11).TextColor(tk.Faint)
				}
				if p.HasSecrets && p.LocalSecrets && *bk.restore[p.ID] && *bk.cfg[p.ID] {
					ui.Checkbox(c.Key("pg-bk-o-"+p.ID), bk.over[p.ID], tr("覆盖本机已有的令牌"))
					if *bk.over[p.ID] {
						ui.Text(c, tr("备份里的令牌会替换本机现有的令牌。")).FontSize(11).TextColor(tk.Bad)
					} else {
						ui.Text(c, tr("本机已有令牌的位置默认保留，只补上缺的。")).FontSize(11).TextColor(tk.Faint)
					}
				}
				if p.Dangerous && *bk.restore[p.ID] {
					ui.Text(c, tr("会运行代码：恢复前会再确认一次。")).FontSize(11).TextColor(tk.Bad)
				}
			}, nil)
		}
		if len(bk.prev.Commands) > 0 {
			rowCustom(c, tk, "pg-bk-ch", func() {
				ui.Text(c, tr("自定义指令")).FontSize(12).FontWeight(650).TextColor(tk.Muted)
			}, nil)
		}
		for _, cm := range bk.prev.Commands {
			cm := cm
			rowCustom(c, tk, "pg-bk-m-"+cm.ID, func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Checkbox(c.Key("pg-bk-mc-"+cm.ID), bk.cmdOn[cm.ID], cm.Name)
					if cm.Group != "" {
						ui.Text(c, cm.Group).FontSize(11.5).TextColor(tk.Faint)
					}
					if cm.Conflict {
						pill(c, tr("同名已存在"), tk.Warn, tk.WarnWeak)
					}
				})
				if cm.Conflict && *bk.cmdOn[cm.ID] {
					if cm.Builtin {
						ui.Segmented(c.Key("pg-bk-ma-"+cm.ID), bk.cmdAns[cm.ID], tr("保留原来的"), tr("改名导入"))
						ui.Text(c, tr("内置指令不能被覆盖，只能保留原来的或改名导入。")).FontSize(11.5).TextColor(tk.Faint)
					} else {
						ui.Segmented(c.Key("pg-bk-ma-"+cm.ID), bk.cmdAns[cm.ID], tr("覆盖"), tr("保留原来的"), tr("改名导入"))
					}
				}
			}, nil)
		}
		if n := bk.overwriteCount(); n > 0 {
			rowi(c, tk, "pg-bk-ow", "", fmt.Sprintf(tr("将覆盖 %d 个插件的令牌"), n), nil)
		}
		rowCustom(c, tk, "pg-bk-go", func() {}, func() {
			if smallButton(c, tk, tr("取消"), nil).Clicked() && !bk.busy {
				a.pg.bk = nil
			}
			label := tr("导入所选")
			if bk.busy {
				label = tr("正在导入…")
			}
			if accentButton(c, tk, label, iCheck).Clicked() && !bk.busy {
				a.pguiBackupApply(x, bk)
			}
		})
	})
	errorBox(c, tk, bk.err)
}
