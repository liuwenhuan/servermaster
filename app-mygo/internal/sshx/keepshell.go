package sshx

import (
	"fmt"
	"regexp"
	"strings"
)

var keepName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidKeepName reports whether name can be a kept session's name (letters, digits, - and _).
func ValidKeepName(name string) bool { return keepName.MatchString(name) }

// KeepCommand is the command a terminal runs instead of the login shell when its session should survive a dropped
// connection: it attaches to the tmux session name, creating it the first time, with tmux's status line hidden and
// the mouse wheel scrolling tmux's history (tmux draws on the alternate screen, so the terminal has none of its own).
// A server without tmux gets notice printed and the login shell, as without the option. name must be ValidKeepName.
func KeepCommand(name, notice string) (string, error) {
	if !ValidKeepName(name) {
		return "", fmt.Errorf("bad session name %q", name)
	}
	notice = strings.Map(func(r rune) rune {
		if strings.ContainsRune("'\"`$\\%\r\n", r) {
			return -1
		}
		return r
	}, notice)
	script := "if command -v tmux >/dev/null 2>&1; then exec tmux new-session -A -s " + name +
		` \; set-option status off \; set-option mouse on; fi; printf "%s\r\n" "` + notice + `"; exec "${SHELL:-/bin/sh}" -l`
	return "exec sh -c '" + script + "'", nil
}

// KillKeepCommand ends the kept session name (nothing happens when it is gone already).
func KillKeepCommand(name string) (string, error) {
	if !ValidKeepName(name) {
		return "", fmt.Errorf("bad session name %q", name)
	}
	return "tmux kill-session -t " + name + " 2>/dev/null; true", nil
}
