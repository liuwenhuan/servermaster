package gui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

var tplScriptKeys = []struct{ key, label string }{
	{"apt", "Debian / Ubuntu"}, {"dnf", "RHEL / Rocky"}, {"apk", "Alpine"}, {"linux", tr("任意 Linux")}, {"windows", tr("Windows（PowerShell）")},
}

var tplRiskKeys = []string{"low", "medium", "high"}

// tplParamEdit is one parameter row in the editor.
type tplParamEdit struct {
	name, help, def string
	typ             int // 0 string, 1 int, 2 bool
	required        bool
}

var tplTypeNames = []string{"string", "int", "bool"}

// tplEdit is the template editor's form state.
type tplEdit struct {
	isNew   bool
	id      string
	name    string
	group   string
	risk    int
	scripts map[string]*string
	params  []*tplParamEdit
	err     string
	orig    *templates.Template // what is being edited: what the form has no field for is kept as it is
}

// tplState is the "模板" page: the list, or the editor when edit != nil.
type tplState struct {
	loaded   bool
	all      []templates.Template
	err      string
	edit     *tplEdit
	deleting string
}

func (s *settingsSheet) tplPage() *tplState {
	if s.tpl == nil {
		s.tpl = &tplState{}
	}
	return s.tpl
}

func (ts *tplState) reload(a *App) {
	ts.loaded = true
	all, err := templates.All(context.Background(), a.Core.Store)
	ts.all, ts.err = all, errText(err)
}

func newTplEdit(t *templates.Template) *tplEdit {
	e := &tplEdit{scripts: map[string]*string{}, isNew: t == nil}
	for _, k := range tplScriptKeys {
		v := ""
		if t != nil {
			v = t.Scripts[k.key]
		}
		e.scripts[k.key] = &v
	}
	if t == nil {
		e.id = fmt.Sprintf("user-%x", time.Now().UnixNano()&0xffffffff)
		e.risk = 1
		return e
	}
	e.id, e.name, e.group = t.ID, t.Name, t.Group
	keep := *t
	e.orig = &keep
	for i, r := range tplRiskKeys {
		if r == t.Risk {
			e.risk = i
		}
	}
	for _, p := range t.Params {
		pe := &tplParamEdit{name: p.Name, help: p.Help, required: p.Required}
		for i, n := range tplTypeNames {
			if n == p.Type {
				pe.typ = i
			}
		}
		if p.Default != nil {
			pe.def = fmt.Sprint(p.Default)
		}
		e.params = append(e.params, pe)
	}
	return e
}

// template builds the template from the form. Scripts left empty are dropped.
func (e *tplEdit) template() templates.Template {
	t := templates.Template{ID: e.id, Name: strings.TrimSpace(e.name), Group: strings.TrimSpace(e.group), Risk: tplRiskKeys[e.risk],
		Scripts: map[string]string{}}
	if o := e.orig; o != nil { // root, timeout, needs, effects, the result flag: the form does not edit them
		t.Spec, t.Description, t.Root, t.Timeout, t.Needs, t.Effects, t.Result = o.Spec, o.Description, o.Root, o.Timeout, o.Needs, o.Effects, o.Result
	}
	for k, v := range e.scripts {
		if strings.TrimSpace(*v) != "" {
			t.Scripts[k] = strings.TrimRight(*v, "\n") + "\n"
		}
	}
	for _, p := range e.params {
		if strings.TrimSpace(p.name) == "" {
			continue
		}
		tp := templates.Param{Name: strings.TrimSpace(p.name), Type: tplTypeNames[p.typ], Help: p.help, Required: p.required}
		if d := strings.TrimSpace(p.def); d != "" {
			switch p.typ {
			case 1:
				var n int
				if _, err := fmt.Sscanf(d, "%d", &n); err == nil {
					tp.Default = n
				} else {
					tp.Default = d
				}
			case 2:
				tp.Default = d == "true" || d == tr("是")
			default:
				tp.Default = d
			}
		}
		if o := e.orig; o != nil {
			// choice, secret, options, pattern, min, max, when: the form has no field for them; keep them
			if op, ok := o.Param(tp.Name); ok {
				kept := op
				kept.Help, kept.Required, kept.Default = tp.Help, tp.Required, tp.Default
				if op.Type == "string" || op.Type == "int" || op.Type == "bool" || op.Type == "" {
					kept.Type = tp.Type
				}
				tp = kept
			}
		}
		t.Params = append(t.Params, tp)
	}
	return t
}

func (a *App) saveTemplate(ts *tplState) {
	e := ts.edit
	if strings.TrimSpace(e.name) == "" {
		e.err = tr("请填写指令的名称")
		return
	}
	if err := templates.Save(context.Background(), a.Core.Store, e.template()); err != nil {
		e.err = tplErrText(err)
		return
	}
	ts.edit = nil
	ts.reload(a)
}

func (a *App) pageTemplates(c *ui.Context, tk *Tokens) {
	ts := a.settings.tplPage()
	if !ts.loaded {
		ts.reload(a)
	}
	if ts.edit != nil {
		a.templateEditor(c, tk, ts)
		return
	}
	pageTitle(c, tk, tr("指令"), "")
	authorHint(c, tk, tr("让 AI 助手帮你写指令，你确认后才保存"))
	errorBox(c, tk, ts.err)
	ui.Row(c).Wrap().GapY(8).Children(func() {
		if accentButton(c, tk, tr("新建指令"), iPlus).Clicked() {
			ts.edit = newTplEdit(nil)
		}
		a.authorButton(c, tk, assistant.ScopeAuthorTemplate)
		if smallButton(c, tk, tr("命令规范"), iInfo).Tooltip(tr("怎样写指令：参数、结果窗口、检查与试运行")).Clicked() {
			a.openCommandSpec()
		}
		if n := len(templates.Hidden(context.Background(), a.Core.Store)); n > 0 {
			if smallButton(c, tk, fmt.Sprintf(tr("恢复已删除的内置指令（%d）"), n), iRefresh).Clicked() {
				ts.err = errText(templates.RestoreDeleted(context.Background(), a.Core.Store))
				ts.reload(a)
			}
		}
	})
	for _, user := range []bool{true, false} {
		var list []templates.Template
		for _, t := range ts.all {
			if t.Builtin != user {
				list = append(list, t)
			}
		}
		title := tr("内置指令")
		if user {
			title = tr("我的指令")
			if len(list) == 0 {
				a.block(c, tk, title, nil, func() {
					rowi(c, tk, "none", tr("还没有自己的指令"), "", nil)
				})
				continue
			}
		}
		a.block(c, tk, fmt.Sprintf("%s · %d", title, len(list)), nil, func() {
			for _, t := range list {
				t := t
				rowWrap(c, tk, "t-"+t.ID, func() {
					ui.Text(c, t.Name).FontSize(13).FontWeight(600).SingleLine()
					sub := t.Group
					if len(t.Params) > 0 {
						sub += fmt.Sprintf(tr(" · %d 个参数"), len(t.Params))
					}
					ui.Text(c, strings.TrimPrefix(sub, " · ")).FontSize(11.5).TextColor(tk.Muted).SingleLine()
				}, func() {
					lvl, _ := risk.ParseLevel(t.Risk)
					l, fg, bg := riskLabel(tk, lvl)
					pill(c, l, fg, bg)
					if t.Modified {
						pill(c, tr("已修改"), tk.Muted, tk.Sunken)
						if smallButton(c, tk, tr("恢复默认"), nil).Clicked() {
							ts.err = errText(templates.Reset(context.Background(), a.Core.Store, t.ID))
							ts.reload(a)
						}
					}
					if a.iconButton(c, tk, iEdit, "", tr("编辑"), false, 0).Clicked() {
						ts.edit = newTplEdit(&t)
					}
					armed := ts.deleting == t.ID
					lbl := tr("删除")
					if armed {
						lbl = tr("确认删除")
					}
					if dangerButton(c, tk, lbl, armed).Clicked() {
						if armed {
							ts.deleting = ""
							ts.err = errText(templates.Delete(context.Background(), a.Core.Store, t.ID))
							ts.reload(a)
						} else {
							ts.deleting = t.ID
						}
					}
				})
			}
		})
	}
}

func (a *App) templateEditor(c *ui.Context, tk *Tokens, ts *tplState) {
	e := ts.edit
	title := tr("新建指令")
	if !e.isNew {
		title = tr("编辑指令")
	}
	back, save := false, false
	ui.Row(c).Gap(8).Children(func() {
		back = smallButton(c, tk, tr("返回列表"), iLeft).Clicked()
		ui.Spacer(c)
		save = accentButton(c, tk, tr("保存"), iCheck).Clicked()
	})
	if back {
		ts.edit = nil
		return
	}
	if save {
		a.saveTemplate(ts)
		return
	}
	pageTitle(c, tk, title, tr("声明的风险不能低于脚本实际风险"))
	errorBox(c, tk, e.err)
	fieldRow(c, tk, tr("名称"), "", func() { ui.TextInput(c, &e.name).Placeholder(tr("例如：重启 nginx")) })
	fieldRow(c, tk, tr("分组"), tr("批量执行里按分组归类，可留空"), func() { ui.TextInput(c, &e.group).Placeholder(tr("例如：服务")) })
	fieldRow(c, tk, tr("风险"), tr("只读的指令会自动执行；中、高风险执行前要确认"), func() {
		ui.Segmented(c, &e.risk, tr("只读"), tr("中风险"), tr("高风险"))
	})
	ui.Text(c, tr("脚本（至少填一个）")).FontSize(12).FontWeight(600).TextColor(tk.Muted)
	for _, k := range tplScriptKeys {
		fieldRow(c, tk, k.label, "", func() {
			ui.TextArea(c.Key("sc-"+k.key), e.scripts[k.key]).Height(64).Font(fontMono).FontSize(12)
		})
	}
	a.block(c, tk, tr("参数"), func() {
		if smallButton(c, tk, tr("添加参数"), iPlus).Clicked() {
			e.params = append(e.params, &tplParamEdit{})
		}
	}, func() {
		if len(e.params) == 0 {
			rowi(c, tk, "np", tr("没有参数"), tr("用 {{名称}} 引用参数，{{#if 名称}}…{{/if}} 做条件"), nil)
		}
		for i, p := range e.params {
			i, p := i, p
			ui.Column(c.Key(fmt.Sprintf("tp-%d", i))).Padding(9, 12).Gap(6).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
				// the name keeps room to type in: the type switch and the delete button go to the next line when it is short
				ui.Row(c).GapX(6).GapY(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.TextInput(c.Key("pn"), &p.name).Placeholder(tr("参数名")).Grow(1).Basis(110).MinWidth(0)
					ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
						ui.Segmented(c.Key("pt"), &p.typ, tr("文本"), tr("整数"), tr("开关"))
						if a.iconButton(c, tk, iTrash, "", tr("删除参数"), false, 0).Clicked() {
							e.params = append(e.params[:i], e.params[i+1:]...)
						}
					})
				})
				ui.Row(c).Gap(6).Children(func() {
					ui.TextInput(c.Key("pd"), &p.def).Placeholder(tr("默认值")).Width(110)
					ui.TextInput(c.Key("ph"), &p.help).Placeholder(tr("说明")).Grow(1).MinWidth(0)
				})
			})
		}
	})
}

// tplErrText words validation errors in Chinese risk names (the core prints the level identifiers).
func tplErrText(err error) string {
	ve, ok := err.(*templates.ValidationError)
	if !ok {
		return err.Error()
	}
	name := func(l risk.Level) string {
		switch l {
		case risk.High:
			return tr("高风险")
		case risk.Medium:
			return tr("中风险")
		}
		return tr("只读")
	}
	parts := append([]string(nil), ve.Problems...)
	for _, r := range ve.Risks {
		label := r.Script
		for _, k := range tplScriptKeys {
			if k.key == r.Script {
				label = k.label
			}
		}
		parts = append(parts, fmt.Sprintf(tr("「%s」的脚本按规则判定为%s，不能声明为%s"), label, name(r.Actual), name(r.Declared)))
	}
	return strings.Join(parts, tr("；"))
}
