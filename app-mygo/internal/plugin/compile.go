package plugin

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// ProcRunner runs a process action (implemented by internal/plugin/proc). Each call starts one program, writes one
// JSON request on its stdin and reads one JSON answer from its stdout.
type ProcRunner interface {
	RunProcess(ctx context.Context, req ProcRequest) (ProcResult, error)
}

// ProcRequest is what the engine hands to the runner. Command is already chosen for this platform; Secrets holds
// only the secrets the action declared.
type ProcRequest struct {
	PluginID, Version, Dir, Action, Profile string
	Command                                 []string
	TimeoutS                                int
	Params                                  map[string]any
	Settings                                map[string]any
	Secrets                                 map[string]string
}

// ProcResult is the answer of the program.
type ProcResult struct {
	OK      bool
	Error   string
	Summary string
	Data    any
}

// Compile turns a manifest into actions: the domain is the plugin id, the name of an action is <id>.<name>. The
// manifest is validated first; a manifest with errors gives a *ValidationError.
func Compile(m *Manifest, env CompileEnv) ([]actions.Action, error) {
	if fs := Validate(m); HasErrors(fs) {
		return nil, &ValidationError{Findings: fs}
	}
	e := newEngine(m, env)
	out := make([]actions.Action, 0, len(m.Actions))
	for i := range m.Actions {
		out = append(out, e.compileAction(&m.Actions[i]))
	}
	return out, nil
}

func (e *engine) multiple() bool { return e.m.Profiles != "single" }

func (e *engine) compileAction(a *ActionSpec) actions.Action {
	third := a.Run == "process" || e.m.ThirdPartyCode
	params := make([]actions.Param, 0, len(a.Params)+1)
	for _, p := range a.Params {
		ap := actions.Param{Name: p.Name, Desc: p.Desc, Required: p.Required, Default: p.Default}
		switch p.Type {
		case "string":
			ap.Type = actions.String
		case "int":
			ap.Type = actions.Int
		case "number":
			ap.Type = actions.Number
		case "bool":
			ap.Type = actions.Bool
		case "choice":
			ap.Type, ap.Enum = actions.Enum, p.Choices
		case "strings":
			ap.Type = actions.Strings
		case "object":
			ap.Type = actions.Object
		}
		params = append(params, ap)
	}
	if e.multiple() {
		names, _ := e.env.profiles()
		acc := actions.Param{Name: "account", Type: actions.String, Desc: "Which account (profile) of the plugin to use. Leave it out for the default account; if the user has several and did not say which, ask first."}
		if len(names) > 0 {
			acc.Type, acc.Enum = actions.Enum, names
		}
		params = append(params, acc)
	}
	summary := a.Summary
	if third {
		summary += " (runs third-party code)"
	}
	act := actions.Action{
		Domain:        e.m.ID,
		Plugin:        e.m.ID,
		PluginVersion: e.m.Version,
		Op:            a.Name,
		Summary:       summary,
		Params:        params,
		Risk:          EffectiveRisk(a),
		Describe: func(args actions.Args) string {
			return e.describe(a, args)
		},
		Covers: []string{"plugin:" + e.m.ID + "." + a.Name},
		Run: func(ctx context.Context, _ *actions.Env, args actions.Args) (actions.Result, error) {
			return e.run(ctx, a, args)
		},
	}
	if EffectiveRisk(a) > 0 || a.Preview != nil || a.Run == "process" {
		act.Prepare = func(ctx context.Context, _ *actions.Env, args actions.Args) (*actions.Prepared, error) {
			return e.prepare(ctx, a, args)
		}
	}
	return act
}

// ---- parameters

func (e *engine) bind(a *ActionSpec, args actions.Args) (map[string]any, string, error) {
	params := map[string]any{}
	for k, v := range args {
		if k != "account" {
			params[k] = v
		}
	}
	for i := range a.Params {
		p := &a.Params[i]
		v, ok := params[p.Name]
		if !ok {
			if p.Default != nil {
				params[p.Name] = p.Default
			}
			continue
		}
		switch x := v.(type) {
		case string:
			limit := p.MaxLen
			if limit <= 0 {
				limit = 4096
			}
			if utf8.RuneCountInString(x) > limit {
				return nil, "", fmt.Errorf(i18n.Tr("参数「%s」太长（最多 %d 个字符）"), p.Name, limit)
			}
			if strings.ContainsRune(x, 0) {
				return nil, "", fmt.Errorf(i18n.Tr("参数「%s」含有非法字符"), p.Name)
			}
			if p.Pattern != "" {
				if re := e.rx[p.Pattern]; re != nil && !re.MatchString(x) {
					return nil, "", fmt.Errorf(i18n.Tr("参数「%s」的格式不对"), p.Name)
				}
			}
		case float64:
			if p.Min != nil && x < *p.Min {
				return nil, "", fmt.Errorf(i18n.Tr("参数「%s」不能小于 %v"), p.Name, *p.Min)
			}
			if p.Max != nil && x > *p.Max {
				return nil, "", fmt.Errorf(i18n.Tr("参数「%s」不能大于 %v"), p.Name, *p.Max)
			}
		}
	}
	names, def := e.env.profiles()
	profile := def
	if acc := args.Str("account"); acc != "" && e.multiple() {
		if len(names) > 0 && !slices.Contains(names, acc) {
			return nil, "", fmt.Errorf(i18n.Tr("插件「%s」没有名为「%s」的配置档"), e.m.Name, acc)
		}
		profile = acc
	}
	return params, profile, nil
}

// ---- approval text

func (e *engine) describe(a *ActionSpec, args actions.Args) string {
	params := map[string]any{}
	for k, v := range args {
		params[k] = v
	}
	for _, p := range a.Params {
		if _, ok := params[p.Name]; !ok && p.Default != nil {
			params[p.Name] = p.Default
		}
	}
	names, def := e.env.profiles()
	profile := def
	if acc := args.Str("account"); acc != "" {
		profile = acc
	}
	text := a.Describe
	if t, err := ParseTemplate(e.env.tr(text)); err == nil {
		if s, err := t.Render(&Scope{Params: params, Account: profile, Lenient: true}); err == nil {
			text = s
		}
	}
	if e.multiple() && (len(names) > 1 || args.Str("account") != "") {
		text += fmt.Sprintf(i18n.Tr("（配置档：%s）"), profile)
	}
	if a.Run == "process" || e.m.ThirdPartyCode {
		text += i18n.Tr("（第三方代码）")
	}
	return text
}

// ---- preview and run

type prepState struct {
	steps map[string]any
	sig   string
}

func (e *engine) mutation(a *ActionSpec) (method, host string) {
	for _, s := range a.Steps {
		if stepFloor(s.Request) > risk.Low {
			method = strings.ToUpper(s.Request.Method)
			rest := strings.TrimPrefix(s.Request.URL, "https://")
			if i := strings.IndexAny(rest, "/?#"); i >= 0 {
				rest = rest[:i]
			}
			host = rest
		}
	}
	return
}

func (e *engine) prepare(ctx context.Context, a *ActionSpec, args actions.Args) (*actions.Prepared, error) {
	params, profile, err := e.bind(a, args)
	if err != nil {
		return nil, err
	}
	c, err := e.newCall(profile)
	if err != nil {
		return nil, err
	}
	pv := &actions.PreviewPlugin{ID: e.m.ID, Version: e.m.Version, ThirdParty: a.Run == "process" || e.m.ThirdPartyCode}
	if e.multiple() {
		pv.Account = profile
	}
	pv.Method, pv.Host = e.mutation(a)
	st := &prepState{}
	pre := &actions.Preview{Kind: "plugin", Plugin: pv}
	if pv.ThirdParty {
		pre.Notes = append(pre.Notes, i18n.Tr("这个动作会运行第三方代码"))
	}
	if a.Preview != nil {
		sc := c.scope(params)
		if err := c.runSteps(ctx, a.Preview.Steps, sc); err != nil {
			return nil, err
		}
		st.steps = sc.Steps
		lines := previewLines(&a.Preview.Show, sc, c.scrub)
		pv.Objects = lines
		st.sig = strings.Join(lines, "\n")
	}
	p := &actions.Prepared{Preview: pre, State: st}
	if a.Preview != nil {
		p.Verify = func() error {
			vctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			vc, err := e.newCall(profile)
			if err != nil {
				return err
			}
			sc := vc.scope(params)
			if err := vc.runSteps(vctx, a.Preview.Steps, sc); err != nil {
				return err
			}
			if strings.Join(previewLines(&a.Preview.Show, sc, vc.scrub), "\n") != st.sig {
				return fmt.Errorf("%w: %s", ErrChanged, i18n.Tr("批准之后，要改动的对象发生了变化，已中止，请重新来过"))
			}
			st.steps = sc.Steps
			return nil
		}
	}
	return p, nil
}

func (e *engine) run(ctx context.Context, a *ActionSpec, args actions.Args) (actions.Result, error) {
	params, profile, err := e.bind(a, args)
	if err != nil {
		return actions.Result{}, err
	}
	c, err := e.newCall(profile)
	if err != nil {
		return actions.Result{}, err
	}
	if a.Run == "process" {
		return e.runProcess(ctx, a, c, params)
	}
	sc := c.scope(params)
	if st, ok := actions.PreparedState(ctx).(*prepState); ok && st != nil && st.steps != nil {
		for k, v := range st.steps {
			sc.Steps[k] = v
		}
	} else if a.Preview != nil {
		if err := c.runSteps(ctx, a.Preview.Steps, sc); err != nil {
			return actions.Result{}, err
		}
	}
	if err := c.runSteps(ctx, a.Steps, sc); err != nil {
		return actions.Result{}, err
	}
	if a.Result == nil {
		return actions.Result{Summary: i18n.Tr("已完成"), Data: map[string]any{"ok": true}}, nil
	}
	data, summary := mapResult(a.Result, sc, c.scrub, e.env.tr)
	return actions.Result{Summary: summary, Data: data}, nil
}

func (e *engine) runProcess(ctx context.Context, a *ActionSpec, c *call, params map[string]any) (actions.Result, error) {
	if e.env.Proc == nil {
		return actions.Result{}, errors.New(i18n.Tr("这个应用没有启用插件进程运行时"))
	}
	p := a.Process
	cmd := p.Command[runtime.GOOS]
	if cmd == nil {
		cmd = p.Command["default"]
	}
	if cmd == nil {
		return actions.Result{}, fmt.Errorf(i18n.Tr("插件没有适用于 %s 的命令"), runtime.GOOS)
	}
	secrets := map[string]string{}
	for _, k := range p.Secrets {
		if v, ok := c.secrets[k]; ok {
			secrets[k] = v
		}
	}
	res, err := e.env.Proc.RunProcess(ctx, ProcRequest{
		PluginID: e.m.ID, Version: e.m.Version, Dir: e.env.Dir, Action: a.Name, Profile: c.profile,
		Command: slices.Clone(cmd), TimeoutS: p.TimeoutS, Params: params, Settings: c.settings, Secrets: secrets,
	})
	if err != nil {
		return actions.Result{}, errors.New(c.scrub.str(err.Error()))
	}
	if !res.OK {
		msg := res.Error
		if msg == "" {
			msg = i18n.Tr("插件进程报告失败")
		}
		return actions.Result{}, errors.New(c.scrub.str(msg))
	}
	data := c.scrub.value(res.Data)
	if data == nil {
		data = map[string]any{"ok": true}
	}
	return actions.Result{Summary: c.scrub.str(res.Summary), Data: data}, nil
}
