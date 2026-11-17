package mgr

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"testing/fstest"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

var _ actions.PluginService = (*Manager)(nil)

func (m *Manager) brief(ctx context.Context, e *entry) actions.PluginBrief {
	s := m.summary(ctx, e)
	b := actions.PluginBrief{ID: s.ID, Name: s.Name, Version: s.Version, Description: s.Description, Source: s.Source,
		Status: string(s.Status), Enabled: s.Enabled, Configured: len(s.Missing) == 0, Dangerous: s.Dangerous, Profiles: s.Profiles, Default: s.DefaultProfile}
	if e.broken != "" {
		return b
	}
	for i := range e.m.Actions {
		a := &e.m.Actions[i]
		ab := actions.PluginActionBrief{Name: e.m.ID + "." + a.Name, Summary: a.Summary, Risk: plugin.EffectiveRisk(a).String()}
		for _, p := range a.Params {
			ab.Params = append(ab.Params, p.Name)
		}
		b.Actions = append(b.Actions, ab)
	}
	return b
}

// PluginList implements actions.PluginService (no settings values, no secrets).
func (m *Manager) PluginList(ctx context.Context) []actions.PluginBrief {
	m.mu.Lock()
	es := make([]*entry, 0, len(m.ent))
	for _, e := range m.ent {
		es = append(es, e)
	}
	m.mu.Unlock()
	sort.Slice(es, func(i, j int) bool { return es[i].m.ID < es[j].m.ID })
	out := make([]actions.PluginBrief, 0, len(es))
	for _, e := range es {
		b := m.brief(ctx, e)
		b.Actions = nil // the list is short; describe has the actions
		out = append(out, b)
	}
	return out
}

// PluginDescribe implements actions.PluginService.
func (m *Manager) PluginDescribe(ctx context.Context, id string) (actions.PluginBrief, bool) {
	e, err := m.get(id)
	if err != nil {
		return actions.PluginBrief{}, false
	}
	return m.brief(ctx, e), true
}

// draftFS builds a file system from a draft for the linter.
func draftFS(files map[string]string) fs.FS {
	mf := fstest.MapFS{}
	for p, c := range files {
		mf[p] = &fstest.MapFile{Data: []byte(c), Mode: 0o644}
	}
	return mf
}

func toFindings(fs []plugin.Finding) (out []actions.PluginFinding, errs, warns int) {
	for _, f := range fs {
		out = append(out, actions.PluginFinding{Severity: string(f.Severity), Code: f.Code, Where: f.Where, Message: f.Message})
		switch f.Severity {
		case plugin.SevError:
			errs++
		case plugin.SevWarn:
			warns++
		}
	}
	return
}

func (m *Manager) existingActions() []string {
	if m.o.Registry == nil {
		return nil
	}
	var out []string
	for _, a := range m.o.Registry.List() {
		if a.Plugin == "" {
			out = append(out, a.Name())
		}
	}
	return out
}

// PluginValidate implements actions.PluginService: manifest, lint and the package checks, nothing written.
func (m *Manager) PluginValidate(files map[string]string) actions.PluginValidation {
	fsys := draftFS(files)
	all := plugin.Lint(fsys, plugin.LintOptions{ExistingActions: m.existingActions()})
	v := actions.PluginValidation{}
	if mf, err := plugin.Parse([]byte(files["plugin.yaml"])); err == nil {
		v.ID, v.Name, v.Version = mf.ID, mf.Name, mf.Version
	}
	if !plugin.HasErrors(all) {
		raw := map[string][]byte{}
		for p, c := range files {
			raw[p] = []byte(c)
		}
		c, err := m.pk.FromDraft(raw, pkg.Origin{Kind: pkg.OriginDraft})
		if err != nil {
			msg := err.Error()
			var fe *pkg.FindingsError
			if errors.As(err, &fe) {
				msg = strings.Join(fe.Problems, "; ")
			}
			all = append(all, plugin.Finding{Severity: plugin.SevError, Code: "package", Message: msg})
		} else {
			v.Dangerous, v.DangerReasons = c.Review.Danger, c.Review.Reasons
			c.Close()
		}
	}
	var errs, warns int
	v.Findings, errs, warns = toFindings(all)
	if v.Findings == nil {
		v.Findings = []actions.PluginFinding{}
	}
	v.Errors, v.Warnings, v.OK = errs, warns, errs == 0
	return v
}

// PluginDraft implements actions.PluginService: checks the files and describes the plugin for the confirmation card.
func (m *Manager) PluginDraft(files map[string]string) (actions.PluginDraft, error) {
	v := m.PluginValidate(files)
	if !v.OK {
		var first []string
		for _, f := range v.Findings {
			if f.Severity == string(plugin.SevError) {
				first = append(first, f.Code+": "+f.Message)
				if len(first) == 3 {
					break
				}
			}
		}
		return actions.PluginDraft{}, fmt.Errorf("the plugin has %d errors (run plugin.validate and fix them): %s", v.Errors, strings.Join(first, "; "))
	}
	if _, err := m.get(v.ID); err == nil {
		if e, _ := m.get(v.ID); e != nil && e.builtin {
			return actions.PluginDraft{}, fmt.Errorf("the id %q belongs to an official plugin: choose another id", v.ID)
		}
	}
	cp := make(map[string]string, len(files))
	for k, c := range files {
		cp[k] = c
	}
	summary := ""
	if mf, err := plugin.Parse([]byte(files["plugin.yaml"])); err == nil {
		summary = mf.Description
	}
	return actions.PluginDraft{Files: cp, ID: v.ID, Name: v.Name, Version: v.Version, Summary: summary,
		Dangerous: v.Dangerous, DangerReasons: v.DangerReasons, Findings: v.Findings}, nil
}

// PromptSection is the text added to the assistant's system prompt about the enabled plugins ("" when there are
// none). It changes when plugins are turned on and off (OnChange tells the app to ask for it again).
func (m *Manager) PromptSection(ctx context.Context) string {
	var lines []string
	multi := false
	for _, s := range m.List(ctx) {
		if !s.Enabled || s.Broken != "" {
			continue
		}
		e, err := m.get(s.ID)
		if err != nil {
			continue
		}
		var names []string
		for i := range e.m.Actions {
			names = append(names, e.m.Actions[i].Name)
		}
		line := fmt.Sprintf("- %s (%s): %s Actions: %s.", s.ID, s.Name, strings.TrimSpace(s.Description), strings.Join(names, ", "))
		if len(s.Profiles) > 1 {
			multi = true
			line += fmt.Sprintf(" Accounts (profiles): %s; default: %s.", strings.Join(s.Profiles, ", "), s.DefaultProfile)
		}
		if s.Dangerous {
			line += " Runs third-party code."
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	out := "Enabled plugins (their actions are domain tools named after the plugin id; each is described by describe_action):\n" + strings.Join(lines, "\n")
	if multi {
		out += "\n- A plugin with several accounts takes an optional `account` parameter. When the user did not say which account to use, ask which one before calling a plugin action; do not guess. Say which account a change was made on."
	}
	out += "\n- Plugins are turned on, configured and given secrets by the user on the plugins page; you cannot do that. If a plugin action fails with plugin_not_configured, tell the user to configure it there."
	return out
}
