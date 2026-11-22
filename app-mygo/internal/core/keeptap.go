package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

// The assistant's commands in a terminal kept in tmux (OpenKeptShell) are followed through the session: these read
// its pane and tap its output (sshx/keeptap.go). They are part of the terminal window, used by its executor.

// keptExec runs a tmux script for the kept session of server id and returns its output.
func (c *Core) keptExec(ctx context.Context, id, cmd string) (string, error) {
	t, err := c.Resolve(ctx, id)
	if err != nil {
		return "", err
	}
	res, err := c.Pool.Exec(ctx, t, cmd, nil, nil)
	if err != nil {
		return "", err
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("exit %d: %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	return string(res.Stdout), nil
}

// KeptDetached lists the tmux sessions the app left on server id that no terminal is attached to (a tab closed with
// 设置 › 网络 › 终端 › 关闭标签页仍保持 tmux 连接 on), the most recently used first; none on a server without tmux.
func (c *Core) KeptDetached(ctx context.Context, id string) ([]sshx.KeptSession, error) {
	if c.Family(id) == remote.Windows {
		return nil, nil
	}
	out, err := c.keptExec(ctx, id, sshx.KeepListCommand)
	if err != nil {
		return nil, err
	}
	return sshx.ParseDetachedKept(out), nil
}

// KeptState reads the pane of the kept session keep on server id (Tmux false: the server has no such session).
func (c *Core) KeptState(ctx context.Context, id, keep string) (sshx.KeepState, error) {
	cmd, err := sshx.KeepStateCommand(keep)
	if err != nil {
		return sshx.KeepState{}, err
	}
	out, err := c.keptExec(ctx, id, cmd)
	if err != nil {
		return sshx.KeepState{}, err
	}
	return sshx.ParseKeepState(out), nil
}

// KeptTap starts the tap tap on the pane of the kept session keep.
func (c *Core) KeptTap(ctx context.Context, id, keep, tap string) error {
	cmd, err := sshx.KeepTapCommand(keep, tap)
	if err != nil {
		return err
	}
	_, err = c.keptExec(ctx, id, cmd)
	return err
}

// KeptFollow gives feed the bytes of the tap from offset from on, until ctx ends or the tap is gone (nil).
func (c *Core) KeptFollow(ctx context.Context, id, keep, tap string, from int64, feed func([]byte)) error {
	cmd, err := sshx.KeepFollowCommand(keep, tap, from)
	if err != nil {
		return err
	}
	t, err := c.Resolve(ctx, id)
	if err != nil {
		return err
	}
	_, err = c.Pool.ExecIO(ctx, t, cmd, nil, feedWriter(feed))
	return err
}

// KeptUntap stops the tap and removes it.
func (c *Core) KeptUntap(ctx context.Context, id, keep, tap string) error {
	cmd, err := sshx.KeepUntapCommand(keep, tap)
	if err != nil {
		return err
	}
	_, err = c.keptExec(ctx, id, cmd)
	return err
}

type feedWriter func([]byte)

func (f feedWriter) Write(p []byte) (int, error) {
	f(append([]byte(nil), p...))
	return len(p), nil
}
