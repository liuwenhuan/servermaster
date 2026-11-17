package actions

// The fs domain: managing the files of a server, as the two-pane file window does (spec/design/file-manager.md):
// list a folder, make one, rename, delete, upload from this machine, download to it, and copy between two servers.
//
// Rules shared with the attachment actions (file_xfer.go, file_links.go):
//   - every path that is written, renamed or deleted is resolved on the server first; the risk is the higher of the
//     literal and the real path, and the real path is checked again right before the change (a link changed in
//     between stops the call);
//   - key and credential files (files.CheckHardDeny) never travel through a call of the assistant or of an external
//     program; the user's own clicks in the window (caller source "gui") may move them, at High risk with the reason
//     in the confirmation;
//   - a root, a drive, a top-level system folder or the home folder itself is never deleted or renamed
//     (transfer.NeverChange), whoever asks.

import (
	"context"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

func init() {
	register(fsActions)
	RegisterNotOpen("fm.recent", "the folders the user uploaded files to from a host's card (file window memory, offered again in the drop dialog); no effect on what the app does")
	RegisterNotOpen("fm.lastdir", "the folder each host's file window pane showed last, opened again with the window (file window memory); no effect on what the app does")
	RegisterNotOpen("fm.hidden", "whether the file window shows hidden files (a view preference of the window)")
}

// fsDeleteMax is the most paths one fs.delete takes.
const fsDeleteMax = 200

// fsHomes remembers the home folder of each server (server id -> path), for the never-delete rule.
var fsHomes sync.Map

func fsGUI(ctx context.Context) bool { return callFrom(ctx).caller.Source == "gui" }

func fsWin(t opsTarget) bool { return t.Server.OSFamily == "windows" }

func fsServer(ctx context.Context, e *Env, alias string) (opsTarget, error) {
	ts, err := opsServers(ctx, e, []string{alias}, false)
	if err != nil {
		return opsTarget{}, err
	}
	return ts[0], nil
}

// fsAbs checks that p is an absolute path of the server's kind and names something (not a root).
func fsAbs(p string, win bool, what string) error {
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return fail("bad_args", ErrBadArgs, "%s must be an absolute path", what)
	}
	if win {
		if !factWinAbs(p) {
			return fail("bad_args", ErrBadArgs, "%s must be an absolute Windows path like C:\\dir\\name", what)
		}
		return nil
	}
	if !strings.HasPrefix(p, "/") {
		return fail("bad_args", ErrBadArgs, "%s must be an absolute path", what)
	}
	return nil
}

// fsClean drops a trailing separator ("/srv/www/" is "/srv/www"), keeping roots.
func fsClean(p string, win bool) string {
	if win {
		q := strings.TrimRight(p, `\/`)
		if len(q) == 2 && q[1] == ':' {
			return q + `\`
		}
		return q
	}
	if p == "/" {
		return p
	}
	return pathpkg.Clean(p)
}

// fsName checks a file name given on its own (new_name, name).
func fsName(n string) error {
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\\\x00\r\n") {
		return fail("bad_args", ErrBadArgs, "%q is not a valid file name", n)
	}
	return nil
}

// fsItem is where an operation on the item p itself (rename, delete, mkdir) lands: its folder is resolved on the
// server, the last part is taken as it is (renaming or deleting a link changes the link, not what it points to).
func fsItem(ctx context.Context, e *Env, t opsTarget, p string, root bool) (linkView, error) {
	win := fsWin(t)
	parent := transfer.ParentPath(p, win)
	if parent == "" {
		return linkView{Literal: p, Real: p}, nil
	}
	pv, err := factLink(ctx, e, t, parent, root)
	if err != nil {
		return linkView{}, err
	}
	lv := linkView{Literal: p, Unknown: pv.Unknown, Why: pv.Why}
	if pv.Real != "" {
		lv.Real = transfer.JoinPath(pv.Real, transfer.BaseName(p, win), win)
		lv.Linked = pv.Linked && lv.Real != p
	}
	return lv, nil
}

// fsRecheckItem is factRecheckLink for fsItem.
func fsRecheckItem(ctx context.Context, e *Env, t opsTarget, approved linkView, root bool) (string, error) {
	now, err := fsItem(ctx, e, t, approved.Literal, root)
	if err != nil {
		return "", err
	}
	if !approved.Unknown && (now.Unknown || now.effective() != approved.effective()) {
		return "", &Error{Code: "changed", Err: fmt.Errorf("%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 批准后指向变了（原先 %s，现在 %s），已停止"), t.Alias, approved.Literal, approved.effective(), now.effective()))}
	}
	return approved.effective(), nil
}

// fsSensitive is why a path names a key or credential file ("" when it does not), by its literal or its real name.
func fsSensitive(names ...string) string {
	for _, n := range names {
		if n == "" {
			continue
		}
		if why, bad := files.CheckHardDeny(n, nil); bad {
			return why
		}
	}
	return ""
}

// fsHome is the login user's home folder on the server (remembered).
func fsHome(ctx context.Context, e *Env, t opsTarget, rem transfer.Remote) string {
	if h, ok := fsHomes.Load(t.ID); ok {
		return h.(string)
	}
	l, err := transfer.List(ctx, rem, "", transfer.ListOptions{Max: 1})
	if err != nil || l.Home == "" {
		return ""
	}
	fsHomes.Store(t.ID, l.Home)
	return l.Home
}

// fsNever refuses a delete or rename of a path that is never changed.
func fsNever(ctx context.Context, e *Env, t opsTarget, rem transfer.Remote, lv linkView) error {
	win := fsWin(t)
	home := fsHome(ctx, e, t, rem)
	for _, p := range []string{lv.Literal, lv.Real} {
		if p != "" && transfer.NeverChange(p, home, win) {
			return factDenied("%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 是根目录、系统目录或家目录本身，不能删除或改名"), t.Alias, p))
		}
	}
	return nil
}

// fsTrack reports a transfer to Caller.Progress (when the caller listens) and lets it be cancelled on its own.
func fsTrack(ctx context.Context, op, name, target string, fn func(ctx context.Context, prog func(transfer.Progress)) error) error {
	report := callFrom(ctx).caller.Progress
	if report == nil {
		return fn(ctx, nil)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ev := Progress{ID: fmt.Sprintf("t%d", progressSeq.Add(1)), Op: op, Name: name, Target: target, State: "running", Cancel: cancel}
	report(ev)
	err := fn(ctx, func(p transfer.Progress) {
		ev.Done, ev.Total, ev.Speed = p.Sent, p.Total, p.BytesPerSec
		report(ev)
	})
	switch {
	case err == nil:
		ev.State = "done"
		if ev.Total > 0 {
			ev.Done = ev.Total
		}
	case errors.Is(err, context.Canceled):
		ev.State = "cancelled"
	default:
		ev.State, ev.Err = "failed", err.Error()
	}
	report(ev)
	return err
}

// fsErr turns a transfer error into a call error with a code the window can act on.
func fsErr(err error) error {
	var ce *Error
	switch {
	case err == nil:
		return nil
	case errors.As(err, &ce):
		return err
	case errors.Is(err, transfer.ErrExists):
		return &Error{Code: "exists", Err: err}
	case errors.Is(err, transfer.ErrNotFound), errors.Is(err, transfer.ErrNotDir), errors.Is(err, transfer.ErrNoDir):
		return &Error{Code: "not_found", Err: err}
	case errors.Is(err, transfer.ErrPermission):
		return &Error{Code: "permission", Err: err}
	case errors.Is(err, transfer.ErrRefused):
		return &Error{Code: "not_permitted", Err: err}
	case errors.Is(err, context.Canceled):
		return &Error{Code: "cancelled", Err: err}
	}
	return err
}

func fsEntryData(en transfer.Entry) map[string]any {
	m := map[string]any{"name": en.Name, "kind": en.Kind}
	if en.Kind != "dir" {
		m["size"] = en.Size
	}
	if !en.MTime.IsZero() {
		m["mtime"] = en.MTime.UTC().Format(time.RFC3339)
	}
	if s := en.ModeString(); s != "" {
		m["mode"] = s
	}
	if en.Owner != "" {
		m["owner"] = en.Owner + ":" + en.Group
	}
	if en.Kind == "link" {
		m["target"] = en.Target
		if en.LinkDir {
			m["link_dir"] = true
		}
		if en.Broken {
			m["broken"] = true
		}
	}
	if en.Hidden {
		m["hidden"] = true
	}
	return m
}

// ---- state handed from Prepare to Run

type fsState struct {
	t, to     opsTarget
	src, dst  linkView // src: the item read, renamed or deleted; dst: where something is written
	items     []linkView
	local     string // fs.upload, fs.download: the path on this machine
	localDir  bool
	att       *factState // fs.upload from an attachment
	name      string
	root      bool
	overwrite bool
	mode      string   // fs.copy: "stream" or "direct"
	direct    fsDirect // fs.copy direct: what the check found
}

func fsStateOf(prep func(context.Context, *Env, Args) (*Prepared, error)) func(context.Context, *Env, Args) (*fsState, error) {
	return func(ctx context.Context, e *Env, a Args) (*fsState, error) {
		if st, ok := preparedState(ctx).(*fsState); ok {
			return st, nil
		}
		p, err := prep(ctx, e, a)
		if err != nil {
			return nil, err
		}
		return p.State.(*fsState), nil
	}
}

// fsRate rates a written target and fills the preview: system folders, authorized_keys, key files, links.
func fsRate(ctx context.Context, p *Preview, t opsTarget, lv linkView, overwrite, root bool, sensitive string) (risk.Level, error) {
	lvl := max(risk.Medium, lv.risk(fsWin(t), overwrite))
	if lvl == risk.High && !overwrite || lv.Unknown {
		p.PathRisk = "high"
		p.Notes = append(p.Notes, i18n.Tr("目标在系统目录"))
	}
	if factKeyListWrite(lv) {
		lvl, p.PathRisk, p.AlwaysAsk = risk.High, "high", true
		p.Notes = append(p.Notes, i18n.Tr("目标是 authorized_keys（谁能登录这台服务器）：始终高风险，必须逐次确认"))
	}
	if sensitive != "" {
		if !fsGUI(ctx) {
			return 0, factDenied("%s", fmt.Sprintf(i18n.Tr("%s 是密钥或凭据类文件（%s）：助手和外部程序不能搬运它，请在文件窗口里自己操作"), lv.Literal, sensitive))
		}
		lvl, p.PathRisk = risk.High, "high"
		p.Notes = append(p.Notes, fmt.Sprintf(i18n.Tr("这是密钥或凭据类文件：%s"), sensitive))
	}
	if root {
		lvl = risk.High
		p.PathRisk = "high"
		p.Notes = append(p.Notes, i18n.Tr("以 root 身份执行"))
	}
	if overwrite {
		p.Notes = append(p.Notes, i18n.Tr("会覆盖已有的同名项"))
	}
	p.Notes = append(p.Notes, lv.notes(t.Alias, false)...)
	return lvl, nil
}

// ---- list

func fsList(ctx context.Context, e *Env, a Args) (Result, error) {
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return Result{}, err
	}
	win := fsWin(t)
	p := strings.TrimSpace(a.Str("path"))
	if p != "" && p != "~" && !(win && (p == "/" || p == `\`)) {
		if err := fsAbs(p, win, "path"); err != nil {
			return Result{}, err
		}
	}
	rem, err := factRemote(ctx, e, t.ID)
	if err != nil {
		return Result{}, err
	}
	max := a.Int("limit")
	if max <= 0 {
		max = 500
		if fsGUI(ctx) {
			max = 20000
		}
	}
	l, err := transfer.List(ctx, rem, p, transfer.ListOptions{Root: a.Bool("root"), Max: max})
	if err != nil {
		return Result{}, fsErr(err)
	}
	if l.Home != "" {
		fsHomes.Store(t.ID, l.Home)
	}
	var out []map[string]any
	hidden := 0
	for _, en := range l.Entries {
		if en.Hidden && !a.Bool("hidden") {
			hidden++
			continue
		}
		out = append(out, fsEntryData(en))
	}
	if out == nil {
		out = []map[string]any{}
	}
	data := map[string]any{"server": t.Alias, "path": l.Path, "home": l.Home, "windows": l.Windows, "entries": out}
	if l.Truncated {
		data["truncated"] = true
	}
	if hidden > 0 {
		data["hidden_not_shown"] = hidden
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("%s 上的 %s：%d 项"), t.Alias, l.Path, len(out)), Data: data}, nil
}

// ---- mkdir

func fsPrepareMkdir(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	p := fsClean(strings.TrimSpace(a.Str("path")), fsWin(t))
	if err := fsAbs(p, fsWin(t), "path"); err != nil {
		return nil, err
	}
	st := &fsState{t: t, root: a.Bool("root")}
	if st.dst, err = fsItem(ctx, e, t, p, st.root); err != nil {
		return nil, err
	}
	pv := &Preview{Kind: "fs_mkdir", Targets: []string{t.Alias}, RemotePath: st.dst.shown(), Root: st.root}
	lvl, err := fsRate(ctx, pv, t, st.dst, false, st.root, "")
	if err != nil {
		return nil, err
	}
	pv.Describe = fmt.Sprintf(i18n.Tr("在 %s 上新建文件夹 %s"), t.Alias, st.dst.shown())
	return &Prepared{Level: lvl, Preview: pv, State: st}, nil
}

func fsMkdir(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareMkdir)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	rem, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	p, err := fsRecheckItem(ctx, e, st.t, st.dst, st.root)
	if err != nil {
		return Result{}, err
	}
	if err := transfer.Mkdir(ctx, rem, p, st.root); err != nil {
		return Result{}, fsErr(err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("已在 %s 上新建 %s"), st.t.Alias, p), Data: map[string]any{"server": st.t.Alias, "path": p}}, nil
}

// ---- rename

func fsPrepareRename(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	win := fsWin(t)
	p := fsClean(strings.TrimSpace(a.Str("path")), win)
	if err := fsAbs(p, win, "path"); err != nil {
		return nil, err
	}
	nn := strings.TrimSpace(a.Str("new_name"))
	if err := fsName(nn); err != nil {
		return nil, err
	}
	parent := transfer.ParentPath(p, win)
	if parent == "" {
		return nil, factDenied("the root cannot be renamed")
	}
	st := &fsState{t: t, root: a.Bool("root"), name: nn}
	if st.src, err = fsItem(ctx, e, t, p, st.root); err != nil {
		return nil, err
	}
	if st.dst, err = fsItem(ctx, e, t, transfer.JoinPath(parent, nn, win), st.root); err != nil {
		return nil, err
	}
	rem, err := factRemote(ctx, e, t.ID)
	if err != nil {
		return nil, err
	}
	if err := fsNever(ctx, e, t, rem, st.src); err != nil {
		return nil, err
	}
	pv := &Preview{Kind: "fs_rename", Targets: []string{t.Alias}, RemotePath: st.src.shown(), Root: st.root}
	lvl := max(risk.Medium, st.src.risk(win, false), st.dst.risk(win, false))
	if lvl == risk.High || st.src.Unknown || st.dst.Unknown {
		pv.PathRisk = "high"
		pv.Notes = append(pv.Notes, i18n.Tr("目标在系统目录"))
	}
	if factKeyListWrite(st.src, st.dst) {
		lvl, pv.PathRisk, pv.AlwaysAsk = risk.High, "high", true
		pv.Notes = append(pv.Notes, i18n.Tr("涉及 authorized_keys（谁能登录这台服务器）：始终高风险，必须逐次确认"))
	}
	if why := fsSensitive(st.src.Literal, st.src.Real); why != "" {
		lvl, pv.PathRisk = risk.High, "high"
		pv.Notes = append(pv.Notes, fmt.Sprintf(i18n.Tr("这是密钥或凭据类文件：%s"), why))
	}
	if st.root {
		lvl, pv.PathRisk = risk.High, "high"
		pv.Notes = append(pv.Notes, i18n.Tr("以 root 身份执行"))
	}
	pv.Notes = append(pv.Notes, st.src.notes(t.Alias, false)...)
	pv.Describe = fmt.Sprintf(i18n.Tr("把 %s 上的 %s 改名为 %s"), t.Alias, st.src.shown(), nn)
	return &Prepared{Level: lvl, Preview: pv, State: st}, nil
}

func fsRename(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareRename)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	rem, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	from, err := fsRecheckItem(ctx, e, st.t, st.src, st.root)
	if err != nil {
		return Result{}, err
	}
	to, err := fsRecheckItem(ctx, e, st.t, st.dst, st.root)
	if err != nil {
		return Result{}, err
	}
	if err := transfer.Rename(ctx, rem, from, to, st.root); err != nil {
		return Result{}, fsErr(err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("已把 %s 改名为 %s"), from, st.name), Data: map[string]any{"server": st.t.Alias, "from": from, "path": to}}, nil
}

// ---- delete

func fsPrepareDelete(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	win := fsWin(t)
	paths := a.Strings("paths")
	if len(paths) == 0 || len(paths) > fsDeleteMax {
		return nil, fail("bad_args", ErrBadArgs, "paths: give 1 to %d paths", fsDeleteMax)
	}
	rem, err := factRemote(ctx, e, t.ID)
	if err != nil {
		return nil, err
	}
	st := &fsState{t: t, root: a.Bool("root")}
	pv := &Preview{Kind: "fs_delete", Targets: []string{t.Alias}, Root: st.root}
	var shown []string
	seen := map[string]bool{}
	for _, raw := range paths {
		p := fsClean(strings.TrimSpace(raw), win)
		if err := fsAbs(p, win, "paths"); err != nil {
			return nil, err
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		lv, err := fsItem(ctx, e, t, p, st.root)
		if err != nil {
			return nil, err
		}
		if err := fsNever(ctx, e, t, rem, lv); err != nil {
			return nil, err
		}
		st.items = append(st.items, lv)
		if lv.risk(win, false) == risk.High {
			pv.PathRisk = "high"
		}
		if factKeyListWrite(lv) {
			pv.AlwaysAsk = true
		}
		pv.Notes = append(pv.Notes, lv.notes(t.Alias, false)...)
		pv.Files = append(pv.Files, PreviewFile{Name: transfer.BaseName(p, win)})
		if len(shown) < 5 {
			shown = append(shown, lv.shown())
		}
	}
	if pv.PathRisk == "high" {
		pv.Notes = append(pv.Notes, i18n.Tr("其中有系统目录里的项"))
	}
	if pv.AlwaysAsk {
		pv.Notes = append(pv.Notes, i18n.Tr("涉及 authorized_keys（谁能登录这台服务器）：必须逐次确认"))
	}
	if st.root {
		pv.Notes = append(pv.Notes, i18n.Tr("以 root 身份执行"))
	}
	pv.Notes = append(pv.Notes, i18n.Tr("删除后不能恢复（服务器上没有回收站）"))
	list := strings.Join(shown, i18n.Tr("、"))
	if len(st.items) > len(shown) {
		list += fmt.Sprintf(i18n.Tr(" 等 %d 项"), len(st.items))
	}
	pv.RemotePath = list
	// whether the items are folders is not looked up (one more round trip each); the file window, which knows,
	// words its own question
	pv.Describe = fmt.Sprintf(i18n.Tr("删除 %s 上的 %s（其中的文件夹会连同里面的全部内容一起删除）"), t.Alias, list)
	return &Prepared{Level: risk.High, Preview: pv, State: st}, nil
}

func fsDelete(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareDelete)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	rem, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	type res struct {
		Path   string `json:"path"`
		Status string `json:"status"` // ok, missing, failed
		Error  string `json:"error,omitempty"`
	}
	var out []res
	ok, bad := 0, 0
	for _, lv := range st.items {
		if ctx.Err() != nil {
			out = append(out, res{lv.Literal, "failed", ctx.Err().Error()})
			bad++
			continue
		}
		p, err := fsRecheckItem(ctx, e, st.t, lv, st.root)
		if err == nil {
			err = transfer.Remove(ctx, rem, p, st.root)
		}
		switch {
		case err == nil:
			ok++
			out = append(out, res{Path: p, Status: "ok"})
		case errors.Is(err, transfer.ErrNotFound):
			ok++
			out = append(out, res{Path: p, Status: "missing"})
		default:
			bad++
			out = append(out, res{lv.Literal, "failed", err.Error()})
		}
	}
	sum := fmt.Sprintf(i18n.Tr("已删除 %s 上的 %d 项"), st.t.Alias, ok)
	if bad > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 项失败"), bad)
	}
	r := Result{Summary: sum, Data: map[string]any{"server": st.t.Alias, "results": out}}
	if ok == 0 && bad > 0 {
		return r, fsErr(errors.New(out[0].Error))
	}
	return r, nil
}

// ---- upload

func fsPrepareUpload(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	ci := callFrom(ctx)
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	win := fsWin(t)
	dir := fsClean(strings.TrimSpace(a.Str("remote_dir")), win)
	if err := fsAbs(dir, win, "remote_dir"); err != nil {
		return nil, err
	}
	st := &fsState{t: t, root: a.Bool("root"), overwrite: a.Bool("overwrite")}
	var name, sensitive string
	var size int64
	if ci.caller.Source == "assistant" {
		fst, _, err := factOperand(ctx, e, Args{"file": a.Str("local")})
		if err != nil {
			return nil, err
		}
		st.att = fst
		name, size, st.localDir = fst.att.Name, fst.att.Size, fst.att.Kind == files.KindDir
		if fst.att.HardDeny {
			sensitive = fst.att.DenyWhy
		}
	} else {
		lp := a.Str("local")
		if !filepath.IsAbs(lp) {
			return nil, fail("bad_args", ErrBadArgs, "local must be an absolute path on this machine")
		}
		fi, err := os.Stat(lp)
		if err != nil {
			return nil, fail("bad_args", ErrBadArgs, "local: %v", err)
		}
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			return nil, fail("bad_args", ErrBadArgs, "%s is not a regular file or a folder", filepath.Base(lp))
		}
		st.local, st.localDir, name, size = lp, fi.IsDir(), filepath.Base(lp), fi.Size()
		sensitive = fsSensitive(lp)
		if sensitive == "" && !st.localDir {
			if real, err := filepath.EvalSymlinks(lp); err == nil {
				sensitive = fsSensitive(real)
			}
		}
	}
	if n := strings.TrimSpace(a.Str("name")); n != "" {
		name = n
	}
	if err := fsName(name); err != nil {
		return nil, err
	}
	st.name = name
	if st.dst, err = factLink(ctx, e, t, transfer.JoinPath(dir, name, win), st.root); err != nil {
		return nil, err
	}
	if sensitive == "" {
		sensitive = fsSensitive(st.dst.Literal, st.dst.Real)
	}
	pv := &Preview{Kind: "fs_upload", Targets: []string{t.Alias}, RemotePath: st.dst.shown(), Overwrite: st.overwrite, Root: st.root}
	pf := PreviewFile{Name: name, Size: size}
	if st.att != nil {
		pf = previewFile(st.att.att, st.att.set)
	}
	pv.Files = []PreviewFile{pf}
	if st.localDir {
		pv.Kind = "fs_upload_dir"
		if st.local != "" {
			if pl, err := transfer.PlanDir(st.local, transfer.DirOptions{Exclude: []string{}}); err == nil {
				pv.Dir = &PreviewDir{Files: pl.Files, Dirs: pl.Dirs, Bytes: pl.Bytes, SkippedLinks: pl.SkippedLinks, Names: pl.Names[:min(len(pl.Names), 20)]}
				pv.Files[0].Size = pl.Bytes
			}
		}
		pv.Notes = append(pv.Notes, i18n.Tr("不跟随符号链接，不带属主"))
	}
	lvl, err := fsRate(ctx, pv, t, st.dst, st.overwrite, st.root, sensitive)
	if err != nil {
		return nil, err
	}
	factNotes(pv, ci)
	pv.Describe = fmt.Sprintf(i18n.Tr("把 %s（%s）上传到 %s 的 %s"), name, factSize(pv.Files[0].Size), t.Alias, st.dst.shown())
	if st.overwrite {
		pv.Describe += i18n.Tr("，覆盖已有文件")
	}
	pr := &Prepared{Level: lvl, Preview: pv, State: st}
	if st.att != nil {
		pr.Verify = st.att.verify
	}
	return pr, nil
}

func fsUpload(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareUpload)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	rem, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	dst, err := factRecheckLink(ctx, e, st.t, st.dst, st.root)
	if err != nil {
		return Result{}, err
	}
	backup := e.Core.Store.Setting(ctx, files.SettingBackup, "true") != "false"
	data := map[string]any{"server": st.t.Alias, "path": dst}
	err = fsTrack(ctx, "upload", st.name, st.t.Alias, func(ctx context.Context, prog func(transfer.Progress)) error {
		if st.localDir {
			local := st.local
			if st.att != nil {
				if local, err = st.att.localPath(); err != nil {
					return err
				}
			}
			pl, err := factOps.PutDir(ctx, rem, local, dst, transfer.DirOptions{Exclude: []string{}, Overwrite: st.overwrite, Root: st.root, Progress: prog})
			data["files"], data["bytes"] = pl.Files, pl.Bytes
			return err
		}
		var src transfer.Source
		want := ""
		if st.att != nil {
			if src, err = st.att.source(); err != nil {
				return err
			}
			want = st.att.bind.SHA256
		} else if src, err = transfer.FileSource(st.local); err != nil {
			return err
		}
		r, err := factOps.Put(ctx, rem, src, dst, transfer.PutOptions{Overwrite: st.overwrite, NoBackup: !backup, Root: st.root, WantSHA256: want, Progress: prog})
		data["bytes"], data["sha256"], data["method"] = r.Bytes, r.SHA256, r.Method
		if r.BackupPath != "" {
			data["backup"] = r.BackupPath
		}
		return err
	})
	if err != nil {
		return Result{}, fsErr(err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("已把 %s 上传到 %s 的 %s"), st.name, st.t.Alias, dst), Data: data}, nil
}

// ---- download

func fsPrepareDownload(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	ci := callFrom(ctx)
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	win := fsWin(t)
	rp := fsClean(strings.TrimSpace(a.Str("remote_path")), win)
	if err := fsAbs(rp, win, "remote_path"); err != nil {
		return nil, err
	}
	st := &fsState{t: t, root: a.Bool("root"), overwrite: a.Bool("overwrite"), name: transfer.BaseName(rp, win)}
	if st.src, err = factLink(ctx, e, t, rp, st.root); err != nil {
		return nil, err
	}
	pv := &Preview{Kind: "fs_download", Targets: []string{t.Alias}, RemotePath: st.src.shownRead(), Root: st.root, Overwrite: st.overwrite,
		Files: []PreviewFile{{Name: st.name}}}
	lvl := risk.Medium
	if st.src.risk(win, false) == risk.High {
		lvl, pv.PathRisk = risk.High, "high"
		pv.Notes = append(pv.Notes, i18n.Tr("文件在系统目录"))
	}
	if why := fsSensitive(st.src.Literal, st.src.Real); why != "" {
		if !fsGUI(ctx) {
			return nil, factDenied("%s", fmt.Sprintf(i18n.Tr("%s 是密钥或凭据类文件（%s）：助手和外部程序不能搬运它，请在文件窗口里自己操作"), rp, why))
		}
		lvl, pv.PathRisk = risk.High, "high"
		pv.Notes = append(pv.Notes, fmt.Sprintf(i18n.Tr("这是密钥或凭据类文件：%s"), why))
	}
	if st.root {
		lvl, pv.PathRisk = risk.High, "high"
		pv.Notes = append(pv.Notes, i18n.Tr("以 root 身份读取"))
	}
	pv.Notes = append(pv.Notes, st.src.notes(t.Alias, true)...)
	where := fileShown(a.Str("save_to"))
	pv.Notes = append(pv.Notes, i18n.Tr("保存位置：")+where)
	factNotes(pv, ci)
	pv.Describe = fmt.Sprintf(i18n.Tr("把 %s 上的 %s 下载到本机 %s"), t.Alias, st.src.shownRead(), where)
	return &Prepared{Level: lvl, Preview: pv, State: st}, nil
}

// fsIsDir says whether a remote path is a folder (by listing it: a file answers ErrNotDir).
func fsIsDir(ctx context.Context, rem transfer.Remote, p string, root bool) (bool, error) {
	_, err := transfer.List(ctx, rem, p, transfer.ListOptions{Root: root, Max: 1})
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, transfer.ErrNotDir):
		return false, nil
	}
	return false, err
}

func fsDownload(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareDownload)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	local := a.Str("save_to")
	if local == "" || local == FileAskUser || !filepath.IsAbs(local) {
		return Result{}, fail("bad_args", ErrBadArgs, "save_to must be an absolute local path")
	}
	if _, err := os.Lstat(local); err == nil && !st.overwrite {
		return Result{}, &Error{Code: "exists", Err: fmt.Errorf("%s: %w", filepath.Base(local), transfer.ErrExists)}
	}
	rem, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	from, err := factRecheckLink(ctx, e, st.t, st.src, st.root)
	if err != nil {
		return Result{}, err
	}
	isDir, err := fsIsDir(ctx, rem, from, st.root)
	if err != nil {
		return Result{}, fsErr(err)
	}
	data := map[string]any{"server": st.t.Alias, "remote_path": from, "saved": dlcShorten(local)}
	err = fsTrack(ctx, "download", st.name, st.t.Alias, func(ctx context.Context, prog func(transfer.Progress)) error {
		if isDir {
			pl, err := transfer.GetDir(ctx, rem, from, local, transfer.GetDirOptions{Overwrite: st.overwrite, Root: st.root, Progress: prog})
			data["files"], data["bytes"] = pl.Files, pl.Bytes
			return err
		}
		if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
			return err
		}
		if fi, err := os.Lstat(local); err == nil && fi.IsDir() {
			return fmt.Errorf("%s exists and is a folder", filepath.Base(local))
		}
		r, err := factOps.Download(ctx, rem, from, local, transfer.DownloadOptions{Root: st.root, Progress: prog})
		data["bytes"], data["sha256"] = r.Bytes, r.SHA256
		return err
	})
	if err != nil {
		return Result{}, fsErr(err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("已把 %s 上的 %s 下载到 %s"), st.t.Alias, st.name, dlcShorten(local)), Data: data}, nil
}

// ---- copy between servers

func fsPrepareCopy(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	ci := callFrom(ctx)
	t, err := fsServer(ctx, e, a.Str("server"))
	if err != nil {
		return nil, err
	}
	to, err := fsServer(ctx, e, a.Str("to_server"))
	if err != nil {
		return nil, err
	}
	sp := fsClean(strings.TrimSpace(a.Str("path")), fsWin(t))
	if err := fsAbs(sp, fsWin(t), "path"); err != nil {
		return nil, err
	}
	dir := fsClean(strings.TrimSpace(a.Str("to_dir")), fsWin(to))
	if err := fsAbs(dir, fsWin(to), "to_dir"); err != nil {
		return nil, err
	}
	mode := strings.TrimSpace(a.Str("mode"))
	switch mode {
	case "", "stream":
		mode = "stream"
	case "direct":
		if !a.Bool("allow_agent_forward") {
			return nil, fail("bad_args", ErrBadArgs, "%v", errDirectConsent)
		}
	default:
		return nil, fail("bad_args", ErrBadArgs, "mode must be \"stream\" or \"direct\"")
	}
	st := &fsState{t: t, to: to, overwrite: a.Bool("overwrite"), name: transfer.BaseName(sp, fsWin(t)), mode: mode}
	if n := strings.TrimSpace(a.Str("name")); n != "" {
		st.name = n
	}
	if err := fsName(st.name); err != nil {
		return nil, err
	}
	if st.src, err = factLink(ctx, e, t, sp, false); err != nil {
		return nil, err
	}
	if st.dst, err = factLink(ctx, e, to, transfer.JoinPath(dir, st.name, fsWin(to)), false); err != nil {
		return nil, err
	}
	if st.src.Unknown {
		return nil, factDenied("%s", fmt.Sprintf(i18n.Tr("无法确认 %s 上的 %s 是否经过符号链接（%s），不复制"), t.Alias, sp, st.src.Why))
	}
	if t.ID == to.ID && fsInside(st.dst.effective(), st.src.effective(), fsWin(t)) {
		return nil, fail("bad_args", ErrBadArgs, "%s", fmt.Sprintf(i18n.Tr("不能把 %s 复制到它自己里面"), sp))
	}
	pv := &Preview{Kind: "fs_copy", Targets: []string{to.Alias}, RemotePath: st.dst.shown(), Overwrite: st.overwrite, Files: []PreviewFile{{Name: st.name}}, CopyMode: mode}
	sensitive := fsSensitive(st.src.Literal, st.src.Real, st.dst.Literal, st.dst.Real)
	lvl, err := fsRate(ctx, pv, to, st.dst, st.overwrite, false, sensitive)
	if err != nil {
		return nil, err
	}
	pv.Notes = append(pv.Notes, st.src.notes(t.Alias, true)...)
	if mode == "direct" {
		st.direct = fsDirectCheck(ctx, e, t, to)
		if !st.direct.ok {
			return nil, &Error{Code: "not_available", Err: fmt.Errorf("%s", fmt.Sprintf(i18n.Tr("不能用服务器直连：%s"), st.direct.why))}
		}
		// a credential leaves this machine for the copy: always high, always asked
		lvl, pv.AlwaysAsk, pv.AgentForward = risk.High, true, t.Alias
		pv.Notes = append(pv.Notes,
			fmt.Sprintf(i18n.Tr("服务器直连：%s 用 %s 直接发给 %s，不经本机"), t.Alias, st.direct.probe.Tool, to.Alias),
			fmt.Sprintf(i18n.Tr("本次传输临时把 SSH agent 转发给 %s：传输期间 %s 上的 root 可以借用它登录 %s（只含这一把密钥，最多签名 %d 次，传输结束立即关闭）"), t.Alias, t.Alias, to.Alias, fsDirectSigns))
	} else {
		pv.Notes = append(pv.Notes, i18n.Tr("经本机内存流式中转，不落盘"))
	}
	factNotes(pv, ci)
	pv.Describe = fmt.Sprintf(i18n.Tr("把 %s 上的 %s 复制到 %s 的 %s"), t.Alias, st.src.shownRead(), to.Alias, st.dst.shown())
	if mode == "direct" {
		pv.Describe += fmt.Sprintf(i18n.Tr("（服务器直连，SSH agent 转发给 %s）"), t.Alias)
	}
	if st.overwrite {
		pv.Describe += i18n.Tr("，覆盖已有文件")
	}
	return &Prepared{Level: lvl, Preview: pv, State: st}, nil
}

// fsInside says whether p is base or below it.
func fsInside(p, base string, win bool) bool {
	if win {
		p, base = strings.ToLower(strings.ReplaceAll(p, "/", `\`)), strings.ToLower(strings.TrimRight(strings.ReplaceAll(base, "/", `\`), `\`))
		return p == base || strings.HasPrefix(p, base+`\`)
	}
	return p == base || strings.HasPrefix(p, strings.TrimSuffix(base, "/")+"/")
}

func fsCopy(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := fsStateOf(fsPrepareCopy)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	from, err := factRemote(ctx, e, st.t.ID)
	if err != nil {
		return Result{}, err
	}
	into, err := factRemote(ctx, e, st.to.ID)
	if err != nil {
		return Result{}, err
	}
	sp, err := factRecheckLink(ctx, e, st.t, st.src, false)
	if err != nil {
		return Result{}, err
	}
	dst, err := factRecheckLink(ctx, e, st.to, st.dst, false)
	if err != nil {
		return Result{}, err
	}
	isDir, err := fsIsDir(ctx, from, sp, false)
	if err != nil {
		return Result{}, fsErr(err)
	}
	backup := e.Core.Store.Setting(ctx, files.SettingBackup, "true") != "false"
	data := map[string]any{"from_server": st.t.Alias, "path": sp, "server": st.to.Alias, "to": dst, "mode": st.mode}
	err = fsTrack(ctx, "copy", st.name, st.to.Alias, func(ctx context.Context, prog func(transfer.Progress)) error {
		var r transfer.RelayResult
		var err error
		switch {
		case st.mode == "direct":
			data["agent_forwarded_to"] = st.t.Alias
			r, err = fsDirectRun(ctx, e, st, from, into, sp, dst, isDir, prog, backup)
		case isDir:
			r, err = transfer.RelayDir(ctx, from, sp, into, dst, transfer.RelayOptions{Overwrite: st.overwrite, Progress: prog})
		default:
			r, err = transfer.RelayFile(ctx, from, sp, into, dst, transfer.RelayOptions{Overwrite: st.overwrite, NoBackup: !backup, Progress: prog})
		}
		if err != nil {
			return err
		}
		data["bytes"], data["method"] = r.Bytes, r.Method
		if isDir {
			data["files"] = r.Files
			if r.Skipped > 0 {
				data["skipped"] = r.Skipped
			}
		} else {
			data["sha256"] = r.SHA256
		}
		if r.BackupPath != "" {
			data["backup"] = r.BackupPath
		}
		return nil
	})
	if err != nil {
		return Result{}, fsErr(err)
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("已把 %s 上的 %s 复制到 %s 的 %s"), st.t.Alias, st.name, st.to.Alias, dst), Data: data}, nil
}

func fsActions() []Action {
	server := Param{Name: "server", Type: String, Required: true, Desc: "Server alias."}
	root := Param{Name: "root", Type: Bool, Desc: "Run as root through sudo (POSIX servers; makes the call high risk)."}
	return []Action{
		{
			Domain: "fs", Op: "list",
			Summary: "List a folder on a server: name, kind (file, dir, link, other), size, modification time, permissions and owner (POSIX), and for symbolic links where they point. An empty path is the login user's home folder; on Windows \"/\" lists the drives. Hidden entries (dot files, Windows hidden) are left out unless hidden is true.",
			Params: []Param{server,
				{Name: "path", Type: String, Desc: "Absolute folder path (empty: the home folder)."},
				{Name: "hidden", Type: Bool, Desc: "Include hidden entries."},
				{Name: "limit", Type: Int, Desc: "Most entries returned (default 500)."},
				root},
			Risk: risk.Low,
			RiskOf: func(a Args) risk.Level {
				return map[bool]risk.Level{true: risk.Medium, false: risk.Low}[a.Bool("root")]
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("列出 %s 上的 %s"), a.Str("server"), map[bool]string{true: i18n.Tr("家目录"), false: a.Str("path")}[a.Str("path") == ""])
			},
			Run:    fsList,
			Covers: []string{"fs:list"},
		},
		{
			Domain: "fs", Op: "mkdir",
			Summary: "Make a folder on a server (its parent must exist; an existing name is an error).",
			Params:  []Param{server, {Name: "path", Type: String, Required: true, Desc: "Absolute path of the new folder."}, root},
			Risk:    risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("在 %s 上新建文件夹 %s"), a.Str("server"), a.Str("path"))
			},
			Prepare: fsPrepareMkdir,
			Run:     fsMkdir,
			Covers:  []string{"fs:mkdir"},
		},
		{
			Domain: "fs", Op: "rename",
			Summary: "Rename a file, folder or link on a server, within its folder. An existing target name is an error (nothing is replaced). Roots, top-level system folders and the home folder itself are never renamed.",
			Params: []Param{server,
				{Name: "path", Type: String, Required: true, Desc: "Absolute path of the item."},
				{Name: "new_name", Type: String, Required: true, Desc: "The new name (a name, not a path)."}, root},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把 %s 上的 %s 改名为 %s"), a.Str("server"), a.Str("path"), a.Str("new_name"))
			},
			Prepare: fsPrepareRename,
			Run:     fsRename,
			Covers:  []string{"fs:rename"},
		},
		{
			Domain: "fs", Op: "delete",
			Summary: "Delete files, folders (with everything in them) or links on a server. There is no recycle bin. A link is removed, not what it points to. Roots, drives, top-level system folders (/etc, /usr, C:\\Windows …) and the home folder itself are refused.",
			Params: []Param{server,
				{Name: "paths", Type: Strings, Required: true, Desc: "Absolute paths to delete (at most 200)."}, root},
			Risk: risk.High,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除 %s 上的 %s"), a.Str("server"), strings.Join(a.Strings("paths"), i18n.Tr("、")))
			},
			Prepare: fsPrepareDelete,
			Run:     fsDelete,
			Covers:  []string{"fs:delete"},
		},
		{
			Domain: "fs", Op: "upload",
			Summary: "Upload a file or a folder from this machine into a folder on a server. The file is written next to the target and renamed into place once its SHA-256 on the server matches; a folder goes as a tar stream (no symbolic links, no owners). Without overwrite an existing name is an error. The assistant gives an attachment id (f1 …) as local; other callers give a path.",
			Params: []Param{server,
				{Name: "local", Type: FileRef, Keep: true, Required: true, Desc: "The file or folder on this machine: an attachment id for the assistant, an absolute path for other callers."},
				{Name: "remote_dir", Type: String, Required: true, Desc: "Absolute path of the folder on the server."},
				{Name: "name", Type: String, Desc: "Name on the server (default: the local name)."},
				{Name: "overwrite", Type: Bool, Desc: "Replace an existing file of the same name (a folder is merged)."}, root},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把 %s 上传到 %s 的 %s"), fileShown(a.Str("local")), a.Str("server"), a.Str("remote_dir"))
			},
			Prepare: fsPrepareUpload,
			Run:     fsUpload,
			Covers:  []string{"fs:upload"},
		},
		{
			Domain: "fs", Op: "download",
			Summary: "Download a file or a folder from a server to this machine. A file is checked by size and SHA-256 before it is moved into place; a folder is fetched into a temporary folder and moved into place at the end. Key and credential files are refused. The assistant must give save_to \"@save\" (the user picks the place).",
			Params: []Param{server,
				{Name: "remote_path", Type: String, Required: true, Desc: "Absolute path of the file or folder on the server."},
				{Name: "save_to", Type: FileRef, FileOut: true, Suggest: "$remote_path", Required: true, Desc: "Where to save it on this machine: \"@save\" for the assistant (a save dialog), an absolute path for other callers."},
				{Name: "overwrite", Type: Bool, Desc: "Replace what is at save_to (a folder is merged)."}, root},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把 %s 上的 %s 下载到本机"), a.Str("server"), a.Str("remote_path"))
			},
			Prepare: fsPrepareDownload,
			Run:     fsDownload,
			Covers:  []string{"fs:download"},
		},
		{
			Domain: "fs", Op: "copy",
			Summary: "Copy a file or a folder from one server into a folder on another (or the same) server. Default mode \"stream\": the source's content streams through this machine's memory (nothing is written to its disk) into the destination, which writes it next to the target and renames it into place after checking it (a file: SHA-256 equal on the source, the stream and the destination; a folder: file count and bytes; no symbolic links, no owners). Mode \"direct\": the source sends it itself with rsync or scp, which needs fs.direct_check to say it is available and allow_agent_forward=true, set only after the user agreed, for this copy, to forward an SSH agent holding the destination's key to the source server (High risk, always asked). Without overwrite an existing name is an error.",
			Params: []Param{server,
				{Name: "path", Type: String, Required: true, Desc: "Absolute path of the file or folder on the source server."},
				{Name: "to_server", Type: String, Required: true, Desc: "Alias of the destination server."},
				{Name: "to_dir", Type: String, Required: true, Desc: "Absolute path of the folder on the destination server."},
				{Name: "name", Type: String, Desc: "Name on the destination (default: the source name)."},
				{Name: "overwrite", Type: Bool, Desc: "Replace an existing file of the same name (a folder is merged)."},
				{Name: "mode", Type: Enum, Enum: []string{"stream", "direct"}, Desc: "\"stream\" (default) through this machine, or \"direct\" from server to server."},
				{Name: "allow_agent_forward", Type: Bool, Desc: "Mode direct only: the user agreed to forward an SSH agent with the destination's key to the source server for this copy."}},
			Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if a.Str("mode") == "direct" {
					return risk.High
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把 %s 上的 %s 复制到 %s 的 %s"), a.Str("server"), a.Str("path"), a.Str("to_server"), a.Str("to_dir"))
			},
			Prepare: fsPrepareCopy,
			Run:     fsCopy,
			Covers:  []string{"fs:copy"},
		},
		{
			Domain: "fs", Op: "direct_check",
			Summary: "Say whether fs.copy can send from one server to another directly (mode \"direct\"), and why not when it cannot: both must be POSIX servers that log in with a private key of this app, the destination must not be behind a jump host or proxy, the source must reach it within 5 seconds and see the host key the app trusts, forward agents, and have rsync or scp. Changes nothing.",
			Params:  []Param{server, {Name: "to_server", Type: String, Required: true, Desc: "Alias of the destination server."}},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("检查 %s 能否直接把文件发给 %s"), a.Str("server"), a.Str("to_server"))
			},
			Run:    fsDirectCheckAction,
			Covers: []string{"fs:direct_check"},
		},
	}
}
