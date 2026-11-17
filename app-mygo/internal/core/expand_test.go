package core

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestExpandPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cases := map[string]string{
		"~":                 home,
		"~/.ssh/id_ed25519": filepath.Join(home, ".ssh", "id_ed25519"),
		"/etc/key":          "/etc/key",
		"~other/key":        "~other/key",
		"relative/key":      "relative/key",
		"":                  "",
	}
	if runtime.GOOS == "windows" {
		cases[`~\.ssh\id_rsa`] = filepath.Join(home, ".ssh", "id_rsa")
		cases[`C:\Users\x\id`] = `C:\Users\x\id`
	}
	for in, want := range cases {
		if got := ExpandPath(in); got != want {
			t.Errorf("ExpandPath(%q) = %q, want %q", in, got, want)
		}
	}
}
