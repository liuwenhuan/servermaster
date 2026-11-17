package transfer

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// rsvWin is a Windows server that answers a script with canned events. The script itself is only checked as text here
// (and was never run on a real Windows host: see assistant-files.md, "符号链接与真实路径").
type rsvWin struct {
	out  string
	last string
}

func (w *rsvWin) Windows() bool { return true }
func (w *rsvWin) Exec(_ context.Context, cmd string, stdin []byte, _ bool) (ExecResult, error) {
	w.last = cmd + string(stdin)
	return ExecResult{Stdout: []byte(w.out)}, nil
}
func (w *rsvWin) ExecIO(ctx context.Context, cmd string, _ io.Reader, out io.Writer, root bool) (ExecResult, error) {
	r, err := w.Exec(ctx, cmd, nil, root)
	out.Write(r.Stdout)
	return r, err
}
func (w *rsvWin) OpenSFTP(context.Context) (SFTP, error) { return nil, ErrNoSFTP }

func TestResolvePathWindowsAnswers(t *testing.T) {
	ctx := context.Background()
	w := &rsvWin{out: "__VPSM_T__ hops 1\r\n__VPSM_T__ real C:\\ProgramData\\ssh\\administrators_authorized_keys\r\n"}
	got, err := ResolvePath(ctx, w, `C:\Users\Public\k`, false)
	if err != nil || got.Path != `C:\ProgramData\ssh\administrators_authorized_keys` || !got.Linked {
		t.Fatalf("%+v %v", got, err)
	}
	// the command carries the script encoded; the script text itself is checked directly
	sc := winResolveScript(`C:\Users\Public\it's`)
	for _, want := range []string{"Get-Item -LiteralPath", "ReparsePoint", `'C:\Users\Public\it''s'`, "$hops -gt 40"} {
		if !strings.Contains(sc, want) {
			t.Fatalf("script lacks %q", want)
		}
	}
	if w.last == "" {
		t.Fatal("nothing was run")
	}
	if _, err := ResolvePath(ctx, &rsvWin{out: "__VPSM_T__ loop\r\n"}, `C:\a`, false); !errors.Is(err, ErrLinkLoop) {
		t.Fatalf("loop: %v", err)
	}
	for _, out := range []string{"__VPSM_T__ fail\r\n", "", "garbage"} {
		if _, err := ResolvePath(ctx, &rsvWin{out: out}, `C:\a`, false); !errors.Is(err, ErrResolve) {
			t.Fatalf("%q: %v", out, err)
		}
	}
	// UNC paths and relative paths are "cannot tell"
	for _, p := range []string{`\\srv\share\f`, `rel\f`, `/etc/x`} {
		if _, err := ResolvePath(ctx, &rsvWin{}, p, false); !errors.Is(err, ErrResolve) {
			t.Fatalf("%s: %v", p, err)
		}
	}
}
