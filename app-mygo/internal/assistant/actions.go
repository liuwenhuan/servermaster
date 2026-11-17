package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// The app's actions as tools of the assistant. One tool per domain (`server`, `group`, `billing`, `settings`,
// `template`, …) whose `op` argument picks the operation, plus `list_actions` and `describe_action` to look things up
// and `ask_secret` to have the user type a password. Everything goes through the actions registry, so the arguments are
// checked and approved there, and what the assistant can do grows with the registry (nothing is listed by hand).

// secretAnswer is what the user typed for ask_secret.
type secretAnswer struct {
	value string
	ok    bool
}

// actionTools are the registry's tools: with all, every domain plus list/describe/ask_secret (a session of all
// servers); otherwise only the `file` domain. The `file` domain is left out when the session has no attachments.
func actionTools(reg *actions.Registry, all, withFiles bool) []llm.Tool {
	var out []llm.Tool
	add := func(name, desc string, schema json.RawMessage) {
		var t llm.Tool
		t.Type = "function"
		t.Function.Name, t.Function.Description, t.Function.Parameters = name, desc, schema
		out = append(out, t)
	}
	for _, d := range reg.DomainTools() {
		if d.Name == "file" && !withFiles || d.Name != "file" && !all {
			continue
		}
		add(d.Name, d.Description, d.Schema)
	}
	if !all {
		return out
	}
	add("list_actions", "List what the app can do: every action as `domain.op: summary [risk]`. Optionally only one domain.",
		json.RawMessage(`{"type":"object","properties":{"domain":{"type":"string"}}}`))
	add("describe_action", "The exact parameters, risk level and description of one action, e.g. `server.add`.",
		json.RawMessage(`{"type":"object","properties":{"action":{"type":"string","description":"domain.op"}},"required":["action"]}`))
	add("ask_secret", "Ask the user to type a password or key in a private box. The text never reaches you: you get a placeholder like ‹SECRET_1›, "+
		"which you pass as the value of a secret parameter (for example `password` of server.add). Use it whenever an action needs a secret the user has not given.",
		json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string","description":"What it is for, one sentence, e.g. the SSH password of web-1."}},"required":["prompt"]}`))
	return out
}

// terminalTools is the `terminal` domain, for the assistant of a terminal tab.
func terminalTools(reg *actions.Registry) []llm.Tool {
	var out []llm.Tool
	for _, d := range reg.DomainTools() {
		if d.Name != "terminal" {
			continue
		}
		var t llm.Tool
		t.Type = "function"
		t.Function.Name, t.Function.Description, t.Function.Parameters = d.Name, d.Description, d.Schema
		out = append(out, t)
	}
	return out
}

// actionTool handles a tool call that belongs to the registry; handled is false for any other tool.
func (s *Session) actionTool(ctx context.Context, name string, raw json.RawMessage, emit func(Event)) (result, summary string, handled bool, err error) {
	reg := s.cfg.Actions
	if reg == nil {
		return "", "", false, nil
	}
	author := s.cfg.Scope.Kind.Authoring()
	if !author && s.cfg.Scope.Kind != ScopeAll && (s.cfg.Files == nil || name != "file") && (s.cfg.TerminalID == "" || name != "terminal") {
		return "", "", false, nil // a session of some servers only has the file tool
	}
	switch name {
	case "list_actions":
		var a struct{ Domain string }
		_ = json.Unmarshal(raw, &a)
		var lines []string
		for _, ac := range reg.List() {
			if a.Domain == "" || ac.Domain == a.Domain {
				lines = append(lines, fmt.Sprintf("%s: %s [%s]", ac.Name(), ac.Summary, ac.Risk))
			}
		}
		sort.Strings(lines)
		return strings.Join(lines, "\n"), fmt.Sprintf(i18n.Tr("%d 个动作"), len(lines)), true, nil
	case "describe_action":
		var a struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", "", true, coded(CodeBadArgs, "invalid arguments: %v", err)
		}
		d, ok := reg.Describe(a.Action)
		if !ok || author && !s.authorAllowsAction(a.Action) {
			return "", "", true, coded(CodeUnknownTool, "unknown action %q", a.Action)
		}
		b, _ := json.Marshal(d)
		return string(b), a.Action, true, nil
	case "ask_secret":
		var a struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &a)
		ph, err := s.askSecret(ctx, emit, a.Prompt)
		if err != nil {
			return "", "", true, err
		}
		b, _ := json.Marshal(map[string]string{"placeholder": ph})
		return string(b), i18n.Tr("用户已输入（不会发给模型）"), true, nil
	}
	known := false
	for _, d := range reg.Domains() {
		if d == name {
			known = true
		}
	}
	if !known {
		return "", "", false, nil
	}
	res, sum, err := s.callAction(ctx, name, raw, emit)
	return res, sum, true, err
}

// askSecret has the user type a secret in the chat (a card, not a message): the value is kept as a placeholder of
// this session and never goes to the model.
func (s *Session) askSecret(ctx context.Context, emit func(Event), prompt string) (string, error) {
	s.mu.Lock()
	s.confirmN++
	id := fmt.Sprintf("s%d", s.confirmN)
	ch := make(chan secretAnswer, 1)
	s.secrets[id] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.secrets, id); s.mu.Unlock() }()
	emit(Event{Kind: EvSecret, ConfirmID: id, Text: prompt})
	select {
	case a := <-ch:
		if !a.ok || a.value == "" {
			return "", &toolError{CodeDenied, ErrDenied}
		}
		return s.red.AddSecret(a.value), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ProvideSecret answers an EvSecret: the typed value, or ok=false when the user cancelled.
func (s *Session) ProvideSecret(id, value string, ok bool) bool {
	s.mu.Lock()
	ch := s.secrets[id]
	s.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- secretAnswer{value, ok}:
		return true
	default:
		return false
	}
}

// callAction runs `domain` + args["op"] through the registry.
func (s *Session) callAction(ctx context.Context, domain string, raw json.RawMessage, emit func(Event)) (string, string, error) {
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return "", "", coded(CodeBadArgs, "invalid arguments: %v", err)
	}
	op, _ := args["op"].(string)
	if op == "" {
		return "", "", coded(CodeBadArgs, "op is required: one of the operations listed in the tool description")
	}
	delete(args, "op")
	name := domain + "." + op
	ac, ok := s.cfg.Actions.Get(name)
	if !ok || s.cfg.Scope.Kind.Authoring() && !s.authorAllowsAction(name) {
		return "", "", coded(CodeUnknownTool, "unknown operation %q of %s", op, domain)
	}
	// Placeholders back to real values. A secret parameter takes the secrets the user typed (it goes straight to the
	// keychain, never back to the model); any other parameter refuses them.
	secret := map[string]bool{}
	for _, p := range ac.Params {
		if p.Type == actions.Secret {
			secret[p.Name] = true
		}
	}
	for k, v := range args {
		r, err := s.restoreValue(v, secret[k])
		if err != nil {
			return "", "", err
		}
		args[k] = r
	}
	if domain == "file" {
		if err := s.scopeFileServers(ctx, ac, args); err != nil {
			return "", "", err
		}
	}
	b, _ := json.Marshal(args)
	caller := actions.Caller{
		Source: "assistant",
		AskLow: s.askAll(),
		AutoBy: func(r actions.Request) (string, string) {
			by, policy := s.actionAutoBy(r)
			if by == actions.AutoSession {
				var targets []string
				if r.Preview != nil {
					targets = r.Preview.Targets
				}
				s.noteAuto(ctx, emit, targets, r.Describe, "", r.Level)
			}
			return by, policy
		},
		Files:    s.fileResolver(),
		Redact:   s.redactForModel,
		Progress: s.cfg.Progress,
		Image:    s.takeImage,
		Approve: func(ctx context.Context, r actions.Request) error {
			var targets []string // none for a change of the app; the servers of a file transfer
			if r.Preview != nil {
				targets = r.Preview.Targets
			}
			return s.confirmActionWith(ctx, emit, targets, r.Describe, r.Level, "", r.Preview)
		},
	}
	if s.cfg.TerminalID != "" {
		ctx = actions.WithTerminal(ctx, s.cfg.TerminalID)
	}
	ctx = actions.WithTermRun(ctx, s.cfg.TermRun)
	res, err := s.cfg.Actions.Call(ctx, caller, name, b)
	if err != nil {
		switch actions.Code(err) {
		case "bad_args":
			return "", "", coded(CodeBadArgs, "%v", err)
		case "unknown_action":
			return "", "", coded(CodeUnknownTool, "%v", err)
		case "denied":
			return "", "", &toolError{CodeDenied, ErrDenied}
		case "not_permitted":
			return "", "", &toolError{CodeNotPermitted, err}
		case "changed":
			return "", "", &toolError{CodeFileChanged, err}
		}
		return "", "", err
	}
	if res.Content {
		s.mu.Lock()
		s.contentCall = true
		s.mu.Unlock()
	}
	out, _ := json.Marshal(res.Data)
	if res.Data == nil {
		out = []byte(`{"ok":true}`)
	}
	sum := res.Summary
	if sum == "" {
		sum = name
	}
	return string(out), sum, nil
}

// restoreValue restores placeholders in a decoded JSON value (strings anywhere inside it).
func (s *Session) restoreValue(v any, secret bool) (any, error) {
	switch x := v.(type) {
	case string:
		if secret {
			return s.restoreForHost(x)
		}
		return s.restore(x)
	case []any:
		for i := range x {
			r, err := s.restoreValue(x[i], secret)
			if err != nil {
				return nil, err
			}
			x[i] = r
		}
	case map[string]any:
		for k := range x {
			r, err := s.restoreValue(x[k], secret)
			if err != nil {
				return nil, err
			}
			x[k] = r
		}
	}
	return v, nil
}
