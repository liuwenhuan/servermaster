package sshx

import (
	"context"
	"errors"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
)

// ExecIO is Exec for streams: stdin is read from r while the command runs and stdout is written to w as it arrives
// (either may be nil), so a file of any size can be fed to or taken from a command without holding it in memory.
// Cancelling ctx ends the command the same way Exec does. Stdout in the result is empty (it went to w).
func ExecIO(ctx context.Context, c *ssh.Client, command string, stdin io.Reader, stdout io.Writer, posix bool) (ExecResult, error) {
	return execIO(ctx, c, command, stdin, stdout, posix, nil)
}

// execIO is ExecIO with a hook that prepares the session before the command starts (agent forwarding).
func execIO(ctx context.Context, c *ssh.Client, command string, stdin io.Reader, stdout io.Writer, posix bool, prep func(*ssh.Session) error) (ExecResult, error) {
	start := time.Now()
	s, err := c.NewSession()
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer s.Close()
	if prep != nil {
		if err := prep(s); err != nil {
			return ExecResult{ExitCode: -1}, err
		}
	}
	errb := &pidSniffer{}
	s.Stdout = stdout
	s.Stderr = errb
	if stdin != nil {
		s.Stdin = stdin
	}
	run := command
	if posix {
		run = "printf '" + pidMarker + "%s\\n' $$ >&2; " + command
	}
	if err := s.Start(run); err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	done := make(chan error, 1)
	go func() { done <- s.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		if pid := errb.PID(); posix && pid > 0 {
			kill(c, pid)
		} else {
			s.Signal(ssh.SIGTERM)
		}
		s.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
		return ExecResult{Stderr: errb.Bytes(), ExitCode: -1, Duration: time.Since(start)}, ctx.Err()
	}
	res := ExecResult{Stderr: errb.Bytes(), Duration: time.Since(start)}
	if !posix {
		res.Stderr = winText(cleanCLIXML(res.Stderr))
	}
	var ee *ssh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitStatus()
		err = nil
	default:
		res.ExitCode = -1
	}
	return res, err
}

// ExecIO runs a streaming command on t through the pooled connection.
func (p *Pool) ExecIO(ctx context.Context, t Target, command string, stdin io.Reader, stdout io.Writer) (ExecResult, error) {
	c, err := p.Client(ctx, t)
	if err != nil {
		return ExecResult{ExitCode: -1}, err
	}
	defer p.Hold(t.ID)() // a transfer can outlast the idle limit; the reaper must leave its connection alone
	return ExecIO(ctx, c, command, stdin, stdout, !t.Windows)
}
