package transfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

const defaultMaxOutput = 256 << 10

// PipeOptions control Pipe.
type PipeOptions struct {
	Root       bool
	WantSHA256 string // approved hash of the content; checked before the command starts
	MaxOutput  int    // bytes of stdout and of stderr kept (default 256 KiB)
	Progress   func(Progress)
}

// RunResult is what a command printed and how it ended.
type RunResult struct {
	Stdout, Stderr []byte
	ExitCode       int
	Truncated      bool
	SHA256         string // of the content sent (Pipe) or uploaded (Run)
	Bytes          int64
}

// Pipe streams src into the standard input of command on the server, without writing it to disk there.
// command is a shell command line (PowerShell on Windows) that the caller has already risk-assessed.
func Pipe(ctx context.Context, rem Remote, src Source, command string, o PipeOptions) (RunResult, error) {
	if err := checkWant(src, o.WantSHA256); err != nil {
		return RunResult{}, err
	}
	rd, err := src.Open()
	if err != nil {
		return RunResult{}, err
	}
	defer rd.Close()
	m := newMeter(ctx, rd, src.Size, o.Progress)
	return runStream(ctx, rem, command, m, o.MaxOutput, o.Root, o.WantSHA256)
}

func runStream(ctx context.Context, rem Remote, command string, m *meter, maxOut int, root bool, want string) (RunResult, error) {
	if maxOut <= 0 {
		maxOut = defaultMaxOutput
	}
	if !rem.Windows() {
		command = "sh -c " + remote.Quote(command)
	}
	out := &capBuf{max: maxOut}
	res, err := rem.ExecIO(ctx, command, m, out, root)
	m.done()
	rr := RunResult{Stdout: out.b.Bytes(), Stderr: capBytes(res.Stderr, maxOut), ExitCode: res.ExitCode,
		Truncated: out.cut || len(res.Stderr) > maxOut, SHA256: m.sum(), Bytes: m.bytes()}
	if err != nil {
		return rr, err
	}
	if want != "" && !strings.EqualFold(rr.SHA256, want) {
		return rr, &HashChangedError{Want: strings.ToLower(want), Got: rr.SHA256}
	}
	return rr, nil
}

func capBytes(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}

// capBuf keeps the first max bytes written and discards the rest.
type capBuf struct {
	b   bytes.Buffer
	max int
	cut bool
}

func (c *capBuf) Write(p []byte) (int, error) {
	room := max(c.max-c.b.Len(), 0)
	if len(p) > room {
		c.cut = true
	}
	c.b.Write(p[:min(room, len(p))])
	return len(p), nil
}

// RunOptions control Run.
type RunOptions struct {
	Interpreter string   // must appear verbatim in Allowed, e.g. "sh", "bash", "python3"
	Allowed     []string // the caller's interpreter whitelist
	Args        []string
	Root        bool
	WantSHA256  string
	Timeout     time.Duration // 0 = none beyond ctx
	MaxOutput   int
	Progress    func(Progress)
}

// Run uploads the script into a private temporary directory (0700), runs it with the interpreter and removes the
// directory afterwards, whatever happened. A non-zero exit status is reported in the result, not as an error.
func Run(ctx context.Context, rem Remote, src Source, o RunOptions) (RunResult, error) {
	if rem.Windows() {
		return wfiRun(ctx, rem, src, o)
	}
	if o.Interpreter == "" || !slices.Contains(o.Allowed, o.Interpreter) {
		return RunResult{}, fmt.Errorf("%w: %q", ErrInterpreterNotAllowed, o.Interpreter)
	}
	if err := checkWant(src, o.WantSHA256); err != nil {
		return RunResult{}, err
	}
	res, err := rem.Exec(ctx, "sh -c "+remote.Quote(`mktemp -d "${TMPDIR:-/tmp}/vpsm-run.XXXXXX"`), nil, false)
	if err != nil {
		return RunResult{}, err
	}
	dir := strings.TrimSpace(string(res.Stdout))
	if res.ExitCode != 0 || !strings.HasPrefix(dir, "/") || strings.ContainsAny(dir, "\r\n") {
		return RunResult{}, execError("create temporary directory", res)
	}
	defer func() {
		cctx, cancel := freshCtx()
		defer cancel()
		rem.Exec(cctx, "sh -c "+remote.Quote("rm -rf "+remote.Quote(dir)), nil, o.Root)
	}()
	script := dir + "/" + safeName(src.Name)
	put, err := Put(ctx, rem, src, script, PutOptions{Mode: 0o700, Overwrite: true, NoBackup: true, WantSHA256: o.WantSHA256, Progress: o.Progress})
	if err != nil {
		return RunResult{}, err
	}
	var sb strings.Builder
	sb.WriteString("cd " + remote.Quote(dir) + " && " + remote.Quote(o.Interpreter) + " " + remote.Quote(script))
	for _, a := range o.Args {
		sb.WriteString(" " + remote.Quote(a))
	}
	rctx := ctx
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		rctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	out := &capBuf{max: orDefault(o.MaxOutput)}
	er, err := rem.ExecIO(rctx, "sh -c "+remote.Quote(sb.String()), nil, io.Writer(out), o.Root)
	rr := RunResult{Stdout: out.b.Bytes(), Stderr: capBytes(er.Stderr, orDefault(o.MaxOutput)), ExitCode: er.ExitCode,
		Truncated: out.cut, SHA256: put.SHA256, Bytes: put.Bytes}
	return rr, err
}

func orDefault(n int) int {
	if n <= 0 {
		return defaultMaxOutput
	}
	return n
}

// safeName keeps a file name usable as a remote file name: letters, digits, dot, dash and underscore only.
func safeName(n string) string {
	var sb strings.Builder
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}
	s := strings.TrimLeft(sb.String(), ".")
	if s == "" {
		return "script"
	}
	return s
}
