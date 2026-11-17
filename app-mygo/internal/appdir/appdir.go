// Package appdir knows where ServerMaster keeps its files and moves the data of the app's former name (VPSMaster)
// over to the new directories, once.
//
//	config dir  <UserConfigDir>/servermaster   plugins, plugin-data, control.sock, keys, docs, lang, logs
//	data dir    ~/.local/share/servermaster    servermaster.db (on macOS/Windows the same as the config dir)
//	mygo dir    <UserConfigDir>/ServerMaster   window state and language of the mygo runtime (named after mygo.json "name")
package appdir

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	// Name is the directory name of the app (lower case, no spaces).
	Name = "servermaster"
	// LegacyName is the directory name before the rename.
	LegacyName = "vpsmaster"
	// DBFile and LegacyDBFile are the database file names inside the data dir.
	DBFile       = "servermaster.db"
	LegacyDBFile = "vpsmaster.db"
	// MarkerFile is left in an old directory that has been migrated.
	MarkerFile = "MIGRATED_TO_SERVERMASTER"
)

// ConfigDir is <UserConfigDir>/servermaster, or "" when the OS has no user config directory.
func ConfigDir() string {
	d, err := os.UserConfigDir()
	if err != nil || d == "" {
		return ""
	}
	return filepath.Join(d, Name)
}

// DataDir is the directory of the database: $XDG_DATA_HOME/servermaster, ~/.local/share/servermaster on Linux and
// the config dir elsewhere. "." when nothing can be found.
func DataDir() string {
	base, ok := dataBase()
	if !ok {
		return "."
	}
	return filepath.Join(base, Name)
}

func dataBase() (string, bool) {
	dir, err := os.UserConfigDir()
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return xdg, true
	}
	if home, herr := os.UserHomeDir(); herr == nil && filepath.Base(dir) == ".config" {
		return filepath.Join(home, ".local", "share"), true
	}
	return dir, err == nil && dir != ""
}

// Migration describes one step Migrate took (or refused to take).
type Migration struct {
	From, To string
	Action   string // "renamed", "copied", "skipped"
	Note     string
	Err      error
}

// Migrate moves the data of the old name to the new directories when the new ones do not exist yet (an empty new
// directory counts as not existing). Nothing in an existing new directory is ever overwritten, and old data is never
// deleted: a directory that could not be renamed is copied and stays, a moved one gets a MIGRATED_TO_SERVERMASTER
// note. logf receives one line per step. Safe to call on every start.
func Migrate(logf func(format string, args ...any)) []Migration {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var out []Migration
	add := func(m Migration) {
		if m.Action == "" && m.Err == nil {
			return
		}
		out = append(out, m)
		switch {
		case m.Err != nil:
			logf("migrate %s -> %s: %v", m.From, m.To, m.Err)
		default:
			logf("migrate %s -> %s: %s %s", m.From, m.To, m.Action, m.Note)
		}
	}

	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		// 1. The app's own config dir, moved as a whole.
		add(moveDir(filepath.Join(cfg, LegacyName), filepath.Join(cfg, Name)))
		// 2. The mygo runtime's user data (window state, language), named after the app name in mygo.json.
		if !sameFile(filepath.Join(cfg, "VPSMaster"), filepath.Join(cfg, LegacyName)) {
			add(moveDir(filepath.Join(cfg, "VPSMaster"), filepath.Join(cfg, "ServerMaster")))
		}
	}
	// 3. The database directory. It may be shared with other programs of the old name (the old nsh edition keeps its
	// own database there), so only the database files are copied; the rest stays where it is.
	if base, ok := dataBase(); ok {
		oldDir, newDir := filepath.Join(base, LegacyName), filepath.Join(base, Name)
		if cfg := ConfigDir(); cfg != "" && filepath.Clean(newDir) == filepath.Clean(cfg) {
			// Same directory as the config dir: it has just been moved as a whole; only the file names are left.
			add(renameDBFiles(newDir))
		} else {
			add(copyDB(oldDir, newDir))
		}
	}
	return out
}

func sameFile(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

// nonEmpty reports whether dir exists and holds something.
func nonEmpty(dir string) bool {
	es, err := os.ReadDir(dir)
	return err == nil && len(es) > 0
}

// moveDir renames old to new (copying when renaming is not possible) unless old is missing or new is already in use.
func moveDir(oldDir, newDir string) Migration {
	m := Migration{From: oldDir, To: newDir}
	oi, err := os.Stat(oldDir)
	if err != nil || !oi.IsDir() {
		return m // nothing to migrate
	}
	if _, err := os.Stat(filepath.Join(oldDir, MarkerFile)); err == nil {
		return m // already migrated earlier
	}
	if nonEmpty(newDir) {
		m.Action, m.Note = "skipped", "(target exists, left untouched)"
		return m
	}
	if _, err := os.Stat(newDir); err == nil {
		_ = os.Remove(newDir) // empty directory in the way
	}
	if err := os.MkdirAll(filepath.Dir(newDir), 0o700); err != nil {
		m.Err = err
		return m
	}
	if err := os.Rename(oldDir, newDir); err == nil {
		m.Action, m.Note = "renamed", ""
		// The old name keeps a note, so the move can be found by anyone who looks there.
		if os.Mkdir(oldDir, 0o700) == nil {
			writeMarker(oldDir, newDir, true)
			// Private keys that came with an import are referenced by absolute path from the database.
			if _, err := os.Stat(filepath.Join(newDir, "keys")); err == nil {
				_ = os.Symlink(filepath.Join(newDir, "keys"), filepath.Join(oldDir, "keys"))
			}
		}
		return m
	}
	// Different file systems or a locked directory: copy and keep the old one.
	if err := copyTree(oldDir, newDir); err != nil {
		_ = os.RemoveAll(newDir) // never leave a half copy that would stop a later attempt
		m.Err = fmt.Errorf("copy: %w (old directory kept)", err)
		return m
	}
	writeMarker(oldDir, newDir, false)
	m.Action, m.Note = "copied", "(old directory kept as a backup)"
	return m
}

func dbFiles(name string) []string { return []string{name, name + "-wal", name + "-shm"} }

// copyDB copies oldDir/vpsmaster.db (with its WAL files) to newDir/servermaster.db unless the new one exists.
func copyDB(oldDir, newDir string) Migration {
	m := Migration{From: filepath.Join(oldDir, LegacyDBFile), To: filepath.Join(newDir, DBFile)}
	if _, err := os.Stat(m.From); err != nil {
		return Migration{}
	}
	if _, err := os.Stat(filepath.Join(oldDir, MarkerFile)); err == nil {
		return Migration{} // copied on an earlier start
	}
	if _, err := os.Stat(m.To); err == nil {
		m.Action, m.Note = "skipped", "(database exists, left untouched)"
		return m
	}
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		m.Err = err
		return m
	}
	for i, f := range dbFiles(LegacyDBFile) {
		src, dst := filepath.Join(oldDir, f), filepath.Join(newDir, dbFiles(DBFile)[i])
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := copyFile(src, dst, 0o600); err != nil {
			for _, d := range dbFiles(DBFile) {
				_ = os.Remove(filepath.Join(newDir, d))
			}
			m.Err = err
			return m
		}
	}
	writeMarker(oldDir, newDir, false)
	m.Action, m.Note = "copied", "(old database kept)"
	return m
}

// renameDBFiles renames vpsmaster.db* to servermaster.db* inside dir when the new name is free.
func renameDBFiles(dir string) Migration {
	m := Migration{From: filepath.Join(dir, LegacyDBFile), To: filepath.Join(dir, DBFile)}
	if _, err := os.Stat(m.From); err != nil {
		return Migration{}
	}
	if _, err := os.Stat(m.To); err == nil {
		return Migration{}
	}
	for i, f := range dbFiles(LegacyDBFile) {
		src := filepath.Join(dir, f)
		if _, err := os.Stat(src); err != nil {
			continue
		}
		if err := os.Rename(src, filepath.Join(dir, dbFiles(DBFile)[i])); err != nil {
			m.Err = err
			return m
		}
	}
	m.Action = "renamed"
	return m
}

func writeMarker(oldDir, newDir string, moved bool) {
	what := "copied (this directory is kept as a backup and no longer used)"
	if moved {
		what = "moved"
	}
	text := fmt.Sprintf("ServerMaster (formerly VPSMaster) %s its data to:\n  %s\n\n"+
		"ServerMaster (原 VPSMaster) 已把数据迁移到上面的目录；这里只保留说明或旧数据备份，不会再被使用。\n", what, newDir)
	_ = os.WriteFile(filepath.Join(oldDir, MarkerFile), []byte(text), 0o644)
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTree copies src to dst (regular files, directories and symlinks), keeping permissions.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == MarkerFile {
			return nil
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(target, info.Mode().Perm()|0o700)
		case info.Mode()&fs.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(l, target)
		case info.Mode().IsRegular():
			if strings.HasSuffix(p, ".sock") {
				return nil // a stale socket is not data
			}
			return copyFile(p, target, info.Mode().Perm())
		}
		return nil
	})
}
