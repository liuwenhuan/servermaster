package ipc

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestSocketPathUsesTheNewConfigDir(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("XDG layout")
	}
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	if got, want := SocketPath(), filepath.Join(cfg, "servermaster", "control.sock"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
