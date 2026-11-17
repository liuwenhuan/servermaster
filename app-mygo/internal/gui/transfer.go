package gui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/portable"
	"github.com/vpsmaster/app-mygo/internal/sshconfig"
)

// xferState is the "导入与导出" page.
type xferState struct {
	// ssh config import wizard
	path   string
	hosts  []sshconfig.Host
	pick   map[string]*bool
	group  string
	exists map[string]bool
	sshErr string
	sshMsg string
	// config file
	fileMsg string
	fileErr string
	// export: the password the file is encrypted with, asked for twice
	expOpen       bool
	expPw, expPw2 string
	expBusy       bool
	// import of an encrypted file: waits here for its password
	impData []byte
	impName string
	impPw   string
	impBusy bool
	// what the running import is doing ("写入主机 3/12"), shown on the button instead of a bare "正在解密…"
	impStage string
	// credentials the keychain did not take; kept in memory until retried or dismissed
	pending     []portable.PendingSecret
	pendingBusy bool
}

func (s *settingsSheet) xfer() *xferState {
	if s.xf == nil {
		s.xf = &xferState{group: tr("导入"), pick: map[string]*bool{}, exists: map[string]bool{}}
	}
	return s.xf
}

// pickFile asks for a file to open; tests replace it. The dialog blocks, so it runs off the UI thread.
func (a *App) pickOpen(title string, done func(path string)) {
	if a.openDialog != nil {
		done(a.openDialog())
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.Win, Title: title,
			Filters: []mygo.FileFilter{{Name: tr("配置文件"), Extensions: []string{"vpsm", "json", "*"}}}})
		p := ""
		if err == nil && len(paths) > 0 {
			p = paths[0]
		}
		a.update(func() { done(p) })
	}()
}

func (a *App) pickSave(title, name string, done func(path string)) {
	if a.saveDialog != nil {
		done(a.saveDialog(name))
		return
	}
	go func() {
		p, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.Win, Title: title, DefaultPath: name,
			Filters: []mygo.FileFilter{{Name: tr("ServerMaster 配置"), Extensions: []string{"vpsm"}}}})
		if err != nil {
			p = ""
		}
		a.update(func() { done(p) })
	}()
}

// loadSSHConfig parses the file and marks the aliases that already exist.
func (a *App) loadSSHConfig(x *xferState, path string) {
	x.sshErr, x.sshMsg, x.path = "", "", path
	if err := files.CheckNotBackup(path); err != nil {
		x.hosts, x.sshErr = nil, err.Error()
		return
	}
	hosts, err := sshconfig.ParseFile(path)
	if err != nil {
		x.hosts, x.sshErr = nil, tr("读取失败：")+shortErr(err.Error())
		return
	}
	x.hosts, x.pick, x.exists = hosts, map[string]*bool{}, map[string]bool{}
	have := map[string]bool{}
	for _, s := range a.servers {
		have[s.Alias] = true
	}
	for _, h := range hosts {
		x.exists[h.Alias] = have[h.Alias]
		v := !have[h.Alias]
		x.pick[h.Alias] = &v
	}
	if len(hosts) == 0 {
		x.sshMsg = tr("这个文件里没有可导入的具体主机（通配符条目会被忽略）。")
	}
}

func (a *App) importPicked(x *xferState) {
	var sel []sshconfig.Host
	for _, h := range x.hosts {
		if p := x.pick[h.Alias]; p != nil && *p && !x.exists[h.Alias] {
			sel = append(sel, h)
		}
	}
	if len(sel) == 0 {
		x.sshErr = tr("请至少勾选一台")
		return
	}
	rep, err := a.Core.ImportSSHHosts(context.Background(), sel, strings.TrimSpace(x.group))
	if err != nil {
		x.sshErr = err.Error()
		return
	}
	if err := a.reloadServers(context.Background()); err != nil {
		x.sshErr = err.Error()
		return
	}
	x.sshErr = ""
	a.loadSSHConfig(x, x.path)
	x.sshMsg = fmt.Sprintf(tr("已导入 %d 台。使用密钥文件的按密钥登录，其余使用 ssh-agent。"), len(rep.Added))
}

func (a *App) pageTransfer(c *ui.Context, tk *Tokens) {
	x := a.settings.xfer()
	pageTitle(c, tk, tr("导入与导出"), tr("从 ~/.ssh/config 带入服务器，或在电脑之间搬配置。导出的文件用你设的密码加密，里面包含密码和私钥，请妥善保管。"))

	a.block(c, tk, tr("从 ~/.ssh/config 导入"), nil, func() {
		rowi(c, tk, "sshpath", tr("读取文件"), firstNonEmpty(x.path, sshconfig.DefaultPath()), func() {
			if accentButton(c, tk, tr("读取"), iRefresh).Clicked() {
				a.loadSSHConfig(x, firstNonEmpty(x.path, sshconfig.DefaultPath()))
			}
			if smallButton(c, tk, tr("选择文件…"), iFolder).Clicked() {
				a.pickOpen(tr("选择 SSH 配置文件"), func(p string) {
					if p != "" {
						a.loadSSHConfig(x, p)
					}
				})
			}
		})
		if len(x.hosts) > 0 {
			for _, h := range x.hosts {
				h := h
				rowCustom(c, tk, "h-"+h.Alias, func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						if x.exists[h.Alias] {
							ui.Text(c, h.Alias).FontWeight(600).TextColor(tk.Faint)
							pill(c, tr("已存在"), tk.Muted, tk.Sunken)
						} else {
							ui.Checkbox(c.Key("ck-"+h.Alias), x.pick[h.Alias], h.Alias)
						}
					})
					detail := fmt.Sprintf("%s@%s:%d", firstNonEmpty(h.User, "root"), h.HostName, h.Port)
					if h.IdentityFile != "" {
						detail += tr(" · 密钥")
					}
					if h.ProxyJump != "" {
						detail += tr(" · 经 ") + h.ProxyJump
					}
					ui.Text(c, detail).FontSize(11.5).TextColor(tk.Muted).Font(fontMono).SingleLine()
				}, nil)
			}
			rowi(c, tk, "grp", tr("放进分组"), tr("新服务器会放在这个分组里"), func() {
				ui.TextInput(c, &x.group).Width(130)
			})
			rowCustom(c, tk, "go", func() {}, func() {
				n := 0
				for _, h := range x.hosts {
					if p := x.pick[h.Alias]; p != nil && *p && !x.exists[h.Alias] {
						n++
					}
				}
				if accentButton(c, tk, fmt.Sprintf(tr("导入 %d 台"), n), iPlus).Clicked() {
					a.importPicked(x)
				}
			})
		}
	})
	errorBox(c, tk, x.sshErr)
	if x.sshMsg != "" {
		note(c, tk, x.sshMsg)
	}

	a.block(c, tk, tr("配置文件"), nil, func() {
		rowi(c, tk, "exp", tr("导出"), tr("服务器、分组、自定义指令、模型、设置，连同密码、私钥和 API Key，用你设的导出密码加密"), func() {
			if smallButton(c, tk, tr("导出…"), iSave).Clicked() {
				x.expOpen, x.fileErr, x.fileMsg = !x.expOpen, "", ""
			}
		})
		if x.expOpen {
			a.pguiExportOptions(c, tk)
			rowi(c, tk, "expnote", "", tr("导出密码只用来加密这个文件，应用不保存它。忘记后文件里的密码和私钥无法找回；换电脑导入时要输入同一个密码。"), nil)
			fieldRowPad(c, tk, tr("导出密码"), fmt.Sprintf(tr("至少 %d 位"), portable.MinPasswordLen), func() { ui.TextInput(c, &x.expPw).Password() })
			fieldRowPad(c, tk, tr("再输一次"), "", func() { ui.TextInput(c, &x.expPw2).Password() })
			rowCustom(c, tk, "expgo", func() {}, func() {
				if smallButton(c, tk, tr("取消"), nil).Clicked() {
					x.expOpen, x.expPw, x.expPw2 = false, "", ""
				}
				label := tr("选择位置并导出")
				if x.expBusy {
					label = tr("正在加密…")
				}
				if accentButton(c, tk, label, iSave).Clicked() && !x.expBusy {
					a.exportConfig(x)
				}
			})
		}
		rowi(c, tk, "imp", tr("导入"), tr("按别名合并：同名服务器更新，其余新增。加密的文件要输入导出密码，其中的密码、私钥会一并恢复"), func() {
			if smallButton(c, tk, tr("选择文件…"), iFolder).Clicked() {
				a.importConfig(x)
			}
		})
		if x.impData != nil {
			rowi(c, tk, "impnote", "", tr("「")+x.impName+tr("」已加密，请输入导出时设置的密码。"), nil)
			fieldRowPad(c, tk, tr("导出密码"), "", func() { ui.TextInput(c, &x.impPw).Password() })
			rowCustom(c, tk, "impgo", func() {}, func() {
				if smallButton(c, tk, tr("取消"), nil).Clicked() {
					x.impData, x.impPw = nil, ""
				}
				label := tr("解密并导入")
				if x.impBusy {
					label = firstNonEmpty(x.impStage, tr("正在解密…"))
				}
				if accentButton(c, tk, label, iCheck).Clicked() && !x.impBusy {
					a.importSealed(x)
				}
			})
		}
	})
	errorBox(c, tk, x.fileErr)
	if x.fileMsg != "" {
		note(c, tk, x.fileMsg)
	}
	a.pendingBlock(c, tk, x)
	a.pguiBackupBlock(c, tk, x) // the plug-ins and commands of a backup, to pick from
}

// fieldRowPad is a labelled input inside a settings block.
func fieldRowPad(c *ui.Context, tk *Tokens, label, hint string, build func()) {
	ui.Column(c.Key("fp-"+label)).Gap(5).Padding(8, 12).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		ui.Text(c, label).FontSize(12).FontWeight(600).TextColor(tk.Muted)
		build()
		if hint != "" {
			ui.Text(c, hint).FontSize(11.5).TextColor(tk.Faint)
		}
	})
}

func note(c *ui.Context, tk *Tokens, msg string) {
	ui.Text(c, msg).FontSize(12.5).TextColor(tk.OK).Padding(8, 10).Radius(8).Background(tk.OKWeak).Selectable()
}

func (a *App) exportConfig(x *xferState) {
	x.fileMsg, x.fileErr = "", ""
	if len([]rune(x.expPw)) < portable.MinPasswordLen {
		x.fileErr = fmt.Sprintf(tr("导出密码至少 %d 位"), portable.MinPasswordLen)
		return
	}
	if x.expPw != x.expPw2 {
		x.fileErr = tr("两次输入的导出密码不一致")
		return
	}
	name := "servermaster-" + time.Now().Format("20060102") + ".vpsm"
	a.pickSave(tr("导出配置"), name, func(p string) {
		if p == "" {
			return
		}
		pw := x.expPw
		x.expBusy = true
		if a.pguiExport(x, pw, p) { // the plug-in manager builds the file: plug-ins and commands as chosen
			return
		}
		go func() { // the key derivation takes a moment
			data, cfg, err := portable.ExportSecure(context.Background(), a.Core.Store, a.coreSecrets(), pw)
			if err == nil {
				err = os.WriteFile(p, data, 0o600)
			}
			a.update(func() {
				x.expBusy = false
				if err != nil {
					x.fileErr = tr("导出失败：") + shortErr(err.Error())
					return
				}
				x.expOpen, x.expPw, x.expPw2 = false, "", ""
				x.fileMsg = fmt.Sprintf(tr("已导出 %d 台服务器和 %d 项密码/密钥到 %s（已加密）"), len(cfg.Servers), cfg.Secrets.Count(), p)
			})
		}()
	})
}

// coreSecrets is the keychain, or nil when there is none.
func (a *App) coreSecrets() core.Secrets {
	if a.Secrets == nil {
		return nil
	}
	return a.Secrets
}

// importKeychainTimeout bounds each keychain call of an import (a locked keyring waits for an unlock dialog).
var importKeychainTimeout = 10 * time.Second

// keyDir is where private keys that came with an import are written when this machine does not have them.
func keyDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "servermaster", "keys")
}

func (a *App) importConfig(x *xferState) {
	a.pickOpen(tr("选择配置文件"), func(p string) {
		if p == "" {
			return
		}
		x.fileMsg, x.fileErr, x.impData, x.impPw = "", "", nil, ""
		data, err := os.ReadFile(p)
		if err != nil {
			x.fileErr = tr("导入失败：") + shortErr(err.Error())
			return
		}
		if portable.IsSealed(data) {
			x.impData, x.impName = data, filepath.Base(p)
			return
		}
		if !a.pguiBackupStart(x, data, "", func() { a.finishImport(x, data, "") }) { // plug-ins and commands to pick from
			a.finishImport(x, data, "")
		}
	})
}

// importSealed opens the encrypted file waiting in x with the typed password.
func (a *App) importSealed(x *xferState) {
	x.fileErr = ""
	if x.impPw == "" {
		x.fileErr = tr("请输入导出密码")
		return
	}
	data, pw := x.impData, x.impPw
	if a.pguiBackupStart(x, data, pw, func() { a.importSealedNow(x, data, pw) }) {
		return
	}
	a.importSealedNow(x, data, pw)
}

func (a *App) importSealedNow(x *xferState, data []byte, pw string) {
	x.impBusy, x.impStage = true, tr("正在解密…")
	go func() {
		progress := func(stage string, done, total int) {
			s := stage
			if total > 1 {
				s = fmt.Sprintf("%s %d/%d", stage, done, total)
			}
			a.update(func() { x.impStage = s + "…" })
		}
		rep, err := portable.ImportFile(context.Background(), a.Core.Store, data, pw, portable.ImportOptions{Secrets: a.coreSecrets(), KeyDir: keyDir(), Progress: progress, KeychainTimeout: importKeychainTimeout})
		a.update(func() {
			x.impBusy, x.impStage = false, ""
			if err != nil {
				x.fileErr = tr("导入失败：") + shortErr(err.Error()) // a wrong password keeps the file waiting
				return
			}
			x.impData, x.impPw = nil, ""
			a.afterImport(x, rep)
		})
	}()
}

func (a *App) finishImport(x *xferState, data []byte, pw string) {
	rep, err := portable.ImportFile(context.Background(), a.Core.Store, data, pw, portable.ImportOptions{Secrets: a.coreSecrets(), KeyDir: keyDir()})
	if err != nil {
		x.fileErr = tr("导入失败：") + shortErr(err.Error())
		return
	}
	a.afterImport(x, rep)
}

func (a *App) afterImport(x *xferState, rep portable.Report) {
	if err := a.reloadServers(context.Background()); err != nil {
		x.fileErr = err.Error()
		return
	}
	a.Core.CredentialsChanged()
	a.loadPrefs()
	if a.settings != nil {
		a.settings.tpl, a.settings.hist = nil, nil
	}
	x.pending = rep.Pending
	msg := fmt.Sprintf(tr("新增 %d 台、更新 %d 台服务器，%d 个自定义指令，%d 个模型。"), len(rep.ServersAdded), len(rep.ServersUpdated), len(rep.TemplatesSaved),
		len(rep.ProvidersAdded)+len(rep.ProvidersUpdated))
	if n := len(rep.PluginsRestored); n > 0 {
		msg += fmt.Sprintf(tr("已装入 %d 个插件（未启用）。"), n)
	}
	if rep.SecretsRestored > 0 {
		msg += fmt.Sprintf(tr("已恢复 %d 项密码/密钥。"), rep.SecretsRestored)
	}
	if len(rep.ServersAdded)+len(rep.ServersUpdated)+len(rep.TemplatesSaved)+len(rep.ProvidersAdded)+len(rep.ProvidersUpdated)+len(rep.PluginsRestored)+rep.SecretsRestored == 0 {
		if len(rep.Warnings) == 0 {
			msg += tr("文件里的内容这台电脑上都已有，没有需要导入的新内容。")
		} else {
			msg += tr("没有导入任何内容，原因见下。")
		}
	}
	if len(rep.Warnings) > 0 {
		msg += tr("\n跳过：") + strings.Join(rep.Warnings, tr("；"))
	}
	x.fileMsg = msg
}

// pendingBlock lists the credentials of the last import that the keychain did not take, with a retry.
func (a *App) pendingBlock(c *ui.Context, tk *Tokens, x *xferState) {
	if len(x.pending) == 0 {
		return
	}
	a.block(c, tk, fmt.Sprintf(tr("%d 项密码/私钥没有写入"), len(x.pending)), nil, func() {
		rowi(c, tk, "pend-note", "", tr("这些服务器已导入，但连接时会因缺少密码或私钥而失败。系统钥匙串可能被锁定（请先解锁登录钥匙环），解锁后点「重试写入」。数据只保留在内存里，关闭本提示或退出程序后就没有了；之后可在服务器设置里手动填写。"), nil)
		for i, p := range x.pending {
			if i >= 8 {
				rowi(c, tk, "pend-more", "", fmt.Sprintf(tr("…还有 %d 项"), len(x.pending)-8), nil)
				break
			}
			rowi(c, tk, fmt.Sprintf("pend-%d", i), p.Label, p.Reason, nil)
		}
		rowCustom(c, tk, "pend-go", func() {}, func() {
			if smallButton(c, tk, tr("放弃并关闭"), nil).Clicked() && !x.pendingBusy {
				x.pending = nil
			}
			label := tr("重试写入")
			if x.pendingBusy {
				label = tr("正在写入…")
			}
			if accentButton(c, tk, label, iCheck).Clicked() && !x.pendingBusy {
				a.retryPending(x)
			}
		})
	})
}

func (a *App) retryPending(x *xferState) {
	x.pendingBusy = true
	list, sec := x.pending, a.coreSecrets()
	go func() {
		n, left := portable.RetryPending(list, sec, 20*time.Second)
		a.update(func() {
			x.pendingBusy = false
			x.pending = left
			if err := a.reloadServers(context.Background()); err != nil {
				x.fileErr = err.Error()
			}
			a.Core.CredentialsChanged() // the servers that waited for their credentials connect now
			x.fileMsg = fmt.Sprintf(tr("已写入 %d 项，还有 %d 项没有写入。"), n, len(left))
		})
	}()
}
