package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// ftrLocal is a Remote that "is" this machine: commands run in a local sh, so the real scripts are exercised without a server.
type ftrLocal struct {
	sftpOK   bool
	rootUsed atomic.Int32
	execs    atomic.Int32
}

func (l *ftrLocal) Windows() bool { return false }

func (l *ftrLocal) cmd(ctx context.Context, c string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "sh", "-c", c)
	killGroup(cmd)
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func (l *ftrLocal) Exec(ctx context.Context, c string, stdin []byte, root bool) (ExecResult, error) {
	var out, errb bytes.Buffer
	r, err := l.ExecIO(ctx, c, bytes.NewReader(stdin), &out, root)
	_ = errb
	r.Stdout = out.Bytes()
	return r, err
}

func (l *ftrLocal) ExecIO(ctx context.Context, c string, stdin io.Reader, stdout io.Writer, root bool) (ExecResult, error) {
	l.execs.Add(1)
	if root {
		l.rootUsed.Add(1)
	}
	cmd := l.cmd(ctx, c)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	var eb bytes.Buffer
	cmd.Stderr = &eb
	err := cmd.Run()
	res := ExecResult{Stderr: eb.Bytes()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case ctx.Err() != nil:
		res.ExitCode = -1
		return res, ctx.Err()
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
		err = nil
	default:
		res.ExitCode = -1
	}
	return res, err
}

func (l *ftrLocal) OpenSFTP(ctx context.Context) (SFTP, error) {
	if !l.sftpOK {
		return nil, ErrNoSFTP
	}
	return ftrFS{}, nil
}

type ftrFS struct{}

func (ftrFS) Create(p string) (io.WriteCloser, error) {
	return os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
}
func (ftrFS) Close() error { return nil }

func ftrWrite(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, mode)
}

func ftrRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ftrNoLeftovers fails when a .vpsm-part file is left in dir.
func ftrNoLeftovers(t *testing.T, dir string) {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(dir, ".*.vpsm-part"))
	if len(m) > 0 {
		t.Errorf("temporary files left behind: %v", m)
	}
}

// ftrBadUploader writes different bytes than it was given.
type ftrBadUploader struct{}

func (ftrBadUploader) Method() string { return "bad" }
func (ftrBadUploader) Upload(ctx context.Context, dst string, r io.Reader, size int64) error {
	b, _ := io.ReadAll(r)
	if len(b) > 0 {
		b[0] ^= 0xff
	}
	return os.WriteFile(dst, b, 0o600)
}

// ftrSlow yields data slowly so a transfer can be cancelled in the middle.
type ftrSlow struct{ n int }

func (s *ftrSlow) Read(p []byte) (int, error) {
	if s.n <= 0 {
		return 0, io.EOF
	}
	time.Sleep(20 * time.Millisecond)
	k := min(len(p), 1024, s.n)
	s.n -= k
	return k, nil
}

func ftrSlowSource(n int) Source {
	return Source{Name: "slow.bin", Size: int64(n), Open: func() (io.ReadCloser, error) { return io.NopCloser(&ftrSlow{n: n}), nil }}
}
