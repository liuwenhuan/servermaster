package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func fsoNames(l Listing) []string {
	var out []string
	for _, e := range l.Entries {
		out = append(out, e.Name)
	}
	slices.Sort(out)
	return out
}

func fsoEntry(t *testing.T, l Listing, name string) Entry {
	t.Helper()
	for _, e := range l.Entries {
		if e.Name == name {
			return e
		}
	}
	t.Fatalf("%s not listed: %v", name, fsoNames(l))
	return Entry{}
}

// The list script on a real shell: kinds, sizes, permissions, hidden files, links (to a folder, to a file, broken), and
// names with spaces, newlines and Chinese characters. Both the find -printf path and the stat fallback are run.
func TestFsoListPosix(t *testing.T) {
	dir := t.TempDir()
	ftrWrite(t, filepath.Join(dir, "a b.txt"), "hello", 0o640)
	ftrWrite(t, filepath.Join(dir, ".hidden"), "x", 0o600)
	ftrWrite(t, filepath.Join(dir, "中文 名.log"), "123456", 0o644)
	ftrWrite(t, filepath.Join(dir, "new\nline"), "", 0o644)
	os.Mkdir(filepath.Join(dir, "sub"), 0o750)
	os.Symlink("sub", filepath.Join(dir, "to-sub"))
	os.Symlink("a b.txt", filepath.Join(dir, "to-file"))
	os.Symlink("/nonexistent/zzz", filepath.Join(dir, "broken"))
	old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(filepath.Join(dir, "a b.txt"), old, old)

	check := func(t *testing.T, l Listing) {
		t.Helper()
		want := []string{".hidden", "a b.txt", "broken", "new\nline", "sub", "to-file", "to-sub", "中文 名.log"}
		if got := fsoNames(l); !slices.Equal(got, want) {
			t.Fatalf("names %q, want %q", got, want)
		}
		f := fsoEntry(t, l, "a b.txt")
		if f.Kind != "file" || f.Size != 5 || f.ModeString() != "rw-r-----" || !f.MTime.Equal(old) || f.Owner == "" {
			t.Errorf("file %+v (%s)", f, f.ModeString())
		}
		if s := fsoEntry(t, l, "sub"); s.Kind != "dir" || !s.IsDir() || s.Perm != 0o750 {
			t.Errorf("dir %+v", s)
		}
		if s := fsoEntry(t, l, "to-sub"); s.Kind != "link" || !s.LinkDir || !s.IsDir() || s.Target != "sub" || s.Broken {
			t.Errorf("link to dir %+v", s)
		}
		if s := fsoEntry(t, l, "to-file"); s.Kind != "link" || s.LinkDir || s.Target != "a b.txt" {
			t.Errorf("link to file %+v", s)
		}
		if s := fsoEntry(t, l, "broken"); !s.Broken || s.Target != "/nonexistent/zzz" {
			t.Errorf("broken link %+v", s)
		}
		if !fsoEntry(t, l, ".hidden").Hidden || fsoEntry(t, l, "sub").Hidden {
			t.Error("hidden flags")
		}
		if l.Path != dir {
			t.Errorf("path %q", l.Path)
		}
	}
	rem := &ftrLocal{}
	l, err := List(context.Background(), rem, dir, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	check(t, l)

	// the fallback: no find -printf (busybox, BSD)
	sc := strings.Replace(posixListScript(dir), "if find . -maxdepth 0 -printf ''", "if false", 1)
	res, err := rem.Exec(context.Background(), "sh -s", []byte(sc), false)
	if err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(string(res.Stdout), "__VPSM_T__ begin\n")
	es, _ := parsePosixEntries([]byte(body), 100)
	if os.Getenv("FSO_SKIP_NEWLINE") == "" {
		// the shell glob keeps the newline in the name too
		check(t, Listing{Path: dir, Entries: es})
	}
}

func TestFsoListHomeErrorsAndLimit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ftrWrite(t, filepath.Join(home, "x"), "1", 0o644)
	ctx := context.Background()
	rem := &ftrLocal{}
	for _, p := range []string{"", "~"} {
		l, err := List(ctx, rem, p, ListOptions{})
		if err != nil || l.Path != home || l.Home != home || len(l.Entries) != 1 {
			t.Errorf("%q: %+v %v", p, l, err)
		}
	}
	if _, err := List(ctx, rem, filepath.Join(home, "nope"), ListOptions{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := List(ctx, rem, filepath.Join(home, "x"), ListOptions{}); !errors.Is(err, ErrNotDir) {
		t.Errorf("not a dir: %v", err)
	}
	if _, err := List(ctx, rem, "relative", ListOptions{}); err == nil {
		t.Error("relative path accepted")
	}
	for i := 0; i < 5; i++ {
		ftrWrite(t, filepath.Join(home, "f"+string(rune('a'+i))), "", 0o644)
	}
	l, err := List(ctx, rem, home, ListOptions{Max: 3})
	if err != nil || len(l.Entries) != 3 || !l.Truncated {
		t.Errorf("limit: %d %v %v", len(l.Entries), l.Truncated, err)
	}
	if os.Getuid() != 0 {
		locked := filepath.Join(home, "locked")
		os.Mkdir(locked, 0o000)
		defer os.Chmod(locked, 0o755)
		if _, err := List(ctx, rem, locked, ListOptions{}); !errors.Is(err, ErrPermission) {
			t.Errorf("unreadable: %v", err)
		}
	}
}

func TestFsoMkdirRenameRemove(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	rem := &ftrLocal{}
	nd := filepath.Join(dir, "new dir")
	if err := Mkdir(ctx, rem, nd, false); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(nd); err != nil || !fi.IsDir() {
		t.Fatal("not made")
	}
	if err := Mkdir(ctx, rem, nd, false); !errors.Is(err, ErrExists) {
		t.Errorf("again: %v", err)
	}
	if err := Mkdir(ctx, rem, filepath.Join(dir, "no", "such"), false); !errors.Is(err, ErrNoDir) {
		t.Errorf("no parent: %v", err)
	}
	ftrWrite(t, filepath.Join(nd, "f.txt"), "data", 0o644)
	ftrWrite(t, filepath.Join(dir, "taken"), "x", 0o644)
	if err := Rename(ctx, rem, nd, filepath.Join(dir, "taken"), false); !errors.Is(err, ErrExists) {
		t.Errorf("rename onto existing: %v", err)
	}
	if err := Rename(ctx, rem, filepath.Join(dir, "ghost"), filepath.Join(dir, "g2"), false); !errors.Is(err, ErrNotFound) {
		t.Errorf("rename missing: %v", err)
	}
	moved := filepath.Join(dir, "moved")
	if err := Rename(ctx, rem, nd, moved, false); err != nil {
		t.Fatal(err)
	}
	if ftrRead(t, filepath.Join(moved, "f.txt")) != "data" {
		t.Error("content lost")
	}
	// a link is removed, never what it points to
	os.Symlink(moved, filepath.Join(dir, "ln"))
	if err := Remove(ctx, rem, filepath.Join(dir, "ln"), false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(moved, "f.txt")); err != nil {
		t.Error("the link's target was removed")
	}
	if err := Remove(ctx, rem, moved, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(moved); !os.IsNotExist(err) {
		t.Error("folder still there")
	}
	if err := Remove(ctx, rem, moved, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("remove missing: %v", err)
	}
	for _, p := range []string{"/", "/etc", "/usr/", "/home", "/usr/bin"} {
		if err := Remove(ctx, rem, p, false); err == nil || !errors.Is(err, ErrRefused) && !strings.Contains(err.Error(), "path") {
			t.Errorf("remove %s: %v", p, err)
		}
	}
	if err := Rename(ctx, rem, "/etc", "/etc2", false); !errors.Is(err, ErrRefused) {
		t.Errorf("rename /etc: %v", err)
	}
	if rem.execs.Load() > 20 {
		t.Errorf("%d execs", rem.execs.Load())
	}
}

func TestFsoNeverChange(t *testing.T) {
	for _, c := range []struct {
		p, home string
		win     bool
		want    bool
	}{
		{"/", "", false, true}, {"/etc", "", false, true}, {"/root", "", false, true}, {"/root/x", "/root", false, false},
		{"/home/u", "/home/u", false, true}, {"/home/u/", "/home/u", false, true}, {"/home/u/a", "/home/u", false, false},
		{"/usr/bin", "", false, true}, {"/srv/www", "", false, false},
		{`C:\`, "", true, true}, {`C:`, "", true, true}, {`C:\Windows`, "", true, true}, {`c:\windows\system32`, "", true, true},
		{`C:\Users\a`, `C:\Users\a`, true, true}, {`C:\Users\a\x`, `C:\Users\a`, true, false}, {`D:\data`, "", true, false},
	} {
		if got := NeverChange(c.p, c.home, c.win); got != c.want {
			t.Errorf("NeverChange(%q, %q, %v) = %v", c.p, c.home, c.win, got)
		}
	}
}

func TestFsoPaths(t *testing.T) {
	for _, c := range []struct {
		dir, name string
		win       bool
		want      string
	}{
		{"/", "etc", false, "/etc"}, {"/a/b", "c", false, "/a/b/c"}, {"/", "C:", true, `C:\`}, {`C:\`, "x", true, `C:\x`}, {`C:\a`, "b", true, `C:\a\b`},
	} {
		if got := JoinPath(c.dir, c.name, c.win); got != c.want {
			t.Errorf("JoinPath(%q,%q) = %q", c.dir, c.name, got)
		}
	}
	for _, c := range []struct {
		p    string
		win  bool
		want string
	}{
		{"/", false, ""}, {"/etc", false, "/"}, {"/a/b/", false, "/a"}, {"/", true, ""}, {`C:\`, true, "/"}, {`C:\a`, true, `C:\`}, {`C:\a\b`, true, `C:\a`},
	} {
		if got := ParentPath(c.p, c.win); got != c.want {
			t.Errorf("ParentPath(%q) = %q, want %q", c.p, got, c.want)
		}
	}
	if BaseName(`C:\a\b.txt`, true) != "b.txt" || BaseName("/x/y", false) != "y" {
		t.Error("BaseName")
	}
}

func fsoTree(t *testing.T, root string) {
	ftrWrite(t, filepath.Join(root, "a.txt"), "alpha", 0o644)
	ftrWrite(t, filepath.Join(root, "bin", "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	ftrWrite(t, filepath.Join(root, "deep", "er", "z 中.dat"), strings.Repeat("z", 70000), 0o644)
	os.MkdirAll(filepath.Join(root, "empty"), 0o755)
	os.Symlink("/etc/passwd", filepath.Join(root, "link"))
}

func fsoCheckTree(t *testing.T, root string) {
	t.Helper()
	if ftrRead(t, filepath.Join(root, "a.txt")) != "alpha" || len(ftrRead(t, filepath.Join(root, "deep", "er", "z 中.dat"))) != 70000 {
		t.Error("content")
	}
	if fi, err := os.Stat(filepath.Join(root, "bin", "run.sh")); err != nil || fi.Mode()&0o100 == 0 {
		t.Errorf("executable bit lost: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(root, "empty")); err != nil || !fi.IsDir() {
		t.Error("empty folder")
	}
	if _, err := os.Lstat(filepath.Join(root, "link")); !os.IsNotExist(err) {
		t.Error("a symbolic link was copied")
	}
}

func TestFsoGetDir(t *testing.T) {
	for _, noTar := range []bool{false, true} {
		src := t.TempDir()
		fsoTree(t, src)
		out := filepath.Join(t.TempDir(), "got")
		var last Progress
		plan, err := GetDir(context.Background(), &ftrLocal{}, src, out, GetDirOptions{NoTar: noTar, Progress: func(p Progress) { last = p }})
		if err != nil {
			t.Fatalf("noTar=%v: %v", noTar, err)
		}
		fsoCheckTree(t, out)
		if plan.Files != 3 || plan.SkippedLinks != 1 || plan.Bytes != 5+18+70000 {
			t.Errorf("noTar=%v plan %+v", noTar, plan)
		}
		if last.Sent != plan.Bytes {
			t.Errorf("noTar=%v progress %+v", noTar, last)
		}
		left, _ := filepath.Glob(filepath.Join(filepath.Dir(out), ".*vpsm-part*"))
		if len(left) > 0 {
			t.Errorf("left %v", left)
		}
		// again without overwrite: refused; with overwrite: merged
		if _, err := GetDir(context.Background(), &ftrLocal{}, src, out, GetDirOptions{NoTar: noTar}); !errors.Is(err, ErrExists) {
			t.Errorf("exists: %v", err)
		}
		ftrWrite(t, filepath.Join(out, "mine.txt"), "keep", 0o644)
		ftrWrite(t, filepath.Join(src, "a.txt"), "ALPHA2", 0o644)
		if _, err := GetDir(context.Background(), &ftrLocal{}, src, out, GetDirOptions{NoTar: noTar, Overwrite: true}); err != nil {
			t.Fatal(err)
		}
		if ftrRead(t, filepath.Join(out, "a.txt")) != "ALPHA2" || ftrRead(t, filepath.Join(out, "mine.txt")) != "keep" {
			t.Error("merge")
		}
	}
}

func TestFsoGetDirCancelLeavesNothing(t *testing.T) {
	src := t.TempDir()
	ftrWrite(t, filepath.Join(src, "big.bin"), strings.Repeat("x", 4<<20), 0o644)
	parent := t.TempDir()
	out := filepath.Join(parent, "got")
	ctx, cancel := context.WithCancel(context.Background())
	var once bool
	_, err := GetDir(ctx, &ftrLocal{}, src, out, GetDirOptions{Progress: func(p Progress) {
		if p.Sent > 0 && !once {
			once = true
			cancel()
		}
	}})
	if err == nil {
		t.Fatal("not cancelled")
	}
	ents, _ := os.ReadDir(parent)
	if len(ents) != 0 {
		t.Errorf("left behind: %v", ents)
	}
}

// A tar stream with a climbing member is refused before anything lands outside.
func TestFsoUntarRefusesEscapes(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"../evil", "/abs", "a/../../evil"} {
		r := fsoTar(t, name)
		m := newMeter(context.Background(), nil, 0, nil)
		if _, err := untar(context.Background(), r, dir, m, 0); !errors.Is(err, ErrUnsafeMember) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
		t.Error("escaped")
	}
}
