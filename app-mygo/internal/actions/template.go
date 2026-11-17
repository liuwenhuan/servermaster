package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func init() { register(templateActions) }

// TemplateAuthoringGuide is the short guide the assistant's system prompt carries for writing commands (templates):
// the workflow and the safety rules. The full format comes from template.schema.
func TemplateAuthoringGuide() string {
	return `Writing a command (template) for the user:
1. Call template.schema once: it returns the manifest spec, the JSON Schema and two worked examples. Follow them.
2. Write the manifest (YAML) and call template.validate. Fix every error; read the warnings. Pass sample_output to check a result line.
3. Call template.dry_run (manifest, params, and a server alias) to see the rendered script per OS and its risk. Nothing runs.
4. Only then call template.save. The user approves it. Never save a manifest that has validation errors.
Rules:
- Scripts are non-interactive: no prompts, editors or pagers; package installs use -y. Linux scripts run with sh on stdin, Windows with PowerShell.
- No secrets in scripts or manifests: take passwords, keys and tokens as parameters of type secret, and never ask for their values in chat.
- Declare risk honestly (low reads only, medium changes the server, high is destructive or hard to undo); the linter rejects a risk lower than the risk rules give the script. Set root: true instead of calling sudo. Declare effects (ports, files, services) and needs.
- Validate every parameter with type, options, pattern, min and max; hide parameters that do not apply with when.
- Exit non-zero on failure. To show a link, QR code, table or report, end the script with one __VPSM_RESULT__{json} line; use {{host}} for the server's address in links.
- Use template.get to read an existing command before changing it; saving over a built-in needs overwrite_builtin: true. To run a command use ops.template.`
}

func templateActions() []Action {
	return []Action{
		{
			Domain: "template", Op: "list",
			Summary: "List the commands (templates) that can be run on servers: id, name, group, declared risk, whether it needs root, built-in or your own, and its parameter names.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("列出自定义指令")
			},
			Covers: []string{"template:list"},
			Run:    runTemplateList,
		},
		{
			Domain: "template", Op: "get",
			Summary: "Show one command in full: the manifest fields, every parameter (type, default, validation, when) and all scripts.",
			Params:  []Param{{Name: "id", Type: String, Desc: "Id of the command (see template.list).", Required: true}},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看自定义指令「%s」"), a.Str("id"))
			},
			Covers: []string{"template:get"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				t, err := findTemplate(ctx, e, a.Str("id"))
				if err != nil {
					return Result{}, err
				}
				return Result{Summary: t.Name, Data: t}, nil
			},
		},
		{
			Domain: "template", Op: "schema",
			Summary: "Return everything needed to write a command correctly: the manifest spec (fields, parameters, when, result protocol, rules), its JSON Schema and two short worked examples. Call it before template.validate.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("读取自定义指令的编写规范")
			},
			Covers: []string{"template:schema"},
			Run:    runTemplateSchema,
		},
		{
			Domain: "template", Op: "validate",
			Summary: "Check a command manifest (YAML or JSON text) without saving it: shell syntax of every script, parameter references, declared risk against the risk rules, when expressions, declared effects, result protocol. Returns findings with severity error, warning or info; errors must be fixed before template.save.",
			Params: []Param{
				{Name: "manifest", Type: String, Desc: "The manifest as YAML or JSON text.", Required: true},
				{Name: "sample_output", Type: String, Desc: "Optional: what the script would print, to check its __VPSM_RESULT__ line."},
			},
			Risk: risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("检查自定义指令的写法（不保存）")
			},
			Covers: []string{"template:validate"},
			Run:    runTemplateValidate,
		},
		{
			Domain: "template", Op: "dry_run",
			Summary: "Render a command for given parameter values and rate its risk, without running anything: returns the rendered script of every OS (secrets shown as ***), the effective risk, which script a given server would run, and which parameters the form would show. Use template for a saved command or manifest for a draft.",
			Params: []Param{
				{Name: "template", Type: String, Desc: "Id of a saved command."},
				{Name: "manifest", Type: String, Desc: "A draft manifest (YAML or JSON text), instead of template."},
				{Name: "params", Type: Object, Desc: "Parameter values by name. For a secret parameter any placeholder will do: real secrets are never needed here."},
				{Name: "server", Type: String, Desc: "Alias of a server: the result says which script it would run and whether the command applies to its OS."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return i18n.Tr("试渲染自定义指令（不执行）")
			},
			Covers: []string{"template:dry_run"},
			Run:    runTemplateDryRun,
		},
		{
			Domain: "template", Op: "save",
			Summary: "Create or update your own command from a manifest (YAML or JSON text). Runs the linter and refuses when it reports errors. A built-in command is only replaced with overwrite_builtin: true (the original can be restored).",
			Params: []Param{
				{Name: "manifest", Type: String, Desc: "The manifest as YAML or JSON text.", Required: true},
				{Name: "overwrite_builtin", Type: Bool, Desc: "Allow storing your version of a built-in command that has the same id.", Default: false},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("保存自定义指令「%s」"), manifestLabel(a.Str("manifest")))
			},
			Covers: []string{"template:save"},
			Run:    runTemplateSave,
		},
		{
			Domain: "template", Op: "delete",
			Summary: "Delete a command. Your own command is gone for good; a built-in one is hidden (and your edit of it dropped) until template.restore brings it back.",
			Params:  []Param{{Name: "id", Type: String, Desc: "Id of the command.", Required: true}},
			Risk:    risk.High,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除自定义指令「%s」"), a.Str("id"))
			},
			Covers: []string{"template:delete"},
			Run:    runTemplateDelete,
		},
		{
			Domain: "template", Op: "restore",
			Summary: "Bring back built-in commands that were deleted (all of them, or the one in id). With reset_edit: true it also throws away your edit of that built-in command, so the original shows again.",
			Params: []Param{
				{Name: "id", Type: String, Desc: "Id of one built-in command; omit to restore every deleted one."},
				{Name: "reset_edit", Type: Bool, Desc: "Also discard your edited copy of the built-in command given in id.", Default: false},
			},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if a.Bool("reset_edit") {
					return risk.High
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				if a.Bool("reset_edit") {
					return fmt.Sprintf(i18n.Tr("丢弃对内置指令「%s」的修改，恢复原样"), a.Str("id"))
				}
				if id := a.Str("id"); id != "" {
					return fmt.Sprintf(i18n.Tr("恢复已删除的内置指令「%s」"), id)
				}
				return i18n.Tr("恢复所有已删除的内置指令")
			},
			Covers: []string{"template:restore"},
			Run:    runTemplateRestore,
		},
	}
}

func manifestLabel(text string) string {
	if t, err := cmdspec.ParseManifest(text); err == nil {
		return firstNonBlank(t.Name, t.ID)
	}
	return "?"
}

func firstNonBlank(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

func runTemplateList(ctx context.Context, e *Env, _ Args) (Result, error) {
	all, err := templates.All(ctx, e.Core.Store)
	if err != nil {
		return Result{}, err
	}
	out := make([]map[string]any, 0, len(all))
	for _, t := range all {
		names := make([]string, 0, len(t.Params))
		for _, p := range t.Params {
			names = append(names, p.Name)
		}
		var oses []string
		for _, k := range templates.ScriptKeys {
			if _, ok := t.Scripts[k]; ok {
				oses = append(oses, k)
			}
		}
		out = append(out, map[string]any{"id": t.ID, "name": t.Name, "group": t.Group, "risk": t.Risk, "root": t.Root,
			"builtin": t.Builtin, "modified": t.Modified, "params": names, "scripts": oses, "result": t.Result, "description": t.Description})
	}
	return Result{Summary: fmt.Sprintf("%d commands", len(out)), Data: out}, nil
}

func runTemplateSchema(context.Context, *Env, Args) (Result, error) {
	type example struct {
		Name string `json:"name"`
		YAML string `json:"yaml"`
	}
	var ex []example
	for _, n := range docs.Examples() {
		ex = append(ex, example{n, docs.Example(n)})
	}
	return Result{Summary: "command manifest spec v2", Data: map[string]any{
		"spec":        docs.Spec(),
		"json_schema": json.RawMessage(docs.Schema()),
		"examples":    ex,
		"workflow":    "template.schema -> template.validate -> template.dry_run -> template.save",
	}}, nil
}

type validateReport struct {
	OK       bool                `json:"ok"` // no errors
	ID       string              `json:"id,omitempty"`
	Errors   int                 `json:"errors"`
	Warnings int                 `json:"warnings"`
	Findings []cmdspec.Finding   `json:"findings"`
	Existing string              `json:"existing,omitempty"` // what saving would replace
	Template *templates.Template `json:"-"`
}

// lintManifest parses and lints; a manifest that does not parse is reported as a finding, not as a failure.
func lintManifest(ctx context.Context, e *Env, text, sample string) validateReport {
	t, err := cmdspec.ParseManifest(text)
	if err != nil {
		return validateReport{Errors: 1, Findings: []cmdspec.Finding{{Severity: cmdspec.Error, Code: "manifest-parse", Where: "manifest", Message: err.Error()}}}
	}
	fs := cmdspec.Lint(t, nil)
	if strings.TrimSpace(sample) != "" {
		fs = append(fs, cmdspec.CheckOutput(sample)...)
	}
	r := validateReport{ID: t.ID, Template: &t}
	if e != nil && e.Core != nil && e.Core.Store != nil && t.ID != "" {
		r.Existing = existingKind(ctx, e.Core.Store, t.ID)
		switch r.Existing {
		case "builtin":
			fs = append(fs, cmdspec.Finding{Severity: cmdspec.Info, Code: "id-builtin", Where: "id", Message: "this id is a built-in command: template.save needs overwrite_builtin: true to store your version of it"})
		case "user":
			fs = append(fs, cmdspec.Finding{Severity: cmdspec.Info, Code: "id-exists", Where: "id", Message: "a command of your own has this id: template.save will update it"})
		}
	}
	for _, f := range fs {
		switch f.Severity {
		case cmdspec.Error:
			r.Errors++
		case cmdspec.Warning:
			r.Warnings++
		}
	}
	r.Findings, r.OK = fs, r.Errors == 0
	return r
}

func existingKind(ctx context.Context, st *store.Store, id string) string {
	if b, err := templates.Builtin(); err == nil {
		for _, x := range b {
			if x.ID == id {
				return "builtin"
			}
		}
	}
	if us, err := templates.User(ctx, st); err == nil {
		for _, x := range us {
			if x.ID == id {
				return "user"
			}
		}
	}
	return ""
}

func runTemplateValidate(ctx context.Context, e *Env, a Args) (Result, error) {
	r := lintManifest(ctx, e, a.Str("manifest"), a.Str("sample_output"))
	sum := fmt.Sprintf("%d errors, %d warnings", r.Errors, r.Warnings)
	return Result{Summary: sum, Data: r}, nil
}

func runTemplateDryRun(ctx context.Context, e *Env, a Args) (Result, error) {
	var t templates.Template
	switch {
	case a.Str("template") != "" && a.Str("manifest") != "":
		return Result{}, fail("bad_args", ErrBadArgs, "give template or manifest, not both")
	case a.Str("template") != "":
		var err error
		if t, err = findTemplate(ctx, e, a.Str("template")); err != nil {
			return Result{}, err
		}
	case a.Str("manifest") != "":
		var err error
		if t, err = cmdspec.ParseManifest(a.Str("manifest")); err != nil {
			return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
		}
	default:
		return Result{}, fail("bad_args", ErrBadArgs, "give template (a saved command) or manifest (a draft)")
	}
	values := map[string]any{}
	for k, v := range a.Obj("params") {
		values[k] = v
	}
	for _, n := range t.SecretNames() {
		values[n] = "placeholder" // a dry run never needs the real value
	}
	family, alias := "", ""
	if s := a.Str("server"); s != "" {
		sv, _, err := findServer(ctx, e, s)
		if err != nil {
			return Result{}, err
		}
		alias = sv.Alias
		switch {
		case sv.OSFamily == "windows":
			family = "windows"
		default:
			family = "linux"
			if e.Core.Monitor != nil {
				if sn, ok := e.Core.Monitor.Snapshot(sv.ID); ok && sn.Sysinfo != nil {
					if f := sn.Sysinfo.PkgFamily(); f != "" {
						family = f
					}
				}
			}
		}
	}
	plan, err := cmdspec.DryRun(t, values, family, nil)
	if err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	lint := cmdspec.Lint(t, nil)
	return Result{Summary: fmt.Sprintf("effective risk %s", plan.Effective), Data: map[string]any{
		"plan": plan, "server": alias, "family": family, "lint_errors": countSeverity(lint, cmdspec.Error), "lint_warnings": countSeverity(lint, cmdspec.Warning),
	}}, nil
}

func countSeverity(fs []cmdspec.Finding, s cmdspec.Severity) int {
	n := 0
	for _, f := range fs {
		if f.Severity == s {
			n++
		}
	}
	return n
}

func runTemplateSave(ctx context.Context, e *Env, a Args) (Result, error) {
	r := lintManifest(ctx, e, a.Str("manifest"), "")
	if !r.OK {
		var lines []string
		for _, f := range r.Findings {
			if f.Severity == cmdspec.Error {
				lines = append(lines, f.String())
			}
		}
		return Result{}, fail("bad_args", ErrBadArgs, "the manifest has %d errors (run template.validate): %s", r.Errors, strings.Join(lines, "; "))
	}
	t := *r.Template
	if r.Existing == "builtin" && !a.Bool("overwrite_builtin") {
		return Result{}, fail("bad_args", ErrBadArgs, "%q is a built-in command: pass overwrite_builtin: true to store your version of it, or choose another id", t.ID)
	}
	t.Builtin, t.Modified = false, false
	if t.Spec == 0 {
		t.Spec = 2
	}
	if err := templates.Save(ctx, e.Core.Store, t); err != nil {
		return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
	}
	what := "created"
	switch r.Existing {
	case "builtin":
		what = "replaced the built-in command with your version"
	case "user":
		what = "updated"
	}
	return Result{Summary: fmt.Sprintf("%s %s", what, t.ID), Data: map[string]any{"id": t.ID, "result": what, "warnings": r.Warnings, "findings": nonInfo(r.Findings)}}, nil
}

func nonInfo(fs []cmdspec.Finding) []cmdspec.Finding {
	var out []cmdspec.Finding
	for _, f := range fs {
		if f.Severity != cmdspec.Info {
			out = append(out, f)
		}
	}
	return out
}

func runTemplateDelete(ctx context.Context, e *Env, a Args) (Result, error) {
	t, err := findTemplate(ctx, e, a.Str("id"))
	if err != nil {
		return Result{}, err
	}
	if err := templates.Delete(ctx, e.Core.Store, t.ID); err != nil {
		return Result{}, err
	}
	if t.Builtin {
		return Result{Summary: "hidden " + t.ID, Data: map[string]any{"id": t.ID, "builtin": true, "note": "template.restore brings it back"}}, nil
	}
	return Result{Summary: "deleted " + t.ID, Data: map[string]any{"id": t.ID, "builtin": false}}, nil
}

func runTemplateRestore(ctx context.Context, e *Env, a Args) (Result, error) {
	id := a.Str("id")
	if a.Bool("reset_edit") {
		if id == "" {
			return Result{}, fail("bad_args", ErrBadArgs, "reset_edit needs the id of a built-in command")
		}
		if existingKind(ctx, e.Core.Store, id) != "builtin" {
			return Result{}, fail("bad_args", ErrBadArgs, "%q is not a built-in command", id)
		}
		if err := templates.Reset(ctx, e.Core.Store, id); err != nil {
			return Result{}, err
		}
	}
	var err error
	if id == "" {
		err = templates.RestoreDeleted(ctx, e.Core.Store)
	} else {
		if existingKind(ctx, e.Core.Store, id) != "builtin" {
			return Result{}, fail("bad_args", ErrBadArgs, "%q is not a built-in command", id)
		}
		err = templates.RestoreOne(ctx, e.Core.Store, id)
	}
	if err != nil {
		return Result{}, err
	}
	return Result{Summary: "restored", Data: map[string]any{"restored": firstNonBlank(id, "all deleted built-in commands"), "reset_edit": a.Bool("reset_edit")}}, nil
}
