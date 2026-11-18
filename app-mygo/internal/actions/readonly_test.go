package actions

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// Every read-only action exists, and none of them is above low risk.
func TestReadOnlyActionsAreRealAndLow(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	for name := range readOnlyActions {
		a, ok := reg.Get(name)
		if !ok {
			t.Errorf("%s is listed as read-only but is not an action", name)
			continue
		}
		if a.Risk != risk.Low {
			t.Errorf("%s is read-only but %v risk", name, a.Risk)
		}
	}
	for _, name := range []string{"ops.run_command", "terminal.run", "nettest.carrier", "nettest.media", "server.update", "settings.set", "file.list", "ops.test"} {
		if ReadOnly(name) {
			t.Errorf("%s must not be read-only", name)
		}
	}
}

// The local gate stops what is not a read for the app's own sources and leaves external callers to their own checks.
func TestLocalGate(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	reg.SetLocalGate(func(a Action) error {
		if ReadOnly(a.Name()) {
			return nil
		}
		return errors.New("view mode")
	})
	gui := Caller{Source: "gui", Approve: func(context.Context, Request) error { return nil }}
	if _, err := reg.Call(context.Background(), gui, "server.list", json.RawMessage(`{}`)); err != nil {
		t.Errorf("a read is allowed: %v", err)
	}
	_, err := reg.Call(context.Background(), gui, "server.delete", json.RawMessage(`{"server":"x"}`))
	if !errors.Is(err, ErrNotAllowed) {
		t.Errorf("a write from the window is refused: %v", err)
	}
	cli := Caller{Source: "cli", Approve: func(context.Context, Request) error { return nil }}
	if _, err := reg.Call(context.Background(), cli, "server.delete", json.RawMessage(`{"server":"x"}`)); err != nil && strings.Contains(err.Error(), "view mode") {
		t.Errorf("an external call is not held by the window's gate: %v", err)
	}
	reg.SetLocalGate(nil)
	if _, err := reg.Call(context.Background(), gui, "server.list", json.RawMessage(`{}`)); err != nil {
		t.Errorf("no gate: %v", err)
	}
}
