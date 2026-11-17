package termexec

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Shell is the language of the shell a terminal runs.
type Shell string

const (
	Auto       Shell = "auto"
	Posix      Shell = "posix" // bash, zsh, sh, dash, ksh
	Fish       Shell = "fish"
	PowerShell Shell = "powershell"
	Cmd        Shell = "cmd"
)

// Shells are the values of the `shell` parameter.
var Shells = []string{string(Auto), string(Posix), string(Fish), string(PowerShell), string(Cmd)}

// MaxCommand is the longest command accepted (a terminal line is limited to 4096 bytes, and the wrapper adds some).
const MaxCommand = 3000

// markerPrefix starts both markers; a command may not contain it.
const markerPrefix = "__VPSM_"

// ErrBadCommand is returned (wrapped) for a command that cannot be sent as one safe line.
var ErrBadCommand = errors.New("bad command")

func badf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadCommand, fmt.Sprintf(format, a...))
}

// NewNonce returns 16 random hexadecimal characters.
func NewNonce() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("termexec: no randomness: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

var nonceRx = regexp.MustCompile(`^[0-9a-f]{8,32}$`)

// BeginMark and EndPrefix are the text the shell prints (never contiguous in the echo of the typed line).
func beginMark(nonce string) string { return markerPrefix + "BEG_" + nonce }
func endPrefix(nonce string) string { return markerPrefix + "END_" + nonce + "_" }

// DetectShell picks the shell for the terminal of a server of the given OS ("linux", "windows") from the last line of
// the screen (the prompt): PowerShell prompts start with "PS ", cmd prompts look like "C:\dir>".
func DetectShell(os, prompt string) Shell {
	p := strings.TrimSpace(prompt)
	switch {
	case strings.HasPrefix(p, "PS ") && strings.HasSuffix(p, ">"):
		return PowerShell
	case cmdPromptRx.MatchString(p):
		return Cmd
	case os == "windows":
		return PowerShell // the default shell the app sets up on Windows hosts; ask for cmd explicitly
	}
	return Posix
}

// A prompt may carry text before the path ("user@host C:\Users\me>" on some machines).
var cmdPromptRx = regexp.MustCompile(`(?:^|\s)[A-Za-z]:\\.*>$`)

// Prepare checks a command and returns what is typed inside the wrapper: the command without its trailing comment.
func Prepare(shell Shell, cmd string) (string, error) {
	if strings.TrimSpace(cmd) == "" {
		return "", badf("the command is empty")
	}
	if len(cmd) > MaxCommand {
		return "", badf("the command is longer than %d bytes; put long scripts in a file", MaxCommand)
	}
	for _, r := range cmd {
		if r == '\n' || r == '\r' {
			return "", badf("the command has a line break; give it as one line (use ; or &&), or use ops.run_command for a script")
		}
		if (r < 0x20 && r != '\t') || r == 0x7f {
			return "", badf("the command has a control character")
		}
	}
	if strings.Contains(cmd, markerPrefix) {
		return "", badf("the command contains the reserved text %s", markerPrefix)
	}
	switch shell {
	case Posix, Fish, PowerShell:
		out, err := stripComment(shell, cmd)
		if err != nil {
			return "", err
		}
		cmd = out
	case Cmd:
		if strings.Count(cmd, `"`)%2 == 1 {
			return "", badf("unbalanced double quote")
		}
	default:
		return "", badf("unknown shell %q", shell)
	}
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", badf("the command is only a comment")
	}
	return cmd, nil
}

// stripComment removes a trailing "# comment" (outside quotes) and checks that quotes are closed: an open quote would
// leave the shell waiting for more input, and a comment would swallow the closing of the wrapper.
func stripComment(shell Shell, s string) (string, error) {
	const (
		none = iota
		single
		double
	)
	state := none
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch state {
		case none:
			switch {
			case r == '\'':
				state = single
			case r == '"':
				state = double
			case (shell == Posix || shell == Fish) && r == '\\':
				if i+1 >= len(rs) {
					return "", badf("the command ends with a backslash")
				}
				i++
			case shell == PowerShell && r == '`':
				if i+1 >= len(rs) {
					return "", badf("the command ends with a backtick")
				}
				i++
			case r == '#' && (i == 0 || rs[i-1] == ' ' || rs[i-1] == '\t' || rs[i-1] == ';' || rs[i-1] == '&' || rs[i-1] == '|' || rs[i-1] == '(' || rs[i-1] == '{'):
				if shell == PowerShell && i+1 < len(rs) && rs[i+1] == '>' {
					return "", badf("block comments (<# #>) are not supported")
				}
				return strings.TrimRight(string(rs[:i]), " \t"), checkClosed(state)
			}
		case single:
			if r == '\'' {
				state = none
			} else if shell == Fish && r == '\\' && i+1 < len(rs) {
				i++
			}
		case double:
			switch {
			case r == '"':
				state = none
			case r == '\\' && shell != PowerShell && i+1 < len(rs):
				i++
			case r == '`' && shell == PowerShell && i+1 < len(rs):
				i++
			}
		}
	}
	if err := checkClosed(state); err != nil {
		return "", err
	}
	return s, nil
}

func checkClosed(state int) error {
	if state != 0 {
		return badf("unbalanced quote")
	}
	return nil
}

// Wrap returns the line to type (without the Enter) that runs cmd, reports its beginning and its exit code with the
// markers of nonce. cmd must come from Prepare.
func Wrap(shell Shell, nonce, cmd string) (string, error) {
	if !nonceRx.MatchString(nonce) {
		return "", badf("bad nonce")
	}
	switch shell {
	case Posix:
		body := cmd // a command ending in & needs no ; before the closing brace
		if !strings.HasSuffix(cmd, "&") || strings.HasSuffix(cmd, "&&") {
			body = strings.TrimRight(cmd, "; \t") + ";"
		}
		return fmt.Sprintf(`printf '%%s%%s\n' '%s' 'BEG_%s'; { %s }; printf '\n%%s%%s_%%d__\n' '%s' 'END_%s' $?`, markerPrefix, nonce, body, markerPrefix, nonce), nil
	case Fish:
		cmd = strings.TrimRight(cmd, "; \t")
		return fmt.Sprintf(`printf '%%s%%s\n' '%s' 'BEG_%s'; begin; %s; end; printf '\n%%s%%s_%%d__\n' '%s' 'END_%s' $status`, markerPrefix, nonce, cmd, markerPrefix, nonce), nil
	case PowerShell:
		// $? is always true after `. { }`, so a failing cmdlet is told by the error it adds to $Error (compared with the
		// newest one from before) and a failing program by $LASTEXITCODE.
		return fmt.Sprintf("Write-Host ('%s'+'BEG_%s'); $global:LASTEXITCODE=$null; $__ve0=if ($Error.Count) { $Error[0] }; . { %s }; $__vec=$LASTEXITCODE; "+
			"$__vne=($Error.Count -gt 0 -and -not [object]::ReferenceEquals($Error[0],$__ve0)); "+
			"$__vc = if ($null -ne $__vec -and $__vec -ne 0) { $__vec } elseif ($__vne -or -not $?) { 1 } else { 0 }; "+
			"Write-Host (\"`n\"+'%s'+'END_%s_'+$__vc+'__')", markerPrefix, nonce, cmd, markerPrefix, nonce), nil
	case Cmd:
		// the caret is dropped by cmd when it runs the line, so the echo of what was typed never holds a marker. The exit
		// code is saved at once: `call echo.` would reset errorlevel to 0 before the end marker reads it.
		return fmt.Sprintf("echo __VPSM^_BEG_%s& %s & call set vpsm_rc=%%^errorlevel%%& call echo.& call echo __VPSM^_END_%s_%%^vpsm_rc%%__", nonce, cmd, nonce), nil
	}
	return "", badf("unknown shell %q", shell)
}
