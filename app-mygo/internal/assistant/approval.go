package assistant

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// Approval is how much one conversation approves by itself, chosen by the user in its window. Only the interface
// sets it (Session.SetApproval): no tool of the model and no action reaches it, so neither the assistant nor an MCP or
// command-line caller can change it, and it never applies to external calls (they have their own Caller).
//
// The rules, in code rather than in the prompt:
//   - high risk always asks (whatever the level; the global "approve.high_ok" setting is not a conversation level);
//   - a call whose preview says AlwaysAsk (authorized_keys writes) always asks;
//   - the level in effect is never above the user's setting actions.KeyAssistantMax (Config.ApprovalMax), read at
//     every decision, so lowering the setting takes effect at once in the conversations already open;
//   - ApproveAsk asks for every command, template, test and action, read-only ones included, and ignores the global
//     auto-approve settings too.
type Approval string

const (
	ApproveAsk    Approval = "ask"    // everything asks, read-only included
	ApproveRead   Approval = "read"   // the default: read-only runs by itself, the rest asks (or follows the settings)
	ApproveMedium Approval = "medium" // medium risk runs by itself too (when the setting allows it)
)

// Approvals are the levels, lowest first.
var Approvals = []Approval{ApproveAsk, ApproveRead, ApproveMedium}

// ParseApproval reads a level; ok is false for an unknown one.
func ParseApproval(s string) (Approval, bool) {
	a := Approval(s)
	return a, slices.Contains(Approvals, a)
}

func (a Approval) rank() int { return slices.Index(Approvals, a) }

// ApprovalState is the level of a conversation: what the user chose, the cap of the settings and what is in effect.
type ApprovalState struct {
	Chosen    Approval `json:"chosen"`
	Max       Approval `json:"max"`
	Effective Approval `json:"effective"`
}

// SetApproval sets the level of this conversation; it is for the interface only (the user's choice). A level above the
// cap of the settings is kept as chosen but only the cap is in effect (ApprovalState says so).
func (s *Session) SetApproval(a Approval) error {
	if _, ok := ParseApproval(string(a)); !ok {
		return fmt.Errorf("unknown approval level %q", a)
	}
	s.mu.Lock()
	old := s.approval
	s.approval = a
	s.mu.Unlock()
	if old != a {
		st := s.Approval()
		s.audit("system", fmt.Sprintf("approval level set by the user: %s (in effect: %s)", a, st.Effective), "")
	}
	return nil
}

// Approval returns the level of this conversation.
func (s *Session) Approval() ApprovalState {
	s.mu.Lock()
	chosen := s.approval
	s.mu.Unlock()
	if chosen == "" {
		chosen = ApproveRead
		if a, ok := ParseApproval(string(s.cfg.Approval)); ok {
			chosen = a
		}
	}
	max := ApproveRead
	if s.cfg.ApprovalMax != nil {
		if m, ok := ParseApproval(string(s.cfg.ApprovalMax())); ok {
			max = m
		}
	}
	eff := chosen
	if eff.rank() > max.rank() {
		eff = max
	}
	return ApprovalState{Chosen: chosen, Max: max, Effective: eff}
}

// askAll says whether the user wants to approve everything in this conversation.
func (s *Session) askAll() bool { return s.Approval().Effective == ApproveAsk }

// sessionAuto says whether the conversation's level approves a call of this level by itself. High never is.
func (s *Session) sessionAuto(lvl risk.Level, alwaysAsk bool) bool {
	if alwaysAsk || lvl != risk.Medium {
		return false
	}
	return s.Approval().Effective == ApproveMedium
}

// actionAutoBy is the Caller.AutoBy of the assistant's action calls: the conversation's level first, then the global
// settings (Config.ActionAuto), unless the user wants to approve everything.
func (s *Session) actionAutoBy(r actions.Request) (string, string) {
	if s.askAll() {
		return "", ""
	}
	if s.sessionAuto(r.Level, r.Preview != nil && r.Preview.AlwaysAsk) {
		return actions.AutoSession, string(ApproveMedium)
	}
	if s.cfg.ActionAuto != nil && s.cfg.ActionAuto(r) {
		return actions.AutoPolicy, ""
	}
	return "", ""
}

// ApprovalChangeEvent is the line of the actions' audit trail for a change of a conversation's level by the user
// (Source "gui"); the interface records it with Host.Record when it calls SetApproval.
func ApprovalChangeEvent(chat string, from, to Approval) actions.Event {
	b, _ := json.Marshal(map[string]string{"from": string(from), "to": string(to), "chat": chat})
	return actions.Event{Source: "gui", Action: "assistant.session_approve", Args: string(b), Verdict: "approved"}
}
