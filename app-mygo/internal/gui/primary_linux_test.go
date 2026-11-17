//go:build linux && (amd64 || arm64)

package gui

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ebitengine/purego"
)

// TestSystemPrimaryRoundTrip writes and reads the real primary selection through GTK. It needs a desktop session, so
// it runs only with VPSM_PRIMARY_E2E=1 (it replaces what is selected on the desktop).
func TestSystemPrimaryRoundTrip(t *testing.T) {
	if os.Getenv("VPSM_PRIMARY_E2E") == "" {
		t.Skip("set VPSM_PRIMARY_E2E=1 on a desktop session")
	}
	if gtkPrimaryInit() {
		t.Fatal("GTK is not loaded yet: the primary selection must not be used")
	}
	gtk, err := purego.Dlopen("libgtk-3.so.0", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Skip(err)
	}
	var initCheck func(argc, argv uintptr) bool
	purego.RegisterLibFunc(&initCheck, gtk, "gtk_init_check")
	if !initCheck(0, 0) {
		t.Skip("no display")
	}
	gtkPrimary.once, gtkPrimary.ok = sync.Once{}, false // look again now that GTK is loaded
	want := "servermaster primary 测试"
	(systemPrimary{}).WritePrimary(want)
	got, ok := (systemPrimary{}).ReadPrimary()
	if !ok || got != want {
		t.Fatalf("read back %q, %v", got, ok)
	}
	// What another program selected comes back too.
	if _, err := exec.LookPath("xclip"); err == nil && os.Getenv("WAYLAND_DISPLAY") == "" {
		other := "selected elsewhere"
		cmd := exec.Command("xclip", "-selection", "primary", "-loops", "1")
		cmd.Stdin = strings.NewReader(other)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
		for i := 0; i < 50; i++ {
			if got, _ = (systemPrimary{}).ReadPrimary(); got == other {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if got != other {
			t.Errorf("another program's selection read as %q", got)
		}
	}
}
