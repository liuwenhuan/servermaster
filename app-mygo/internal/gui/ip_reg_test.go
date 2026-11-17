package gui

import "testing"

// The two buttons call actions the registry must have.
func TestIPActionsRegistered(t *testing.T) {
	a := fixture(t)
	reg := a.actionRegistry()
	for _, n := range []string{"nettest.reputation", "nettest.media"} {
		if _, ok := reg.Get(n); !ok {
			t.Errorf("action %s is not registered", n)
		}
	}
}
