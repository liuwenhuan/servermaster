package actions

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/cmdspec"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func init() { register(impTemplateActions) }

const impManifestMax = 512 << 10

func impTemplateActions() []Action {
	return []Action{
		{
			Domain: "template", Op: "create",
			Summary: "Add your own command from a manifest file (YAML) the user attached. The file is read on this machine and its text is not shown to you. It is checked with the linter and rendered with sample values (nothing runs); the user sees the result and approves before it is saved. A built-in command with the same id is never replaced unless overwrite_builtin is true. Use template.save instead when you wrote the manifest yourself.",
			Params: []Param{
				{Name: "manifest_file", Type: FileRef, Keep: true, Required: true, Desc: "The command manifest file (YAML or JSON)."},
				{Name: "overwrite_builtin", Type: Bool, Default: false, Desc: "Allow storing your version of a built-in command that has the same id."},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("从文件 %s 添加自定义命令"), fileShown(a.Str("manifest_file")))
			},
			Prepare: impTemplatePrepare,
			Covers:  []string{"template:create"},
			Run:     impTemplateRun,
		},
	}
}

// impSampleValues gives every parameter without a default a value that is likely to pass, for the trial rendering.
func impSampleValues(t templates.Template) map[string]any {
	v := map[string]any{}
	for _, p := range t.Params {
		if p.Default != nil || !p.Required {
			continue
		}
		switch p.Type {
		case "choice":
			if len(p.Options) > 0 {
				v[p.Name] = p.Options[0]
			}
		case "int":
			n := 1.0
			if p.Min != nil {
				n = *p.Min
			}
			v[p.Name] = n
		case "bool":
			v[p.Name] = false
		default:
			if len(p.Options) > 0 {
				v[p.Name] = p.Options[0]
			} else {
				v[p.Name] = "example"
			}
		}
	}
	return v
}

type impTemplateCheck struct {
	t       templates.Template
	report  validateReport
	plan    *cmdspec.Plan
	planErr string
}

// impCheckManifest lints the text and renders it with sample values. A manifest with lint errors is an error.
func impCheckManifest(ctx context.Context, e *Env, text string, overwriteBuiltin bool) (*impTemplateCheck, error) {
	if len(text) > impManifestMax || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, fail("bad_args", ErrBadArgs, "%s", i18n.Tr("这不是一份合法的命令清单文件（须是 512 KB 以内的 UTF-8 文本）"))
	}
	r := lintManifest(ctx, e, text, "")
	if !r.OK {
		var lines []string
		for _, f := range r.Findings {
			if f.Severity == cmdspec.Error {
				if len(lines) == 6 {
					lines = append(lines, "…")
					break
				}
				lines = append(lines, f.String())
			}
		}
		return nil, fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("命令清单有 %d 处错误，未保存：%s"), r.Errors, strings.Join(lines, "；")))
	}
	if r.Existing == "builtin" && !overwriteBuiltin {
		return nil, fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("「%s」是内置命令，不会被覆盖；请改 id，或明确允许 overwrite_builtin"), r.ID))
	}
	c := &impTemplateCheck{t: *r.Template, report: r}
	if plan, err := cmdspec.DryRun(c.t, impSampleValues(c.t), "", nil); err != nil {
		c.planErr = err.Error()
	} else {
		c.plan = &plan
	}
	return c, nil
}

func impTemplatePrepare(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	att, set, data, err := impSource(ctx, e, a.Str("manifest_file"))
	if err != nil {
		return nil, err
	}
	c, err := impCheckManifest(ctx, e, string(data), a.Bool("overwrite_builtin"))
	if err != nil {
		return nil, err
	}
	info := &ImpTemplateInfo{ID: c.t.ID, Name: c.t.Name, Group: c.t.Group, Risk: c.t.Risk, Root: c.t.Root,
		Errors: c.report.Errors, Warnings: c.report.Warnings, Existing: c.report.Existing, Effective: c.t.Risk}
	for _, p := range c.t.Params {
		info.Params = append(info.Params, p.Name)
	}
	for _, k := range templates.ScriptKeys {
		if _, ok := c.t.Scripts[k]; ok {
			info.Scripts = append(info.Scripts, k)
		}
	}
	pi := &PreviewImport{Template: info, Total: 1, New: 1}
	if c.report.Existing == "user" {
		pi.New, pi.Update = 0, 1
		pi.Notes = append(pi.Notes, i18n.Tr("已有同 id 的自己的命令，会更新它"))
	}
	if c.plan != nil {
		info.Effective = c.plan.Effective
	} else {
		pi.Notes = append(pi.Notes, fmt.Sprintf(i18n.Tr("试渲染没有通过：%s"), c.planErr))
	}
	if c.report.Warnings > 0 {
		for _, f := range c.report.Findings {
			if f.Severity == cmdspec.Warning && len(pi.Issues) < 10 {
				pi.Issues = append(pi.Issues, f.String())
			}
		}
	}
	lvl := risk.Medium
	if c.report.Existing == "builtin" {
		lvl = risk.High
		pi.Notes = append(pi.Notes, i18n.Tr("会用你的版本替换内置命令（可以恢复原样）"))
	}
	desc := fmt.Sprintf(i18n.Tr("从文件「%s」（%s）添加自定义命令「%s」：声明风险 %s，试渲染后风险 %s，%d 个错误，%d 个警告"), att.Name, att.Short(), firstNonBlank(c.t.Name, c.t.ID), info.Risk, info.Effective, info.Errors, info.Warnings)
	return &Prepared{Level: lvl, Verify: impVerify(set, att), Preview: &Preview{
		Kind: "import_template", Describe: desc, Files: []PreviewFile{impFileInfo(att)}, Import: pi, External: externalSource(callFrom(ctx).caller),
	}}, nil
}

func impTemplateRun(ctx context.Context, e *Env, a Args) (Result, error) {
	_, _, data, err := impSource(ctx, e, a.Str("manifest_file"))
	if err != nil {
		return Result{}, err
	}
	res, err := runTemplateSave(ctx, e, Args{"manifest": string(data), "overwrite_builtin": a.Bool("overwrite_builtin")})
	if err != nil {
		return Result{}, err
	}
	return res, nil
}
