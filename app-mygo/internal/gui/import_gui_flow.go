package gui

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// igFlow is the import window: planning, looking, committing, the summary.
type igFlow struct {
	kind fgImport
	path string
	name string

	plan *igPlan
	busy bool
	err  string

	pw     string // backup password (typed, never shown, cleared on close)
	pwErr  bool
	ack    bool // the user accepts a high-risk import
	res    *igResult
	failed bool // the commit failed as a whole (retry is offered)

	// host list controls
	mapSel map[string]string
	dupSel string
	pwOn   bool // the passwords of a host list go to the keychain
	group  string
	last   string // the options the plan was made with
	gen    int    // answers of older plans are dropped
}

const igNone = "—"

// igMaxBytes is the biggest file the flow takes (a backup may be bigger than the rest).
func igMaxBytes(k fgImport) int64 {
	if k == fgImpBackup {
		return 64 << 20
	}
	return 8 << 20
}

// igService is the service the window uses.
func (a *App) igService() igService {
	if a.igs != nil {
		return a.igs
	}
	return igActions{a}
}

// igPrecheck says what is wrong with a dropped file before anything is planned ("" when it can be tried).
func igPrecheck(p fgProbe) string {
	switch {
	case p.Hard:
		return tr("私钥：在添加服务器的表单里选择，或让助手添加")
	case p.Import == fgImpNone:
		return ""
	case p.Size == 0:
		return tr("文件是空的")
	case p.Size > igMaxBytes(p.Import):
		return fmt.Sprintf(tr("文件太大（超过 %s）"), fgSize(igMaxBytes(p.Import)))
	}
	return ""
}

// igOpen starts the import window for a file.
func (a *App) igOpen(kind fgImport, path string) {
	f := &igFlow{kind: kind, path: path, name: fgEscName(baseName(path)), mapSel: map[string]string{}, dupSel: igDupLabel("skip"), pwOn: true}
	a.ig = f
	a.igPlanNow(f, nil)
}

func igDupLabel(d string) string {
	if d == "update" {
		return tr("更新已有的")
	}
	return tr("跳过已有的")
}

func igDupKey(label string) string {
	if label == tr("更新已有的") {
		return "update"
	}
	return "skip"
}

func (f *igFlow) opts() igOpts {
	o := igOpts{Password: f.pw, Dup: igDupKey(f.dupSel), Group: f.group, NoPw: !f.pwOn}
	if len(f.mapSel) > 0 {
		o.Map = map[string]string{}
		for k, v := range f.mapSel {
			if v == igNone {
				v = ""
			}
			o.Map[k] = v
		}
	}
	return o
}

func (f *igFlow) sig() string {
	o := f.opts()
	return fmt.Sprintf("%v|%s|%s|%s|%v", o.Map, o.Dup, o.Group, o.Password, o.NoPw)
}

// igPlanNow makes the plan off the interface thread. keep, when set, carries the user's ticks over a re-plan.
func (a *App) igPlanNow(f *igFlow, keep *igPlan) {
	f.busy, f.err = true, ""
	f.gen++
	gen, o := f.gen, f.opts()
	f.last = f.sig()
	svc := a.igService()
	go func() {
		p, err := svc.Plan(context.Background(), f.kind, f.path, o)
		a.update(func() {
			if gen != f.gen || a.ig != f {
				return
			}
			f.busy = false
			switch {
			case errors.Is(err, errIGPassword):
				f.pwErr = true
				if f.plan == nil {
					f.plan = &igPlan{Kind: f.kind, Path: f.path, Name: f.name, Encrypted: true, Risk: risk.High, RestoreSecrets: true}
				}
				f.pw = ""
			case err != nil:
				f.err = igPlanMessage(err)
			default:
				igScrub(p)
				if keep != nil { // keep what the user ticked
					on := map[string]*igItem{}
					for _, it := range keep.Items {
						on[it.ID] = it
					}
					for _, it := range p.Items {
						if o, ok := on[it.ID]; ok {
							it.On, it.Pick = o.On, o.Pick
						}
					}
				}
				f.plan = p
				f.pwErr = false
				if f.mapSel != nil && len(p.Map) > 0 && len(f.mapSel) == 0 {
					for _, k := range igFieldKeys {
						v := p.Map[k]
						if v == "" {
							v = igNone
						}
						f.mapSel[k] = v
					}
					f.last = f.sig()
				}
			}
		})
	}()
}

func igPlanMessage(err error) string {
	if os.IsNotExist(err) {
		return tr("读不到这个文件")
	}
	return fmt.Sprintf(tr("不能导入这个文件：%s"), err.Error())
}

// igCommitNow runs the import through the actions.
func (a *App) igCommitNow(f *igFlow) {
	if f.plan == nil || f.busy {
		return
	}
	for _, it := range f.plan.Items { // an ambiguous entry is chosen by the user, never guessed
		if it.On && !it.Disabled && len(it.Choices) > 1 && it.Pick == "" {
			f.err = fmt.Sprintf(tr("「%s」匹配到多台主机，请先选择"), it.Label+" "+it.Value)
			return
		}
	}
	f.busy, f.err, f.failed = true, "", false
	p, o, pw := f.plan, f.opts(), f.pw
	p.Group, p.Dup = o.Group, o.Dup
	if len(o.Map) > 0 {
		p.Map = o.Map
	}
	svc := a.igService()
	go func() {
		res, err := svc.Commit(context.Background(), p, o, pw)
		a.update(func() {
			f.busy = false
			if a.ig != f {
				return
			}
			if errors.Is(err, errIGPassword) {
				f.pwErr, f.pw, f.plan.Encrypted = true, "", true
				return
			}
			if err != nil {
				f.err, f.failed = err.Error(), true
				return
			}
			f.res = &res
			f.pw = ""
		})
	}()
}

func (a *App) igClose() {
	if a.ig != nil {
		a.ig.pw, a.ig.gen = "", a.ig.gen+1
	}
	a.ig = nil
}

// igEntry is the drop bar's button: the window for kinds that need a look, never a blind import.
func (a *App) igFromBar(b *fgDropBar, kind fgImport, path string) {
	a.fgd = nil
	a.igOpen(kind, path)
}

// igWindow draws the import window.
func (a *App) igWindow(c *ui.Context, tk *Tokens, w, h float32) {
	f := a.ig
	if f == nil {
		return
	}
	w, h = safeSize(c) // the room the bars and the keyboard leave (the caller's size is the whole window)
	ui.Overlay(c, func() {
		back := ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).
			Padding(safePad(c, 16)...).Background(tk.Scrim).Modal()
		if back.OverlayShortcut(0, ui.KeyEscape) {
			a.igClose()
			return
		}
		back.Children(func() {
			a.dialogSurface(ui.Column(c.Key("igwin")).Width(min(640, w-32)).MaxHeight(h-32).Radius(14), tk).Border(1, tk.Line).Clip().
				Shadow(0, 20, 60, -10, ui.RGBA(0, 0, 0, 0.45)).Transition(popIn()).Children(func() {
				a.igHeader(c, tk, f)
				ui.Scroll(c).Grow(1).MinHeight(0).MaxHeight(h - 150).Children(func() {
					ui.Column(c).Padding(12, 18, 14, 18).Gap(10).Children(func() { a.igBody(c, tk, f, w) })
				})
				a.igFooter(c, tk, f)
			})
		})
	})
}

func igTitle(k fgImport) string {
	switch k {
	case fgImpSSH:
		return tr("导入 SSH 配置里的主机")
	case fgImpHosts:
		return tr("导入主机清单")
	case fgImpBackup:
		return tr("导入备份")
	case fgImpCmd:
		return tr("添加指令")
	case fgImpBill:
		return tr("导入账单")
	}
	return tr("导入")
}

func (a *App) igHeader(c *ui.Context, tk *Tokens, f *igFlow) {
	ui.Row(c).Padding(12, 14, 10, 18).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
		ui.Icon(c, fgIClip).FontSize(16).TextColor(tk.Accent)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, igTitle(f.kind)).FontWeight(650).FontSize(15)
			ui.Text(c, f.name).FontSize(11.5).TextColor(tk.Muted).SingleLine()
		})
		if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
			a.igClose()
		}
	})
}

func (a *App) igBody(c *ui.Context, tk *Tokens, f *igFlow, w float32) {
	switch {
	case f.res != nil:
		a.igResultView(c, tk, f)
		return
	case f.plan == nil && f.busy:
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(14, 14)
			ui.Text(c, tr("正在读取文件…")).FontSize(12.5).TextColor(tk.Muted)
		})
		return
	case f.plan == nil:
		errorBox(c, tk, firstNonEmpty(f.err, tr("读不懂这个文件")))
		return
	}
	p := f.plan
	if p.Encrypted {
		ui.Text(c, tr("这个备份已加密。输入导出时设的密码（不会显示，也不会记录）。")).FontSize(12.5).TextColor(tk.Muted)
		if ui.TextInput(c.Key("igpw"), &f.pw).Password().AutoFocus().Placeholder(tr("导出密码")).Submitted() && f.pw != "" {
			a.igPlanNow(f, nil)
		}
		if f.pwErr {
			ui.Text(c, tr("密码不对，或文件已损坏")).FontSize(12).TextColor(tk.Bad)
		}
		return
	}
	switch f.kind {
	case fgImpHosts:
		a.igHostsBody(c, tk, f, w)
	case fgImpSSH, fgImpBill:
		a.igItemsBody(c, tk, f)
	case fgImpBackup:
		for _, s := range p.Facts {
			ui.Text(c, "· "+s).FontSize(12.5)
		}
		ui.Switch(c.Key("igrs"), &p.RestoreSecrets).Label(tr("把密码和私钥放回系统钥匙串"))
		ui.Text(c, tr("按别名合并：同名服务器会被备份里的内容更新。")).FontSize(11.5).TextColor(tk.Muted)
	case fgImpCmd:
		a.igCmdBody(c, tk, f)
	}
	if f.err != "" {
		errorBox(c, tk, f.err)
	}
}

func (a *App) igGroupField(c *ui.Context, tk *Tokens, f *igFlow) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tr("放进分组")).FontSize(12).TextColor(tk.Muted).Shrink(0)
		ui.Combobox(c.Key("iggrp"), &f.group, a.groups).Placeholder(tr("不分组")).Width(200)
	})
}

func (a *App) igHostsBody(c *ui.Context, tk *Tokens, f *igFlow, w float32) {
	p := f.plan
	ui.Text(c, fmt.Sprintf(tr("共 %d 行，其中 %d 行与现有主机重名"), p.Total, p.Dupes)).FontSize(12.5)
	if p.Secrets > 0 {
		ui.Text(c, tr("密码列不会显示，也不会导入：请在导入后用密钥或另行设置")).FontSize(11.5).TextColor(tk.Muted)
	}
	// the field mapping
	opts := append([]string{igNone}, p.Cols...)
	ui.Row(c.Key("igmap")).Gap(10).Wrap().Children(func() {
		for _, k := range igFieldKeys {
			k := k
			ui.Column(c.Key("igm-" + k)).Gap(2).Width(120).Children(func() {
				ui.Text(c, igFieldLabel(k)).FontSize(11).TextColor(tk.Muted)
				v := f.mapSel[k]
				if v == "" {
					v = igNone
				}
				ui.Combobox(c.Key("igmc-"+k), &v, opts).FillWidth()
				f.mapSel[k] = v
			})
		}
	})
	ui.Row(c).Gap(14).Wrap().AlignItems(ui.End).Children(func() {
		ui.Column(c.Key("igdup")).Gap(2).Width(150).Children(func() {
			ui.Text(c, tr("重名时")).FontSize(11).TextColor(tk.Muted)
			ui.Combobox(c.Key("igdupc"), &f.dupSel, []string{tr("跳过已有的"), tr("更新已有的")}).FillWidth()
		})
		a.igGroupField(c, tk, f)
	})
	if f.sig() != f.last && !f.busy {
		a.igPlanNow(f, p)
	}
	if p.PwCol {
		ui.Switch(c.Key("igpwon"), &f.pwOn).Label(fmt.Sprintf(tr("把 %d 台的密码存入系统钥匙串（不显示）"), p.Passwords))
	}
	for _, s := range p.Facts {
		ui.Text(c, "· "+s).FontSize(11.5).TextColor(tk.Muted)
	}
	// preview rows: no password column ever gets here
	ui.Text(c, fmt.Sprintf(tr("预览（前 %d 行）"), len(p.Rows))).FontSize(11).TextColor(tk.Muted)
	head := p.Cols
	if len(p.Fields) > 0 {
		head = nil
		for _, k := range p.Fields {
			head = append(head, igFieldLabel(k))
		}
	}
	ui.ScrollHorizontal(c.Key("igtab")).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			ui.Row(c).Gap(0).Children(func() {
				for _, col := range head {
					ui.Text(c, col).FontSize(11).FontWeight(650).TextColor(tk.Muted).Width(110).SingleLine().Padding(2, 4)
				}
				if len(p.Status) > 0 {
					ui.Text(c, tr("状态")).FontSize(11).FontWeight(650).TextColor(tk.Muted).Width(120).SingleLine().Padding(2, 4)
				}
			})
			for i, r := range p.Rows {
				ui.Row(c.Key(fmt.Sprintf("igr%d", i))).Gap(0).Children(func() {
					for _, v := range r {
						ui.Text(c, v).FontSize(11.5).Width(110).SingleLine().Padding(2, 4)
					}
					if i < len(p.Status) {
						st := p.Status[i]
						col := tk.Muted
						if st.Status == "invalid" {
							col = tk.Bad
						}
						ui.Text(c, igStatusLabel(st.Status)).FontSize(11).TextColor(col).Width(120).SingleLine().Padding(2, 4).Tooltip(st.Note)
					}
				})
			}
		})
	})
}

func igStatusLabel(s string) string {
	switch s {
	case "new":
		return tr("新增")
	case "update":
		return tr("更新")
	case "skip", "duplicate":
		return tr("重复，跳过")
	case "invalid":
		return tr("无效")
	}
	return s
}

func (a *App) igItemsBody(c *ui.Context, tk *Tokens, f *igFlow) {
	p := f.plan
	n := 0
	for _, it := range p.Items {
		if it.On {
			n++
		}
	}
	if f.kind == fgImpBill {
		ui.Text(c, tr("以下是从文件里识别出的账单项。请逐项核对，勾选的才会写入。")).FontSize(12.5)
	} else {
		ui.Text(c, fmt.Sprintf(tr("找到 %d 台主机，已勾选 %d 台"), len(p.Items), n)).FontSize(12.5)
		a.igGroupField(c, tk, f)
	}
	for i, it := range p.Items {
		it := it
		ui.Row(c.Key(fmt.Sprintf("igi%d", i))).Gap(10).AlignItems(ui.Center).Padding(4, 0).Wrap().Children(func() {
			if it.Disabled {
				ui.Text(c, "—").TextColor(tk.Faint).Width(36)
			} else {
				ui.Switch(c.Key(fmt.Sprintf("igis%d", i)), &it.On)
			}
			ui.Column(c).Gap(1).Grow(1).MinWidth(120).Children(func() {
				ui.Text(c, it.Label).FontSize(12.5).FontWeight(600).SingleLine()
				sub := it.Sub
				if it.Value != "" {
					sub = it.Value
				}
				if sub != "" {
					ui.Text(c, sub).FontSize(11).TextColor(tk.Muted).SingleLine()
				}
				if it.Note != "" {
					ui.Text(c, it.Note).FontSize(11).TextColor(tk.Faint)
				}
			})
			if len(it.Choices) > 1 {
				pick := it.Pick
				ui.Combobox(c.Key(fmt.Sprintf("igic%d", i)), &pick, it.Choices).Placeholder(tr("选择主机")).Width(170)
				it.Pick = pick
			} else if it.Pick != "" && f.kind == fgImpBill {
				ui.Text(c, "→ "+it.Pick).FontSize(11.5).TextColor(tk.Muted)
			}
		})
	}
}

func (a *App) igCmdBody(c *ui.Context, tk *Tokens, f *igFlow) {
	p := f.plan
	if p.CmdName != "" {
		ui.Text(c, fmt.Sprintf(tr("命令 ID：%s"), p.CmdName)).FontSize(12.5).FontWeight(600)
	}
	switch p.Existing {
	case "builtin":
		ui.Text(c, tr("和内置命令同名：保存会替换它的内容（可以恢复）")).FontSize(11.5).TextColor(tk.Warn)
	case "user":
		ui.Text(c, tr("已有同名的指令：保存会更新它")).FontSize(11.5).TextColor(tk.Warn)
	}
	ui.Text(c, fmt.Sprintf(tr("检查结果：%d 个错误，%d 个警告"), p.Errors, p.Warnings)).FontSize(12.5).TextColor(map[bool]ui.Color{true: tk.Bad, false: tk.OK}[p.Errors > 0])
	for i, fi := range p.Findings {
		col := tk.Muted
		switch fi.Level {
		case "error":
			col = tk.Bad
		case "warning":
			col = tk.Warn
		}
		ui.Text(c.Key(fmt.Sprintf("igf%d", i)), firstNonEmpty(fi.Where+"：", "")+fi.Message).FontSize(11.5).TextColor(col)
	}
	for _, l := range p.Dry {
		ui.Text(c, "· "+l).FontSize(11.5).TextColor(tk.Muted)
	}
	if p.Errors > 0 {
		ui.Text(c, tr("有错误，不能保存。请改好文件后重新拖入。")).FontSize(12).TextColor(tk.Bad)
	}
}

func (a *App) igResultView(c *ui.Context, tk *Tokens, f *igFlow) {
	r := f.res
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		col, ic := tk.OK, iCheck
		if r.Failed > 0 {
			col = tk.Warn
		}
		ui.Icon(c, ic).FontSize(14).TextColor(col)
		ui.Text(c, firstNonEmpty(r.Message, tr("已导入"))).FontSize(13.5).FontWeight(600)
	})
	ui.Text(c, fmt.Sprintf(tr("新增 %d，更新 %d，跳过 %d，失败 %d"), r.Added, r.Updated, r.Skipped, r.Failed)).FontSize(12.5).TextColor(tk.Muted)
	for i, why := range r.Reasons {
		ui.Text(c.Key(fmt.Sprintf("igre%d", i)), "· "+why).FontSize(11.5).TextColor(tk.Bad)
	}
}

func (a *App) igFooter(c *ui.Context, tk *Tokens, f *igFlow) {
	ui.Column(c).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
		high := f.plan != nil && f.plan.Risk == risk.High && f.res == nil && !f.plan.Encrypted
		if high {
			ui.Row(c).Padding(8, 18, 0, 18).Children(func() {
				ui.Switch(c.Key("igack"), &f.ack).Label(tr("我知道这是高风险操作：会覆盖现有设置"))
			})
		}
		ui.Row(c).Padding(10, 18).Gap(8).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(func() {
			if f.plan != nil && f.res == nil && !f.plan.Encrypted {
				lab, fg, bg := tr("会修改数据"), tk.Warn, tk.WarnWeak
				if f.plan.Risk == risk.High {
					lab, fg, bg = tr("高风险"), tk.Bad, tk.BadWeak
				}
				ui.Text(c, lab).FontSize(11).FontWeight(650).TextColor(fg).Background(bg).Padding(2, 8).Radius(999)
				ui.Spacer(c)
			}
			switch {
			case f.res != nil:
				if f.res.Failed > 0 {
					if smallButton(c, tk, tr("重试"), nil).Height(28).Clicked() {
						f.res = nil
						a.igCommitNow(f)
					}
				}
				if accentButton(c, tk, tr("完成"), iCheck).Height(28).Clicked() {
					a.igClose()
				}
			case f.busy:
				ui.Spinner(c).Size(14, 14)
				ui.Text(c, tr("正在处理…")).FontSize(12).TextColor(tk.Muted)
			default:
				if f.failed {
					if smallButton(c, tk, tr("重试"), nil).Height(28).Clicked() {
						a.igCommitNow(f)
					}
				}
				if smallButton(c, tk, tr("取消"), nil).Height(28).Clicked() {
					a.igClose()
				}
				if f.plan != nil && !f.plan.Encrypted {
					ok := (!high || f.ack) && !(f.kind == fgImpCmd && f.plan.Errors > 0)
					lab := igYes(f.kind)
					if ok {
						if accentButton(c, tk, lab, iCheck).Height(28).Clicked() {
							a.igCommitNow(f)
						}
					} else {
						smallButton(c, tk, lab, nil).Height(28)
					}
				} else if f.plan != nil {
					if accentButton(c, tk, tr("解锁"), iCheck).Height(28).Clicked() && f.pw != "" {
						a.igPlanNow(f, nil)
					}
				}
			}
		})
	})
}

func igYes(k fgImport) string {
	switch k {
	case fgImpBackup:
		return tr("确认导入")
	case fgImpCmd:
		return tr("保存命令")
	case fgImpBill:
		return tr("导入勾选的账单项")
	}
	return tr("导入主机")
}

// igKindOfAction maps a recommended action of a chip to the import it stands for.
func igKindOfAction(id string) fgImport {
	switch id {
	case "import-ssh":
		return fgImpSSH
	case "import-hosts":
		return fgImpHosts
	case "import-backup":
		return fgImpBackup
	case "import-cmd":
		return fgImpCmd
	case "import-bill":
		return fgImpBill
	}
	return fgImpNone
}
