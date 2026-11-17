package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFtrPutBasicBothMethods(t *testing.T) {
	for _, sftpOK := range []bool{true, false} {
		name := map[bool]string{true: "sftp", false: "stream"}[sftpOK]
		t.Run(name, func(t *testing.T) {
			rem := &ftrLocal{sftpOK: sftpOK}
			dir := t.TempDir()
			dst := filepath.Join(dir, "out.txt")
			res, err := Put(context.Background(), rem, BytesSource("a.txt", []byte("hello")), dst, PutOptions{Mode: 0o640})
			if err != nil {
				t.Fatal(err)
			}
			if res.Method != name {
				t.Errorf("method %q, want %q", res.Method, name)
			}
			if ftrRead(t, dst) != "hello" || res.Bytes != 5 || len(res.SHA256) != 64 || res.Overwrote {
				t.Errorf("bad result %+v", res)
			}
			if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o640 {
				t.Errorf("mode %v", fi.Mode().Perm())
			}
			ftrNoLeftovers(t, dir)
		})
	}
}

func TestFtrPutOverwriteBackup(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "conf")
	ftrWrite(t, dst, "old", 0o640)
	_, err := Put(context.Background(), rem, BytesSource("c", []byte("new")), dst, PutOptions{})
	if !errors.Is(err, ErrExists) {
		t.Fatalf("want ErrExists, got %v", err)
	}
	if ftrRead(t, dst) != "old" {
		t.Fatal("target changed")
	}
	now := time.Date(2026, 11, 13, 10, 20, 30, 0, time.UTC)
	res, err := Put(context.Background(), rem, BytesSource("c", []byte("new")), dst, PutOptions{Overwrite: true, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if want := dst + ".vpsm-bak-20261113-102030"; res.BackupPath != want {
		t.Errorf("backup %q, want %q", res.BackupPath, want)
	}
	if ftrRead(t, res.BackupPath) != "old" || ftrRead(t, dst) != "new" || !res.Overwrote {
		t.Error("backup or content wrong")
	}
	if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode of the replaced file should be kept, got %v", fi.Mode().Perm())
	}
	res, err = Put(context.Background(), rem, BytesSource("c", []byte("newer")), dst, PutOptions{Overwrite: true, NoBackup: true})
	if err != nil || res.BackupPath != "" {
		t.Fatalf("NoBackup: %v %+v", err, res)
	}
	ftrNoLeftovers(t, dir)
}

func TestFtrPutNoDirAndParents(t *testing.T) {
	rem := &ftrLocal{}
	dst := filepath.Join(t.TempDir(), "a", "b", "f")
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), dst, PutOptions{}); !errors.Is(err, ErrNoDir) {
		t.Fatalf("want ErrNoDir, got %v", err)
	}
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), dst, PutOptions{MakeParents: true}); err != nil {
		t.Fatal(err)
	}
	if ftrRead(t, dst) != "x" {
		t.Fatal("content")
	}
	if _, err := Put(context.Background(), rem, BytesSource("f", nil), "relative/path", PutOptions{}); err == nil {
		t.Fatal("relative path accepted")
	}
	if _, err := Put(context.Background(), rem, BytesSource("f", nil), filepath.Dir(dst), PutOptions{Overwrite: true}); err == nil {
		t.Fatal("directory target accepted")
	}
}

func TestFtrPutHashMismatchOnServer(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "f")
	ftrWrite(t, dst, "old", 0o644)
	_, err := Put(context.Background(), rem, BytesSource("f", []byte("payload")), dst, PutOptions{Overwrite: true, Uploader: ftrBadUploader{}})
	var hm *HashMismatchError
	if !errors.As(err, &hm) {
		t.Fatalf("want HashMismatchError, got %v", err)
	}
	if ftrRead(t, dst) != "old" {
		t.Fatal("target must be untouched")
	}
	ftrNoLeftovers(t, dir)
	if m, _ := filepath.Glob(dst + ".vpsm-bak-*"); len(m) != 0 {
		t.Errorf("backup made before verification: %v", m)
	}
}

func TestFtrPutWantSHAChanged(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "f")
	_, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), dst, PutOptions{WantSHA256: strings.Repeat("0", 64)})
	var hc *HashChangedError
	if !errors.As(err, &hc) {
		t.Fatalf("want HashChangedError, got %v", err)
	}
	if rem.execs.Load() != 0 {
		t.Error("nothing should reach the server when the approved hash does not match")
	}
	want, _ := HashSource(BytesSource("f", []byte("x")))
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), dst, PutOptions{WantSHA256: strings.ToUpper(want)}); err != nil {
		t.Fatal(err)
	}
}

func TestFtrPutCancelCleansUp(t *testing.T) {
	for _, sftpOK := range []bool{true, false} {
		rem := &ftrLocal{sftpOK: sftpOK}
		dir := t.TempDir()
		dst := filepath.Join(dir, "big")
		ftrWrite(t, dst, "old", 0o644)
		ctx, cancel := context.WithCancel(context.Background())
		var once sync.Once
		_, err := Put(ctx, rem, ftrSlowSource(200_000), dst, PutOptions{Overwrite: true, Progress: func(p Progress) {
			if p.Sent > 3000 {
				once.Do(cancel)
			}
		}})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("sftp=%v: want Canceled, got %v", sftpOK, err)
		}
		if ftrRead(t, dst) != "old" {
			t.Error("target changed by a cancelled upload")
		}
		ftrNoLeftovers(t, dir)
	}
}

func TestFtrPutProgress(t *testing.T) {
	rem := &ftrLocal{}
	data := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB
	var last Progress
	var n int
	_, err := Put(context.Background(), rem, BytesSource("f", []byte(data)), filepath.Join(t.TempDir(), "f"), PutOptions{Progress: func(p Progress) {
		if p.Sent < last.Sent {
			t.Errorf("progress went backwards: %d after %d", p.Sent, last.Sent)
		}
		last = p
		n++
	}})
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 || last.Sent != int64(len(data)) || last.Total != int64(len(data)) || last.BytesPerSec <= 0 {
		t.Errorf("final progress %+v after %d calls", last, n)
	}
}

func TestFtrPutRootRequestsElevation(t *testing.T) {
	rem := &ftrLocal{sftpOK: true}
	res, err := Put(context.Background(), rem, BytesSource("f", []byte("x")), filepath.Join(t.TempDir(), "f"), PutOptions{Root: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Method != "stream" {
		t.Errorf("a root target must not use sftp (it runs as the login user), got %q", res.Method)
	}
	if rem.rootUsed.Load() < 3 {
		t.Errorf("preflight, upload and install should all run as root, got %d", rem.rootUsed.Load())
	}
}

func TestFtrPutSymlinkTargetKeepsLink(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	ftrWrite(t, real, "old", 0o644)
	link := filepath.Join(dir, "link")
	os.Symlink(real, link)
	if _, err := Put(context.Background(), rem, BytesSource("f", []byte("new")), link, PutOptions{Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(link); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced by a regular file")
	}
	if ftrRead(t, real) != "new" {
		t.Error("the link's target should have been updated")
	}
}

func TestFtrFileSourceRefusesNonRegular(t *testing.T) {
	if _, err := FileSource(t.TempDir()); err == nil {
		t.Error("directory accepted")
	}
	p := filepath.Join(t.TempDir(), "f")
	ftrWrite(t, p, "abc", 0o600)
	s, err := FileSource(p)
	if err != nil || s.Size != 3 || s.Name != "f" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestFtrEachOrderAndLimit(t *testing.T) {
	var cur, peak int32
	var mu sync.Mutex
	ids := []string{"a", "b", "c", "d", "e", "f", "g"}
	out := Each(context.Background(), ids, 0, func(ctx context.Context, id string) (string, error) {
		mu.Lock()
		cur++
		peak = max(peak, cur)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		cur--
		mu.Unlock()
		if id == "c" {
			return "", errors.New("boom")
		}
		return strings.ToUpper(id), nil
	})
	if peak > DefaultParallel {
		t.Errorf("peak concurrency %d > %d", peak, DefaultParallel)
	}
	for i, o := range out {
		if o.ID != ids[i] {
			t.Fatalf("order broken at %d", i)
		}
		if (ids[i] == "c") != (o.Err != nil) {
			t.Errorf("%s: err %v", ids[i], o.Err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, o := range Each(ctx, ids, 2, func(context.Context, string) (int, error) { return 1, nil }) {
		if o.Err == nil {
			t.Error("cancelled fan-out ran a job")
		}
	}
}

func TestFtrMultiProgress(t *testing.T) {
	var sum Progress
	m := NewMultiProgress(func(s Progress, per map[string]Progress) { sum = s })
	m.For("a")(Progress{Sent: 10, Total: 100, BytesPerSec: 5})
	m.For("b")(Progress{Sent: 20, Total: 50, BytesPerSec: 7})
	if sum.Sent != 30 || sum.Total != 150 || sum.BytesPerSec != 12 {
		t.Errorf("%+v", sum)
	}
}

// Found on a real Debian host: GNU sha256sum puts a backslash in front of the hash when the file name contains one, so
// uploads and downloads of such names failed with a bogus hash mismatch.
func TestFtrPutAndDownloadNameWithBackslash(t *testing.T) {
	for _, sftpOK := range []bool{true, false} {
		rem := &ftrLocal{sftpOK: sftpOK}
		dir := t.TempDir()
		dst := filepath.Join(dir, `we\ird\n name.txt`)
		res, err := Put(context.Background(), rem, BytesSource("a.txt", []byte("hello")), dst, PutOptions{})
		if err != nil {
			t.Fatalf("sftp=%v: %v", sftpOK, err)
		}
		if ftrRead(t, dst) != "hello" {
			t.Fatal("content")
		}
		back := filepath.Join(dir, "back.txt")
		dr, err := Download(context.Background(), rem, dst, back, DownloadOptions{})
		if err != nil || dr.SHA256 != res.SHA256 || ftrRead(t, back) != "hello" {
			t.Fatalf("download: %+v %v", dr, err)
		}
	}
}
