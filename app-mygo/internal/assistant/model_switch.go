package assistant

import (
	"encoding/json"
	"errors"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

// ModelChoice is a model to go on with in a conversation (the model menu of the window).
type ModelChoice struct {
	Model      Model  // the client
	Name       string // the model's name, for the record ("gpt-4o-mini")
	ProviderID string
	// Trusted: the provider is a local model the user trusts (nothing redacted). A conversation that ran with a trusted
	// model cannot go on with one that is not: what it holds was never redacted.
	Trusted bool
	Vision  llm.Vision
}

// SetModel switches the model of the conversation; it is for the interface (the user's choice). It takes effect at the
// start of the next turn (a turn that is running finishes with the model it started with); everything said so far
// stays in the context. The switch is written to the audit trail when it takes effect.
func (s *Session) SetModel(c ModelChoice) error {
	if c.Model == nil {
		return errors.New("assistant: SetModel needs a Model")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Trusted && !c.Trusted && s.hadTurnLocked() {
		return errors.New(i18n.Tr("这个对话用的是可信的本机模型，内容没有脱敏，不能切换到不可信的模型；请新开一个对话"))
	}
	s.nextModel = &c
	return nil
}

// hadTurnLocked says whether the conversation already holds messages (s.mu held).
func (s *Session) hadTurnLocked() bool { return len(s.msgs) > 0 }

// ModelName is the model the conversation uses now, as named by the last SetModel ("" before any switch).
func (s *Session) ModelName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modelName
}

// applyModel puts a pending switch in place; called with turnMu held, before a turn.
func (s *Session) applyModel() {
	s.mu.Lock()
	c := s.nextModel
	s.nextModel = nil
	if c == nil {
		s.mu.Unlock()
		return
	}
	if s.cfg.Trusted && !c.Trusted && len(s.msgs) > 0 { // the history changed since SetModel was accepted (Resume)
		s.mu.Unlock()
		return
	}
	from := s.modelName
	s.cfg.Model, s.cfg.Trusted, s.cfg.Vision, s.modelName = c.Model, c.Trusted, c.Vision, c.Name
	if c.ProviderID != "" {
		s.cfg.ProviderID = c.ProviderID
	}
	s.mu.Unlock()
	tj, _ := json.Marshal(map[string]any{"model": c.Name, "provider": c.ProviderID, "from": from, "trusted": c.Trusted})
	s.audit("system", "model switched to "+c.Name, string(tj))
}
