package netproxy

import (
	"os"
	"path/filepath"
	"strings"
)

// kioslavercPath is KDE's settings file; tests point it elsewhere.
var kioslavercPath = func() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "kioslaverc")
}

// desktopProxy reads GNOME (gsettings, only when the program exists, 1s limit, failures are silent) and then KDE.
func desktopProxy() SystemProxy {
	if _, err := lookPath("gsettings"); err == nil {
		get := func(schema, key string) string {
			out, err := runCmd("gsettings", "get", schema, key)
			if err != nil {
				return ""
			}
			return strings.TrimSpace(out)
		}
		if s := parseGSettings(get); !s.Empty() || s.PAC != "" {
			return s
		}
	}
	if p := kioslavercPath(); p != "" {
		if f, err := os.Open(p); err == nil {
			defer f.Close()
			return parseKioslaverc(f)
		}
	}
	return SystemProxy{}
}
