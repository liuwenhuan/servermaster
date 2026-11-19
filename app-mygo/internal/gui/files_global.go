package gui

import (
	"context"
	"fmt"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// pickOpenMulti asks for files to attach; tests answer through openDialog. The dialog blocks, so it runs off the UI thread.
func (a *App) pickOpenMulti(title string, done func(paths []string)) {
	if a.openDialog != nil {
		if p := a.openDialog(); p != "" {
			done([]string{p})
		}
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.Win, Title: title, Multiple: true})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() { done(paths) })
	}()
}

// pickSaveAny asks where to save a file of any kind; tests answer through saveDialog.
func (a *App) pickSaveAny(title, name string, done func(path string)) {
	if a.saveDialog != nil {
		done(a.saveDialog(name))
		return
	}
	go func() {
		p, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.Win, Title: title, DefaultPath: name})
		if err != nil {
			p = ""
		}
		a.update(func() { done(p) })
	}()
}

// fgDropBar is the light strip that asks what to do with files dropped on the main window (design 3.6).
type fgDropBar struct {
	paths []string
	probe []fgProbe
	busy  bool
	msg   string // the result of an import
	err   string
}

// fgDropped handles files dropped on a blank place of the main window.
func (a *App) fgDropped(paths []string) {
	if a.denyView() {
		return
	}
	fb := a.fileAPI()
	if fb == nil || len(paths) == 0 {
		return
	}
	b := &fgDropBar{paths: paths}
	for _, p := range paths {
		b.probe = append(b.probe, fb.Probe(p))
	}
	a.fgd = b
}

// fgImportable is the one file the bar can import, when that is what was dropped.
func (b *fgDropBar) importable() (fgProbe, string, bool) {
	if len(b.paths) != 1 || b.probe[0].Import == fgImpNone {
		return fgProbe{}, "", false
	}
	return b.probe[0], b.paths[0], true
}

func fgImportQuestion(kind fgImport) (ask, yes string) {
	switch kind {
	case fgImpSSH:
		return tr("这是 SSH 配置，导入其中的主机吗？"), tr("导入主机")
	case fgImpHosts:
		return tr("这是主机清单，导入其中的主机吗？"), tr("导入主机")
	case fgImpBackup:
		return tr("这是备份文件，导入吗？"), tr("导入备份")
	case fgImpCmd:
		return tr("这是指令，添加吗？"), tr("添加指令")
	case fgImpBill:
		return tr("这是账单，导入费用吗？"), tr("导入账单")
	}
	return "", ""
}

// fgDropBarView shows the strip above the status bar.
func (a *App) fgDropBarView(c *ui.Context, tk *Tokens, w float32) {
	b := a.fgd
	if b == nil {
		return
	}
	ui.Overlay(c, func() {
		ui.Row(c.Key("fgbar")).Absolute().Left(0).Right(0).Bottom(a.safeBottom + statusBarHeight + 12).Justify(ui.Center).PassThrough().Children(func() {
			card := a.surface(ui.Row(c.Key("fgbarcard")).Gap(10).Padding(9, 12).Radius(11), tk).Border(1, tk.Line).
				Shadow(0, 6, 22, -4, ui.RGBA(0, 0, 0, 0.25)).AlignItems(ui.Center).Wrap().MaxWidth(min(w-24, 640))
			card.Children(func() {
				ui.Icon(c, fgIClip).FontSize(16).TextColor(tk.Accent).Shrink(0)
				switch {
				case b.msg != "":
					ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK)
					ui.Text(c, b.msg).FontSize(12.5).Shrink(1).MinWidth(0)
					if smallButton(c, tk, tr("好"), nil).Clicked() {
						a.fgd = nil
					}
					return
				case b.busy:
					ui.Spinner(c).Size(14, 14)
					ui.Text(c, tr("正在导入…")).FontSize(12.5)
					return
				}
				if len(b.probe) == 1 && b.probe[0].Hard {
					// a private key: never offered to the assistant, never sent to a model
					ui.Column(c).Gap(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, igPrecheck(b.probe[0])).FontSize(12.5).FontWeight(600)
						ui.Text(c, fgEscName(b.probe[0].Name)).FontSize(11).TextColor(tk.Muted).SingleLine()
					})
					if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
						a.fgd = nil
					}
					return
				}
				if p, path, ok := b.importable(); ok {
					ask, yes := fgImportQuestion(p.Import)
					bad := igPrecheck(p)
					ui.Column(c).Gap(1).Shrink(1).MinWidth(0).Children(func() {
						ui.Text(c, ask).FontSize(12.5).FontWeight(600)
						ui.Text(c, fgEscName(p.Name)).FontSize(11).TextColor(tk.Muted).SingleLine()
						if bad != "" {
							ui.Text(c, bad).FontSize(11.5).TextColor(tk.Bad)
						}
					})
					if bad == "" && accentButton(c, tk, yes, nil).Height(28).Clicked() {
						a.igFromBar(b, p.Import, path)
						return
					}
				} else {
					text := fmt.Sprintf(tr("在 AI助手里打开「%s」吗？"), fgEscName(b.probe[0].Name))
					if len(b.paths) > 1 {
						text = fmt.Sprintf(tr("在 AI助手里打开这 %d 个文件吗？"), len(b.paths))
					}
					ui.Text(c, text).FontSize(12.5).FontWeight(600).Shrink(1).MinWidth(0)
				}
				open := smallButton(c, tk, tr("在助手里打开"), iChat).Height(28)
				if open.Clicked() {
					a.fgd = nil
					a.fgOpenInAssistant(assistant.Scope{Kind: assistant.ScopeAll}, b.paths)
				}
				if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
					a.fgd = nil
				}
			})
		})
	})
}

// fgImportNow runs the import of the file the strip asked about.
func (a *App) fgImportNow(b *fgDropBar, kind fgImport, path string) {
	b.busy, b.err = true, ""
	fb := a.fileAPI()
	go func() {
		msg, err := fb.Import(context.Background(), kind, path)
		a.update(func() {
			b.busy = false
			if err != nil {
				b.err = err.Error()
				return
			}
			if msg == "" {
				msg = tr("已导入")
			}
			b.msg = msg
		})
	}()
}

// fgOpenInAssistant opens the assistant on a scope (the open one, when it already is on it) and attaches the files.
func (a *App) fgOpenInAssistant(sc assistant.Scope, paths []string) {
	if a.ai == nil || scopeKey(a.ai.scope) != scopeKey(sc) {
		a.openAssistant(sc)
	}
	if a.ai != nil {
		a.ai.fgAdd(paths)
	}
}

// fgDroppedOnHost handles files dropped on a host's card: the assistant of that host, with the files attached.
func (a *App) fgDroppedOnHost(id string, paths []string) {
	if a.denyView() {
		return
	}
	if a.fileAPI() == nil || len(paths) == 0 {
		return
	}
	a.fgOpenInAssistant(assistant.Scope{Kind: assistant.ScopeServer, IDs: []string{id}}, paths)
}

// fgMainDrop is the main window's own drop target: files that no panel and no card took.
func (a *App) fgMainDrop(root ui.Element, c *ui.Context, tk *Tokens) (veil bool) {
	if fs := root.DroppedFiles(); fs != nil {
		a.fgDropped(fs)
	}
	return root.FileDragOver()
}
