//go:build windows

package transfer

import "os/exec"

// killGroup: Windows has no process groups to signal; the default cancel (kill the process) is enough for the helper.
func killGroup(cmd *exec.Cmd) {}
