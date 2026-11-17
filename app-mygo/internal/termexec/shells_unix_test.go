//go:build !windows

package termexec

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// shellPane is a terminal in front of a real shell binary: a typed line is echoed, then run with `<shell> -c`, its
// output is delivered the way a pty does (\n becomes \r\n) in small pieces, and a prompt follows.
type shellPane struct {
	fakePane
	m     *Manager
	shell string
}

func (s *shellPane) Write(p []byte) error {
	if err := s.fakePane.Write(p); err != nil {
		return err
	}
	line := strings.TrimSuffix(string(p), "\r")
	if len(p) == 0 || p[len(p)-1] != '\r' {
		return nil
	}
	go func() {
		s.m.FeedOutput([]byte(line + "\r\n")) // the echo of the typed line
		cmd := exec.Command(s.shell, "-c", line)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		_ = cmd.Run()
		b := bytes.ReplaceAll(out.Bytes(), []byte("\n"), []byte("\r\n"))
		for len(b) > 0 { // pieces of 7 bytes: the markers arrive split
			n := min(7, len(b))
			s.m.FeedOutput(b[:n])
			b = b[n:]
		}
		s.m.FeedOutput([]byte("user@host:~$ "))
	}()
	return nil
}

func TestRealShells(t *testing.T) {
	for _, name := range []string{"sh", "bash", "dash", "zsh", "fish"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Logf("%s is not installed: skipped", name)
			continue
		}
		sh := Posix
		if name == "fish" {
			sh = Fish
		}
		t.Run(name, func(t *testing.T) {
			sp := &shellPane{shell: path}
			sp.screen = "user@host:~$ "
			sp.m = NewManager(sp, Options{Timing: fastTiming})
			sp.onWrite = func(b []byte) { sp.m.FeedInput(b) }
			type tc struct {
				cmd, out string
				code     int
			}
			cases := []tc{
				{"echo hello", "hello\n", 0},
				{"printf abc", "abc", 0},
				{"false", "", 1},
				{"(exit 3)", "", 3},
				{"echo out; echo err >&2; (exit 7)", "out\nerr\n", 7},
				{"echo a # a comment", "a\n", 0},
				{`echo "a # b"`, "a # b\n", 0},
				{"true", "", 0},
				{"printf 'x\\ny\\n'", "x\ny\n", 0},
				{`printf '%s\n' "__VPSM"_END_ffffffffffffffff_0__`, "__VPSM_END_ffffffffffffffff_0__\n", 0},
				{"echo bg & wait", "bg\n", 0},
			}
			if name != "fish" {
				cases = append(cases, tc{`sh -c 'kill -9 $$'`, "", 137}, tc{"ls /definitely/not/here 2>/dev/null", "", -1})
			}
			for _, c := range cases {
				r, err := sp.m.Start(Request{Command: c.cmd, Shell: sh})
				if err != nil {
					t.Fatalf("%q: %v", c.cmd, err)
				}
				s := r.Wait(context.Background(), 10*time.Second)
				if s.Status != Done {
					t.Fatalf("%q: %+v", c.cmd, s)
				}
				if c.code >= 0 && s.ExitCode != c.code {
					t.Errorf("%q: exit %d, want %d", c.cmd, s.ExitCode, c.code)
				}
				if c.code < 0 && s.ExitCode == 0 {
					t.Errorf("%q: exit 0", c.cmd)
				}
				if c.code == 137 && s.Signal != "SIGKILL" {
					t.Errorf("%q: signal %q", c.cmd, s.Signal)
				}
				// zsh and fish print a few more lines for some commands; the stable ones are exact
				if c.code == 137 { // the shell says "Killed" in its own words
					continue
				}
				if s.Output != c.out && !(name == "fish" && strings.TrimSpace(s.Output) == strings.TrimSpace(c.out)) {
					t.Errorf("%q: output %q, want %q", c.cmd, s.Output, c.out)
				}
			}
		})
	}
}
