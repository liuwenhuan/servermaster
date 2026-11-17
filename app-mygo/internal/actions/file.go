package actions

// The file domain: what the assistant (and MCP, the CLI) can do with the files a user attached to a conversation.
// Attachments are named by id; this package never gives a model a local path, and the text it reads from a file goes
// through the caller's Redact first. See spec/design/assistant-files.md and assistant-files-contract.md.
//
// Here: list, inspect, peek (read-only) and diff. The actions that change servers are in file_xfer.go.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/transfer"
)

func init() { register(fileReadActions) }

// factFileParam is the attachment parameter of the file actions.
func factFileParam(desc string) Param {
	return Param{Name: "file", Type: FileRef, Keep: true, Required: true, Desc: desc}
}

// factDenied is the error of something the user has not allowed (a read level, a protected file).
func factDenied(format string, a ...any) error {
	return fail("not_permitted", ErrNotAllowed, format, a...)
}

// factErr turns an error of the files package into a call error.
func factErr(err error) error {
	switch {
	case errors.Is(err, files.ErrHardDeny), errors.Is(err, files.ErrLevel):
		return &Error{Code: "not_permitted", Err: errors.New(files.Message(err))}
	case errors.Is(err, files.ErrChanged):
		return &Error{Code: "changed", Err: err}
	case errors.Is(err, files.ErrStale), errors.Is(err, files.ErrNoSuchAttachment), errors.Is(err, files.ErrTooLarge):
		return &Error{Code: "bad_args", Err: errors.New(files.Message(err))}
	}
	return err
}

func factSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// factName is what the approval texts call an attachment: its name and the first 12 characters of its hash.
func factName(att files.Attachment) string {
	if att.SHA256 == "" {
		return att.Name
	}
	return fmt.Sprintf("%s [%s]", att.Name, att.Short())
}

// factAttachmentOnly resolves the attachment of a call and returns a Prepared with a small Preview (read-only actions).
func factReadPrepare(kind string) func(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	return func(ctx context.Context, e *Env, a Args) (*Prepared, error) {
		ci := callFrom(ctx)
		att, set, err := ci.attachment(e, a.Str("file"))
		if err != nil {
			return nil, err
		}
		pf := PreviewFile{ID: att.ID, Name: att.Name, Size: att.Size, SHA256: att.SHA256, Sha12: att.Short(), Kind: string(att.Kind), Generated: att.Generated}
		return &Prepared{Level: risk.Low, Preview: &Preview{Kind: kind, Files: []PreviewFile{pf}, External: externalSource(ci.caller)}, State: &factState{att: att, set: set}}, nil
	}
}

func fileReadActions() []Action {
	stateOf := func(ctx context.Context, e *Env, a Args, kind string) (*factState, error) {
		if st, ok := preparedState(ctx).(*factState); ok {
			return st, nil
		}
		p, err := factReadPrepare(kind)(ctx, e, a)
		if err != nil {
			return nil, err
		}
		return p.State.(*factState), nil
	}
	return []Action{
		{
			Domain: "file", Op: "list",
			Summary: "List the files the user attached to this conversation: id, name, size, kind, SHA-256 prefix, the read level the user allowed (L0 name only, L1 structure summary, L2 sampled lines, L3 whole text), whether the attachment is still valid, and whether it is protected (a key or credential file whose content is never sent to you).",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("列出对话里的附件")
			},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				set := callFrom(ctx).fileSet(e)
				out := []map[string]any{}
				if set != nil {
					for _, att := range set.List() {
						out = append(out, att.ModelView())
					}
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 个附件"), len(out)), Data: map[string]any{"attachments": out}}, nil
			},
		},
		{
			Domain: "file", Op: "inspect",
			Summary: "Read the structure summary (level L1) of an attachment, parsed on the user's machine: lines, encoding and CRLF of text; columns and row count of CSV; top-level keys of JSON/YAML; the file list of an archive (with unsafe members flagged); time range and level counts of a log. It contains no file content.",
			Params:  []Param{factFileParam("The attachment to inspect.")},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看附件 %s 的结构摘要"), a.Str("file"))
			},
			Prepare: factReadPrepare("inspect"),
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				st, err := stateOf(ctx, e, a, "inspect")
				if err != nil {
					return Result{}, err
				}
				sum, err := st.set.Inspect(st.att.ID)
				if err != nil {
					return Result{}, factErr(err)
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%s 的结构摘要"), st.att.Name), Data: factSummaryData(st.att, sum)}, nil
			},
			Covers: []string{"files:inspect"},
		},
		{
			Domain: "file", Op: "peek",
			Summary: "Read text from an attachment: the first `head` lines, the last `tail` lines and lines that contain any of the `grep` keywords (with `context` lines around them), or the whole text with `full`. Works only on files the user allowed you to read (level L2 or L3 shown by file.list); a protected file is never readable. The text is redacted before you see it, and the user is told how many lines were sent to you.",
			Params: []Param{
				factFileParam("The attachment to read."),
				{Name: "head", Type: Int, Desc: "Lines from the start (default 20 when nothing else is asked)."},
				{Name: "tail", Type: Int, Desc: "Lines from the end."},
				{Name: "grep", Type: Strings, Desc: "Case-insensitive keywords: the matching lines are returned with their line numbers."},
				{Name: "context", Type: Int, Desc: "Lines before and after each match (0-5)."},
				{Name: "full", Type: Bool, Desc: "The whole text (needs level L3 and a file of at most 48 KB)."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("读取附件 %s 的文本"), a.Str("file"))
			},
			Prepare: factReadPrepare("peek"),
			Run:     filePeek(stateOf),
			Covers:  []string{"files:peek"},
		},
		{
			Domain: "file", Op: "diff",
			Summary: "Compare an attachment with a text file on a server. The server's file is fetched to the user's machine (at most 2 MB), compared there, and only a summary of the differences comes back (line counts and the first changed lines, redacted; the changed lines only when the user allowed reading the attachment at level L2 or higher). Protected files (keys, credentials) are never compared.",
			Params: []Param{
				factFileParam("The local file to compare."),
				{Name: "server", Type: String, Required: true, Desc: "Server alias."},
				{Name: "remote_path", Type: String, Required: true, Desc: "Absolute path of the file on the server."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把附件 %s 与 %s 上的 %s 比较"), a.Str("file"), a.Str("server"), a.Str("remote_path"))
			},
			Prepare: func(ctx context.Context, e *Env, a Args) (*Prepared, error) {
				p, err := factReadPrepare("diff")(ctx, e, a)
				if err != nil {
					return nil, err
				}
				p.Preview.Targets = []string{a.Str("server")}
				p.Preview.RemotePath = a.Str("remote_path")
				return p, nil
			},
			Run:    fileDiff(stateOf),
			Covers: []string{"files:diff"},
		},
	}
}

// ---- inspect

func factSummaryData(att files.Attachment, s files.Summary) map[string]any {
	m := map[string]any{"id": att.ID, "name": att.Name, "kind": string(s.Kind), "size": att.Size}
	set := func(k string, v any, ok bool) {
		if ok {
			m[k] = v
		}
	}
	set("lines", s.Lines, s.Lines > 0)
	set("encoding", s.Encoding, s.Encoding != "")
	set("crlf", true, s.CRLF)
	set("columns", s.Columns, len(s.Columns) > 0)
	set("rows", s.Rows, s.Rows > 0)
	set("keys", s.Keys, len(s.Keys) > 0)
	set("items", s.Items, s.Items > 0)
	if len(s.Entries) > 0 {
		type ent struct {
			Name string `json:"name"`
			Size int64  `json:"size,omitempty"`
			Dir  bool   `json:"dir,omitempty"`
		}
		var es []ent
		for i, x := range s.Entries {
			if i == 100 {
				break
			}
			es = append(es, ent{x.Name, x.Size, x.Dir})
		}
		m["entries"] = es
		m["entries_total"] = max(s.EntriesTotal, len(s.Entries))
	}
	set("unsafe_members", s.Unsafe, len(s.Unsafe) > 0)
	set("time_from", s.TimeFrom.Format(time.RFC3339), !s.TimeFrom.IsZero())
	set("time_to", s.TimeTo.Format(time.RFC3339), !s.TimeTo.IsZero())
	set("levels", s.Levels, len(s.Levels) > 0)
	set("notes", s.Notes, len(s.Notes) > 0)
	return m
}

// ---- peek

func filePeek(stateOf func(context.Context, *Env, Args, string) (*factState, error)) func(ctx context.Context, e *Env, a Args) (Result, error) {
	return func(ctx context.Context, e *Env, a Args) (Result, error) {
		ci := callFrom(ctx)
		red, ok := ci.redactFor()
		if !ok {
			return Result{}, factDenied("file text cannot be read here: there is no redaction for it")
		}
		st, err := stateOf(ctx, e, a, "peek")
		if err != nil {
			return Result{}, err
		}
		att := st.att
		if att.HardDeny {
			return Result{}, factDenied("%s is a protected file (key or credential): its content is never sent to you", att.Name)
		}
		var p files.Peeked
		if a.Bool("full") {
			if att.Level < files.L3 {
				return Result{}, factDenied("the user allowed reading %s only up to %s; ask them to allow the whole text", att.Name, att.Level)
			}
			p, err = st.set.Full(att.ID, 48<<10)
		} else {
			if att.Level < files.L2 {
				return Result{}, factDenied("the user has not allowed you to read the text of %s (level %s); use file.inspect, or ask them to allow reading", att.Name, att.Level)
			}
			o := files.PeekOptions{Head: a.Int("head"), Tail: a.Int("tail"), Grep: a.Strings("grep"), Context: min(max(a.Int("context"), 0), 5), MaxBytes: 32 << 10}
			p, err = st.set.Peek(att.ID, o)
		}
		if err != nil {
			if errors.Is(err, files.ErrTooLarge) {
				return Result{}, fail("bad_args", ErrBadArgs, "%s is too large to read whole: use head, tail or grep", att.Name)
			}
			return Result{}, factErr(err)
		}
		text := red(p.Text)
		sum := fmt.Sprintf(i18n.Tr("已把 %s 的 %d 行发给模型"), att.Name, p.Lines)
		if ci.caller.Source != "assistant" {
			sum = fmt.Sprintf(i18n.Tr("已读取 %s 的 %d 行"), att.Name, p.Lines)
		}
		if ci.caller.Source == "assistant" {
			ci.notify(sum)
		}
		return Result{Summary: sum, Content: true, Data: map[string]any{"name": att.Name, "lines": p.Lines, "truncated": p.Truncated, "text": text}}, nil
	}
}

// ---- diff

const (
	factDiffMax   = 2 << 20 // bytes fetched from the server and compared
	factDiffCells = 6 << 20 // size of the line-by-line comparison table
)

func fileDiff(stateOf func(context.Context, *Env, Args, string) (*factState, error)) func(ctx context.Context, e *Env, a Args) (Result, error) {
	return func(ctx context.Context, e *Env, a Args) (Result, error) {
		ci := callFrom(ctx)
		red, ok := ci.redactFor()
		if !ok {
			return Result{}, factDenied("file text cannot be read here: there is no redaction for it")
		}
		st, err := stateOf(ctx, e, a, "diff")
		if err != nil {
			return Result{}, err
		}
		att := st.att
		if att.HardDeny {
			return Result{}, factDenied("%s is a protected file (key or credential): it is never compared", att.Name)
		}
		if att.Kind == files.KindDir {
			return Result{}, fail("bad_args", ErrBadArgs, "diff compares a file, not a folder")
		}
		rp := strings.TrimSpace(a.Str("remote_path"))
		if !strings.HasPrefix(rp, "/") && !factWinAbs(rp) || strings.ContainsAny(rp, "\x00\r\n") {
			return Result{}, fail("bad_args", ErrBadArgs, "remote_path must be an absolute path")
		}
		targets, err := opsServers(ctx, e, []string{a.Str("server")}, false)
		if err != nil {
			return Result{}, err
		}
		// where the path really ends: the never-fetch rules and the key-list rule apply to the literal name and the real one
		lv, err := factLink(ctx, e, targets[0], rp, false)
		if err != nil {
			return Result{}, err
		}
		if lv.Unknown {
			return Result{}, factDenied("%s", fmt.Sprintf(i18n.Tr("无法确认 %s 上的 %s 是否经过符号链接（%s），不比较它"), targets[0].Alias, rp, lv.Why))
		}
		for _, n := range []string{lv.Literal, lv.Real} {
			if why, denied := files.CheckHardDeny(n, nil); denied {
				return Result{}, factDenied("%s on the server is a protected file (%s): it is never compared", filepath.Base(n), why)
			}
		}
		local, err := factReadText(st, factDiffMax)
		if err != nil {
			return Result{}, err
		}
		tmp, err := os.MkdirTemp("", "vpsm-diff-")
		if err != nil {
			return Result{}, err
		}
		defer os.RemoveAll(tmp)
		rem, err := factRemote(ctx, e, targets[0].ID)
		if err != nil {
			return Result{}, err
		}
		got, err := factOps.Download(ctx, rem, lv.Real, filepath.Join(tmp, "remote"), transfer.DownloadOptions{MaxBytes: factDiffMax})
		if err != nil {
			return Result{}, fmt.Errorf("fetch %s from %s: %w", rp, targets[0].Alias, err)
		}
		raw, err := os.ReadFile(got.LocalPath)
		if err != nil {
			return Result{}, err
		}
		for _, n := range []string{lv.Literal, lv.Real} {
			if why, denied := files.CheckHardDeny(n, raw); denied {
				return Result{}, factDenied("%s on the server is a protected file (%s): it is never compared", filepath.Base(n), why)
			}
		}
		if !utf8.Valid(raw) || strings.IndexByte(string(raw), 0) >= 0 {
			return Result{}, fail("bad_args", ErrBadArgs, "the file on the server is not text")
		}
		same := string(raw) == local
		if kind := files.KeyListKind(lv.Real); kind != "" || files.KeyListKind(lv.Literal) != "" {
			if kind == "" {
				kind = files.KeyListKind(lv.Literal)
			}
			return fileDiffKeyList(targets[0].Alias, lv, kind, local, raw, same), nil
		}
		data := map[string]any{"server": targets[0].Alias, "remote_path": rp, "identical": same, "local_sha256": att.Short(), "remote_sha256": got.SHA256[:min(12, len(got.SHA256))]}
		if lv.Linked && lv.Real != lv.Literal {
			data["remote_path_real"] = lv.Real // the file read is behind a symbolic link
		}
		if same {
			return Result{Summary: fmt.Sprintf(i18n.Tr("%s 与 %s 上的文件完全相同"), att.Name, targets[0].Alias), Data: data}, nil
		}
		d := factLineDiff(factLines(local), factLines(string(raw)))
		data["lines_local"], data["lines_remote"] = d.nLocal, d.nRemote
		data["lines_only_local"], data["lines_only_remote"] = d.removed, d.added
		data["too_different"] = d.tooBig
		sum := fmt.Sprintf(i18n.Tr("%s 与 %s 上的文件不同：本机多 %d 行，服务器多 %d 行"), att.Name, targets[0].Alias, d.removed, d.added)
		res := Result{Summary: sum, Data: data}
		if att.Level >= files.L2 && !d.tooBig {
			// "-" lines only in the attachment, "+" lines only on the server
			var hunks []map[string]any
			for _, h := range d.hunks {
				if len(hunks) == 20 {
					data["more_hunks"] = true
					break
				}
				hunks = append(hunks, map[string]any{"local_line": h.local, "remote_line": h.remote, "diff": red(strings.Join(h.lines, "\n"))})
			}
			data["differences"] = hunks
			res.Content = true
		} else if att.Level < files.L2 {
			data["note"] = "the user has not allowed reading this file, so only counts are given"
		}
		return res, nil
	}
}

func factWinAbs(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') || strings.HasPrefix(p, `\\`)
}

// factReadText reads the text of an attachment (at most max bytes) for a local comparison.
func factReadText(st *factState, max int64) (string, error) {
	var b []byte
	if st.att.Generated {
		c, err := st.set.Content(st.att.ID)
		if err != nil {
			return "", factErr(err)
		}
		b = c
	} else {
		p, err := st.set.PathFor(st.att.ID)
		if err != nil {
			return "", factErr(err)
		}
		f, err := os.Open(p)
		if err != nil {
			return "", err
		}
		defer f.Close()
		buf := make([]byte, max+1)
		n, _ := f.Read(buf)
		b = buf[:n]
	}
	if int64(len(b)) > max {
		return "", fail("bad_args", ErrBadArgs, "%s is larger than %s: it cannot be compared", st.att.Name, factSize(max))
	}
	if !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return "", fail("bad_args", ErrBadArgs, "%s is not text", st.att.Name)
	}
	return string(b), nil
}

func factLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

type factHunk struct {
	local, remote int // first line numbers (1-based) in the attachment and in the server's file
	lines         []string
}

type factDiffResult struct {
	nLocal, nRemote int
	removed, added  int // lines only in the attachment, lines only on the server
	hunks           []factHunk
	tooBig          bool
}

// factLineDiff compares two texts by lines (longest common subsequence after cutting the common start and end).
func factLineDiff(a, b []string) factDiffResult {
	r := factDiffResult{nLocal: len(a), nRemote: len(b)}
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if (len(ma)+1)*(len(mb)+1) > factDiffCells {
		r.tooBig = true
		r.removed, r.added = len(ma), len(mb)
		return r
	}
	// table of LCS lengths
	w := len(mb) + 1
	t := make([]int32, (len(ma)+1)*w)
	for i := len(ma) - 1; i >= 0; i-- {
		for j := len(mb) - 1; j >= 0; j-- {
			if ma[i] == mb[j] {
				t[i*w+j] = t[(i+1)*w+j+1] + 1
			} else {
				t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
			}
		}
	}
	var cur *factHunk
	flush := func() {
		if cur != nil {
			r.hunks = append(r.hunks, *cur)
			cur = nil
		}
	}
	i, j := 0, 0
	add := func(prefix, line string) {
		if cur == nil {
			cur = &factHunk{local: pre + i + 1, remote: pre + j + 1}
		}
		if len(cur.lines) < 40 {
			cur.lines = append(cur.lines, prefix+line)
		}
	}
	for i < len(ma) || j < len(mb) {
		switch {
		case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
			flush()
			i++
			j++
		case j < len(mb) && (i == len(ma) || t[i*w+j+1] >= t[(i+1)*w+j]):
			add("+ ", mb[j])
			r.added++
			j++
		default:
			add("- ", ma[i])
			r.removed++
			i++
		}
	}
	flush()
	return r
}

// fileDiffKeyList compares an authorized_keys or known_hosts file of a server with the attachment by key fingerprint.
// The assistant never gets a line of it: no comment, option or host name, only counts and SHA-256 fingerprints.
func fileDiffKeyList(alias string, lv linkView, kind, local string, raw []byte, same bool) Result {
	r := files.SummarizeKeyList(kind, raw)
	l := files.SummarizeKeyList(kind, []byte(local))
	data := map[string]any{"server": alias, "remote_path": lv.Literal, "kind": kind, "identical": same, "remote": r.Data(),
		"note": "this is a key list: only counts and fingerprints are given (read level L1), never its lines, comments or host names"}
	if lv.Linked && lv.Real != lv.Literal {
		data["remote_path_real"] = lv.Real
	}
	for k, v := range files.DiffFingerprints(l, r) {
		data[k] = v
	}
	sum := fmt.Sprintf(i18n.Tr("%s 上的 %s 有 %d 条密钥（只给数量和指纹）"), alias, filepath.Base(lv.Literal), r.Entries)
	if same {
		sum = fmt.Sprintf(i18n.Tr("附件与 %s 上的 %s 完全相同"), alias, filepath.Base(lv.Literal))
	}
	return Result{Summary: sum, Data: data}
}
