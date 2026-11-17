package templates

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// RiskIssue says a script is riskier than the template declares.
type RiskIssue struct {
	Script   string // scripts key (apt, dnf, linux, windows ...)
	Declared risk.Level
	Actual   risk.Level
}

// ValidationError lists everything wrong with a template.
type ValidationError struct {
	Problems []string
	Risks    []RiskIssue
}

func (e *ValidationError) Error() string {
	var parts []string
	parts = append(parts, e.Problems...)
	for _, r := range e.Risks {
		parts = append(parts, fmt.Sprintf(i18n.Tr("脚本「%s」按规则判定为 %s，不能声明为 %s"), r.Script, r.Actual, r.Declared))
	}
	return strings.Join(parts, i18n.Tr("；"))
}

// Classify rates one script of a template with every parameter at its default (bool parameters
// default to off, strings without a default to a sample word), which is what runs unless the user
// changes a parameter; the app classifies the rendered script again at run time.
func (t Template) Classify(rules *risk.Rules, script string) risk.Level {
	out, err := t.RenderRaw(script, t.SampleValues(), false)
	if err != nil {
		out = script
	}
	return rules.Classify(out)
}

// Validate checks a template before it is saved: id, name, a known risk, at least one script, and
// that the declared risk is not below what the risk rules say about any script.
func Validate(t Template, rules *risk.Rules) error {
	ve := &ValidationError{}
	if strings.TrimSpace(t.ID) == "" {
		ve.Problems = append(ve.Problems, i18n.Tr("自定义指令的 ID 不能为空"))
	}
	if strings.TrimSpace(t.Name) == "" {
		ve.Problems = append(ve.Problems, i18n.Tr("自定义指令的名称不能为空"))
	}
	declared, err := risk.ParseLevel(t.Risk)
	if err != nil {
		ve.Problems = append(ve.Problems, i18n.Tr("风险等级必须是 low、medium 或 high"))
	}
	if len(t.Scripts) == 0 {
		ve.Problems = append(ve.Problems, i18n.Tr("至少需要一个系统的脚本"))
	}
	names := make([]string, 0, len(t.Scripts))
	for k := range t.Scripts {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		s := t.Scripts[k]
		if strings.TrimSpace(s) == "" {
			ve.Problems = append(ve.Problems, fmt.Sprintf(i18n.Tr("脚本「%s」为空"), k))
			continue
		}
		if err == nil {
			if actual := t.Classify(rules, s); actual > declared {
				ve.Risks = append(ve.Risks, RiskIssue{Script: k, Declared: declared, Actual: actual})
			}
		}
	}
	if len(ve.Problems)+len(ve.Risks) > 0 {
		return ve
	}
	return nil
}

// rowMeta is what a stored template carries besides name, group, risk, params and scripts. The params column holds
// either the plain list of parameters (older rows) or {"params": [...], "meta": {...}}.
type rowMeta struct {
	Spec        int      `json:"spec,omitempty"`
	Description string   `json:"description,omitempty"`
	Root        bool     `json:"root,omitempty"`
	Timeout     int      `json:"timeout,omitempty"`
	Needs       []string `json:"needs,omitempty"`
	Effects     *Effects `json:"effects,omitempty"`
	Result      bool     `json:"result,omitempty"`
}

func fromRow(r store.TemplateRow) (Template, error) {
	t := Template{ID: r.ID, Name: r.Name, Group: r.Group, Risk: r.Risk}
	raw := strings.TrimSpace(r.Params)
	if strings.HasPrefix(raw, "{") {
		var w struct {
			Params []Param `json:"params"`
			Meta   rowMeta `json:"meta"`
		}
		if err := json.Unmarshal([]byte(raw), &w); err != nil {
			return t, fmt.Errorf("template %s params: %w", r.ID, err)
		}
		t.Params = w.Params
		m := w.Meta
		t.Spec, t.Description, t.Root, t.Timeout, t.Needs, t.Effects, t.Result = m.Spec, m.Description, m.Root, m.Timeout, m.Needs, m.Effects, m.Result
	} else if err := json.Unmarshal([]byte(raw), &t.Params); err != nil {
		return t, fmt.Errorf("template %s params: %w", r.ID, err)
	}
	if err := json.Unmarshal([]byte(r.Scripts), &t.Scripts); err != nil {
		return t, fmt.Errorf("template %s scripts: %w", r.ID, err)
	}
	return t, nil
}

func toRow(t Template) store.TemplateRow {
	var p []byte
	m := rowMeta{t.Spec, t.Description, t.Root, t.Timeout, t.Needs, t.Effects, t.Result}
	if t.Effects.Empty() {
		m.Effects = nil
	}
	if m.Spec == 0 && m.Description == "" && !m.Root && m.Timeout == 0 && len(m.Needs) == 0 && m.Effects == nil && !m.Result {
		p, _ = json.Marshal(append([]Param{}, t.Params...))
	} else {
		p, _ = json.Marshal(map[string]any{"params": append([]Param{}, t.Params...), "meta": m})
	}
	s, _ := json.Marshal(t.Scripts)
	return store.TemplateRow{ID: t.ID, Name: t.Name, Group: t.Group, Risk: t.Risk, Params: string(p), Scripts: string(s)}
}

// Merge returns built-in templates followed by user templates. A user template with the id of a built-in one is
// that built-in as the user edited it: it replaces the built-in where it stands (Builtin stays true, Modified is set).
func Merge(builtin, user []Template) []Template {
	out := append([]Template(nil), builtin...)
	at := map[string]int{}
	for i, b := range builtin {
		at[b.ID] = i
	}
	for _, u := range user {
		if i, ok := at[u.ID]; ok {
			u.Builtin, u.Modified = true, true
			out[i] = u
			continue
		}
		u.Builtin = false
		out = append(out, u)
	}
	return out
}

// hiddenKey is the setting that holds the ids of the built-in templates the user deleted.
const hiddenKey = "templates.hidden"

// Hidden lists the built-in templates the user deleted.
func Hidden(ctx context.Context, st *store.Store) []string {
	var ids []string
	_ = json.Unmarshal([]byte(st.Setting(ctx, hiddenKey, "[]")), &ids)
	return ids
}

func setHidden(ctx context.Context, st *store.Store, ids []string) error {
	b, _ := json.Marshal(ids)
	return st.SetSetting(ctx, hiddenKey, string(b))
}

// RestoreDeleted brings every deleted built-in template back.
func RestoreDeleted(ctx context.Context, st *store.Store) error { return setHidden(ctx, st, nil) }

// All returns the built-in templates (as edited, minus the deleted ones) plus the user's own.
func All(ctx context.Context, st *store.Store) ([]Template, error) {
	b, err := Builtin()
	if err != nil {
		return nil, err
	}
	user, err := User(ctx, st)
	if err != nil {
		return nil, err
	}
	hidden := map[string]bool{}
	for _, id := range Hidden(ctx, st) {
		hidden[id] = true
	}
	var out []Template
	for _, t := range Merge(b, user) {
		if !(t.Builtin && hidden[t.ID]) {
			out = append(out, t)
		}
	}
	return out, nil
}

// User returns only the user's stored templates.
func User(ctx context.Context, st *store.Store) ([]Template, error) {
	rows, err := st.Templates(ctx)
	if err != nil {
		return nil, err
	}
	var out []Template
	for _, r := range rows {
		t, err := fromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// Save validates and stores a template. Saving one with the id of a built-in template stores the user's edit of it.
func Save(ctx context.Context, st *store.Store, t Template) error {
	rules, err := risk.Default()
	if err != nil {
		return err
	}
	t.ID = strings.TrimSpace(t.ID)
	if err := Validate(t, rules); err != nil {
		return err
	}
	// Saving a deleted built-in brings it back.
	if hs := Hidden(ctx, st); len(hs) > 0 {
		var keep []string
		for _, id := range hs {
			if id != t.ID {
				keep = append(keep, id)
			}
		}
		if len(keep) != len(hs) {
			if err := setHidden(ctx, st, keep); err != nil {
				return err
			}
		}
	}
	row := toRow(t)
	row.UpdatedAt = time.Now().Unix()
	return st.SaveTemplate(ctx, row)
}

// Delete removes a user's template. For a built-in one it is deleted from the list (and the user's edit of it
// goes): RestoreDeleted brings it back.
func Delete(ctx context.Context, st *store.Store, id string) error {
	if b, err := Builtin(); err == nil {
		for _, x := range b {
			if x.ID == id {
				if err := st.DeleteTemplate(ctx, id); err != nil {
					return err
				}
				for _, h := range Hidden(ctx, st) {
					if h == id {
						return nil
					}
				}
				return setHidden(ctx, st, append(Hidden(ctx, st), id))
			}
		}
	}
	return st.DeleteTemplate(ctx, id)
}

// Reset throws away the user's edit of a built-in template, so the original shows again.
func Reset(ctx context.Context, st *store.Store, id string) error { return st.DeleteTemplate(ctx, id) }

// RestoreOne brings one deleted built-in template back.
func RestoreOne(ctx context.Context, st *store.Store, id string) error {
	hs := Hidden(ctx, st)
	var keep []string
	for _, h := range hs {
		if h != id {
			keep = append(keep, h)
		}
	}
	if len(keep) == len(hs) {
		return nil
	}
	return setHidden(ctx, st, keep)
}
