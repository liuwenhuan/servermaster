package assistant

// File attachments in a conversation: the session holds a files.Set (the user adds files in the interface), tells the
// model what is attached (names, sizes, kinds, read levels; never a folder), resolves attachment ids for the actions
// and hides local folders and file text from the model. See spec/design/assistant-files.md.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Files returns the attachments of the conversation (nil when the session has none): the interface adds, removes and
// sets the read level of attachments on it.
func (s *Session) Files() *files.Set { return s.cfg.Files }

// fileResolver answers the actions' FileResolver and FileSetHolder on the session's attachments.
type fileResolver struct{ s *Session }

func (r fileResolver) FileSet() *files.Set { return r.s.cfg.Files }

func (r fileResolver) Input(_ context.Context, id string) (string, error) {
	p, err := r.s.cfg.Files.PathFor(id)
	if err != nil {
		return "", errors.New(files.Message(err))
	}
	return p, nil
}

func (r fileResolver) Output(ctx context.Context, suggest string) (string, error) {
	if r.s.cfg.SaveDialog == nil {
		return "", errors.New(i18n.Tr("这里没有保存对话框"))
	}
	return r.s.cfg.SaveDialog(ctx, suggest)
}

// fileCaller returns the resolver of the session (nil without attachments).
func (s *Session) fileResolver() actions.FileResolver {
	if s.cfg.Files == nil {
		return nil
	}
	return fileResolver{s}
}

func humanSize(n int64) string {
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

// attachmentManifest is the list of attachments the model gets: id, name (no folder), size, kind and read level.
func (s *Session) attachmentManifest() string {
	if s.cfg.Files == nil {
		return ""
	}
	var lines []string
	for _, a := range s.cfg.Files.List() {
		l := fmt.Sprintf("- %s: %s, %s, %s, read level %s", a.ID, a.Name, humanSize(a.Size), a.Kind, a.Level)
		switch {
		case a.HardDeny:
			l += ", protected: its content is never sent to you"
		case a.Stale:
			l += ", no longer valid (the file is gone or changed)"
		}
		if a.Generated {
			l += ", written by you"
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

// withManifest appends the attachment list to the user's text when it changed since the last turn.
func (s *Session) withManifest(text string) string {
	if s.cfg.Files == nil {
		return text
	}
	m := s.attachmentManifest()
	s.mu.Lock()
	same := m == s.lastManifest
	s.lastManifest = m
	s.mu.Unlock()
	switch {
	case same:
		return text
	case m == "":
		return text + "\n\n[No files are attached to this conversation now.]"
	}
	return text + "\n\n[Files attached to this conversation (use only these ids in the file tool; you see names, not folders):]\n" + m
}

// refreshLocalDirs collects the local folders of the attachments: they are hidden from the model, which knows only
// file names.
func (s *Session) refreshLocalDirs() {
	if s.cfg.Files == nil {
		return
	}
	seen := map[string]bool{}
	var dirs []string
	add := func(p string) {
		if p == "" {
			return
		}
		d := filepath.Dir(p)
		if s := filepath.ToSlash(d); seen[d] || d == "." || d == string(filepath.Separator) || strings.Count(strings.Trim(s, "/"), "/") < 1 ||
			s == "/tmp" || s == "/var/tmp" {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	for _, a := range s.cfg.Files.List() {
		add(a.Path)
		add(a.GivenPath)
		if a.Kind == files.KindDir {
			// the folder itself is local too
			for _, p := range []string{a.Path, a.GivenPath} {
				if p != "" && !seen[p] {
					seen[p] = true
					dirs = append(dirs, p)
				}
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	s.mu.Lock()
	s.localDirs = dirs
	s.mu.Unlock()
}

// hideLocalPaths replaces the folders of the attachments in text bound for the model.
func (s *Session) hideLocalPaths(text string) (string, int) {
	s.mu.Lock()
	dirs := s.localDirs
	s.mu.Unlock()
	n := 0
	for _, d := range dirs {
		if c := strings.Count(text, d); c > 0 {
			n += c
			text = strings.ReplaceAll(text, d, "‹local-folder›")
		}
	}
	return text, n
}

// redactForModel is what the file actions use to hide secrets in the text they read from a file.
func (s *Session) redactForModel(text string) string {
	out, _ := s.redactText(text)
	return out
}

// takeContentFlag reports (and clears) whether the last action result carried file content, which the audit trail
// must not keep.
func (s *Session) takeContentFlag() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.contentCall
	s.contentCall = false
	return c
}

// scopeFileServers keeps the servers of a file call inside the session's scope: with one server in scope an omitted
// list means that server; naming another is refused.
func (s *Session) scopeFileServers(ctx context.Context, ac actions.Action, args map[string]any) error {
	for _, p := range ac.Params {
		if p.Name != "servers" && p.Name != "server" {
			continue
		}
		var aliases []string
		switch v := args[p.Name].(type) {
		case string:
			aliases = []string{v}
		case []any:
			for _, x := range v {
				if str, ok := x.(string); ok {
					aliases = append(aliases, str)
				}
			}
		}
		targets, err := s.resolve(ctx, aliases, false)
		if err != nil {
			return err
		}
		if p.Name == "server" {
			args[p.Name] = targets[0].Alias
			continue
		}
		out := make([]any, len(targets))
		for i, t := range targets {
			out[i] = t.Alias
		}
		args[p.Name] = out
	}
	return nil
}
