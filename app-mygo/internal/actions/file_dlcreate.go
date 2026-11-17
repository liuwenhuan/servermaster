package actions

// Phase 4 of the file attachments: fetching a file from servers (file.download) and files the assistant writes
// (file.create). See spec/design/assistant-files.md 3.5 and 5.2.
//
//   - file.download never lets the assistant name a place on this machine: the user picks it in the save dialog
//     (save_to = "@save"), or the file goes to the download folder of the settings, one sub-folder per server.
//     Private keys and credential files are refused, a size limit applies, and the SHA-256 on the server and on this
//     machine must match (transfer.Download).
//   - file.create keeps what the assistant wrote in the conversation as a generated attachment (memory only) and
//     tells the interface to show a card for it. It can then be uploaded or deployed like any attachment.

import (
	"context"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

// DownloadDirSetting is the setting that names the folder fetched files go to when the user does not choose a place.
const DownloadDirSetting = "files.download_dir"

const (
	dlcDefaultDir = "~/Downloads/ServerMaster"
	dlcBigBytes   = 50 << 20 // a download this big is high risk
	dlcMaxCreate  = 2 << 20  // the most text file.create accepts
)

func init() {
	RegisterSetting(Setting{Key: DownloadDirSetting, Label: i18n.Tr("取回文件的下载目录"), Type: String, Default: dlcDefaultDir,
		Desc:       "Folder on this computer that files fetched from servers go to when the user does not choose a place; each server gets a sub-folder. Not changeable by the assistant.",
		AIWritable: false})
	register(dlcActions)
}

// dlcProbe looks at a file on a server before it is fetched: its size and its first bytes. Tests replace it.
var dlcProbe = func(ctx context.Context, rem transfer.Remote, p string, root bool) (int64, []byte, error) {
	sc := "P=" + remote.Quote(p) + "\n" +
		`if [ ! -f "$P" ]; then echo nofile; exit 0; fi
if [ ! -r "$P" ]; then echo noread; exit 0; fi
echo "size $(wc -c < "$P" | tr -d ' ')"
head -c 2048 -- "$P"
`
	res, err := rem.Exec(ctx, "sh -s", []byte(sc), root)
	if err != nil {
		return 0, nil, err
	}
	line, rest, _ := strings.Cut(string(res.Stdout), "\n")
	switch {
	case line == "nofile":
		return 0, nil, errors.New("not a regular file on the server")
	case line == "noread":
		return 0, nil, errors.New("not readable by the login user")
	case !strings.HasPrefix(line, "size "):
		return 0, nil, fmt.Errorf("cannot look at the file (exit %d): %s", res.ExitCode, strings.TrimSpace(string(res.Stderr)))
	}
	n, _ := strconv.ParseInt(strings.TrimPrefix(line, "size "), 10, 64)
	return n, []byte(rest), nil
}

type dlcState struct {
	targets []opsTarget
	remote  string
	root    bool
	max     int64
	size    int64
	save    bool                // the user picks the place (save_to given)
	links   map[string]linkView // server id -> where remote_path really ends (symbolic links)
}

func dlcLimits(ctx context.Context, e *Env) files.Limits {
	if e == nil || e.Core == nil || e.Core.Store == nil {
		return files.DefaultLimits()
	}
	return files.LimitsFrom(func(k string) string { return e.Core.Store.Setting(ctx, k, "") })
}

// dlcDir is the folder of the settings that fetched files go to ("~" is this user's home).
func dlcDir(ctx context.Context, e *Env) string {
	d := dlcDefaultDir
	if e != nil && e.Core != nil && e.Core.Store != nil {
		if s := strings.TrimSpace(e.Core.Store.Setting(ctx, DownloadDirSetting, "")); s != "" {
			d = s
		}
	}
	if d == "~" || strings.HasPrefix(d, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			d = filepath.Join(h, strings.TrimPrefix(d, "~"))
		}
	}
	return filepath.Clean(d)
}

func dlcPrepare(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	ci := callFrom(ctx)
	rp := strings.TrimSpace(a.Str("remote_path"))
	if rp == "" || strings.ContainsAny(rp, "\x00\r\n") || strings.HasSuffix(rp, "/") {
		return nil, fail("bad_args", ErrBadArgs, "remote_path must be the absolute path of one file on the server")
	}
	// private keys and credential files are never fetched (by name here, by content below)
	if why, bad := files.CheckHardDeny(rp, nil); bad {
		return nil, factDenied("%s is not fetched: %s", pathpkg.Base(rp), why)
	}
	targets, err := opsServers(ctx, e, a.Strings("servers"), false)
	if err != nil {
		return nil, err
	}
	st := &dlcState{targets: targets, remote: rp, root: a.Bool("root"), save: a.Has("save_to")}
	st.max = dlcLimits(ctx, e).MaxFile
	type probed struct {
		size int64
		head []byte
		lv   linkView
	}
	ids := make([]string, len(targets))
	byID := map[string]opsTarget{}
	for i, t := range targets {
		ids[i] = t.ID
		byID[t.ID] = t
	}
	st.links = map[string]linkView{}
	out := transfer.Each(ctx, ids, 3, func(ctx context.Context, id string) (probed, error) {
		t := byID[id]
		// where the path really ends: a link with an innocent name must not lead to a key or a system file
		lv, err := factLink(ctx, e, t, rp, st.root)
		if err != nil {
			return probed{}, err
		}
		if lv.Unknown {
			return probed{lv: lv}, nil
		}
		if why, bad := files.CheckHardDeny(lv.effective(), nil); bad {
			return probed{lv: lv}, factDenied("%s", fmt.Sprintf(i18n.Tr("%s 上的 %s 指向 %s，不取回：%s"), t.Alias, rp, pathpkg.Base(lv.effective()), why))
		}
		if t.Server.OSFamily == "windows" {
			return probed{lv: lv}, nil // not looked at beforehand
		}
		rem, err := factRemote(ctx, e, id)
		if err != nil {
			return probed{}, err
		}
		n, head, err := dlcProbe(ctx, rem, lv.effective(), st.root)
		if err != nil {
			return probed{}, fmt.Errorf("%s: %s: %w", t.Alias, rp, err)
		}
		return probed{n, head, lv}, nil
	})
	for i, o := range out {
		if o.Err != nil {
			var ce *Error
			if errors.As(o.Err, &ce) {
				return nil, o.Err
			}
			return nil, fail("bad_args", ErrBadArgs, "%v", o.Err)
		}
		st.links[ids[i]] = o.Value.lv
		if o.Value.lv.Unknown {
			// content cannot be checked against the real name: nothing is fetched on a guess
			return nil, factDenied("%s", fmt.Sprintf(i18n.Tr("无法确认 %s 上的 %s 是否经过符号链接（%s），不取回"), byID[ids[i]].Alias, rp, o.Value.lv.Why))
		}
		for _, n := range []string{rp, o.Value.lv.effective()} {
			if why, bad := files.CheckHardDeny(n, o.Value.head); bad {
				return nil, factDenied("%s is not fetched: %s", pathpkg.Base(n), why)
			}
		}
		if st.max > 0 && o.Value.size > st.max {
			return nil, fail("bad_args", ErrBadArgs, "%s is %s, over the limit of %s (the user can raise files.max_file_mb)", pathpkg.Base(rp), factSize(o.Value.size), factSize(st.max))
		}
		st.size = max(st.size, o.Value.size)
	}
	lvl := risk.Medium
	var notes []string
	p := &Preview{Kind: "download", Targets: factAliases(targets), RemotePath: rp, Root: st.root,
		Files: []PreviewFile{{Name: files.DisplayName(pathpkg.Base(rp)), Size: st.size}}}
	for _, t := range targets {
		lv := st.links[t.ID]
		if lv.risk(t.Server.OSFamily == "windows", false) == risk.High {
			lvl = risk.High
			p.PathRisk = "high"
		}
		notes = append(notes, lv.notes(t.Alias, true)...)
	}
	if p.PathRisk == "high" {
		notes = append(notes, i18n.Tr("文件在系统目录"))
	}
	if st.size >= dlcBigBytes {
		lvl = risk.High
		notes = append(notes, fmt.Sprintf(i18n.Tr("文件较大（%s）"), factSize(st.size)))
	}
	if st.root {
		lvl = risk.High
		notes = append(notes, i18n.Tr("以 root 身份读取"))
	}
	where := ""
	if st.save {
		where = fileShown(a.Str("save_to"))
	} else {
		where = filepath.Join(dlcDir(ctx, e), "<"+i18n.Tr("主机")+">")
	}
	notes = append(notes, i18n.Tr("保存位置：")+where)
	p.Notes = notes
	factNotes(p, ci)
	shownPath := rp
	if !factDiffer(st.links) {
		shownPath = st.links[targets[0].ID].shownRead()
	} else {
		for _, t := range targets {
			if lv := st.links[t.ID]; lv.Linked {
				shownPath += fmt.Sprintf(i18n.Tr("（%s 上经符号链接，实际读取 %s）"), t.Alias, lv.Real)
			}
		}
	}
	p.Describe = fmt.Sprintf(i18n.Tr("把 %s 上的 %s（%s）取回到本机，保存到 %s"), serverText(p.Targets), shownPath, factSize(st.size), where)
	return &Prepared{Level: lvl, Preview: p, State: st}, nil
}

// dlcDest is where the file of one server goes on this machine. saved is what the model may be told about it.
func (st *dlcState) dest(ctx context.Context, e *Env, t opsTarget, chosen string, overwrite bool) (local, saved string, err error) {
	name := files.RemoteName(pathpkg.Base(strings.ReplaceAll(st.remote, `\`, "/")))
	if chosen != "" {
		local, saved = chosen, filepath.Base(chosen)
		if len(st.targets) > 1 { // one sub-folder per server next to the chosen file
			sub := files.RemoteName(t.Alias)
			local = filepath.Join(filepath.Dir(chosen), sub, filepath.Base(chosen))
			saved = sub + "/" + filepath.Base(chosen)
		}
		if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
			return "", "", err
		}
		if fi, err := os.Lstat(local); err == nil {
			if !fi.Mode().IsRegular() {
				return "", "", fail("bad_args", ErrBadArgs, "%s exists and is not a plain file", filepath.Base(local))
			}
			if !overwrite {
				return "", "", fail("bad_args", ErrBadArgs, "%s exists (set overwrite to replace it)", filepath.Base(local))
			}
		}
		return local, saved, nil
	}
	dir := filepath.Join(dlcDir(ctx, e), files.RemoteName(t.Alias))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	local = filepath.Join(dir, name)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 1; ; i++ { // never replace what is there
		if _, err := os.Lstat(local); os.IsNotExist(err) {
			break
		}
		if i > 999 {
			return "", "", fail("exec_failed", ErrBadArgs, "too many files named %s in %s", name, dir)
		}
		local = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
	return local, dlcShorten(local), nil
}

// dlcShorten writes this user's home as "~", so the model learns no user name.
func dlcShorten(p string) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" && strings.HasPrefix(p, h+string(filepath.Separator)) {
		return "~" + filepath.ToSlash(strings.TrimPrefix(p, h))
	}
	return filepath.ToSlash(p)
}

func dlcRun(ctx context.Context, e *Env, a Args) (Result, error) {
	st, ok := preparedState(ctx).(*dlcState)
	if !ok {
		p, err := dlcPrepare(ctx, e, a)
		if err != nil {
			return Result{}, err
		}
		st = p.State.(*dlcState)
	}
	ci := callFrom(ctx)
	chosen := a.Str("save_to")
	overwrite := a.Bool("overwrite")
	base := files.DisplayName(pathpkg.Base(st.remote))
	entries, _ := factFan(ctx, st.targets, false, factTracked("download", base, func(ctx context.Context, t opsTarget, prog func(transfer.Progress)) factEntry {
		rem, err := factRemote(ctx, e, t.ID)
		if err != nil {
			return factFail(t, err)
		}
		local, saved, err := st.dest(ctx, e, t, chosen, overwrite)
		if err != nil {
			return factFail(t, err)
		}
		from, err := factRecheckLink(ctx, e, t, st.links[t.ID], st.root)
		if err != nil {
			return factFail(t, err)
		}
		r, err := factOps.Download(ctx, rem, from, local, transfer.DownloadOptions{MaxBytes: st.max, Root: st.root, Progress: prog})
		if err != nil {
			return factFail(t, err)
		}
		ci.notify(fmt.Sprintf(i18n.Tr("已把 %s 上的 %s 保存到 %s"), t.Alias, base, r.LocalPath))
		return factEntry{Server: t.Alias, Status: "ok", Path: saved, SHA256: r.SHA256, Bytes: r.Bytes}
	}))
	return factResult(fmt.Sprintf(i18n.Tr("取回 %s"), base), entries, st.targets, false, false), nil
}

// ---- file.create

// dlcSecretWarning says how many things in a text look like passwords or keys (0: none).
func dlcSecretWarning(name, text string) int {
	n := 0
	if rules, err := redact.Default(); err == nil {
		out, _ := rules.NewSession(nil).Redact(text)
		n = strings.Count(out, "‹SECRET_")
	}
	if _, bad := files.CheckHardDeny(name, []byte(text)); bad && n == 0 {
		n = 1
	}
	return n
}

func dlcPreview(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 24 {
		lines = append(lines[:24], "…")
	}
	s := strings.Join(lines, "\n")
	if r := []rune(s); len(r) > 1600 {
		s = string(r[:1600]) + "…"
	}
	return s
}

func dlcCreate(ctx context.Context, e *Env, a Args) (Result, error) {
	ci := callFrom(ctx)
	set := ci.fileSet(e)
	if set == nil {
		return Result{}, fail("bad_args", ErrBadArgs, "there is no conversation to keep a generated file in")
	}
	name := strings.TrimSpace(a.Str("name"))
	text := a.Str("content")
	switch {
	case name == "":
		return Result{}, fail("bad_args", ErrBadArgs, "name is empty")
	case text == "":
		return Result{}, fail("bad_args", ErrBadArgs, "content is empty")
	case len(text) > dlcMaxCreate:
		return Result{}, fail("bad_args", ErrBadArgs, "content is %s, over the limit of %s", factSize(int64(len(text))), factSize(dlcMaxCreate))
	case !utf8.ValidString(text) || strings.ContainsRune(text, 0):
		return Result{}, fail("bad_args", ErrBadArgs, "content must be UTF-8 text")
	}
	att, err := set.AddGenerated(name, []byte(text))
	if err != nil {
		return Result{}, factErr(err)
	}
	if ci.caller.Progress != nil {
		ci.caller.Progress(Progress{Gen: &GenFile{ID: att.ID, Name: att.Name, Size: att.Size, Preview: dlcPreview(text)}})
	}
	data := map[string]any{"id": att.ID, "name": att.Name, "size": att.Size, "sha12": att.Short(), "kind": string(att.Kind),
		"next": "the user can preview and save it; upload it with file.upload, or install a service configuration with file.deploy_config, using this id"}
	sum := fmt.Sprintf(i18n.Tr("已生成 %s（%s），在对话里可预览、保存或上传"), att.Name, factSize(att.Size))
	if n := dlcSecretWarning(att.Name, text); n > 0 {
		ci.notify(fmt.Sprintf(i18n.Tr("提示：生成的 %s 里有 %d 处像密码或密钥的内容，保存或上传前请确认"), att.Name, n))
		data["warning"] = "the text contains something that looks like a password or key; do not put real secrets in generated files, use placeholders and tell the user"
	}
	return Result{Summary: sum, Data: data}, nil
}

func dlcActions() []Action {
	return []Action{
		{
			Domain: "file", Op: "download",
			Summary: "Fetch a file from one or more servers to the user's computer. You never choose the place: pass save_to \"@save\" and the user picks the location in a save dialog (with several servers, each gets its own sub-folder next to it), or omit save_to and the file goes to the user's download folder, in a sub-folder per server. Private keys and credential files are refused; the size limit is the one for attachments; the SHA-256 on the server and on the computer must match. Only the file name is returned, never a folder of the computer. A system folder, a big file or root are high risk.",
			Params: []Param{
				{Name: "servers", Type: Strings, Required: true, Desc: "Server aliases."},
				{Name: "remote_path", Type: String, Required: true, Desc: "Absolute path of the file on the server."},
				{Name: "save_to", Type: FileRef, FileOut: true, Suggest: "$remote_path", Desc: "Pass \"@save\" to let the user choose where to save. Omit it to use the download folder."},
				{Name: "overwrite", Type: Bool, Desc: "Replace an existing file (set automatically for a place the user chose in the dialog)."},
				{Name: "root", Type: Bool, Desc: "Read the file as root (through sudo). Raises the risk."},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("取回 %s 上的 %s"), serverText(a.Strings("servers")), a.Str("remote_path"))
			},
			Prepare: dlcPrepare,
			Run:     dlcRun,
			Covers:  []string{"files:download"},
		},
		{
			Domain: "file", Op: "create",
			Summary: "Write a text file (for example a new nginx.conf) and keep it in the conversation as a generated attachment with an id: the user sees a preview card and can save it to their computer or upload it. Then use its id with file.upload, or file.deploy_config for a service configuration. The text lives in memory only. Do not put real passwords or keys in it. At most 2 MB.",
			Params: []Param{
				{Name: "name", Type: String, Required: true, Desc: "File name, e.g. nginx.conf (no folder)."},
				{Name: "content", Type: String, Required: true, NoAudit: true, Desc: "The whole text of the file, UTF-8."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("生成文件 %s（%d 字节）"), a.Str("name"), len(a.Str("content")))
			},
			Run:    dlcCreate,
			Covers: []string{"files:create"},
		},
	}
}
