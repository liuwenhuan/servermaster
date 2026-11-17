package actions

// The direct copy between two servers (fs.copy mode "direct", spec/design/file-manager.md「服务器直连」): the source
// server runs rsync or scp to the destination itself, authenticating with the destination's key through an SSH agent
// this app forwards for that one transfer. Possible only when:
//   - both servers are POSIX and log in with a private key of this app (keychain or a file), not a password or the
//     system's agent;
//   - the destination is reached directly (no jump host, no proxy);
//   - the app already trusts the destination's host key, and the source reaches the destination within 5 seconds and
//     sees that very key (ssh-keyscan on the source);
//   - the source's sshd forwards agents, and it has rsync (with rsync on the destination too) or scp.
//
// What is forwarded is not the user's agent: an in-process agent that holds the destination's key only, refuses any
// change, signs at most fsDirectSigns times, lives on a connection of its own to the source and is closed with it when
// the copy ends. The user agrees to it for each copy (allow_agent_forward), the call is High risk and always asked.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// fsDirectSigns is how many signatures the forwarded agent makes at most (one login, one retry).
const fsDirectSigns = 2

// Test hooks: the tool to use instead of the one the check found, and the agent of each direct copy.
var (
	fsDirectTool  = ""
	fsDirectAgent func(*sshx.LimitedAgent)
)

// fsDirect is what the check of a direct copy found.
type fsDirect struct {
	ok     bool
	code   string // why not (a transfer.Direct* code, or "windows", "same", "auth", "route", "connect")
	why    string // the reason in the interface language
	probe  transfer.DirectProbe
	target transfer.DirectTarget
}

// fsFwd is the forwarding connection as the transfer package wants it.
type fsFwd struct{ c *sshx.ForwardConn }

func (f fsFwd) ExecIO(ctx context.Context, cmd string, in io.Reader, out io.Writer) (transfer.ExecResult, error) {
	r, err := f.c.ExecIO(ctx, cmd, in, out)
	return transfer.ExecResult{Stderr: r.Stderr, ExitCode: r.ExitCode}, err
}

func fsAuthWhy(t opsTarget) (string, bool) {
	switch t.Server.AuthType {
	case string(sshx.AuthKey):
		return "", true
	case string(sshx.AuthAgent):
		return fmt.Sprintf(i18n.Tr("%s 用系统 SSH agent 里的密钥登录，无法单独转发，不能直连"), t.Alias), false
	}
	return fmt.Sprintf(i18n.Tr("%s 用密码登录，无法直连"), t.Alias), false
}

// fsDirectCheck says whether t can copy to `to` directly and why not. Nothing is sent to `to` but a TCP connection
// and the SSH greeting from t (ssh-keyscan), and a "command -v rsync" from this app.
func fsDirectCheck(ctx context.Context, e *Env, t, to opsTarget) fsDirect {
	no := func(code, why string) fsDirect { return fsDirect{code: code, why: why} }
	switch {
	case fsWin(t):
		return no("windows", fmt.Sprintf(i18n.Tr("%s 是 Windows 主机，不支持服务器直连"), t.Alias))
	case fsWin(to):
		return no("windows", fmt.Sprintf(i18n.Tr("%s 是 Windows 主机，不支持服务器直连"), to.Alias))
	case t.ID == to.ID:
		return no("same", i18n.Tr("源和目标是同一台主机，不需要直连"))
	}
	if why, ok := fsAuthWhy(t); !ok {
		return no("auth", why)
	}
	if why, ok := fsAuthWhy(to); !ok {
		return no("auth", why)
	}
	switch {
	case to.Server.JumpID != "":
		return no("route", fmt.Sprintf(i18n.Tr("%s 经跳板连接，%s 无法直接连到它"), to.Alias, t.Alias))
	case to.Server.ProxyID != "":
		return no("route", fmt.Sprintf(i18n.Tr("%s 经代理连接，%s 无法直接连到它"), to.Alias, t.Alias))
	}
	srcT, err := e.Core.Resolve(ctx, t.ID)
	if err != nil {
		return no("auth", fmt.Sprintf(i18n.Tr("%s 缺少登录凭据：%v"), t.Alias, err))
	}
	toT, err := e.Core.Resolve(ctx, to.ID)
	if err != nil {
		return no("auth", fmt.Sprintf(i18n.Tr("%s 缺少登录凭据：%v"), to.Alias, err))
	}
	_, pub, err := sshx.RawKey(toT)
	if err != nil {
		return no("auth", fmt.Sprintf(i18n.Tr("%s 的私钥不能用于直连：%v"), to.Alias, err))
	}
	dt := transfer.DirectTarget{Host: toT.Host, Port: toT.Port, User: toT.User, Fingerprint: e.Core.Pool.HostKeys.Known(to.ID),
		PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))}
	if dt.Port == 0 {
		dt.Port = 22
	}
	if dt.Fingerprint == "" {
		return no(transfer.DirectNoTrust, fmt.Sprintf(i18n.Tr("还没有信任 %s 的主机密钥，先连接它一次"), to.Alias))
	}
	empty, _ := sshx.NewLimitedAgent(0) // the check only needs to see that forwarding works: an agent with no key
	defer empty.Close()
	fc, err := sshx.DialForward(ctx, srcT, e.Core.Pool.HostKeys, empty)
	if err != nil {
		return no("connect", fmt.Sprintf(i18n.Tr("连不上 %s：%v"), t.Alias, err))
	}
	defer fc.Close()
	into, err := factRemote(ctx, e, to.ID)
	if err != nil {
		return no("connect", fmt.Sprintf(i18n.Tr("连不上 %s：%v"), to.Alias, err))
	}
	p := transfer.ProbeDirect(ctx, fsFwd{fc}, into, dt)
	if !p.OK && p.Reason == transfer.DirectProbeFailed && strings.Contains(p.Detail, sshx.ErrNoAgentForwarding.Error()) {
		p.Reason = transfer.DirectNoAgent
	}
	d := fsDirect{ok: p.OK, code: p.Reason, probe: p, target: dt}
	switch p.Reason {
	case transfer.DirectNoSSH:
		d.why = fmt.Sprintf(i18n.Tr("%s 上没有 ssh 客户端"), t.Alias)
	case transfer.DirectNoKeyscan:
		d.why = fmt.Sprintf(i18n.Tr("%s 上没有 ssh-keyscan，无法确认它能连到 %s"), t.Alias, to.Alias)
	case transfer.DirectNoTool:
		d.why = fmt.Sprintf(i18n.Tr("%s 上没有 rsync 或 scp"), t.Alias)
	case transfer.DirectNoAgent:
		d.why = fmt.Sprintf(i18n.Tr("%s 的 sshd 不允许转发 SSH agent（AllowAgentForwarding no）"), t.Alias)
	case transfer.DirectUnreachable:
		d.why = fmt.Sprintf(i18n.Tr("%s 连不到 %s（%s，5 秒内没有连上）"), t.Alias, to.Alias, transfer.DirectHostPort(dt))
	case transfer.DirectHostKey:
		d.why = fmt.Sprintf(i18n.Tr("从 %s 看到的 %s 主机密钥与应用里信任的不一致，不直连"), t.Alias, to.Alias)
	case transfer.DirectNoTrust:
		d.why = fmt.Sprintf(i18n.Tr("还没有信任 %s 的主机密钥，先连接它一次"), to.Alias)
	case transfer.DirectProbeFailed:
		d.why = fmt.Sprintf(i18n.Tr("检查 %s 能否直连 %s 时出错：%s"), t.Alias, to.Alias, p.Detail)
	}
	if d.ok && fsDirectTool != "" {
		d.probe.Tool = fsDirectTool
	}
	return d
}

// fsDirectRun does a checked direct copy: a connection of its own to the source with an agent that holds only the
// destination's key, closed (connection, then agent) as soon as the copy ends.
func fsDirectRun(ctx context.Context, e *Env, st *fsState, from, into transfer.Remote, sp, dst string, isDir bool, prog func(transfer.Progress), backup bool) (transfer.RelayResult, error) {
	srcT, err := e.Core.Resolve(ctx, st.t.ID)
	if err != nil {
		return transfer.RelayResult{}, err
	}
	toT, err := e.Core.Resolve(ctx, st.to.ID)
	if err != nil {
		return transfer.RelayResult{}, err
	}
	raw, pub, err := sshx.RawKey(toT)
	if err != nil {
		return transfer.RelayResult{}, err
	}
	dt := st.direct.target
	if got := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))); got != dt.PublicKey {
		return transfer.RelayResult{}, &Error{Code: "changed", Err: fmt.Errorf("%s", fmt.Sprintf(i18n.Tr("%s 的私钥在批准后变了，已停止"), st.to.Alias))}
	}
	ag, err := sshx.NewLimitedAgent(fsDirectSigns, raw)
	if err != nil {
		return transfer.RelayResult{}, err
	}
	defer ag.Close()
	if fsDirectAgent != nil {
		fsDirectAgent(ag)
	}
	fc, err := sshx.DialForward(ctx, srcT, e.Core.Pool.HostKeys, ag)
	if err != nil {
		return transfer.RelayResult{}, err
	}
	defer fc.Close()
	return transfer.DirectCopy(ctx, fsFwd{fc}, from, sp, isDir, into, dst, dt, st.direct.probe,
		transfer.DirectOptions{Overwrite: st.overwrite, NoBackup: !backup, Progress: prog})
}

// fsDirectCheckAction is fs.direct_check: whether a direct copy between two servers is possible, and why not.
func fsDirectCheckAction(ctx context.Context, e *Env, a Args) (Result, error) {
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return Result{}, err
	}
	to, err := fsServer(ctx, e, a.Str("to_server"))
	if err != nil {
		return Result{}, err
	}
	d := fsDirectCheck(ctx, e, t, to)
	data := map[string]any{"server": t.Alias, "to_server": to.Alias, "available": d.ok}
	if d.ok {
		data["tool"] = d.probe.Tool
		return Result{Summary: fmt.Sprintf(i18n.Tr("%s 可以直接把文件发给 %s（%s）"), t.Alias, to.Alias, d.probe.Tool), Data: data}, nil
	}
	data["reason"], data["code"] = d.why, d.code
	return Result{Summary: d.why, Data: data}, nil
}

var errDirectConsent = errors.New("mode direct forwards an SSH agent to the source server for the copy: allow_agent_forward must be true, and only after the user agreed to it for this copy")
