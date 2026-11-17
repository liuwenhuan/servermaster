package actions

// The file actions that change servers: upload (a file, or a folder as a tar stream), run (a script), pipe (a file as
// the standard input of a command) and deploy_config (backup, check, replace, reload, roll back). Each one
//   - reads the attachment on this machine in Prepare and shows its real content in the approval (Preview),
//   - binds the approval to the file's SHA-256 and checks it again before anything is sent (Prepared.Verify, and
//     WantSHA256 inside the transfer),
//   - runs on several servers in parallel (3 at a time), the first one alone when it changes something and there are
//     more than 3, as ops.run_command does.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

func init() { register(fileXferActions) }

// factOps are the transfer functions the actions use; tests replace them so no SSH connection is needed.
var factOps = struct {
	Put      func(ctx context.Context, rem transfer.Remote, src transfer.Source, dst string, o transfer.PutOptions) (transfer.PutResult, error)
	PutDir   func(ctx context.Context, rem transfer.Remote, localDir, dstDir string, o transfer.DirOptions) (transfer.DirPlan, error)
	Run      func(ctx context.Context, rem transfer.Remote, src transfer.Source, o transfer.RunOptions) (transfer.RunResult, error)
	Pipe     func(ctx context.Context, rem transfer.Remote, src transfer.Source, command string, o transfer.PipeOptions) (transfer.RunResult, error)
	Deploy   func(ctx context.Context, rem transfer.Remote, src transfer.Source, dst string, o transfer.DeployOptions) (transfer.DeployResult, error)
	Download func(ctx context.Context, rem transfer.Remote, remotePath, localPath string, o transfer.DownloadOptions) (transfer.DownloadResult, error)
}{transfer.Put, transfer.PutDir, transfer.Run, transfer.Pipe, transfer.Deploy, transfer.Download}

// factRemote opens one server (credentials bound). Tests replace it.
var factRemote = func(ctx context.Context, e *Env, id string) (transfer.Remote, error) {
	t, err := e.Core.Resolve(ctx, id)
	if err != nil {
		return nil, err
	}
	return transfer.NewSSH(e.Core.Pool, t), nil
}

// factState is what Prepare computed and Run uses.
type factState struct {
	att     files.Attachment
	set     *files.Set
	bind    files.Binding
	bound   bool
	targets []opsTarget
	dst     map[string]string   // server id -> remote path
	links   map[string]linkView // server id -> what the destination resolves to (symbolic links)
	mode    fs.FileMode
	interp  string
	cfg     transfer.ConfigType
	root    bool
}

// linkList is the resolved destinations of all targets.
func (s *factState) linkList() []linkView {
	var out []linkView
	for _, t := range s.targets {
		out = append(out, s.links[t.ID])
	}
	return out
}

// factKeyListNote marks a write to an authorized_keys file: always high risk, and approved one call at a time (an
// automatic approval setting does not cover it).
func factKeyListNote(p *Preview, st *factState) {
	if factKeyListWrite(st.linkList()...) {
		p.AlwaysAsk = true
		p.Notes = append(p.Notes, i18n.Tr("目标是 authorized_keys（谁能登录这台服务器）：始终高风险，必须逐次确认"))
	}
}

func (s *factState) verify() error {
	if !s.bound {
		return nil
	}
	return s.set.Verify(s.att.ID, s.bind)
}

// factOperand resolves and binds the attachment of a call.
func factOperand(ctx context.Context, e *Env, a Args) (*factState, *callInfo, error) {
	ci := callFrom(ctx)
	att, set, err := ci.attachment(e, a.Str("file"))
	if err != nil {
		return nil, ci, err
	}
	b, err := set.Bind(att.ID)
	if err != nil {
		return nil, ci, factErr(err)
	}
	att, _ = set.Get(att.ID)
	return &factState{att: att, set: set, bind: b, bound: true}, ci, nil
}

func (s *factState) source() (transfer.Source, error) {
	name := files.RemoteName(s.att.Name)
	if s.att.Generated {
		c, err := s.set.Content(s.att.ID)
		if err != nil {
			return transfer.Source{}, factErr(err)
		}
		return transfer.BytesSource(name, c), nil
	}
	p, err := s.set.PathFor(s.att.ID)
	if err != nil {
		return transfer.Source{}, factErr(err)
	}
	src, err := transfer.FileSource(p)
	if err != nil {
		return transfer.Source{}, err
	}
	src.Name = name
	return src, nil
}

func (s *factState) localPath() (string, error) {
	p, err := s.set.PathFor(s.att.ID)
	return p, factErr(err)
}

func factStateOf(prepare func(context.Context, *Env, Args) (*Prepared, error)) func(context.Context, *Env, Args) (*factState, error) {
	return func(ctx context.Context, e *Env, a Args) (*factState, error) {
		if st, ok := preparedState(ctx).(*factState); ok {
			return st, nil
		}
		p, err := prepare(ctx, e, a)
		if err != nil {
			return nil, err
		}
		return p.State.(*factState), nil
	}
}

var modeRx = regexp.MustCompile(`^0?[0-7]{3}$`)

func factMode(s string) (fs.FileMode, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	if !modeRx.MatchString(s) {
		return 0, fail("bad_args", ErrBadArgs, "mode must be three octal digits such as 0644 (no setuid, setgid or sticky bits)")
	}
	n, _ := strconv.ParseUint(s, 8, 32)
	return fs.FileMode(n), nil
}

func factHasWindows(ts []opsTarget) bool {
	for _, t := range ts {
		if t.Server.OSFamily == "windows" {
			return true
		}
	}
	return false
}

func factAliases(ts []opsTarget) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = t.Alias
	}
	return out
}

// factDest is the remote path an attachment goes to on one server. An empty path means the default upload folder; a
// path ending in a separator is a folder.
func factDest(ctx context.Context, e *Env, att files.Attachment, remotePath string, win bool) (string, error) {
	remotePath = strings.TrimSpace(remotePath)
	name := files.RemoteName(att.Name)
	join := func(dir string) string {
		if win {
			return strings.TrimRight(dir, `\/`) + `\` + name
		}
		return path.Join(dir, name)
	}
	if strings.ContainsAny(remotePath, "\x00\r\n") {
		return "", fail("bad_args", ErrBadArgs, "remote_path has control characters")
	}
	switch {
	case remotePath == "":
		dir := files.DefaultUploadDir(win)
		if !win && e != nil && e.Core != nil && e.Core.Store != nil {
			dir = e.Core.Store.Setting(ctx, files.SettingUploadDir, dir)
		}
		return join(dir), nil
	case strings.HasSuffix(remotePath, "/") || win && strings.HasSuffix(remotePath, `\`):
		if !win && !strings.HasPrefix(remotePath, "/") || win && !factWinAbs(remotePath) && !strings.HasPrefix(remotePath, "%") {
			return "", fail("bad_args", ErrBadArgs, "remote_path must be absolute")
		}
		return join(remotePath), nil
	}
	if !win && !strings.HasPrefix(remotePath, "/") || win && !factWinAbs(remotePath) && !strings.HasPrefix(remotePath, "%") {
		return "", fail("bad_args", ErrBadArgs, "remote_path must be an absolute path (give a folder with a trailing / to keep the file name)")
	}
	return remotePath, nil
}

// factDests computes the destination on every target and the highest path risk. The destinations are resolved on
// the servers (symbolic links), and the risk is the higher of the literal and the real path. paths is shown in the
// preview; notes are its warnings.
func factDests(ctx context.Context, e *Env, st *factState, remotePath string, overwrite bool) (lvl risk.Level, paths string, sys bool, notes []string, err error) {
	st.dst = map[string]string{}
	for _, t := range st.targets {
		win := t.Server.OSFamily == "windows"
		d, err := factDest(ctx, e, st.att, remotePath, win)
		if err != nil {
			return 0, "", false, nil, err
		}
		st.dst[t.ID] = d
	}
	if st.links, err = factLinks(ctx, e, st.targets, st.dst, st.root); err != nil {
		return 0, "", false, nil, err
	}
	seen := map[string]bool{}
	var list []string
	for _, t := range st.targets {
		win := t.Server.OSFamily == "windows"
		lv := st.links[t.ID]
		lvl = max(lvl, lv.risk(win, overwrite))
		sys = sys || lv.Unknown || files.ClassifyRemotePath(lv.Literal, win) == risk.High || lv.Real != "" && files.ClassifyRemotePath(lv.Real, win) == risk.High
		notes = append(notes, lv.notes(t.Alias, false)...)
		if d := lv.shown(); !seen[d] {
			seen[d] = true
			list = append(list, d)
		}
	}
	if len(list) == 1 {
		return lvl, list[0], sys, notes, nil
	}
	var parts []string
	for _, t := range st.targets {
		parts = append(parts, t.Alias+": "+st.links[t.ID].shown())
	}
	return lvl, strings.Join(parts, "; "), sys, notes, nil
}

// ---- results

type factEntry struct {
	Server     string `json:"server"`
	Status     string `json:"status"` // ok, failed, cancelled
	Error      string `json:"error,omitempty"`
	Path       string `json:"path,omitempty"`
	SHA256     string `json:"sha256,omitempty"`
	Bytes      int64  `json:"bytes,omitempty"`
	Files      int    `json:"files,omitempty"`
	Backup     string `json:"backup,omitempty"`
	Method     string `json:"method,omitempty"`
	Overwrote  bool   `json:"overwrote,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Output     string `json:"output,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	ConfigType string `json:"config_type,omitempty"`
	Validated  *bool  `json:"validated,omitempty"`
	Outcome    string `json:"outcome,omitempty"` // deploy: ok, unvalidated, validate_failed, reload_failed
	RolledBack bool   `json:"rolled_back,omitempty"`
	Reloaded   bool   `json:"reloaded,omitempty"`
}

// factFan runs fn on every target, 3 at a time; with canary the first target runs alone and the others only when it
// succeeded. The entries are in the order of targets.
func factFan(ctx context.Context, targets []opsTarget, canary bool, fn func(ctx context.Context, t opsTarget) factEntry) (entries []factEntry, canaryFailed bool) {
	byID := map[string]opsTarget{}
	for _, t := range targets {
		byID[t.ID] = t
	}
	do := func(ts []opsTarget) []factEntry {
		ids := make([]string, len(ts))
		for i, t := range ts {
			ids[i] = t.ID
		}
		out := transfer.Each(ctx, ids, 3, func(ctx context.Context, id string) (factEntry, error) {
			return fn(ctx, byID[id]), nil
		})
		es := make([]factEntry, len(out))
		for i, o := range out {
			es[i] = o.Value
			if o.Err != nil {
				es[i] = factEntry{Server: ts[i].Alias, Status: "cancelled", Error: o.Err.Error()}
			}
		}
		return es
	}
	if canary && len(targets) > 1 {
		first := do(targets[:1])
		if first[0].Status != "ok" {
			rest := make([]factEntry, 0, len(targets)-1)
			for _, t := range targets[1:] {
				rest = append(rest, factEntry{Server: t.Alias, Status: "cancelled", Error: "the first server failed, so this one was not started"})
			}
			return append(first, rest...), true
		}
		return append(first, do(targets[1:])...), false
	}
	return do(targets), false
}

func factResult(verb string, entries []factEntry, targets []opsTarget, canary, canaryFailed bool) Result {
	ok, failed, cancelled := 0, 0, 0
	for _, en := range entries {
		switch en.Status {
		case "ok":
			ok++
		case "failed":
			failed++
		default:
			cancelled++
		}
	}
	sum := fmt.Sprintf(i18n.Tr("%s：%d 台成功"), verb, ok)
	if failed > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台失败"), failed)
	}
	if cancelled > 0 {
		sum += fmt.Sprintf(i18n.Tr("，%d 台未执行"), cancelled)
	}
	body := map[string]any{"results": entries}
	if canary && len(targets) > 1 {
		body["canary"] = targets[0].Alias
		sum += i18n.Tr("（先灰度 ") + targets[0].Alias + i18n.Tr("）")
		if canaryFailed {
			body["note"] = "the first server failed, so the others were not run"
		}
	}
	return Result{Summary: sum, Data: body}
}

func factFail(t opsTarget, err error) factEntry {
	st := "failed"
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		st = "cancelled"
	}
	return factEntry{Server: t.Alias, Status: st, Error: err.Error()}
}

func factNotes(p *Preview, ci *callInfo) {
	p.External = externalSource(ci.caller)
	if p.External {
		p.Notes = append(p.Notes, i18n.Tr("文件路径由外部程序给出"))
	}
}

// ---- upload

func factPrepareUpload(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	st, ci, err := factOperand(ctx, e, a)
	if err != nil {
		return nil, err
	}
	if st.targets, err = opsServers(ctx, e, a.Strings("servers"), false); err != nil {
		return nil, err
	}
	if st.mode, err = factMode(a.Str("mode")); err != nil {
		return nil, err
	}
	st.root = a.Bool("root")
	overwrite := a.Bool("overwrite")
	lvl, paths, sys, linkNotes, err := factDests(ctx, e, st, a.Str("remote_path"), overwrite)
	if err != nil {
		return nil, err
	}
	lvl = max(lvl, risk.Medium)
	if factKeyListWrite(st.linkList()...) {
		lvl = risk.High
	}
	p := &Preview{Kind: "upload", Targets: factAliases(st.targets), RemotePath: paths, Overwrite: overwrite, Root: st.root}
	pf := previewFile(st.att, st.set)
	p.Files = []PreviewFile{pf}
	if lvl == risk.High {
		p.PathRisk = "high"
	}
	if st.mode != 0 {
		p.Mode = fmt.Sprintf("%04o", st.mode)
	}
	if st.att.Kind == files.KindDir {
		p.Kind = "upload_dir"
		lim := st.set.Limits()
		pl, err := transfer.PlanDir(st.att.Path, transfer.DirOptions{MaxFiles: lim.MaxDirFiles, MaxBytes: lim.MaxTotal})
		if err != nil {
			return nil, fail("bad_args", ErrBadArgs, "%s: %v", st.att.Name, err)
		}
		p.Dir = &PreviewDir{Files: pl.Files, Dirs: pl.Dirs, Bytes: pl.Bytes, Excluded: pl.Excluded, SkippedLinks: pl.SkippedLinks, Names: pl.Names[:min(len(pl.Names), 20)]}
		p.Notes = append(p.Notes, fmt.Sprintf(i18n.Tr("默认排除 %s，不跟随符号链接"), strings.Join(transfer.DefaultExcludes, " ")))
	}
	if overwrite && e != nil && e.Core != nil && e.Core.Store != nil && e.Core.Store.Setting(ctx, files.SettingBackup, "true") != "false" && st.att.Kind != files.KindDir {
		p.Backup = files.RemoteName(st.att.Name) + ".vpsm-bak-" + i18n.Tr("<时间>")
	}
	if a.Str("remote_path") == "" {
		p.Notes = append(p.Notes, i18n.Tr("没有指定目标路径，放进默认上传目录"))
	}
	if sys {
		p.Notes = append(p.Notes, i18n.Tr("目标在系统目录"))
	}
	p.Notes = append(p.Notes, linkNotes...)
	factKeyListNote(p, st)
	if overwrite {
		p.Notes = append(p.Notes, i18n.Tr("会覆盖已有文件"))
	}
	if st.root {
		p.Notes = append(p.Notes, i18n.Tr("以 root 身份写入"))
	}
	factNotes(p, ci)
	p.Describe = fmt.Sprintf(i18n.Tr("把 %s（%s）上传到 %s 的 %s"), factName(st.att), factSize(st.att.Size), serverText(p.Targets), paths)
	if overwrite {
		p.Describe += i18n.Tr("，覆盖已有文件")
	}
	return &Prepared{Level: lvl, Preview: p, Verify: st.verify, State: st}, nil
}

func factUpload(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := factStateOf(factPrepareUpload)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	backup := e.Core.Store.Setting(ctx, files.SettingBackup, "true") != "false"
	mkdirs := a.Bool("make_dirs") || a.Str("remote_path") == ""
	overwrite := a.Bool("overwrite")
	lim := st.set.Limits()
	canary := len(st.targets) > opsCanaryAbove
	entries, cf := factFan(ctx, st.targets, canary, factTracked("upload", st.att.Name, func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry {
		rem, err := factRemote(ctx, e, t.ID)
		if err != nil {
			return factFail(t, err)
		}
		dst, err := factRecheckLink(ctx, e, t, st.links[t.ID], st.root)
		if err != nil {
			return factFail(t, err)
		}
		if st.att.Kind == files.KindDir {
			lp, err := st.localPath()
			if err != nil {
				return factFail(t, err)
			}
			if err := st.verify(); err != nil {
				return factFail(t, factErr(err))
			}
			pl, err := factOps.PutDir(ctx, rem, lp, dst, transfer.DirOptions{MaxFiles: lim.MaxDirFiles, MaxBytes: lim.MaxTotal, Overwrite: overwrite, Root: st.root, Progress: prog})
			if err != nil {
				return factFail(t, err)
			}
			return factEntry{Server: t.Alias, Status: "ok", Path: dst, Files: pl.Files, Bytes: pl.Bytes}
		}
		src, err := st.source()
		if err != nil {
			return factFail(t, err)
		}
		r, err := factOps.Put(ctx, rem, src, dst, transfer.PutOptions{Mode: st.mode, Overwrite: overwrite, NoBackup: !backup, MakeParents: mkdirs, Root: st.root, WantSHA256: st.bind.SHA256, Progress: prog})
		if err != nil {
			var hc *transfer.HashChangedError
			if errors.As(err, &hc) {
				err = &Error{Code: "changed", Err: err}
			}
			return factFail(t, err)
		}
		return factEntry{Server: t.Alias, Status: "ok", Path: r.Path, SHA256: r.SHA256, Bytes: r.Bytes, Backup: r.BackupPath, Method: r.Method, Overwrote: r.Overwrote}
	}))
	return factResult(fmt.Sprintf(i18n.Tr("上传 %s"), st.att.Name), entries, st.targets, canary, cf), nil
}

// ---- run

// factScript reads the attachment as a script and rates it. The interpreter is the one asked for or the one the
// shebang/extension names; it must be on the allowed list.
func factScript(st *factState, ci *callInfo, interp string, args []string, win bool) (*PreviewScript, risk.Level, []string, error) {
	rules, err := risk.Default()
	if err != nil {
		return nil, 0, nil, err
	}
	if st.att.Kind == files.KindDir {
		return nil, 0, nil, fail("bad_args", ErrBadArgs, "run needs a file, not a folder")
	}
	var sum files.ScriptSummary
	if st.att.Generated {
		c, err := st.set.Content(st.att.ID)
		if err != nil {
			return nil, 0, nil, factErr(err)
		}
		sum = files.SummarizeScript(st.att.Name, c, rules)
	} else if sum, err = files.SummarizeScriptFile(st.att, rules); err != nil {
		if errors.Is(err, files.ErrTooLarge) {
			return nil, 0, nil, fail("bad_args", ErrBadArgs, "%s is larger than 2 MB: it is not run as a script", st.att.Name)
		}
		if errors.Is(err, files.ErrLevel) {
			return nil, 0, nil, fail("bad_args", ErrBadArgs, "%s is not a text script", st.att.Name)
		}
		return nil, 0, nil, factErr(err)
	}
	if win {
		if interp, err = factWinInterpreter(st.att.Name, interp, args); err != nil {
			return nil, 0, nil, err
		}
	} else {
		if interp == "" {
			interp = sum.Interpreter
		}
		if interp == "" {
			return nil, 0, nil, fail("bad_args", ErrBadArgs, "cannot tell which interpreter runs %s: give `interpreter` (sh, bash, dash, zsh, python3, perl)", st.att.Name)
		}
		if !files.InterpreterAllowed(interp) {
			return nil, 0, nil, fail("bad_args", ErrBadArgs, "interpreter %q is not allowed (sh, bash, dash, ash, zsh, python3, perl)", interp)
		}
	}
	st.interp = interp
	ps := &PreviewScript{Lines: sum.Lines, Interpreter: interp, InterpreterOK: true, CRLF: sum.CRLF, Level: sum.Level.String(), Head: sum.Head}
	for _, h := range sum.Hits {
		ps.Hits = append(ps.Hits, PreviewHit{Line: h.Line, Text: h.Text, Level: h.Level.String()})
	}
	lvl := max(sum.Level, risk.Medium)
	// the arguments are part of what runs
	if len(args) > 0 {
		lvl = max(lvl, classifyCommand(interp+" "+strings.Join(args, " ")))
	}
	var notes []string
	if sum.CRLF && !win {
		notes = append(notes, i18n.Tr("脚本使用 Windows 换行（CRLF），在 Linux 上可能无法运行"))
	}
	return ps, lvl, notes, nil
}

// factWinInterpreter picks how a script runs on a Windows server, by its extension: .ps1 with Windows PowerShell
// (powershell -File; pwsh when asked and installed), .bat/.cmd with cmd /c. Programs (.exe, .msi …) and anything else
// are refused before the user is asked; so are cmd arguments with characters cmd.exe would interpret.
func factWinInterpreter(name, interp string, args []string) (string, error) {
	ext := strings.ToLower(path.Ext(strings.ReplaceAll(name, `\`, "/")))
	want := ""
	switch ext {
	case ".ps1":
		want = "powershell"
		if interp == "pwsh" {
			want = "pwsh"
		}
	case ".bat", ".cmd":
		want = "cmd"
	default:
		return "", fail("bad_args", ErrBadArgs, "on Windows only PowerShell scripts (.ps1) and batch files (.bat, .cmd) are run, not %s", name)
	}
	if interp != "" && interp != want {
		return "", fail("bad_args", ErrBadArgs, "%s runs with %s on Windows, not %q", name, want, interp)
	}
	if want == "cmd" {
		for _, a := range args {
			if strings.ContainsAny(a, "&|<>^%!\"\r\n") {
				return "", fail("bad_args", ErrBadArgs, "argument %q has characters cmd.exe would interpret", a)
			}
		}
	}
	return want, nil
}

// factOneFamily refuses a call that mixes Windows and Linux servers where the two need different things (a script
// interpreter, a configuration type). It returns whether the servers are Windows.
func factOneFamily(ts []opsTarget, what string) (bool, error) {
	win := factHasWindows(ts)
	if win {
		for _, t := range ts {
			if t.Server.OSFamily != "windows" {
				return false, fail("bad_args", ErrBadArgs, "%s: Windows and Linux servers need separate calls", what)
			}
		}
	}
	return win, nil
}

func factPrepareRun(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	st, ci, err := factOperand(ctx, e, a)
	if err != nil {
		return nil, err
	}
	if st.targets, err = opsServers(ctx, e, a.Strings("servers"), false); err != nil {
		return nil, err
	}
	win, err := factOneFamily(st.targets, "run")
	if err != nil {
		return nil, err
	}
	st.root = a.Bool("root") && !win
	args := a.Strings("args")
	ps, lvl, notes, err := factScript(st, ci, a.Str("interpreter"), args, win)
	if err != nil {
		return nil, err
	}
	if st.root {
		lvl = risk.High
		notes = append(notes, i18n.Tr("以 root 身份运行"))
	}
	if win {
		notes = append(notes, i18n.Tr("Windows 没有 sudo：脚本以登录账户的权限运行，临时目录 %TEMP%\\servermaster-upload 用完即删"))
	}
	p := &Preview{Kind: "run", Targets: factAliases(st.targets), Root: st.root, Script: ps, Notes: notes,
		Command: strings.TrimSpace(st.interp + " " + strings.Join(args, " ")), Files: []PreviewFile{previewFile(st.att, st.set)}}
	factNotes(p, ci)
	p.Describe = fmt.Sprintf(i18n.Tr("在 %s 上用 %s 运行脚本 %s（%s，%d 行，风险 %s）"), serverText(p.Targets), st.interp, factName(st.att), factSize(st.att.Size), ps.Lines, ps.Level)
	return &Prepared{Level: lvl, Preview: p, Verify: st.verify, State: st}, nil
}

func factRun(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := factStateOf(factPrepareRun)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	canary := len(st.targets) > opsCanaryAbove
	entries, cf := factFan(ctx, st.targets, canary, factTracked("run", st.att.Name, func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry {
		rem, err := factRemote(ctx, e, t.ID)
		if err != nil {
			return factFail(t, err)
		}
		src, err := st.source()
		if err != nil {
			return factFail(t, err)
		}
		r, err := factOps.Run(ctx, rem, src, transfer.RunOptions{Interpreter: st.interp, Allowed: []string{st.interp}, Args: a.Strings("args"),
			Root: st.root, WantSHA256: st.bind.SHA256, Timeout: 10 * time.Minute, MaxOutput: opsOutputLimit * 2, Progress: prog})
		return factRunEntry(t, r, err)
	}))
	return factResult(fmt.Sprintf(i18n.Tr("运行 %s"), st.att.Name), entries, st.targets, canary, cf), nil
}

// factRunEntry makes the entry of a command that ran: a non-zero exit status is "failed" with its output.
func factRunEntry(t opsTarget, r transfer.RunResult, err error) factEntry {
	if err != nil {
		var hc *transfer.HashChangedError
		if errors.As(err, &hc) {
			err = &Error{Code: "changed", Err: err}
		}
		return factFail(t, err)
	}
	out := string(r.Stdout)
	if len(r.Stderr) > 0 {
		out += "\n[stderr]\n" + string(r.Stderr)
	}
	code := r.ExitCode
	en := factEntry{Server: t.Alias, Status: "ok", ExitCode: &code, Output: clipOutput(out, opsOutputLimit), Truncated: r.Truncated, SHA256: r.SHA256, Bytes: r.Bytes}
	if code != 0 {
		en.Status = "failed"
	}
	return en
}

// ---- pipe

var interpreterWords = map[string]bool{"sh": true, "bash": true, "dash": true, "ash": true, "zsh": true, "python": true, "python3": true,
	"perl": true, "ruby": true, "node": true, "php": true, "pwsh": true, "powershell": true, "source": true, ".": true, "eval": true}

// factFeedsInterpreter says whether the command runs what it reads (the file is then code, not data).
func factFeedsInterpreter(cmd string) bool {
	for _, seg := range regexp.MustCompile(`[|;&]+|\bsudo\b|\benv\b|\bxargs\b`).Split(cmd, -1) {
		f := strings.Fields(seg)
		for len(f) > 0 && (strings.Contains(f[0], "=") || strings.HasPrefix(f[0], "-")) {
			f = f[1:]
		}
		if len(f) > 0 && interpreterWords[path.Base(f[0])] {
			return true
		}
	}
	return false
}

func factPreparePipe(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	st, ci, err := factOperand(ctx, e, a)
	if err != nil {
		return nil, err
	}
	if st.att.Kind == files.KindDir {
		return nil, fail("bad_args", ErrBadArgs, "pipe needs a file, not a folder")
	}
	cmd := strings.TrimSpace(a.Str("command"))
	if cmd == "" {
		return nil, fail("bad_args", ErrBadArgs, "command is empty")
	}
	if st.targets, err = opsServers(ctx, e, a.Strings("servers"), false); err != nil {
		return nil, err
	}
	st.root = a.Bool("root")
	// the command is rated as it is; a file that is fed to an interpreter is rated as a script too
	lvl := max(classifyCommand(cmd), risk.Medium)
	p := &Preview{Kind: "pipe", Targets: factAliases(st.targets), Root: st.root, Command: cmd, Files: []PreviewFile{previewFile(st.att, st.set)}}
	if factFeedsInterpreter(cmd) {
		if ps, sl, notes, err := factScript(st, ci, "sh", nil, false); err == nil {
			lvl = max(lvl, sl)
			p.Script, p.Notes = ps, append(p.Notes, notes...)
			p.Script.Interpreter, p.Script.InterpreterOK = path.Base(strings.Fields(cmd)[0]), true
		}
	}
	if st.root {
		lvl = risk.High
		p.Notes = append(p.Notes, i18n.Tr("以 root 身份运行"))
	}
	p.Notes = append(p.Notes, i18n.Tr("内容直接送进命令的标准输入，不会在服务器上留下文件"))
	factNotes(p, ci)
	p.Describe = fmt.Sprintf(i18n.Tr("把 %s（%s）作为标准输入送给 %s 上的命令：%s"), factName(st.att), factSize(st.att.Size), serverText(p.Targets), oneLine(cmd, 200))
	return &Prepared{Level: lvl, Preview: p, Verify: st.verify, State: st}, nil
}

func factPipe(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := factStateOf(factPreparePipe)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	cmd := strings.TrimSpace(a.Str("command"))
	canary := len(st.targets) > opsCanaryAbove
	entries, cf := factFan(ctx, st.targets, canary, factTracked("pipe", st.att.Name, func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry {
		rem, err := factRemote(ctx, e, t.ID)
		if err != nil {
			return factFail(t, err)
		}
		src, err := st.source()
		if err != nil {
			return factFail(t, err)
		}
		r, err := factOps.Pipe(ctx, rem, src, cmd, transfer.PipeOptions{Root: st.root, WantSHA256: st.bind.SHA256, MaxOutput: opsOutputLimit * 2, Progress: prog})
		return factRunEntry(t, r, err)
	}))
	return factResult(fmt.Sprintf(i18n.Tr("送入 %s"), st.att.Name), entries, st.targets, canary, cf), nil
}

// ---- deploy_config

func factPrepareDeploy(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	st, ci, err := factOperand(ctx, e, a)
	if err != nil {
		return nil, err
	}
	if st.att.Kind == files.KindDir {
		return nil, fail("bad_args", ErrBadArgs, "deploy_config needs a file, not a folder")
	}
	if st.targets, err = opsServers(ctx, e, a.Strings("servers"), false); err != nil {
		return nil, err
	}
	win, err := factOneFamily(st.targets, "deploy_config")
	if err != nil {
		return nil, err
	}
	rp := strings.TrimSpace(a.Str("remote_path"))
	if win {
		if !factWinAbs(rp) || strings.HasPrefix(rp, `\\`) || strings.HasSuffix(rp, `\`) || strings.HasSuffix(rp, "/") || strings.ContainsAny(rp, "\x00\r\n") {
			return nil, fail("bad_args", ErrBadArgs, `remote_path must be the full path of the configuration file, e.g. C:\ProgramData\ssh\sshd_config`)
		}
	} else if !strings.HasPrefix(rp, "/") || strings.HasSuffix(rp, "/") || strings.ContainsAny(rp, "\x00\r\n") {
		return nil, fail("bad_args", ErrBadArgs, "remote_path must be the absolute path of the configuration file")
	}
	st.root = a.Bool("root") && !win
	st.dst = map[string]string{}
	for _, t := range st.targets {
		st.dst[t.ID] = rp
	}
	if st.links, err = factLinks(ctx, e, st.targets, st.dst, st.root); err != nil {
		return nil, err
	}
	linkNotes, sys := []string(nil), false
	for _, t := range st.targets {
		lv := st.links[t.ID]
		linkNotes = append(linkNotes, lv.notes(t.Alias, false)...)
		sys = sys || lv.risk(win, false) == risk.High
	}
	shown := st.links[st.targets[0].ID].shown()
	if len(st.targets) > 1 && factDiffer(st.links) {
		var parts []string
		for _, t := range st.targets {
			parts = append(parts, t.Alias+": "+st.links[t.ID].shown())
		}
		shown = strings.Join(parts, "; ")
	}
	typ := a.Str("config_type")
	if typ == "" {
		typ = transfer.DetectConfigType(rp)
	}
	if typ == "" { // a link with an innocent name to a known configuration file
		for _, t := range st.targets {
			if typ = transfer.DetectConfigType(st.links[t.ID].effective()); typ != "" {
				break
			}
		}
	}
	p := &Preview{Kind: "deploy", Targets: factAliases(st.targets), RemotePath: shown, Overwrite: true, Root: st.root, ConfigType: typ,
		Files: []PreviewFile{previewFile(st.att, st.set)}}
	types := transfer.ConfigTypes()
	if win {
		types = transfer.WindowsConfigTypes()
		if a.Str("config_type") == "" && !slices.Contains(factTypeNames(types), typ) {
			typ = "" // a guess from the file name that Windows has no checker for
		}
	}
	if typ != "" {
		for _, ct := range types {
			if ct.Name == typ {
				st.cfg = ct
			}
		}
		if st.cfg.Name == "" {
			if win {
				return nil, fail("bad_args", ErrBadArgs, "config_type %q is not supported on Windows (%s)", typ, strings.Join(factTypeNames(types), ", "))
			}
			return nil, fail("bad_args", ErrBadArgs, "unknown config_type %q", typ)
		}
		p.Validate, p.Reload = st.cfg.Validate, st.cfg.Reload
		if win {
			// Windows: the service is not restarted (restarting sshd drops the connection the deployment runs over;
			// IIS reads its configuration files by itself), so nothing is reloaded
			p.Reload = ""
			p.Validate = factWinCheckShown(st.cfg)
			p.Rollback = i18n.Tr("校验不通过时不替换原文件")
			p.Notes = append(p.Notes, i18n.Tr("Windows 上不重启服务：sshd 的新配置在下次重启服务后生效，IIS 会自动读取"))
		} else if st.cfg.Validate != "" {
			p.Rollback = i18n.Tr("校验失败或重载失败时，自动还原备份并再次重载")
		}
	} else if win {
		p.Notes = append(p.Notes, fmt.Sprintf(i18n.Tr("无法识别配置类型：只上传，不做校验（Windows 支持的类型：%s）"), strings.Join(factTypeNames(types), ", ")))
	} else {
		p.Notes = append(p.Notes, i18n.Tr("无法识别配置类型：只上传，不做校验，也不重载"))
	}
	if win {
		p.Notes = append(p.Notes, i18n.Tr("Windows 没有 sudo：以登录账户的权限写入，系统配置需要管理员账户"))
	}
	p.Backup = path.Base(strings.ReplaceAll(rp, `\`, "/")) + ".vpsm-bak-" + i18n.Tr("<时间>")
	if sys {
		p.PathRisk = "high"
		p.Notes = append(p.Notes, i18n.Tr("目标在系统目录"))
	}
	p.Notes = append(p.Notes, linkNotes...)
	factKeyListNote(p, st)
	if st.root {
		p.Notes = append(p.Notes, i18n.Tr("以 root 身份写入"))
	}
	factNotes(p, ci)
	what := typ
	if what == "" {
		what = i18n.Tr("未知类型")
	}
	if win {
		p.Describe = fmt.Sprintf(i18n.Tr("把 %s（%s）部署为 %s 上的 %s 配置 %s：备份、校验、替换，校验不通过不改动原文件，不重启服务"), factName(st.att), factSize(st.att.Size), serverText(p.Targets), what, shown)
	} else {
		p.Describe = fmt.Sprintf(i18n.Tr("把 %s（%s）部署为 %s 上的 %s 配置 %s：备份、校验、替换、重载，失败自动回滚"), factName(st.att), factSize(st.att.Size), serverText(p.Targets), what, shown)
	}
	return &Prepared{Level: risk.High, Preview: p, Verify: st.verify, State: st}, nil
}

func factDeploy(ctx context.Context, e *Env, a Args) (Result, error) {
	st, err := factStateOf(factPrepareDeploy)(ctx, e, a)
	if err != nil {
		return Result{}, err
	}
	canary := len(st.targets) > opsCanaryAbove
	entries, cf := factFan(ctx, st.targets, canary, factTracked("deploy", st.att.Name, func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry {
		rem, err := factRemote(ctx, e, t.ID)
		if err != nil {
			return factFail(t, err)
		}
		dst, err := factRecheckLink(ctx, e, t, st.links[t.ID], st.root)
		if err != nil {
			return factFail(t, err)
		}
		src, err := st.source()
		if err != nil {
			return factFail(t, err)
		}
		r, err := factOps.Deploy(ctx, rem, src, dst, transfer.DeployOptions{Type: st.cfg.Name, Root: st.root, WantSHA256: st.bind.SHA256, Progress: prog})
		if err != nil {
			var hc *transfer.HashChangedError
			if errors.As(err, &hc) {
				err = &Error{Code: "changed", Err: err}
			}
			return factFail(t, err)
		}
		v := r.Validated
		en := factEntry{Server: t.Alias, Status: "ok", Path: r.Path, Backup: r.BackupPath, Method: r.Method, ConfigType: r.Type, Validated: &v,
			Outcome: r.Status, RolledBack: r.RolledBack, Reloaded: r.Reloaded, Output: clipOutput(r.ValidateOutput, opsOutputLimit)}
		if r.Status == "validate_failed" || r.Status == "reload_failed" {
			en.Status = "failed"
			en.Error = r.Status
		}
		return en
	}))
	return factResult(fmt.Sprintf(i18n.Tr("部署 %s"), st.att.Name), entries, st.targets, canary, cf), nil
}

// factWinCheckShown is the check of a Windows configuration type as the approval card shows it: the PowerShell that
// runs it is long (process with a time limit, output through temporary files), the user only needs what it checks.
func factWinCheckShown(ct transfer.ConfigType) string {
	switch ct.Name {
	case "sshd":
		return "sshd.exe -t -f {file}"
	case "iis":
		return i18n.Tr("解析 XML，根元素须为 <configuration>")
	}
	return ct.Validate
}

func factTypeNames(ts []transfer.ConfigType) []string {
	var out []string
	for _, ct := range ts {
		out = append(out, ct.Name)
	}
	return out
}

func fileXferActions() []Action {
	serversParam := Param{Name: "servers", Type: Strings, Required: true, Desc: "Server aliases."}
	rootParam := Param{Name: "root", Type: Bool, Desc: "Do it as root (through sudo). Raises the risk."}
	typeNames := factTypeNames(transfer.ConfigTypes())
	for _, n := range factTypeNames(transfer.WindowsConfigTypes()) {
		if !slices.Contains(typeNames, n) {
			typeNames = append(typeNames, n)
		}
	}
	describeBy := func(format func() string) func(Args) string {
		return func(a Args) string { return fmt.Sprintf(format(), a.Str("file"), serverText(a.Strings("servers"))) }
	}
	return []Action{
		{
			Domain: "file", Op: "upload",
			Summary: "Upload an attachment (a file, or a whole folder sent as a tar stream) to one or more servers. The file is written under a temporary name, its SHA-256 is checked on the server, then it is renamed into place; an existing file is backed up first when `overwrite` is true (it is refused otherwise). Without `remote_path` the default upload folder is used; `remote_path` ending in / is a folder that keeps the file name. System folders (/etc, /usr, ~/.ssh …) and overwriting are high risk. For a service configuration file use file.deploy_config instead. A folder skips .git, node_modules and *.log and does not follow links. Ask the user where the file should go before uploading.",
			Params: []Param{
				factFileParam("The attachment to upload."),
				serversParam,
				{Name: "remote_path", Type: String, Desc: "Absolute path on the server: a file, or a folder ending in /. Default: the upload folder."},
				{Name: "overwrite", Type: Bool, Desc: "Replace the target when it exists (a backup <name>.vpsm-bak-<time> is kept)."},
				{Name: "mode", Type: String, Desc: "Permission bits as three octal digits, e.g. 0644. Default: those of the replaced file, 0644 for a new one."},
				{Name: "make_dirs", Type: Bool, Desc: "Create the target folder when it does not exist."},
				rootParam,
			},
			Risk:     risk.Medium,
			Describe: describeBy(func() string { return i18n.Tr("上传附件 %s 到 %s") }),
			Prepare:  factPrepareUpload,
			Run:      factUpload,
			Covers:   []string{"files:upload"},
		},
		{
			Domain: "file", Op: "run",
			Summary: "Run an attached script on one or more servers: it is uploaded to a private temporary folder (0700), run with an allowed interpreter (sh, bash, dash, ash, zsh, python3, perl) and removed afterwards. On Windows servers a .ps1 runs with Windows PowerShell (powershell -File, or pwsh when asked) and a .bat/.cmd with cmd, from %TEMP%\\servermaster-upload, with the login account's rights (no sudo); other files are not run, and Windows and Linux servers need separate calls. The script is read and rated on the user's machine; the user approves that exact content and it is checked again before it runs. The output (about 16 KB per server) comes back. A changing script on more than 3 servers runs on the first one first.",
			Params: []Param{
				factFileParam("The attached script."),
				serversParam,
				{Name: "interpreter", Type: String, Desc: "sh, bash, dash, ash, zsh, python3 or perl (Windows: powershell, pwsh or cmd). Default: from the #! line or the file extension."},
				{Name: "args", Type: Strings, Desc: "Arguments of the script."},
				rootParam,
			},
			Risk:     risk.Medium,
			Describe: describeBy(func() string { return i18n.Tr("运行脚本附件 %s，服务器 %s") }),
			Prepare:  factPrepareRun,
			Run:      factRun,
			Covers:   []string{"files:run"},
		},
		{
			Domain: "file", Op: "pipe",
			Summary: "Feed an attachment to the standard input of a command on one or more servers without leaving a file there, e.g. `mysql mydb`, `psql -f -`, `kubectl apply -f -`, `crontab -` or `zcat | mysql`. The command is rated as written; a file fed to a shell or interpreter is rated as a script. The command is shown and audited as written: never put passwords or keys in it.",
			Params: []Param{
				factFileParam("The attachment sent to the command's stdin."),
				serversParam,
				{Name: "command", Type: String, Required: true, Desc: "The command line that reads the file from its standard input."},
				rootParam,
			},
			Risk:     risk.Medium,
			Describe: describeBy(func() string { return i18n.Tr("把附件 %s 送进命令，服务器 %s") }),
			Prepare:  factPreparePipe,
			Run:      factPipe,
			Covers:   []string{"files:pipe"},
		},
		{
			Domain: "file", Op: "deploy_config",
			Summary: "Install a service configuration file safely: upload under a temporary name, back up the old file, check the new one with the service's own checker (nginx -t, sshd -t, visudo -cf, named-checkconf …), replace atomically, reload the service, and put the old file back if the check or the reload fails. You only choose the configuration type; the check and reload commands come from the application. With an unknown type the file is only uploaded and the result says it was not validated. On Windows servers the types are sshd (C:\\ProgramData\\ssh\\sshd_config, checked with sshd -t) and iis (web.config, applicationHost.config: well-formed XML); the file is backed up, checked and replaced, but the service is not restarted, and Windows and Linux servers need separate calls. Always high risk.",
			Params: []Param{
				factFileParam("The attachment holding the new configuration."),
				serversParam,
				{Name: "remote_path", Type: String, Required: true, Desc: "Absolute path of the configuration file on the server, e.g. /etc/nginx/nginx.conf or C:\\ProgramData\\ssh\\sshd_config."},
				{Name: "config_type", Type: Enum, Enum: typeNames, Desc: "The kind of configuration; default: guessed from remote_path."},
				rootParam,
			},
			Risk:     risk.High,
			Describe: describeBy(func() string { return i18n.Tr("部署配置附件 %s 到 %s") }),
			Prepare:  factPrepareDeploy,
			Run:      factDeploy,
			Covers:   []string{"files:deploy_config"},
		},
	}
}
