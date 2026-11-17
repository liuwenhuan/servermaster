package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ftrSlowDest is a Remote whose streaming commands read their stdin slowly (a slow destination).
type ftrSlowDest struct {
	ftrLocal
	delay time.Duration
}

type ftrDrip struct {
	r     io.Reader
	delay time.Duration
}

func (d ftrDrip) Read(p []byte) (int, error) {
	time.Sleep(d.delay)
	if len(p) > 16<<10 {
		p = p[:16<<10]
	}
	return d.r.Read(p)
}

func (s *ftrSlowDest) ExecIO(ctx context.Context, c string, stdin io.Reader, stdout io.Writer, root bool) (ExecResult, error) {
	if stdin != nil {
		stdin = ftrDrip{stdin, s.delay}
	}
	return s.ftrLocal.ExecIO(ctx, c, stdin, stdout, root)
}

func ftrSHA(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func ftrBig(n int) string {
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		b.WriteString("line ")
		b.WriteString(strings.Repeat(string(rune('a'+i%26)), 40))
		b.WriteByte('\n')
	}
	return b.String()[:n]
}

func TestRelayFile(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	from, into := &ftrLocal{}, &ftrLocal{sftpOK: true}
	big := ftrBig(5 << 20)
	ftrWrite(t, filepath.Join(src, "数据 备份.bin"), big, 0o644)
	ftrWrite(t, filepath.Join(src, "empty"), "", 0o644)
	var peak atomic.Int64
	var last Progress
	for _, name := range []string{"数据 备份.bin", "empty"} {
		r, err := RelayFile(context.Background(), from, filepath.Join(src, name), into, filepath.Join(dst, name), RelayOptions{Peak: &peak, Progress: func(p Progress) { last = p }})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := ftrSHA(t, filepath.Join(src, name)); r.SHA256 != want || ftrSHA(t, filepath.Join(dst, name)) != want {
			t.Errorf("%s: hash %s, want %s", name, r.SHA256, want)
		}
		if r.Method != "stream" {
			t.Errorf("method %q", r.Method)
		}
	}
	if last.Total != 0 && last.Sent != last.Total {
		t.Errorf("last progress %+v", last)
	}
	if peak.Load() > RelayBuffer {
		t.Errorf("pipe held %d bytes", peak.Load())
	}
	// an existing target: refused without overwrite, replaced (with a backup) with it
	ftrWrite(t, filepath.Join(src, "数据 备份.bin"), "new content", 0o644)
	if _, err := RelayFile(context.Background(), from, filepath.Join(src, "数据 备份.bin"), into, filepath.Join(dst, "数据 备份.bin"), RelayOptions{}); !errors.Is(err, ErrExists) {
		t.Errorf("existing: %v", err)
	}
	r, err := RelayFile(context.Background(), from, filepath.Join(src, "数据 备份.bin"), into, filepath.Join(dst, "数据 备份.bin"), RelayOptions{Overwrite: true})
	if err != nil || ftrRead(t, filepath.Join(dst, "数据 备份.bin")) != "new content" || r.BackupPath == "" {
		t.Errorf("overwrite: %v %+v", err, r)
	}
	ftrNoLeftovers(t, dst)
}

// The stream is refused when it is not what the source reported (the file changed after it was hashed).
func TestRelayFileHashChecked(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	ftrWrite(t, filepath.Join(src, "f"), "abcdef", 0o644)
	r := openRemoteFile(context.Background(), &ftrLocal{}, filepath.Join(src, "f"), 6, strings.Repeat("0", 64), RelayOptions{})
	_, err := io.ReadAll(r)
	r.Close()
	var hm *HashMismatchError
	if !errors.As(err, &hm) {
		t.Errorf("want a hash mismatch, got %v", err)
	}
	r = openRemoteFile(context.Background(), &ftrLocal{}, filepath.Join(src, "f"), 3, "", RelayOptions{})
	_, err = io.ReadAll(r)
	r.Close()
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("longer than reported: %v", err)
	}
	ftrNoLeftovers(t, dst)
}

func ftrRelayTree(t *testing.T, root string) {
	ftrWrite(t, filepath.Join(root, "站点", "index.html"), "<h1>你好</h1>", 0o644)
	ftrWrite(t, filepath.Join(root, "站点", "css", "a b.css"), "body{}", 0o644)
	ftrWrite(t, filepath.Join(root, "empty.txt"), "", 0o644)
	ftrWrite(t, filepath.Join(root, "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	ftrWrite(t, filepath.Join(root, "big.bin"), ftrBig(3<<20), 0o644)
	os.MkdirAll(filepath.Join(root, "空目录"), 0o755)
	os.Symlink("/etc/passwd", filepath.Join(root, "link"))
}

func TestRelayDir(t *testing.T) {
	for _, listed := range []bool{false, true} {
		src, dst := t.TempDir(), t.TempDir()
		ftrRelayTree(t, filepath.Join(src, "tree"))
		var from Remote = &ftrLocal{}
		if listed {
			from = ftrNoTar{&ftrLocal{}}
		}
		into := &ftrLocal{}
		var peak atomic.Int64
		var last Progress
		r, err := RelayDir(context.Background(), from, filepath.Join(src, "tree"), into, filepath.Join(dst, "副本"), RelayOptions{Peak: &peak, Buffer: 256 << 10, Progress: func(p Progress) { last = p }})
		if err != nil {
			t.Fatalf("listed=%v: %v", listed, err)
		}
		if r.Files != 5 || r.Skipped != 1 || r.Bytes != int64(3<<20+len("<h1>你好</h1>")+len("body{}")+len("#!/bin/sh\necho hi\n")) {
			t.Errorf("listed=%v: %+v", listed, r)
		}
		for _, f := range []string{"站点/index.html", "站点/css/a b.css", "empty.txt", "run.sh", "big.bin"} {
			if ftrSHA(t, filepath.Join(src, "tree", f)) != ftrSHA(t, filepath.Join(dst, "副本", f)) {
				t.Errorf("listed=%v: %s differs", listed, f)
			}
		}
		if fi, err := os.Stat(filepath.Join(dst, "副本", "空目录")); err != nil || !fi.IsDir() {
			t.Errorf("listed=%v: empty folder: %v", listed, err)
		}
		if fi, err := os.Stat(filepath.Join(dst, "副本", "run.sh")); err != nil || fi.Mode().Perm()&0o100 == 0 {
			t.Errorf("listed=%v: run.sh lost its executable bit", listed)
		}
		if _, err := os.Lstat(filepath.Join(dst, "副本", "link")); !os.IsNotExist(err) {
			t.Errorf("listed=%v: a link was copied", listed)
		}
		if fi, _ := os.Stat(filepath.Join(dst, "副本")); fi.Mode().Perm() != 0o755 {
			t.Errorf("listed=%v: folder mode %v", listed, fi.Mode())
		}
		if peak.Load() > 256<<10 {
			t.Errorf("pipe held %d bytes", peak.Load())
		}
		if last.Sent != r.Bytes {
			t.Errorf("listed=%v: last progress %+v", listed, last)
		}
		// again: the folder is there; without overwrite it is an error, with it the folders are merged
		if _, err := RelayDir(context.Background(), from, filepath.Join(src, "tree"), into, filepath.Join(dst, "副本"), RelayOptions{}); !errors.Is(err, ErrExists) {
			t.Errorf("existing: %v", err)
		}
		ftrWrite(t, filepath.Join(dst, "副本", "only-here"), "x", 0o644)
		ftrWrite(t, filepath.Join(src, "tree", "empty.txt"), "now full", 0o644)
		if _, err := RelayDir(context.Background(), from, filepath.Join(src, "tree"), into, filepath.Join(dst, "副本"), RelayOptions{Overwrite: true}); err != nil {
			t.Fatal(err)
		}
		if ftrRead(t, filepath.Join(dst, "副本", "only-here")) != "x" || ftrRead(t, filepath.Join(dst, "副本", "empty.txt")) != "now full" {
			t.Error("merge")
		}
		ftrNoLeftovers(t, dst)
	}
}

// ftrNoTar is a source without tar: the folder goes file by file.
type ftrNoTar struct{ *ftrLocal }

func (n ftrNoTar) Exec(ctx context.Context, c string, stdin []byte, root bool) (ExecResult, error) {
	if c == "sh -s" {
		stdin = bytes.ReplaceAll(stdin, []byte("command -v tar"), []byte("command -v no-such-tar"))
	}
	return n.ftrLocal.Exec(ctx, c, stdin, root)
}

// A slow destination makes the source wait: no pipe holds more than its buffer.
func TestRelayBoundedWithSlowDestination(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	ftrWrite(t, filepath.Join(src, "f.bin"), ftrBig(2<<20), 0o644)
	ftrRelayTree(t, filepath.Join(src, "d"))
	slow := &ftrSlowDest{delay: 2 * time.Millisecond}
	var peak atomic.Int64
	const buf = 64 << 10
	if _, err := RelayFile(context.Background(), &ftrLocal{}, filepath.Join(src, "f.bin"), slow, filepath.Join(dst, "f.bin"), RelayOptions{Buffer: buf, Peak: &peak}); err != nil {
		t.Fatal(err)
	}
	if _, err := RelayDir(context.Background(), &ftrLocal{}, filepath.Join(src, "d"), slow, filepath.Join(dst, "d"), RelayOptions{Buffer: buf, Peak: &peak}); err != nil {
		t.Fatal(err)
	}
	if p := peak.Load(); p > buf || p == 0 {
		t.Errorf("peak %d, buffer %d", p, buf)
	}
	if ftrSHA(t, filepath.Join(src, "f.bin")) != ftrSHA(t, filepath.Join(dst, "f.bin")) {
		t.Error("content")
	}
}

// Cancelling in the middle leaves nothing on the destination.
func TestRelayCancelLeavesNothing(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	ftrWrite(t, filepath.Join(src, "f.bin"), ftrBig(4<<20), 0o644)
	ftrRelayTree(t, filepath.Join(src, "d"))
	slow := &ftrSlowDest{delay: 5 * time.Millisecond}
	for _, dir := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		o := RelayOptions{Buffer: 64 << 10, Progress: func(p Progress) {
			if p.Sent > 256<<10 {
				cancel()
			}
		}}
		var err error
		if dir {
			_, err = RelayDir(ctx, &ftrLocal{}, filepath.Join(src, "d"), slow, filepath.Join(dst, "d"), o)
		} else {
			_, err = RelayFile(ctx, &ftrLocal{}, filepath.Join(src, "f.bin"), slow, filepath.Join(dst, "f.bin"), o)
		}
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("dir=%v: %v", dir, err)
		}
	}
	if ents, _ := os.ReadDir(dst); len(ents) != 0 {
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Errorf("left on the destination: %v", names)
	}
}

func TestBPipe(t *testing.T) {
	var peak atomic.Int64
	p := newBPipe(context.Background(), 10, &peak)
	go func() {
		for i := 0; i < 100; i++ {
			p.Write([]byte("0123456"))
		}
		p.CloseWrite(nil)
	}()
	b, err := io.ReadAll(p)
	if err != nil || string(b) != strings.Repeat("0123456", 100) {
		t.Fatalf("%v %q", err, b)
	}
	if peak.Load() > 10 {
		t.Errorf("peak %d", peak.Load())
	}
	// a closed reader fails the writer; a cancelled context both
	p = newBPipe(context.Background(), 4, nil)
	p.CloseRead(io.ErrClosedPipe)
	if _, err := p.Write([]byte("abcdef")); err != io.ErrClosedPipe {
		t.Errorf("write after close: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p = newBPipe(ctx, 4, nil)
	go cancel()
	if _, err := p.Read(make([]byte, 4)); !errors.Is(err, context.Canceled) {
		t.Errorf("read after cancel: %v", err)
	}
}
