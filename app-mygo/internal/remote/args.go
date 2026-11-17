package remote

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/vpsmaster/shared"
)

// Arg is one script parameter. Linux scripts receive the values positionally (`sh -s -- v1 v2 ...`, in order);
// Windows scripts receive them as variables assigned before the body ($Var = 'value').
type Arg struct {
	Var string // PowerShell variable name without the $, e.g. "URL"
	Val string
}

var numRe = regexp.MustCompile(`^-?[0-9]+$`)

// SharedArgs is Shared for scripts that take parameters (route, speed, bench, vnstat).
func SharedArgs(name string, fam Family, args ...Arg) (Script, error) {
	for _, a := range args {
		if strings.ContainsAny(a.Val, "\x00\r\n") {
			return Script{}, fmt.Errorf("argument %s contains a control character", a.Var)
		}
	}
	switch fam {
	case Linux:
		sc, err := Shared(name, fam)
		if err != nil {
			return sc, err
		}
		if len(args) > 0 {
			var sb strings.Builder
			sb.WriteString("sh -s --")
			for _, a := range args {
				sb.WriteString(" '" + strings.ReplaceAll(a.Val, "'", `'\''`) + "'")
			}
			sc.Command = sb.String()
		}
		return sc, nil
	case Windows:
		b, err := shared.FS.ReadFile("scripts/windows/" + name + ".ps1")
		if err != nil {
			return Script{}, fmt.Errorf("no windows script %q", name)
		}
		var sb strings.Builder
		for _, a := range args {
			if numRe.MatchString(a.Val) {
				fmt.Fprintf(&sb, "$%s = %s\n", a.Var, a.Val)
			} else {
				fmt.Fprintf(&sb, "$%s = '%s'\n", a.Var, strings.ReplaceAll(a.Val, "'", "''"))
			}
		}
		sb.Write(b)
		cmd, in := PowerShellAuto(sb.String())
		return Script{Command: cmd, Stdin: in}, nil
	}
	return Script{}, fmt.Errorf("unknown OS family %q", fam)
}

// Runner executes a prepared Script on one server (the server and its credentials are bound by the caller) and returns
// its stdout and exit code. onOutput, when not nil, receives stdout chunks while the script runs (progress lines).
// Cancelling ctx must stop the remote process; an error means it could not be run at all.
type Runner func(ctx context.Context, sc Script, onOutput func([]byte)) (stdout []byte, exitCode int, err error)

// LineSplitter feeds complete lines of a chunked stream to fn; call it with each chunk and Flush at the end.
type LineSplitter struct {
	buf []byte
	fn  func(line string)
}

// NewLineSplitter returns a splitter that calls fn for every complete line (without the line break).
func NewLineSplitter(fn func(line string)) *LineSplitter { return &LineSplitter{fn: fn} }

// Write adds a chunk.
func (l *LineSplitter) Write(p []byte) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return
		}
		l.fn(strings.TrimRight(string(l.buf[:i]), "\r"))
		l.buf = l.buf[i+1:]
	}
}

// Flush emits a trailing partial line, if any.
func (l *LineSplitter) Flush() {
	if len(l.buf) > 0 {
		l.fn(strings.TrimRight(string(l.buf), "\r"))
		l.buf = nil
	}
}
