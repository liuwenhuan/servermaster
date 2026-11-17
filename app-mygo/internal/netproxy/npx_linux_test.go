package netproxy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNpxDesktopWithFakeCommands(t *testing.T) {
	oldRun, oldLook, oldKde := runCmd, lookPath, kioslavercPath
	t.Cleanup(func() { runCmd, lookPath, kioslavercPath = oldRun, oldLook, oldKde })
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")

	// no gsettings, KDE file present
	dir := t.TempDir()
	rc := filepath.Join(dir, "kioslaverc")
	os.WriteFile(rc, []byte("[General]\nx=1\n\n[Proxy Settings]\nProxyType=1\nhttpProxy=http://kde.example 3128\nhttpsProxy=http://kde.example 3128\nNoProxyFor=localhost,.corp\n"), 0o600)
	kioslavercPath = func() string { return rc }
	lookPath = func(string) (string, error) { return "", errors.New("not found") }
	s := System()
	if s.HTTP != "http://kde.example:3128" || s.Source != "kde" || s.NoProxy != "localhost,.corp" {
		t.Fatalf("kde: %+v", s)
	}

	// gsettings wins when present; failures are silent
	lookPath = func(string) (string, error) { return "/usr/bin/gsettings", nil }
	runCmd = func(name string, args ...string) (string, error) {
		if len(args) == 3 && args[1] == "org.gnome.system.proxy" && args[2] == "mode" {
			return "'manual'\n", nil
		}
		if len(args) == 3 && args[1] == "org.gnome.system.proxy.http" && args[2] == "host" {
			return "'gn.example'\n", nil
		}
		if len(args) == 3 && args[1] == "org.gnome.system.proxy.http" && args[2] == "port" {
			return "8000\n", nil
		}
		return "", errors.New("fail")
	}
	s = System()
	if s.HTTP != "http://gn.example:8000" || s.Source != "gsettings" {
		t.Fatalf("gsettings: %+v", s)
	}

	// gsettings says none, no kde file: nothing
	runCmd = func(string, ...string) (string, error) { return "'none'\n", nil }
	kioslavercPath = func() string { return filepath.Join(dir, "missing") }
	if s := System(); !s.Empty() {
		t.Fatalf("none: %+v", s)
	}

	// environment beats the desktop
	t.Setenv("HTTP_PROXY", "http://envwins:1")
	if s := System(); s.Source != "env" || s.HTTP != "http://envwins:1" {
		t.Fatalf("env: %+v", s)
	}
}
