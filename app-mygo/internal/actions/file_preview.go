package actions

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// Preview is the real content an approval is about, as the file actions compute it on this machine before the user is
// asked. The interface draws the confirmation card from it (assistant-files-contract.md, "审批预览数据结构"); the
// audit trail keeps its metadata, never the lines in Head. All fields are optional.
type Preview struct {
	Kind     string `json:"kind"`               // "upload", "upload_dir", "run", "pipe", "deploy", "diff", "peek", "inspect", "list"
	Describe string `json:"describe,omitempty"` // the one-line approval text (file name, hash prefix and target); replaces Request.Describe

	Files   []PreviewFile `json:"files,omitempty"`
	Targets []string      `json:"targets,omitempty"` // server aliases

	RemotePath string `json:"remote_path,omitempty"` // where it goes (per-server paths joined when they differ)
	PathRisk   string `json:"path_risk,omitempty"`   // "high" when the target is a system directory or an overwrite
	Overwrite  bool   `json:"overwrite,omitempty"`
	Backup     string `json:"backup,omitempty"` // what the old file is kept as, "" when there is no backup
	Mode       string `json:"mode,omitempty"`   // permission bits, "0644"
	Root       bool   `json:"root,omitempty"`   // through sudo

	Command string `json:"command,omitempty"` // pipe: the command that reads the file; run: interpreter and arguments

	Script *PreviewScript `json:"script,omitempty"` // run, pipe into an interpreter
	Dir    *PreviewDir    `json:"dir,omitempty"`    // upload_dir

	ConfigType string `json:"config_type,omitempty"` // deploy
	Validate   string `json:"validate,omitempty"`    // the check the application runs, "" = none
	Reload     string `json:"reload,omitempty"`
	Rollback   string `json:"rollback,omitempty"` // what happens when the check fails

	Import *PreviewImport `json:"import,omitempty"` // imports (imp_preview.go): host list, bill, command, private key

	Plugin *PreviewPlugin `json:"plugin,omitempty"` // a plugin action (internal/plugin): what it will change

	AlwaysAsk bool `json:"always_ask,omitempty"` // an automatic-approval setting does not cover this call: the user is asked every time

	CopyMode     string `json:"copy_mode,omitempty"`     // fs.copy: "stream" (through this machine) or "direct" (server to server)
	AgentForward string `json:"agent_forward,omitempty"` // fs.copy direct: the server an SSH agent is forwarded to for the copy

	Notes    []string `json:"notes,omitempty"` // warnings in the interface language: CRLF, unvalidated, system directory …
	External bool     `json:"external,omitempty"`
}

// PreviewPlugin is the approval data of a plugin action: who, which account, what request, and the real objects it
// will change (read from the service before the user is asked). Nothing in it is a secret.
type PreviewPlugin struct {
	ID         string   `json:"id"`
	Version    string   `json:"version,omitempty"`
	Account    string   `json:"account,omitempty"`
	ThirdParty bool     `json:"third_party,omitempty"` // the action runs third-party code
	Method     string   `json:"method,omitempty"`      // the changing request, e.g. DELETE
	Host       string   `json:"host,omitempty"`
	Objects    []string `json:"objects,omitempty"` // one line per object that will be changed
}

// PreviewFile is one attachment in a Preview. Head holds the first lines of a text file (local display only: it is
// never sent to a model nor written to the audit trail).
type PreviewFile struct {
	ID        string   `json:"id,omitempty"`
	Name      string   `json:"name"`
	Size      int64    `json:"size"`
	SHA256    string   `json:"sha256,omitempty"`
	Sha12     string   `json:"sha12,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Lines     int      `json:"lines,omitempty"`
	Generated bool     `json:"generated,omitempty"`
	Head      []string `json:"head,omitempty"`
}

// PreviewScript is the local reading of a script that is about to run on a server.
type PreviewScript struct {
	Lines         int          `json:"lines"`
	Interpreter   string       `json:"interpreter,omitempty"`
	InterpreterOK bool         `json:"interpreter_ok"`
	CRLF          bool         `json:"crlf,omitempty"`
	Level         string       `json:"level"` // "low", "medium", "high"
	Hits          []PreviewHit `json:"hits,omitempty"`
	Head          []string     `json:"head,omitempty"`
}

// PreviewHit is a line of the script that the risk rules rate Medium or higher.
type PreviewHit struct {
	Line  int    `json:"line"`
	Text  string `json:"text"`
	Level string `json:"level"`
}

// PreviewDir is what a directory upload would send.
type PreviewDir struct {
	Files        int      `json:"files"`
	Dirs         int      `json:"dirs"`
	Bytes        int64    `json:"bytes"`
	Excluded     int      `json:"excluded"`
	SkippedLinks int      `json:"skipped_links"`
	Names        []string `json:"names,omitempty"` // relative paths, the first ones
}

// Prepared is what Action.Prepare returns.
type Prepared struct {
	Level   risk.Level   // added to the action's own level (the higher wins)
	Preview *Preview     // shown in the approval
	Verify  func() error // called after the approval, before Run
	State   any          // handed to Run through the context (preparedState)
}

// auditJSON is the metadata of the call for the audit trail: names, sizes, hashes, targets, the path and the result
// line. It never includes Head or any other content. Nil-safe.
func (p *Preview) auditJSON(result string) string {
	if p == nil {
		return ""
	}
	type f struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256,omitempty"`
		Kind   string `json:"kind,omitempty"`
	}
	m := struct {
		Kind       string   `json:"kind"`
		Files      []f      `json:"files,omitempty"`
		Targets    []string `json:"targets,omitempty"`
		RemotePath string   `json:"remote_path,omitempty"`
		Overwrite  bool     `json:"overwrite,omitempty"`
		Command    string   `json:"command,omitempty"`
		Config     string   `json:"config_type,omitempty"`
		External   bool     `json:"external,omitempty"`
		CopyMode   string   `json:"copy_mode,omitempty"`
		AgentTo    string   `json:"agent_forwarded_to,omitempty"`
		Result     string   `json:"result,omitempty"`
	}{Kind: p.Kind, Targets: p.Targets, RemotePath: p.RemotePath, Overwrite: p.Overwrite, Command: p.Command, Config: p.ConfigType, External: p.External,
		CopyMode: p.CopyMode, AgentTo: p.AgentForward, Result: result}
	for _, x := range p.Files {
		m.Files = append(m.Files, f{x.Name, x.Size, x.SHA256, x.Kind})
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// ---- what a call knows about its caller

type callInfoKey struct{}
type preparedKey struct{}

type callInfo struct{ caller Caller }

func withCallInfo(ctx context.Context, ci *callInfo) context.Context {
	return context.WithValue(ctx, callInfoKey{}, ci)
}

func callFrom(ctx context.Context) *callInfo {
	ci, _ := ctx.Value(callInfoKey{}).(*callInfo)
	if ci == nil {
		ci = &callInfo{}
	}
	return ci
}

// preparedState is what Prepare left for Run (nil when Run is called without Call).
func preparedState(ctx context.Context) any { return ctx.Value(preparedKey{}) }

// PreparedState is preparedState for actions defined outside this package (plugins).
func PreparedState(ctx context.Context) any { return preparedState(ctx) }

// FileSetHolder is implemented by a FileResolver that has the attachments of a conversation.
type FileSetHolder interface{ FileSet() *files.Set }

// fileSet is the caller's attachments (nil when it has none).
func (ci *callInfo) fileSet(e *Env) *files.Set {
	var res FileResolver = ci.caller.Files
	if res == nil && e != nil {
		res = e.Files
	}
	if h, ok := res.(FileSetHolder); ok {
		return h.FileSet()
	}
	return nil
}

// attachment finds the attachment a file parameter names. An assistant call (and any call that gives an id the
// conversation knows) uses the conversation's attachments; any other caller gives a local path, which is attached to a
// private set for this call alone (it was already rated High for approval by Call). The returned Set is the one the
// attachment lives in.
func (ci *callInfo) attachment(e *Env, ref string) (files.Attachment, *files.Set, error) {
	set := ci.fileSet(e)
	if attachmentIDRx.MatchString(ref) {
		if set == nil {
			return files.Attachment{}, nil, fail("bad_args", ErrBadArgs, "there are no attachments in this conversation")
		}
		a, ok := set.Get(ref)
		if !ok {
			return files.Attachment{}, nil, fail("bad_args", ErrBadArgs, "no attachment %q (file.list shows the ids)", ref)
		}
		if err := set.Recheck(ref); err != nil {
			return files.Attachment{}, nil, fail("bad_args", ErrBadArgs, "%s", files.Message(err))
		}
		a, _ = set.Get(ref)
		return a, set, nil
	}
	if ci.caller.Source == "assistant" {
		return files.Attachment{}, nil, fail("bad_args", ErrBadArgs, "give the id of an attachment (f1, f2, …), not a path")
	}
	tmp := files.NewSet(files.DefaultLimits())
	added, errs := tmp.Add(ref)
	if len(errs) > 0 || len(added) == 0 {
		msg := "cannot attach the file"
		if len(errs) > 0 {
			msg = errs[0].Err.Error()
		}
		return files.Attachment{}, nil, fail("bad_args", ErrBadArgs, "%s", msg)
	}
	a := added[0]
	// the caller named this file and the approval (always High for a path) is the consent to read it
	_ = tmp.SetLevel(a.ID, files.L3)
	a, _ = tmp.Get(a.ID)
	return a, tmp, nil
}

// redactFor returns the function that hides secrets in text read from a file for this caller. An assistant call without
// one is refused (false): the text must never go to a model unredacted.
func (ci *callInfo) redactFor() (func(string) string, bool) {
	if ci.caller.Redact != nil {
		return ci.caller.Redact, true
	}
	if ci.caller.Source == "assistant" {
		return nil, false
	}
	rules, err := redact.Default()
	if err != nil {
		return nil, false
	}
	sess := rules.NewSession(nil)
	return func(s string) string { out, _ := sess.Redact(s); return out }, true
}

// ---- previews of one attachment

// previewFile describes an attachment for the card: name, size, hash, line count and the first lines of a text file.
func previewFile(att files.Attachment, set *files.Set) PreviewFile {
	pf := PreviewFile{ID: att.ID, Name: att.Name, Size: att.Size, SHA256: att.SHA256, Sha12: att.Short(), Kind: string(att.Kind), Generated: att.Generated}
	if att.Kind == files.KindDir {
		return pf
	}
	if sum, err := files.Inspect(att); err == nil {
		pf.Lines = sum.Lines
	}
	if !att.HardDeny {
		pf.Head = headLines(att, set, 5)
	}
	return pf
}

// headLines reads the first lines of a text attachment for the local card ([] when it is not text).
func headLines(att files.Attachment, set *files.Set, n int) []string {
	var data []byte
	switch {
	case att.Generated:
		if set == nil {
			return nil
		}
		b, err := set.Content(att.ID)
		if err != nil || len(b) == 0 || strings.IndexByte(string(b[:min(len(b), 4096)]), 0) >= 0 {
			return nil
		}
		b = b[:min(len(b), 4096)]
		return splitHead(string(b[:validPrefix(b)]), n)
	case att.Path == "":
		return nil
	}
	f, err := os.Open(att.Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 4096)
	k, _ := f.Read(buf)
	data = buf[:k]
	if k == 0 || !utf8.Valid(data[:validPrefix(data)]) || strings.IndexByte(string(data), 0) >= 0 {
		return nil
	}
	return splitHead(string(data[:validPrefix(data)]), n)
}

// validPrefix is the length of data cut back so that it does not end in the middle of a rune.
func validPrefix(b []byte) int {
	n := len(b)
	for i := 0; i < 4 && n > 0 && !utf8.Valid(b[:n]); i++ {
		n--
	}
	return n
}

var lineNoRx = regexp.MustCompile(`^\d+: `)

func splitHead(s string, n int) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		l = lineNoRx.ReplaceAllString(l, "")
		if r := []rune(l); len(r) > 160 {
			l = string(r[:160]) + "…"
		}
		out = append(out, l)
		if len(out) == n {
			break
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}
