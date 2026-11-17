package files

import (
	"bytes"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

var (
	posixSystemDirs = []string{"/etc", "/usr", "/bin", "/sbin", "/boot", "/sys", "/proc", "/dev", "/root/.ssh", "/var/spool/cron", "/var/lib/sudo"}
	libDirRx        = regexp.MustCompile(`^/lib(32|64|x32)?(/|$)`)
	winSystemRx     = regexp.MustCompile(`^(?:[a-z]:)?/(?:windows|program files(?: \(x86\))?|programdata/ssh)(?:/|$)`)
	shortNameRx     = regexp.MustCompile(`^[^.]{1,6}~[0-9]+(\.[^.]{0,3})?$`)
	winEnvRx        = regexp.MustCompile(`^(?:%(?:windir|systemroot|programfiles|programfiles\(x86\)|programdata)%|\$env:(?:windir|systemroot|programfiles|programdata))(?:/|$)`)
)

// ClassifyRemotePath rates a target path on a server: High for system folders (/etc /usr /bin /sbin /lib* /boot /sys
// /proc /dev, the root folder itself, cron and sudo state, any .ssh folder, any authorized_keys file wherever it is; on Windows C:\Windows, Program Files,
// ProgramData\ssh and any .ssh), Medium for anything else. The path is cleaned first, so "/tmp/../etc/x" is High.
func ClassifyRemotePath(p string, windows bool) risk.Level {
	p = strings.TrimSpace(p)
	if windows {
		q := strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
		q = path.Clean(q)
		// Windows drops trailing dots and spaces from names ("C:\Windows. " is C:\Windows) and has 8.3 short names
		// (PROGRA~1 is Program Files, which cannot be told from the text): the first is undone, the second is High
		parts := strings.Split(q, "/")
		for i, c := range parts {
			parts[i] = strings.TrimRight(c, ". ")
			if shortNameRx.MatchString(c) {
				return risk.High
			}
		}
		q = strings.Join(parts, "/")
		if winSystemRx.MatchString(q) || winEnvRx.MatchString(q) || hasSegment(q, ".ssh") || KeyListKind(q) == KeyListAuthorized {
			return risk.High
		}
		return risk.Medium
	}
	q := p
	if q == "~" || strings.HasPrefix(q, "~/") {
		q = "/~" + strings.TrimPrefix(q, "~") // keep "~" a literal folder name; only .ssh below it matters
	}
	if !strings.HasPrefix(q, "/") && !strings.HasPrefix(q, "/~") {
		if strings.Contains("/"+q+"/", "/../") {
			return risk.High // a relative path that climbs: no telling where it lands
		}
		q = "/" + q
	}
	q = path.Clean(q)
	if q == "/" || libDirRx.MatchString(q) || hasSegment(q, ".ssh") || KeyListKind(q) == KeyListAuthorized {
		return risk.High
	}
	for _, d := range posixSystemDirs {
		if q == d || strings.HasPrefix(q, d+"/") {
			return risk.High
		}
	}
	return risk.Medium
}

func hasSegment(p, seg string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == seg {
			return true
		}
	}
	return false
}

// PathRisk is ClassifyRemotePath, and at least High when the upload replaces an existing file.
func PathRisk(p string, windows, overwrite bool) risk.Level {
	l := ClassifyRemotePath(p, windows)
	if overwrite {
		l = max(l, risk.High)
	}
	return l
}

// DefaultUploadDir is where uploads go when the user does not say.
func DefaultUploadDir(windows bool) string {
	if windows {
		return `%TEMP%\servermaster-upload\`
	}
	return "/tmp/servermaster-upload/"
}

// --- scripts ---

var allowedInterpreters = map[string]bool{
	"sh": true, "bash": true, "dash": true, "ash": true, "zsh": true, "python": true, "python3": true, "perl": true, "pwsh": true, "powershell": true,
}

var pythonVersionRx = regexp.MustCompile(`^python3(\.\d+)?$`)

// InterpreterAllowed says whether an interpreter name is on the list that scripts may be run with.
func InterpreterAllowed(name string) bool {
	return allowedInterpreters[name] || pythonVersionRx.MatchString(name)
}

// ScriptHit is a line of a script that is not read-only.
type ScriptHit struct {
	Line  int
	Text  string
	Level risk.Level
}

// ScriptSummary is what the user sees before a script is run: not the whole script, but its size, its start, what in
// it the risk rules object to, and whether it can run at all.
type ScriptSummary struct {
	Lines         int
	Head          []string // first 8 lines, control characters escaped; redact before sending to a model
	Level         risk.Level
	Hits          []ScriptHit // at most 10
	CRLF          bool
	Interpreter   string
	InterpreterOK bool
}

func scriptInterpreter(name string, first string) string {
	first = strings.TrimRight(first, "\r")
	if strings.HasPrefix(first, "#!") {
		f := strings.Fields(strings.TrimPrefix(first, "#!"))
		if len(f) > 0 {
			bin := path.Base(f[0])
			if bin == "env" {
				for _, a := range f[1:] {
					if strings.HasPrefix(a, "-") || strings.Contains(a, "=") {
						continue
					}
					return path.Base(a)
				}
				return ""
			}
			return bin
		}
	}
	switch strings.ToLower(path.Ext(strings.ReplaceAll(name, `\`, "/"))) {
	case ".sh":
		return "sh"
	case ".bash":
		return "bash"
	case ".zsh":
		return "zsh"
	case ".py":
		return "python3"
	case ".pl":
		return "perl"
	case ".ps1":
		return "pwsh"
	}
	return ""
}

// SummarizeScript describes a script: line count, first lines, the interpreter (from the shebang or the extension) and
// whether it is on the allowed list, CRLF line endings, and the risk of the whole script and of the lines that are
// not read-only. Running a script is never below Medium. rules nil means the default risk rules.
func SummarizeScript(name string, content []byte, rules *risk.Rules) ScriptSummary {
	if rules == nil {
		rules, _ = risk.Default()
	}
	text := string(content)
	s := ScriptSummary{CRLF: strings.Contains(text, "\r\n"), Level: risk.Medium}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n")
	if text == "" {
		lines = nil
	}
	s.Lines = len(lines)
	if len(lines) > 0 {
		s.Interpreter = scriptInterpreter(name, lines[0])
	} else {
		s.Interpreter = scriptInterpreter(name, "")
	}
	s.InterpreterOK = InterpreterAllowed(s.Interpreter)
	for i, l := range lines {
		if i < 8 {
			s.Head = append(s.Head, visible(l, 200))
		}
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if rules == nil {
			continue
		}
		if lv := rules.Classify(t); lv >= risk.Medium && len(s.Hits) < 10 {
			s.Hits = append(s.Hits, ScriptHit{Line: i + 1, Text: visible(t, 200), Level: lv})
		}
	}
	if rules != nil {
		var body []string
		for _, l := range lines {
			if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
				body = append(body, l)
			}
		}
		s.Level = max(s.Level, rules.Classify(strings.Join(body, "\n")))
	} else {
		s.Level = risk.High // no rules to judge by: assume the worst
	}
	return s
}

// SummarizeScriptFile reads an attachment (at most 2 MB, ErrTooLarge beyond) and summarizes it as a script. The read
// level of the attachment does not matter: the content stays on this machine.
func SummarizeScriptFile(a Attachment, rules *risk.Rules) (ScriptSummary, error) {
	if a.Kind == KindDir {
		return ScriptSummary{}, ErrLevel
	}
	if err := quickCheck(a); err != nil {
		return ScriptSummary{}, err
	}
	if a.Size > 2<<20 {
		return ScriptSummary{}, ErrTooLarge
	}
	r, err := a.open()
	if err != nil {
		return ScriptSummary{}, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, 2<<20+1))
	if err != nil {
		return ScriptSummary{}, err
	}
	if len(b) > 2<<20 {
		return ScriptSummary{}, ErrTooLarge
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return ScriptSummary{}, ErrLevel // a binary is not a script
	}
	return SummarizeScript(a.Name, b, rules), nil
}

// --- archive members ---

var driveRx = regexp.MustCompile(`^[A-Za-z]:`)

// CheckMember says whether an archive member is safe to unpack into a folder: no NUL, no absolute path, no ".."
// segment, and a symbolic link whose target stays inside the folder (it is resolved from the link's own folder).
func CheckMember(name, linkTarget string) (why string, ok bool) {
	return checkMember(name, linkTarget, false)
}

// checkMember is CheckMember; a hard link's target is a member name, so it is resolved from the archive root.
func checkMember(name, linkTarget string, hard bool) (why string, ok bool) {
	shown := visible(name, 120)
	if name == "" || strings.ContainsRune(name, 0) || strings.ContainsRune(linkTarget, 0) {
		return i18n.Tr("成员名为空或含空字符：") + shown, false
	}
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || driveRx.MatchString(n) {
		return i18n.Tr("成员使用绝对路径：") + shown, false
	}
	if hasSegment(n, "..") {
		return i18n.Tr("成员路径含 ..：") + shown, false
	}
	if linkTarget != "" {
		l := strings.ReplaceAll(linkTarget, `\`, "/")
		if strings.HasPrefix(l, "/") || driveRx.MatchString(l) {
			return i18n.Tr("链接指向绝对路径：") + shown, false
		}
		target := path.Join(path.Dir(n), l)
		if hard {
			target = path.Clean(l)
		}
		if target == ".." || strings.HasPrefix(target, "../") {
			return i18n.Tr("链接指向解包目录之外：") + shown, false
		}
	}
	return "", true
}

// CheckMembers returns one line for every unsafe member.
func CheckMembers(es []ArchiveEntry) []string {
	var out []string
	for _, e := range es {
		if why, ok := checkMember(e.Name, e.Link, e.HardLink); !ok {
			out = append(out, why)
		}
	}
	return out
}
