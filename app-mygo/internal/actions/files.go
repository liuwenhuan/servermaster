package actions

import (
	"context"
	pathpkg "path"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// FileAskUser is the value of an output file parameter (FileRef with FileOut) that means "the user picks the place in
// a save dialog".
const FileAskUser = "@save"

// FileResolver turns the file references of a call into local paths. The app implements it on top of the session's
// attachments (files.Set) and the save dialog; tests use a fake.
type FileResolver interface {
	// Input returns the real local path of the attachment id. It should recheck the attachment (files.Set.PathFor), so
	// a file that has gone or changed is an error.
	Input(ctx context.Context, id string) (string, error)
	// Output asks the user, in a save dialog, where to write; suggest is the proposed file name. The user cancelling
	// is an error.
	Output(ctx context.Context, suggest string) (string, error)
}

var attachmentIDRx = regexp.MustCompile(`^f[1-9][0-9]{0,5}$`)

func externalSource(c Caller) bool { return c.Source == "mcp" || c.Source == "cli" }

// fileParams are the FileRef parameters that the call carries.
func fileParams(a Action, args Args) []Param {
	var out []Param
	for _, p := range a.Params {
		if p.Type == FileRef && args.Has(p.Name) {
			out = append(out, p)
		}
	}
	return out
}

// checkFileRefs enforces what a caller may put in a file parameter: the in-app assistant only an attachment id (or
// FileAskUser for an output file), never a path; the others a path, and FileAskUser only for an output file.
func checkFileRefs(a Action, args Args, c Caller) error {
	for _, p := range fileParams(a, args) {
		v := args.Str(p.Name)
		switch {
		case v == FileAskUser && !p.FileOut:
			return fail("bad_args", ErrBadArgs, "%s: %q is only for files the app writes; give an attachment id", a.Name(), p.Name)
		case c.Source == "assistant" && p.FileOut && v != FileAskUser:
			return fail("bad_args", ErrBadArgs, "%s: %q must be %q: the user chooses where the file goes", a.Name(), p.Name, FileAskUser)
		case c.Source == "assistant" && !p.FileOut && !attachmentIDRx.MatchString(v):
			return fail("bad_args", ErrBadArgs, "%s: %q must be the id of an attachment (f1, f2, …), not a path", a.Name(), p.Name)
		}
	}
	return nil
}

// hasLocalPath says whether an external caller (MCP, command line) named a path on this machine in the call.
func hasLocalPath(a Action, args Args, c Caller) bool {
	if !externalSource(c) {
		return false
	}
	for _, p := range fileParams(a, args) {
		if args.Str(p.Name) != FileAskUser {
			return true
		}
	}
	return false
}

// resolveFileRefs runs after the approval and before Run: attachment ids become paths, FileAskUser opens the save
// dialog. It returns a copy of the arguments. A path chosen in the dialog was confirmed there, so an "overwrite"
// parameter, when the action has one, is set.
func resolveFileRefs(ctx context.Context, e *Env, a Action, args Args, c Caller) (Args, error) {
	ps := fileParams(a, args)
	if len(ps) == 0 {
		return args, nil
	}
	out := Args{}
	for k, v := range args {
		out[k] = v
	}
	res := c.Files
	if res == nil && e != nil {
		res = e.Files
	}
	for _, p := range ps {
		v := args.Str(p.Name)
		switch {
		case p.Keep && v != FileAskUser:
			// the action looks the attachment up itself
		case v == FileAskUser:
			if res == nil {
				return nil, fail("exec_failed", ErrBadArgs, "%s: there is no save dialog available", a.Name())
			}
			suggest := p.Suggest
			if strings.HasPrefix(suggest, "$") { // "$remote_path": the file name of another argument
				suggest = pathpkg.Base(strings.ReplaceAll(args.Str(suggest[1:]), `\`, "/"))
				if suggest == "." || suggest == "/" {
					suggest = ""
				}
			}
			if suggest == "" {
				suggest = a.Domain + "-" + a.Op
			}
			path, err := res.Output(ctx, suggest)
			if err != nil {
				return nil, &Error{Code: "denied", Err: err}
			}
			out[p.Name] = path
			for _, q := range a.Params {
				if q.Name == "overwrite" && q.Type == Bool {
					out["overwrite"] = true
				}
			}
		case c.Source == "assistant":
			if res == nil {
				return nil, fail("exec_failed", ErrBadArgs, "%s: there are no attachments in this conversation", a.Name())
			}
			path, err := res.Input(ctx, v)
			if err != nil {
				return nil, &Error{Code: "bad_args", Err: err}
			}
			out[p.Name] = path
		}
	}
	return out, nil
}

// fileShown is how a file parameter is written in the text of an approval.
func fileShown(v string) string {
	if v == FileAskUser {
		return i18n.Tr("你在保存对话框里选择的位置")
	}
	return v
}
