package sshx

import (
	"fmt"
	"strconv"
	"strings"
)

// A terminal kept in a tmux session (KeepCommand) shows tmux's drawing of the pane, not what the programs in it
// print, so the assistant's commands in it are followed through a tap: tmux's pipe-pane copies the pane's raw output
// to a private file on the server (KeepTapCommand), another channel reads it from any offset (KeepFollowCommand,
// again after a dropped connection), and KeepUntapCommand stops it. The scripts run under sh whatever the login
// shell is.

// tapLimit is the most a tap writes (a command that floods the terminal must not fill the server's disk). dd copies
// what it reads at once (head would hold it back until its count is full); a short read counts as a block, so the
// limit is an upper bound.
const tapLimit = 64 << 20

// tapGlob is the start of every tap file of the session name.
func tapGlob(name string) string { return "/tmp/sm-tap-" + name + "-" }

func tapFile(name, tap string) string { return tapGlob(name) + tap }

// pane is the tmux target of the session name's current pane (exact name, not a prefix of another session's).
func pane(name string) string { return `"=` + name + `:"` }

func checkTap(name, tap string) error {
	if !ValidKeepName(name) {
		return fmt.Errorf("bad session name %q", name)
	}
	if !ValidKeepName(tap) {
		return fmt.Errorf("bad tap name %q", tap)
	}
	return nil
}

func underSh(script string) string { return "exec sh -c '" + script + "'" }

// KeepState is what the pane of a kept session shows (ParseKeepState).
type KeepState struct {
	Tmux bool // the session exists: false when the server has no tmux and the terminal runs a plain shell
	// Starting: the server has tmux but not the session (yet): the terminal has just been opened (or the session
	// ended). It is neither a tmux pane nor a plain shell to type into.
	Starting bool
	Alt      bool   // a full-screen program (editor, pager, top) is on in the pane
	InMode   bool   // the pane is in a tmux mode (copy mode: the user scrolled back)
	Screen   string // the visible lines of the pane
}

// KeepStateCommand prints the state of the kept session name for ParseKeepState.
func KeepStateCommand(name string) (string, error) {
	if !ValidKeepName(name) {
		return "", fmt.Errorf("bad session name %q", name)
	}
	p := pane(name)
	return underSh(`command -v tmux >/dev/null 2>&1 || { echo none; exit 0; }; ` +
		`s=$(tmux display-message -p -t ` + p + ` "#{alternate_on} #{pane_in_mode}" 2>/dev/null) || { echo starting; exit 0; }; ` +
		`echo "$s"; tmux capture-pane -p -t ` + p), nil
}

// ParseKeepState reads what KeepStateCommand printed. Only "none" means a plain shell: anything else it cannot read
// (an empty answer from a session that is being created) counts as starting, so nothing is typed into a terminal
// whose kind is not known.
func ParseKeepState(out string) KeepState {
	first, rest, _ := strings.Cut(out, "\n")
	f := strings.Fields(first)
	switch {
	case len(f) == 1 && f[0] == "none":
		return KeepState{}
	case len(f) == 2 && isBit(f[0]) && isBit(f[1]):
		return KeepState{Tmux: true, Alt: f[0] == "1", InMode: f[1] == "1", Screen: rest}
	}
	return KeepState{Starting: true}
}

func isBit(s string) bool { return s == "0" || s == "1" }

// KeepTapCommand starts the tap tap on the pane of the kept session name: a new private file that receives
// everything the pane outputs from now on. A pane in copy mode leaves it first, so what is typed reaches the shell.
// It fails when the file exists already.
func KeepTapCommand(name, tap string) (string, error) {
	if err := checkTap(name, tap); err != nil {
		return "", err
	}
	p := pane(name)
	return underSh(`f=` + tapFile(name, tap) + `; umask 077; set -C; : > "$f" || exit 1; ` +
		`if [ "$(tmux display-message -p -t ` + p + ` "#{pane_in_mode}")" = 1 ]; then tmux send-keys -X -t ` + p + ` cancel; fi; ` +
		`tmux set-option -q -t "=` + name + `:" ` + tapOption + ` ` + tap + `; ` +
		`exec tmux pipe-pane -t ` + p + ` "exec dd bs=4096 count=` + strconv.Itoa(tapLimit/4096) + ` 2>/dev/null >> $f"`), nil
}

// KeepFollowCommand writes the tap's bytes from offset from (0 is the first) and what comes after, until the tap
// is removed or the session ends. It exits at once when the tap is gone. A watcher in the background ends it, so a
// reader whose connection dropped does not stay behind on the server.
func KeepFollowCommand(name, tap string, from int64) (string, error) {
	if err := checkTap(name, tap); err != nil {
		return "", err
	}
	if from < 0 {
		return "", fmt.Errorf("bad offset %d", from)
	}
	return underSh(`f=` + tapFile(name, tap) + `; [ -e "$f" ] || exit 3; ` +
		`( while [ -e "$f" ] && tmux has-session -t "=` + name + `" 2>/dev/null; do sleep 1; done; kill $$ ) </dev/null >/dev/null 2>&1 & ` +
		`exec tail -c +` + strconv.FormatInt(from+1, 10) + ` -f "$f"`), nil
}

// tapOption is the session's user option naming its current tap: a late untap of an older tap (a closed tab's, while
// a new tab of the same session already taps it) must not stop the newer one.
const tapOption = "@sm_tap"

// KeepUntapCommand stops the pane's tap, if it is still this one, and removes the file (nothing happens when it is
// gone already).
func KeepUntapCommand(name, tap string) (string, error) {
	if err := checkTap(name, tap); err != nil {
		return "", err
	}
	return underSh(`if [ "$(tmux show-options -qv -t "=` + name + `:" ` + tapOption + ` 2>/dev/null)" = ` + tap + ` ]; then ` +
		`tmux pipe-pane -t ` + pane(name) + ` 2>/dev/null; tmux set-option -qu -t "=` + name + `:" ` + tapOption + `; fi; ` +
		`rm -f ` + tapFile(name, tap) + `; true`), nil
}
