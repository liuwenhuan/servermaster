package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The plugin actions: what the assistant, MCP and the CLI may do about plugins. Reading (list, describe, schema,
// validate) is open. Writing a plugin is only a proposal: plugin.submit hands the files to the app, which asks the
// user in the chat; installing, enabling, secrets, profiles, the MCP/CLI switches and import/export of plugins are
// the user's own operations in the settings page and are deliberately not actions (see the RegisterNotOpen calls).

// Settings keys of the global MCP / CLI switches for plugins (the per-plugin switches live in the plugin's own record
// "pluginmeta.<id>", written by the plugin manager).
const (
	SettingPluginsMCP = "plugins.mcp_open"
	SettingPluginsCLI = "plugins.cli_open"
)

// PluginBrief is what the assistant sees of one plugin: never settings values or secrets.
type PluginBrief struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Version     string              `json:"version"`
	Description string              `json:"description,omitempty"`
	Source      string              `json:"source"`
	Status      string              `json:"status"` // unconfigured | disabled | enabled
	Enabled     bool                `json:"enabled"`
	Configured  bool                `json:"configured"`
	Dangerous   bool                `json:"third_party_code,omitempty"`
	Profiles    []string            `json:"profiles,omitempty"`
	Default     string              `json:"default_profile,omitempty"`
	Actions     []PluginActionBrief `json:"actions,omitempty"`
}

// PluginActionBrief is one action of a plugin.
type PluginActionBrief struct {
	Name    string   `json:"name"` // id.name
	Summary string   `json:"summary"`
	Risk    string   `json:"risk"`
	Params  []string `json:"params,omitempty"`
}

// PluginFinding is one result of checking a plugin.
type PluginFinding struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Where    string `json:"where,omitempty"`
	Message  string `json:"message"`
}

// PluginValidation is the result of plugin.validate.
type PluginValidation struct {
	OK            bool            `json:"ok"`
	ID            string          `json:"id,omitempty"`
	Name          string          `json:"name,omitempty"`
	Version       string          `json:"version,omitempty"`
	Errors        int             `json:"errors"`
	Warnings      int             `json:"warnings"`
	Findings      []PluginFinding `json:"findings"`
	Dangerous     bool            `json:"third_party_code"`
	DangerReasons []string        `json:"third_party_reasons,omitempty"`
}

// PluginDraft is a plugin the assistant wrote, waiting for the user to confirm it in the chat.
type PluginDraft struct {
	Files         map[string]string
	ID            string
	Name          string
	Version       string
	Summary       string
	Dangerous     bool
	DangerReasons []string
	Findings      []PluginFinding
}

// PluginService is the plugin manager as the actions see it (the manager lives in internal/plugin/mgr, which depends
// on this package, so the dependency is turned around here).
type PluginService interface {
	PluginList(ctx context.Context) []PluginBrief
	PluginDescribe(ctx context.Context, id string) (PluginBrief, bool)
	// PluginValidate checks a plugin given as files (path -> content); nothing is written.
	PluginValidate(files map[string]string) PluginValidation
	// PluginDraft checks the files and makes the draft the app shows the user; an error means it cannot be proposed.
	PluginDraft(files map[string]string) (PluginDraft, error)
	// DefaultProfile is the profile used by calls that give no account ("" when unknown).
	DefaultProfile(id string) string
}

// PluginSubmitter is an optional part of Host: the app shows the draft to the user in the chat ("plugin written")
// and, when the user confirms, imports it as installed-but-not-enabled. It returns when the card is shown, not when
// the user answers.
type PluginSubmitter interface {
	PluginDraftSubmitted(ctx context.Context, d PluginDraft) error
}

func init() {
	register(pluginActions)
	for _, s := range []Setting{
		{Key: SettingPluginsMCP, Label: i18n.Tr("允许插件对 MCP 开放"), Type: Bool, Default: "false",
			Desc: "Global switch: plugin actions may be used by MCP clients (each plugin has its own switch too). Not changeable by the assistant."},
		{Key: SettingPluginsCLI, Label: i18n.Tr("允许插件对命令行开放"), Type: Bool, Default: "false",
			Desc: "Global switch: plugin actions may be used from the command line (each plugin has its own switch too). Not changeable by the assistant."},
	} {
		s.AIWritable = false
		RegisterSetting(s)
	}
	RegisterNotOpen("plugin.*", "settings of plugins (plugin.<id>.<profile>.<key>); the user edits them in the plugins page")
	RegisterNotOpen("pluginmeta.*", "state of a plugin (enabled, MCP/CLI switches, profiles, risk acknowledgement); the user manages it in the plugins page")
}

// pluginSettingKey says whether a settings key belongs to the plugin system.
func pluginSettingKey(key string) bool {
	return strings.HasPrefix(key, "plugin.") || strings.HasPrefix(key, "pluginmeta.")
}

const pluginAuthoringGuide = `How to write a plugin for the user:
1. Call plugin.schema once: it returns the plugin specification, the JSON Schema of plugin.yaml and worked examples.
2. Ask the user which service and API they want to use and what it should be able to do. Never ask for tokens or passwords in the chat: the user types them into the plugin's settings page.
3. Write the files as {path: content} (plugin.yaml is required; tests/*.yaml and README.md are welcome). Prefer declarative HTTP plugins; use a process plugin only when HTTP cannot do it.
4. Call plugin.validate with the files and fix every error. Read the warnings.
5. Call plugin.submit. It does not install or enable anything: the user sees a card in the chat and confirms the import, then turns the plugin on in the settings page. You cannot confirm or enable it.
Rules: put secrets only in settings of type secret and use them only in the auth section; declare every host in permissions.network; declare risk honestly (reads low, changes medium, deletes high); never put a secret placeholder into a file.`

func pluginActions() []Action {
	return []Action{
		{
			Domain: "plugin", Op: "list", Risk: risk.Low,
			Summary:  "List the installed plugins with their status (unconfigured, disabled, enabled), whether they are configured, their profiles and what each can do. Never shows settings values or secrets.",
			Describe: func(Args) string { return i18n.Tr("列出插件") },
			Covers:   []string{"plugin:list"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				svc, err := pluginSvc(e)
				if err != nil {
					return Result{}, err
				}
				l := svc.PluginList(ctx)
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 个插件"), len(l)), Data: map[string]any{"plugins": l}}, nil
			},
		},
		{
			Domain: "plugin", Op: "describe", Risk: risk.Low,
			Summary:  "Show one plugin: status, profiles (accounts) and its actions with parameters and risk. If it is not enabled or not configured, tell the user to do it on the plugins page.",
			Params:   []Param{{Name: "id", Type: String, Desc: "Plugin id (see plugin.list).", Required: true}},
			Describe: func(a Args) string { return fmt.Sprintf(i18n.Tr("查看插件「%s」"), a.Str("id")) },
			Covers:   []string{"plugin:describe"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				svc, err := pluginSvc(e)
				if err != nil {
					return Result{}, err
				}
				b, ok := svc.PluginDescribe(ctx, a.Str("id"))
				if !ok {
					return Result{}, fail("bad_args", ErrBadArgs, "no plugin %q (see plugin.list)", a.Str("id"))
				}
				return Result{Summary: b.Name + " " + b.Version + " (" + b.Status + ")", Data: b}, nil
			},
		},
		{
			Domain: "plugin", Op: "schema", Risk: risk.Low,
			Summary:  "Return everything needed to write a plugin correctly: the specification, the JSON Schema of plugin.yaml, worked examples and the authoring guide. Call it before plugin.validate.",
			Describe: func(Args) string { return i18n.Tr("读取插件的编写规范") },
			Covers:   []string{"plugin:schema"},
			Run: func(context.Context, *Env, Args) (Result, error) {
				ex := docs.PluginExamples()
				names := make([]string, 0, len(ex))
				for n := range ex {
					names = append(names, n)
				}
				sort.Strings(names)
				type file struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				var files []file
				for _, n := range names {
					files = append(files, file{n, ex[n]})
				}
				return Result{Summary: "plugin specification", Data: map[string]any{
					"spec":        docs.PluginSpec(),
					"json_schema": json.RawMessage(docs.PluginSchema()),
					"examples":    files,
					"guide":       pluginAuthoringGuide,
					"workflow":    "plugin.schema -> plugin.validate -> plugin.submit (the user confirms in the chat)",
				}}, nil
			},
		},
		{
			Domain: "plugin", Op: "validate", Risk: risk.Low,
			Summary: "Check a plugin (its files) without writing anything: manifest schema, template references, permissions, risk floors per HTTP method, secrets only in auth, executables. Returns findings with severity error, warn or info; errors must be fixed before plugin.submit.",
			Params: []Param{
				{Name: "files", Type: Object, Desc: "The plugin files as an object {path: text}, e.g. {\"plugin.yaml\": \"...\", \"tests/basic.yaml\": \"...\"}. plugin.yaml is required.", Required: true, NoAudit: true},
			},
			Describe: func(Args) string { return i18n.Tr("检查插件文件（只检查，不保存）") },
			Covers:   []string{"plugin:validate"},
			Run: func(_ context.Context, e *Env, a Args) (Result, error) {
				svc, err := pluginSvc(e)
				if err != nil {
					return Result{}, err
				}
				files, err := pluginFiles(a)
				if err != nil {
					return Result{}, err
				}
				v := svc.PluginValidate(files)
				return Result{Summary: fmt.Sprintf("%d errors, %d warnings", v.Errors, v.Warnings), Data: v}, nil
			},
		},
		{
			Domain: "plugin", Op: "submit", Risk: risk.Low,
			Summary: "Propose a plugin you wrote: the files are checked and shown to the user in the chat as a card \"plugin written\". Nothing is saved, installed or enabled; the user confirms the import and turns it on themselves. Call plugin.validate first and fix all errors.",
			Params: []Param{
				{Name: "files", Type: Object, Desc: "The plugin files as an object {path: text}. plugin.yaml is required.", Required: true, NoAudit: true},
			},
			Describe: func(a Args) string {
				id := ""
				if f, err := pluginFiles(a); err == nil {
					id = pluginIDGuess(f["plugin.yaml"])
				}
				if id == "" {
					return i18n.Tr("提交一个新写的插件给你确认（不会安装或启用）")
				}
				return fmt.Sprintf(i18n.Tr("提交新写的插件「%s」给你确认（不会安装或启用）"), id)
			},
			Covers: []string{"plugin:submit"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				svc, err := pluginSvc(e)
				if err != nil {
					return Result{}, err
				}
				files, err := pluginFiles(a)
				if err != nil {
					return Result{}, err
				}
				d, err := svc.PluginDraft(files)
				if err != nil {
					return Result{}, fail("bad_args", ErrBadArgs, "%v", err)
				}
				sub, ok := e.Host.(PluginSubmitter)
				if !ok {
					return Result{}, fail("exec_failed", ErrNotAllowed, "there is no window to show the plugin to the user in; ask the user to save the files and import them in the plugins page")
				}
				if err := sub.PluginDraftSubmitted(ctx, d); err != nil {
					return Result{}, err
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("已把插件「%s」提交给用户确认"), d.Name), Data: map[string]any{
					"status": "waiting_for_user", "id": d.ID, "version": d.Version,
					"note": "The user has to confirm the import in the chat and turn the plugin on in the plugins page. You cannot do either; tell the user what to do next.",
				}}, nil
			},
		},
	}
}

func pluginSvc(e *Env) (PluginService, error) {
	if e == nil || e.Plugins == nil {
		return nil, fail("exec_failed", ErrNotAllowed, "plugins are not available")
	}
	return e.Plugins, nil
}

// maxPluginDraftBytes bounds what plugin.validate and plugin.submit take (the import limit of a package is 5 MB).
const maxPluginDraftBytes = 2 << 20

// pluginFiles reads the files argument: an object of path -> text, with no secret placeholders in it.
func pluginFiles(a Args) (map[string]string, error) {
	raw := a.Obj("files")
	if len(raw) == 0 {
		return nil, fail("bad_args", ErrBadArgs, "files must be an object {path: text} with at least plugin.yaml")
	}
	out := map[string]string{}
	total := 0
	for p, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, fail("bad_args", ErrBadArgs, "files[%q] must be text", p)
		}
		if strings.Contains(s, "‹SECRET_") {
			return nil, fail("bad_args", ErrBadArgs, "files[%q] contains a secret placeholder: plugins never carry secrets; the user types them into the plugin's settings", p)
		}
		total += len(s)
		out[p] = s
	}
	if total > maxPluginDraftBytes {
		return nil, fail("bad_args", ErrBadArgs, "the files are larger than %d MB", maxPluginDraftBytes>>20)
	}
	if _, ok := out["plugin.yaml"]; !ok {
		return nil, fail("bad_args", ErrBadArgs, "plugin.yaml is missing")
	}
	return out, nil
}

// pluginIDGuess reads the id: line of a manifest for the approval text, without parsing the whole file.
func pluginIDGuess(manifest string) string {
	for _, l := range strings.Split(manifest, "\n") {
		if v, ok := strings.CutPrefix(l, "id:"); ok {
			v, _, _ = strings.Cut(v, "#")
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}
