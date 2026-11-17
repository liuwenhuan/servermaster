package appdir

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// sandbox points the config dir and the data dir at a temp directory (Linux layout).
func sandbox(t *testing.T) (cfg, data string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("XDG layout")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, ".local", "share"))
	return filepath.Join(root, ".config"), filepath.Join(root, ".local", "share")
}

func TestPaths(t *testing.T) {
	cfg, data := sandbox(t)
	if ConfigDir() != filepath.Join(cfg, "servermaster") || DataDir() != filepath.Join(data, "servermaster") {
		t.Errorf("%s %s", ConfigDir(), DataDir())
	}
}

func TestMigrateMovesConfigDirWithPluginsAndKeepsANote(t *testing.T) {
	cfg, data := sandbox(t)
	old := filepath.Join(cfg, "vpsmaster")
	write(t, filepath.Join(old, "plugins", "cf", "plugin.yaml"), "id: cf")
	write(t, filepath.Join(old, "plugin-data", "cf", "state.json"), "{}")
	write(t, filepath.Join(old, "keys", "id_ed25519"), "KEY")
	write(t, filepath.Join(old, "control.sock.txt"), "x")
	write(t, filepath.Join(cfg, "VPSMaster", "window-state.json"), "{}")
	write(t, filepath.Join(data, "vpsmaster", "vpsmaster.db"), "DB")
	write(t, filepath.Join(data, "vpsmaster", "vpsmaster.db-wal"), "WAL")
	write(t, filepath.Join(data, "vpsmaster", "vpsmaster-nsh.db"), "NSH")

	var logs []string
	res := Migrate(func(f string, a ...any) { logs = append(logs, f) })
	if len(res) != 3 || len(logs) != 3 {
		t.Fatalf("steps %+v logs %v", res, logs)
	}
	nw := filepath.Join(cfg, "servermaster")
	if read(t, filepath.Join(nw, "plugins", "cf", "plugin.yaml")) != "id: cf" || read(t, filepath.Join(nw, "plugin-data", "cf", "state.json")) != "{}" {
		t.Error("plugin files did not arrive")
	}
	// The old directory stays as a note; keys remain reachable under the old absolute path.
	if !strings.Contains(read(t, filepath.Join(old, MarkerFile)), nw) {
		t.Error("no note in the old config dir")
	}
	if read(t, filepath.Join(old, "keys", "id_ed25519")) != "KEY" {
		t.Error("old key path no longer resolves")
	}
	if exists(filepath.Join(old, "plugins")) {
		t.Error("old plugins must have moved")
	}
	if read(t, filepath.Join(cfg, "ServerMaster", "window-state.json")) != "{}" {
		t.Error("mygo runtime dir did not move")
	}
	// The database is copied; the old files and the other program's database stay.
	nd := filepath.Join(data, "servermaster")
	if read(t, filepath.Join(nd, "servermaster.db")) != "DB" || read(t, filepath.Join(nd, "servermaster.db-wal")) != "WAL" {
		t.Error("database not copied")
	}
	if read(t, filepath.Join(data, "vpsmaster", "vpsmaster.db")) != "DB" || read(t, filepath.Join(data, "vpsmaster", "vpsmaster-nsh.db")) != "NSH" {
		t.Error("old data touched")
	}
	if exists(filepath.Join(nd, "vpsmaster-nsh.db")) {
		t.Error("other programs' files must not be copied")
	}
	if !exists(filepath.Join(data, "vpsmaster", MarkerFile)) {
		t.Error("no note next to the old database")
	}

	// Second start: nothing happens, nothing is overwritten.
	write(t, filepath.Join(nw, "plugins", "cf", "plugin.yaml"), "id: cf-edited")
	write(t, filepath.Join(nd, "servermaster.db"), "NEWDB")
	if res := Migrate(nil); len(res) != 0 {
		t.Errorf("second run: %+v", res)
	}
	if read(t, filepath.Join(nw, "plugins", "cf", "plugin.yaml")) != "id: cf-edited" || read(t, filepath.Join(nd, "servermaster.db")) != "NEWDB" {
		t.Error("second run overwrote data")
	}
}

func TestMigrateNeverOverwritesAnExistingNewDir(t *testing.T) {
	cfg, data := sandbox(t)
	write(t, filepath.Join(cfg, "vpsmaster", "plugins", "old", "plugin.yaml"), "old")
	write(t, filepath.Join(cfg, "servermaster", "plugins", "new", "plugin.yaml"), "new")
	write(t, filepath.Join(data, "vpsmaster", "vpsmaster.db"), "OLDDB")
	write(t, filepath.Join(data, "servermaster", "servermaster.db"), "NEWDB")

	res := Migrate(nil)
	for _, m := range res {
		if m.Err != nil || m.Action != "skipped" {
			t.Errorf("%+v", m)
		}
	}
	if exists(filepath.Join(cfg, "servermaster", "plugins", "old")) || read(t, filepath.Join(cfg, "servermaster", "plugins", "new", "plugin.yaml")) != "new" {
		t.Error("new config dir was changed")
	}
	if read(t, filepath.Join(cfg, "vpsmaster", "plugins", "old", "plugin.yaml")) != "old" || exists(filepath.Join(cfg, "vpsmaster", MarkerFile)) {
		t.Error("old config dir was changed")
	}
	if read(t, filepath.Join(data, "servermaster", "servermaster.db")) != "NEWDB" {
		t.Error("new database was overwritten")
	}
}

func TestMigrateTreatsAnEmptyNewDirAsMissing(t *testing.T) {
	cfg, _ := sandbox(t)
	write(t, filepath.Join(cfg, "vpsmaster", "plugins", "a", "plugin.yaml"), "a")
	if err := os.MkdirAll(filepath.Join(cfg, "servermaster"), 0o700); err != nil { // e.g. made by an early MkdirAll
		t.Fatal(err)
	}
	Migrate(nil)
	if read(t, filepath.Join(cfg, "servermaster", "plugins", "a", "plugin.yaml")) != "a" {
		t.Error("not migrated into the empty directory")
	}
}

func TestMigrateWithNothingToMigrate(t *testing.T) {
	cfg, _ := sandbox(t)
	if res := Migrate(nil); len(res) != 0 {
		t.Errorf("%+v", res)
	}
	if exists(filepath.Join(cfg, "servermaster")) || exists(filepath.Join(cfg, "vpsmaster")) {
		t.Error("fresh install must not create directories here")
	}
}

// When renaming is impossible the tree is copied and the old one is kept untouched.
func TestCopyTreeFallback(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "a"), filepath.Join(root, "b")
	write(t, filepath.Join(src, "plugins", "x", "f"), "1")
	write(t, filepath.Join(src, "top"), "2")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(dst, "plugins", "x", "f")) != "1" || read(t, filepath.Join(dst, "top")) != "2" || !exists(filepath.Join(src, "top")) {
		t.Error("copy")
	}
}
