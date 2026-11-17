//go:build !windows

package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rsvTree makes a small tree under a real (symlink-free) temp dir and returns its root.
func rsvTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func rsvMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestResolvePathLinks(t *testing.T) {
	root := rsvTree(t)
	rsvMust(t, os.MkdirAll(filepath.Join(root, "etc", "sudoers.d"), 0o755))
	rsvMust(t, os.MkdirAll(filepath.Join(root, "home", "u", ".ssh"), 0o755))
	rsvMust(t, os.MkdirAll(filepath.Join(root, "tmp", "sub"), 0o755))
	rsvMust(t, os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte("x"), 0o644))
	// absolute link to a system folder, a link to a file, a relative link into ~/.ssh, a chain, a link to a link folder
	rsvMust(t, os.Symlink(filepath.Join(root, "etc"), filepath.Join(root, "tmp", "etclink")))
	rsvMust(t, os.Symlink(filepath.Join(root, "etc", "passwd"), filepath.Join(root, "tmp", "pw")))
	rsvMust(t, os.Symlink("../home/u/.ssh", filepath.Join(root, "tmp", "sshrel")))
	rsvMust(t, os.Symlink("pw", filepath.Join(root, "tmp", "pw2")))
	rsvMust(t, os.Symlink("pw2", filepath.Join(root, "tmp", "pw3")))
	rsvMust(t, os.Symlink("up2", filepath.Join(root, "tmp", "sub", "up")))
	rsvMust(t, os.Symlink("../etclink", filepath.Join(root, "tmp", "sub", "up2")))
	// dangling link: the write would create the target
	rsvMust(t, os.Symlink(filepath.Join(root, "etc", "new-file"), filepath.Join(root, "tmp", "dangling")))
	rem := &ftrLocal{}
	ctx := context.Background()
	cases := []struct {
		in, want string
		linked   bool
	}{
		{root + "/tmp/plain.txt", root + "/tmp/plain.txt", false},                           // does not exist, nothing linked
		{root + "/tmp/./sub/../plain.txt", root + "/tmp/plain.txt", false},                  // . and ..
		{root + "/tmp/etclink/passwd", root + "/etc/passwd", true},                          // link to a folder, existing file
		{root + "/tmp/etclink/sudoers.d/90-x", root + "/etc/sudoers.d/90-x", true},          // link to a folder, new file below it
		{root + "/tmp/etclink/not/yet/there", root + "/etc/not/yet/there", true},            // several missing levels below a link
		{root + "/tmp/pw", root + "/etc/passwd", true},                                      // link to a file
		{root + "/tmp/pw3", root + "/etc/passwd", true},                                     // chain of three
		{root + "/tmp/sshrel/authorized_keys", root + "/home/u/.ssh/authorized_keys", true}, // relative link into ~/.ssh
		{root + "/tmp/sub/up/passwd", root + "/etc/passwd", true},                           // relative link to a link
		{root + "/tmp/sub/up2/passwd", root + "/etc/passwd", true},                          // ../ then a link
		{root + "/tmp/etclink/../tmp/pw", root + "/etc/passwd", true},                       // .. is applied to the real folder: etc/.. is root, then tmp/pw
		{root + "/tmp/dangling", root + "/etc/new-file", true},                              // dangling link
	}
	for _, c := range cases {
		got, err := ResolvePath(ctx, rem, c.in, false)
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if got.Path != c.want || got.Linked != c.linked {
			t.Errorf("%s: got %+v, want %s linked=%v", strings.TrimPrefix(c.in, root), got, c.want, c.linked)
		}
	}
}

func TestResolvePathLoopAndLong(t *testing.T) {
	root := rsvTree(t)
	rsvMust(t, os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "a")))
	rsvMust(t, os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "b")))
	rsvMust(t, os.Symlink("self", filepath.Join(root, "self")))
	rem := &ftrLocal{}
	for _, p := range []string{root + "/a", root + "/b/x", root + "/self"} {
		if _, err := ResolvePath(context.Background(), rem, p, false); !errors.Is(err, ErrLinkLoop) {
			t.Errorf("%s: %v", p, err)
		}
	}
	// a chain longer than 40 links is a loop as far as the kernel is concerned
	prev := filepath.Join(root, "end")
	rsvMust(t, os.WriteFile(prev, []byte("x"), 0o644))
	for i := 0; i < 45; i++ {
		l := filepath.Join(root, "l"+string(rune('a'+i%26))+string(rune('a'+i/26)))
		rsvMust(t, os.Symlink(prev, l))
		prev = l
	}
	if _, err := ResolvePath(context.Background(), rem, prev, false); !errors.Is(err, ErrLinkLoop) {
		t.Errorf("long chain: %v", err)
	}
}

func TestResolvePathFailsSafely(t *testing.T) {
	rem := &ftrLocal{}
	for _, p := range []string{"", "relative/path", "/a\nb"} {
		if _, err := ResolvePath(context.Background(), rem, p, false); !errors.Is(err, ErrResolve) {
			t.Errorf("%q: %v", p, err)
		}
	}
	// a remote that answers nothing useful (exit status without the events) is "cannot tell", never "nothing linked"
	if _, err := ResolvePath(context.Background(), &rsvSilent{}, "/etc/x", false); !errors.Is(err, ErrResolve) {
		t.Errorf("silent remote: %v", err)
	}
}

// rsvSilent answers every command with nothing.
type rsvSilent struct{ ftrLocal }

func (*rsvSilent) Exec(context.Context, string, []byte, bool) (ExecResult, error) {
	return ExecResult{ExitCode: 1, Stderr: []byte("boom")}, nil
}

func TestResolvePathQuoting(t *testing.T) {
	root := rsvTree(t)
	rsvMust(t, os.MkdirAll(filepath.Join(root, "it's a dir", "$(touch pwned)"), 0o755))
	rsvMust(t, os.Symlink(filepath.Join(root, "it's a dir"), filepath.Join(root, "l ink")))
	got, err := ResolvePath(context.Background(), &ftrLocal{}, root+"/l ink/$(touch pwned)/f `x`", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := root + "/it's a dir/$(touch pwned)/f `x`"; got.Path != want || !got.Linked {
		t.Fatalf("got %+v want %s", got, want)
	}
	if _, err := os.Stat("pwned"); err == nil {
		t.Fatal("the path was executed")
	}
}
