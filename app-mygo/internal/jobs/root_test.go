package jobs

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// An item marked Root is run through the sudo wrapper, with the login password in front of the script when the target
// has one; the script itself is not touched.
func TestRootItemsAreElevated(t *testing.T) {
	var gotCmd string
	var gotIn []byte
	exec := func(_ context.Context, _ sshx.Target, command string, stdin []byte, _ func([]byte)) (sshx.ExecResult, error) {
		gotCmd, gotIn = command, stdin
		return sshx.ExecResult{}, nil
	}
	run := func(it Item) {
		r := Start(exec, []Item{it}, Options{})
		for range r.Events() {
		}
	}
	run(Item{ServerID: "a", Command: "sh -s", Stdin: []byte("apt-get install -y x\n"), Root: true})
	if !strings.Contains(gotCmd, "sudo -n") || string(gotIn) != "apt-get install -y x\n" {
		t.Errorf("no password: %q %q", gotCmd, gotIn)
	}
	run(Item{ServerID: "a", Target: sshx.Target{Password: "pw"}, Command: "sh -s", Stdin: []byte("apt-get install -y x\n"), Root: true})
	if !strings.Contains(gotCmd, "sudo -S") || string(gotIn) != "pw\napt-get install -y x\n" {
		t.Errorf("with password: %q %q", gotCmd, gotIn)
	}
	run(Item{ServerID: "a", Command: "sh -s", Stdin: []byte("ls\n")})
	if gotCmd != "sh -s" || string(gotIn) != "ls\n" {
		t.Errorf("not root: %q %q", gotCmd, gotIn)
	}
}
