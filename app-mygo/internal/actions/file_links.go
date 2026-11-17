package actions

// Symbolic links on the server. A write (or a read) through a link lands on the link's target, so the risk of a path
// must not be judged on its text alone: /tmp/x -> /etc/sudoers.d, ~/notes -> ~/.ssh/authorized_keys. Every file action
// that names a path on a server resolves it first (transfer.ResolvePath), rates the literal path AND the real one and
// takes the higher risk, applies the never-fetch rules (CheckHardDeny) to both names, and shows the user where the data
// really goes. What was approved is checked again right before the transfer: a link that was changed in between stops
// the call. See spec/design/assistant-files.md, "符号链接与真实路径".

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// factResolve finds the real path on a server. Tests replace it.
var factResolve = func(ctx context.Context, rem transfer.Remote, p string, root bool) (transfer.Resolved, error) {
	return transfer.ResolvePath(ctx, rem, p, root)
}

// linkView is what resolving one path on one server found.
type linkView struct {
	Literal string
	Real    string // "" when the path was not resolved (an environment variable on Windows)
	Linked  bool   // the real path differs because of a link or junction
	Unknown bool   // resolving failed: treated as the highest risk
	Why     string // why it failed, for the user
}

// effective is the path the data will reach: the real one when known.
func (l linkView) effective() string {
	if l.Real != "" {
		return l.Real
	}
	return l.Literal
}

// risk rates the target: the higher of the literal and the real path; an unknown real path is High.
func (l linkView) risk(win, overwrite bool) risk.Level {
	if l.Unknown {
		return risk.High
	}
	return files.TargetRisk(l.Literal, l.Real, win, overwrite)
}

// shown is the path as an approval text shows it.
func (l linkView) shown() string {
	if l.Linked && l.Real != l.Literal {
		return fmt.Sprintf(i18n.Tr("%s（经符号链接，实际写入 %s）"), l.Literal, l.Real)
	}
	return l.Literal
}

// shownRead is shown for something that is read.
func (l linkView) shownRead() string {
	if l.Linked && l.Real != l.Literal {
		return fmt.Sprintf(i18n.Tr("%s（经符号链接，实际读取 %s）"), l.Literal, l.Real)
	}
	return l.Literal
}

// notes are the warnings of the approval card.
func (l linkView) notes(alias string, read bool) []string {
	switch {
	case l.Unknown:
		return []string{fmt.Sprintf(i18n.Tr("%s：无法确认 %s 是否经过符号链接（%s），按高风险处理"), alias, l.Literal, l.Why)}
	case l.Linked && l.Real != l.Literal && read:
		return []string{fmt.Sprintf(i18n.Tr("%s：%s 是符号链接，实际读取 %s"), alias, l.Literal, l.Real)}
	case l.Linked && l.Real != l.Literal:
		return []string{fmt.Sprintf(i18n.Tr("%s：%s 经符号链接，实际写入 %s"), alias, l.Literal, l.Real)}
	}
	return nil
}

// factLinkErr turns a resolver error into a call error. A loop is refused; "cannot tell" is returned as unknown (nil
// error) so the caller decides (writes go on at High risk, reads of content for a model stop).
func factLinkErr(alias, p string, err error) (unknown bool, why string, out error) {
	switch {
	case err == nil:
		return false, "", nil
	case errors.Is(err, transfer.ErrLinkLoop):
		return false, "", fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 经过循环的符号链接（链接指回自己，或超过 40 层），不能使用"), alias, p))
	case errors.Is(err, transfer.ErrResolve):
		w := strings.TrimPrefix(err.Error(), transfer.ErrResolve.Error())
		w = strings.TrimSpace(strings.TrimPrefix(w, ":"))
		if w == "" {
			w = i18n.Tr("服务器没有给出结果")
		}
		return true, oneLine(w, 120), nil
	}
	return true, oneLine(err.Error(), 120), nil
}

// envPath says whether a Windows path starts with an environment variable (it cannot be resolved here).
func envPath(p string) bool {
	return strings.HasPrefix(p, "%") || strings.HasPrefix(strings.ToLower(p), "$env:")
}

// factLink resolves one path on one server.
func factLink(ctx context.Context, e *Env, t opsTarget, p string, root bool) (linkView, error) {
	lv := linkView{Literal: p}
	win := t.Server.OSFamily == "windows"
	if win && envPath(p) {
		return lv, nil
	}
	rem, err := factRemote(ctx, e, t.ID)
	if err != nil {
		return lv, err
	}
	r, err := factResolve(ctx, rem, p, root)
	if err != nil {
		unknown, why, out := factLinkErr(t.Alias, p, err)
		if out != nil {
			return lv, out
		}
		lv.Unknown, lv.Why = unknown, why
		return lv, nil
	}
	lv.Real, lv.Linked = r.Path, r.Linked
	return lv, nil
}

// factLinks resolves the destination of every target, three servers at a time.
func factLinks(ctx context.Context, e *Env, targets []opsTarget, pathOf map[string]string, root bool) (map[string]linkView, error) {
	ids := make([]string, len(targets))
	byID := map[string]opsTarget{}
	for i, t := range targets {
		ids[i] = t.ID
		byID[t.ID] = t
	}
	out := transfer.Each(ctx, ids, 3, func(ctx context.Context, id string) (linkView, error) {
		return factLink(ctx, e, byID[id], pathOf[id], root)
	})
	m := map[string]linkView{}
	for i, o := range out {
		if o.Err != nil {
			return nil, fmt.Errorf("%s: %w", byID[ids[i]].Alias, o.Err)
		}
		m[ids[i]] = o.Value
	}
	return m, nil
}

// factRecheckLink runs right before a transfer: the path must still end where the user was told. It returns the path
// to give the transfer: the real one (what was approved, with no link left to follow) on POSIX and on Windows alike,
// the literal one only when the path could not be resolved. On Windows the literal path used to be passed on, and
// overwriting a file symbolic link then replaced the link itself instead of the file the approval named.
func factRecheckLink(ctx context.Context, e *Env, t opsTarget, approved linkView, root bool) (string, error) {
	now, err := factLink(ctx, e, t, approved.Literal, root)
	if err != nil {
		return "", err
	}
	if now.Unknown && !approved.Unknown {
		return "", fail("changed", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 现在无法确认是否经过符号链接，已停止"), t.Alias, approved.Literal))
	}
	if !approved.Unknown && now.effective() != approved.effective() {
		return "", &Error{Code: "changed", Err: fmt.Errorf("%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 批准后指向变了（原先 %s，现在 %s），已停止"), t.Alias, approved.Literal, approved.effective(), now.effective()))}
	}
	if !approved.Unknown && approved.Real != "" {
		return approved.Real, nil
	}
	return approved.Literal, nil
}

// factKeyListWrite says whether a write goes to an authorized_keys file by its literal or its real name.
func factKeyListWrite(lvs ...linkView) bool {
	for _, l := range lvs {
		if files.KeyListKind(l.Literal) == files.KeyListAuthorized || files.KeyListKind(l.Real) == files.KeyListAuthorized {
			return true
		}
	}
	return false
}

// factDiffer says whether the servers resolved the same path to different places.
func factDiffer(m map[string]linkView) bool {
	first, set := "", false
	for _, l := range m {
		if !set {
			first, set = l.shown(), true
		} else if l.shown() != first {
			return true
		}
	}
	return false
}
