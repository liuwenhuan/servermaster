package assistant

import (
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/shared"
)

// The writing assistants (ScopeAuthorTemplate, ScopeAuthorPlugin) are opened from the settings pages 指令 and 插件.
// They help the user write and test their own commands or plugins and nothing else: the tools are an allow-list
// enforced here, in code (a tool or operation outside it does not exist for the model and is refused with
// unknown_tool if called anyway), and the system prompt is its own (shared/llm/author-prompt.md).

// authorActions are the actions of the registry each writing assistant may call.
var authorActions = map[ScopeKind][]string{
	ScopeAuthorTemplate: {"template.list", "template.get", "template.schema", "template.validate", "template.dry_run", "template.save", "template.create"},
	ScopeAuthorPlugin:   {"plugin.list", "plugin.describe", "plugin.schema", "plugin.validate", "plugin.submit"},
}

// authorFileOps are the operations on the conversation's attachments a writing assistant may use: read a manifest the
// user attached, hand back a file it wrote. Nothing that goes to a server (upload, run, pipe, deploy_config, diff,
// download).
var authorFileOps = []string{"file.list", "file.inspect", "file.peek", "file.view", "file.create"}

// authorShared are the server tools of a writing assistant: for commands, list the servers and run a saved command on
// the one the user picked to test on (rated and approved like any run); a plugin assistant has none.
var authorShared = map[ScopeKind][]string{
	ScopeAuthorTemplate: {"list_servers", "run_template"},
}

// AuthorActions lists the registry actions a writing assistant of kind k may call (nil for any other kind).
func AuthorActions(k ScopeKind) []string { return slices.Clone(authorActions[k]) }

// authorAllowsAction says whether a writing session may call the action "domain.op".
func (s *Session) authorAllowsAction(name string) bool {
	k := s.cfg.Scope.Kind
	if slices.Contains(authorActions[k], name) {
		return true
	}
	return s.cfg.Files != nil && slices.Contains(authorFileOps, name)
}

// authorAllowsTool says whether a writing session has the tool name (a shared tool, a domain or a helper).
func (s *Session) authorAllowsTool(name string) bool {
	if name == "describe_action" || slices.Contains(authorShared[s.cfg.Scope.Kind], name) {
		return true
	}
	for _, a := range authorActions[s.cfg.Scope.Kind] {
		if d, _, _ := strings.Cut(a, "."); d == name {
			return true
		}
	}
	return name == "file" && s.cfg.Files != nil
}

// authorTools are the tools of a writing session: its shared tools, its operations grouped by domain, and
// describe_action (which answers only for those operations).
func authorTools(cfg Config) ([]llm.Tool, error) {
	all, err := llm.SharedTools(false)
	if err != nil {
		return nil, err
	}
	var out []llm.Tool
	for _, t := range all {
		if slices.Contains(authorShared[cfg.Scope.Kind], t.Function.Name) {
			out = append(out, t)
		}
	}
	if cfg.Actions == nil {
		return out, nil
	}
	keep := func(a actions.Action) bool {
		n := a.Name()
		return slices.Contains(authorActions[cfg.Scope.Kind], n) || cfg.Files != nil && slices.Contains(authorFileOps, n)
	}
	for _, d := range cfg.Actions.DomainToolsWhere(keep) {
		var t llm.Tool
		t.Type = "function"
		t.Function.Name, t.Function.Description, t.Function.Parameters = d.Name, d.Description, d.Schema
		out = append(out, t)
	}
	var t llm.Tool
	t.Type = "function"
	t.Function.Name = "describe_action"
	t.Function.Description = "The exact parameters, risk level and description of one of your operations, e.g. `template.validate`."
	t.Function.Parameters = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","description":"domain.op"}},"required":["action"]}`)
	return append(out, t), nil
}

// authorPrompt renders the system prompt of a writing session.
func authorPrompt(cfg Config) string {
	vars := map[string]string{"lang": cfg.Lang}
	switch cfg.Scope.Kind {
	case ScopeAuthorTemplate:
		vars["template"] = "1"
		vars["template_guide"] = actions.TemplateAuthoringGuide()
	case ScopeAuthorPlugin:
		vars["plugin"] = "1"
		vars["plugin_guide"] = strings.TrimSpace(string(shared.Read("llm/plugin-authoring.md")))
	}
	if cfg.Files != nil {
		vars["files"] = "1"
	}
	return renderPrompt(string(shared.Read("llm/author-prompt.md")), vars)
}

// ToolNames lists the names of the tools the model is offered in this session, sorted (for tests and the interface).
func (s *Session) ToolNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.tools))
	for _, t := range s.tools {
		out = append(out, t.Function.Name)
	}
	sort.Strings(out)
	return out
}

// Tools are the tools the model is offered in this session.
func (s *Session) Tools() []llm.Tool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tools)
}

// Kind is the scope kind of the session.
func (s *Session) Kind() ScopeKind { return s.cfg.Scope.Kind }

// System is the system prompt the session sends (as sent, for tests and the "实际发送内容" view).
func (s *Session) System() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.system
}
