package sshx

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var keepName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidKeepName reports whether name can be a kept session's name (letters, digits, - and _).
func ValidKeepName(name string) bool { return keepName.MatchString(name) }

// KeepOptions are the texts and choices of KeepCommand.
type KeepOptions struct {
	NoTmux  string       // printed when the server has no tmux, before the plain login shell
	Install *KeepInstall // when not nil: a server without tmux asks first, then installs it in the terminal
}

// KeepInstall is the confirmation a terminal shows before it installs tmux, and what it prints after the answer.
// Texts are printed as they are: no ' " ` $ \ or %, and no line breaks (those are dropped).
type KeepInstall struct {
	Ask        []string // what is about to happen and why, one printed line each
	Question   string   // asked on its own line, with [y/N] after it
	Installing string   // printed when the answer is yes
	Declined   string   // printed for any other answer (and Ctrl+C or an end of input), before the plain shell
}

// KeepCommand is the command a terminal runs instead of the login shell when its session should survive a dropped
// connection: it attaches to the tmux session name, creating it the first time, with tmux's status line hidden and
// the mouse wheel scrolling tmux's history (tmux draws on the alternate screen, so the terminal has none of its own).
// A server without tmux gets o.NoTmux printed and the login shell, as without the option; with o.Install it first
// shows what is about to happen and waits for the answer in the terminal: only y or yes installs tmux with the
// system's package manager, as root or through sudo (which may ask for its password there); any other answer, Ctrl+C
// and an end of input leave the plain shell. name must be ValidKeepName.
func KeepCommand(name string, o KeepOptions) (string, error) {
	if !ValidKeepName(name) {
		return "", fmt.Errorf("bad session name %q", name)
	}
	script := ""
	if in := o.Install; in != nil {
		script = "trap : INT; if ! command -v tmux >/dev/null 2>&1; then "
		for _, l := range in.Ask {
			script += printLine(l)
		}
		script += `printf "%s" "` + safeNotice(in.Question) + ` [y/N] "; ans=; read ans || printf "\r\n"; ` +
			`case "$ans" in y|Y|yes|YES|Yes) ` + printLine(in.Installing) + installTmux + `;; *) ` + printLine(in.Declined) + `;; esac; fi; `
	}
	script += "if command -v tmux >/dev/null 2>&1; then exec tmux new-session -A -s " + name +
		` \; set-option status off \; set-option mouse on; fi; printf "%s\r\n" "` + safeNotice(o.NoTmux) + `"; exec "${SHELL:-/bin/sh}" -l`
	return "exec sh -c '" + script + "'", nil
}

// printLine is the script's command that prints one line of text on the terminal.
func printLine(s string) string { return `printf "%s\r\n" "` + safeNotice(s) + `"; ` }

// installTmux installs tmux with the package manager the server has (sh, no single quotes). The trap of
// KeepCommand is a handler, not an ignore, so the shell or tmux exec'd after it gets Ctrl+C back.
const installTmux = `S=; [ "$(id -u)" = 0 ] || S=sudo; ` +
	`if command -v apt-get >/dev/null 2>&1; then $S env DEBIAN_FRONTEND=noninteractive apt-get install -y tmux || ` +
	`{ $S env DEBIAN_FRONTEND=noninteractive apt-get update && $S env DEBIAN_FRONTEND=noninteractive apt-get install -y tmux; }; ` +
	`elif command -v dnf >/dev/null 2>&1; then $S dnf install -y tmux; ` +
	`elif command -v yum >/dev/null 2>&1; then $S yum install -y tmux; ` +
	`elif command -v apk >/dev/null 2>&1; then $S apk add tmux; ` +
	`elif command -v pacman >/dev/null 2>&1; then $S pacman -S --noconfirm tmux; ` +
	`elif command -v zypper >/dev/null 2>&1; then $S zypper -n install tmux; fi`

// safeNotice drops the characters that would break out of the printf argument in KeepCommand's script.
func safeNotice(s string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("'\"`$\\%\r\n", r) {
			return -1
		}
		return r
	}, s)
}

// KeepPrefix starts the name of every session the app keeps (the rest is random), so a session left by a closed
// tab can be told from the user's own.
const KeepPrefix = "servermaster-"

// KeepListCommand lists the server's tmux sessions for ParseDetachedKept (nothing when there is no tmux). The path is
// last: it is the only field that may hold the separator.
const KeepListCommand = `tmux list-sessions -F "#{session_attached}|#{session_activity}|#{session_name}|#{pane_current_command}|#{pane_current_path}" 2>/dev/null; true`

// KeptSession is a session the app left on a server that no terminal is attached to.
type KeptSession struct {
	Name     string
	Activity time.Time // the last output or input
	Command  string    // what runs in front in it (bash, top, …)
	Path     string    // its working directory
}

// ParseDetachedKept returns the sessions of the app that no terminal is attached to, the most recently used first.
func ParseDetachedKept(out string) []KeptSession {
	var l []KeptSession
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(strings.TrimRight(line, "\r"), "|", 5)
		if len(f) != 5 || f[0] != "0" || !strings.HasPrefix(f[2], KeepPrefix) || !ValidKeepName(f[2]) {
			continue
		}
		at, _ := strconv.ParseInt(f[1], 10, 64)
		l = append(l, KeptSession{Name: f[2], Activity: time.Unix(at, 0), Command: f[3], Path: f[4]})
	}
	sort.SliceStable(l, func(i, j int) bool { return l[i].Activity.After(l[j].Activity) })
	return l
}

// KillKeepCommand ends the kept session name and removes its taps (nothing happens when it is gone already).
func KillKeepCommand(name string) (string, error) {
	if !ValidKeepName(name) {
		return "", fmt.Errorf("bad session name %q", name)
	}
	return "tmux kill-session -t " + name + " 2>/dev/null; rm -f " + tapGlob(name) + "*; true", nil
}
