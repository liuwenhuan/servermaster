package plugin

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Lint codes beyond those of Validate (the codes of Validate are listed in the plugin specification):
//
//	manifest.missing  manifest.parse     action.conflict
//	files.too_many    files.too_large    files.type      files.executable   files.symlink   files.vcs
//	readme.missing    icon.too_large     icon.missing
//	i18n.missing_file i18n.missing       i18n.invalid
//	tests.none        tests.invalid      tests.unknown_action   tests.action_untested
//	help.missing

// Limits of a package (the import code applies the same ones to an archive).
const (
	MaxPackageFiles = 200
	MaxPackageBytes = 5 << 20
	MaxIconBytes    = 32 << 10
)

// LintOptions tune the check.
type LintOptions struct {
	// ExistingActions are the names ("domain.op") already taken by other actions (the app's own and other plugins'):
	// an action of this plugin with the same name is an error.
	ExistingActions []string
}

var (
	cjk            = regexp.MustCompile(`[\x{4e00}-\x{9fff}]`)
	allowedExt     = map[string]bool{".yaml": true, ".yml": true, ".json": true, ".md": true, ".svg": true, ".png": true, ".txt": true}
	executableExts = map[string]bool{".exe": true, ".dll": true, ".so": true, ".dylib": true, ".sh": true, ".bash": true, ".bat": true, ".cmd": true, ".ps1": true, ".py": true, ".pl": true, ".rb": true, ".js": true, ".mjs": true, ".jar": true, ".com": true, ".msi": true, ".scr": true, ".vbs": true, ".lua": true, ".php": true}
)

// LintDir checks a plugin directory: everything Lint does, plus executable permission bits and symbolic links, which
// an fs.FS does not show.
func LintDir(dir string, opt LintOptions) []Finding {
	out := Lint(os.DirFS(dir), opt)
	proc := false
	if m := readManifest(os.DirFS(dir)); m != nil {
		proc = IsDangerous(m)
	}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			out = append(out, Finding{SevError, "files.symlink", rel, "symbolic links are not allowed in a plugin"})
			return nil
		}
		if !d.IsDir() && info.Mode()&0o111 != 0 && !proc {
			out = append(out, Finding{SevError, "files.executable", rel, "the file has an executable permission bit, but the plugin is declarative"})
		}
		return nil
	})
	return out
}

func readManifest(fsys fs.FS) *Manifest {
	b, err := fs.ReadFile(fsys, "plugin.yaml")
	if err != nil {
		return nil
	}
	m, err := Parse(b)
	if err != nil {
		return nil
	}
	return m
}

// Lint checks a plugin (fsys is its root): the manifest against every rule, the files of the package, the
// translation, the tests. It never runs anything.
func Lint(fsys fs.FS, opt LintOptions) []Finding {
	var out []Finding
	add := func(sev Severity, code, where, msg string) { out = append(out, Finding{sev, code, where, msg}) }
	data, err := fs.ReadFile(fsys, "plugin.yaml")
	if err != nil {
		return []Finding{{SevError, "manifest.missing", "plugin.yaml", "the package has no plugin.yaml at its root"}}
	}
	m, err := Parse(data)
	if err != nil {
		return []Finding{{SevError, "manifest.parse", "plugin.yaml", err.Error()}}
	}
	out = append(out, Validate(m)...)
	for _, a := range m.Actions {
		if slices.Contains(opt.ExistingActions, m.ID+"."+a.Name) {
			add(SevError, "action.conflict", "actions."+a.Name, "an action named "+m.ID+"."+a.Name+" already exists")
		}
	}
	dangerous := IsDangerous(m)

	// files
	n, total := 0, int64(0)
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".hg" || d.Name() == ".svn" {
				add(SevError, "files.vcs", p, "version-control data does not belong in a package")
				return fs.SkipDir
			}
			return nil
		}
		n++
		info, err := d.Info()
		if err == nil {
			total += info.Size()
			if info.Mode()&fs.ModeSymlink != 0 {
				add(SevError, "files.symlink", p, "symbolic links are not allowed in a plugin")
			}
		}
		ext := strings.ToLower(path.Ext(p))
		switch {
		case executableExts[ext]:
			if dangerous {
				add(SevInfo, "files.executable_listed", p, "an executable or script: the user is told about it when importing")
			} else {
				add(SevError, "files.executable", p, "executable files are not allowed in a declarative plugin")
			}
		case !allowedExt[ext] && !dangerous:
			add(SevError, "files.type", p, "files of this type are not allowed (yaml, json, md, svg, png, txt)")
		}
		return nil
	})
	if n > MaxPackageFiles {
		add(SevError, "files.too_many", "", "a package has at most 200 files")
	}
	if total > MaxPackageBytes {
		add(SevError, "files.too_large", "", "a package is at most 5 MB")
	}
	if _, err := fs.Stat(fsys, "README.md"); err != nil {
		add(SevWarn, "readme.missing", "README.md", "a README tells the user what the plugin does and what it needs")
	}
	if st, err := fs.Stat(fsys, "icon.svg"); err == nil {
		if st.Size() > MaxIconBytes {
			add(SevError, "icon.too_large", "icon.svg", "the icon is at most 32 KB")
		}
	} else {
		add(SevInfo, "icon.missing", "icon.svg", "an icon.svg makes the plugin easy to recognize")
	}

	out = append(out, lintI18n(fsys, m)...)
	out = append(out, lintTests(fsys, m)...)
	if len(m.Settings) > 0 {
		anyHelp := false
		for _, s := range m.Settings {
			if strings.TrimSpace(s.Help) != "" {
				anyHelp = true
			}
		}
		if !anyHelp {
			add(SevWarn, "help.missing", "settings", "no setting has help: explain where the user finds each value")
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return sevRank(out[i].Severity) < sevRank(out[j].Severity) })
	return out
}

func sevRank(s Severity) int {
	switch s {
	case SevError:
		return 0
	case SevWarn:
		return 1
	}
	return 2
}

// userTexts are the Chinese strings of the manifest the user reads; each needs an English entry in i18n/en.json.
func userTexts(m *Manifest) map[string]string {
	t := map[string]string{}
	put := func(where, s string) {
		if s != "" && cjk.MatchString(s) {
			t[s] = where
		}
	}
	put("name", m.Name)
	put("description", m.Description)
	for _, s := range m.Settings {
		put("settings."+s.Key+".label", s.Label)
		put("settings."+s.Key+".help", s.Help)
	}
	if h := m.Healthcheck; h != nil {
		for i, p := range h.Fallback {
			put("healthcheck.fallback["+strconv.Itoa(i)+"].note", p.Note)
		}
		for i, d := range h.Details {
			put("healthcheck.details["+strconv.Itoa(i)+"].label", d.Label)
			if d.Filter != nil {
				put("healthcheck.details["+strconv.Itoa(i)+"].filter.error", d.Filter.Error)
				put("healthcheck.details["+strconv.Itoa(i)+"].filter.ambiguous", d.Filter.Ambiguous)
			}
		}
	}
	for _, a := range m.Actions {
		put("actions."+a.Name+".describe", a.Describe)
		if a.Preview != nil {
			put("actions."+a.Name+".preview.title", a.Preview.Title)
			put("actions."+a.Name+".preview.summary", a.Preview.Show.Summary)
		}
		if a.Result != nil {
			put("actions."+a.Name+".result.summary", a.Result.Summary)
			put("actions."+a.Name+".result.empty", a.Result.Empty)
		}
		for _, s := range a.Steps {
			if s.WhenNotFound != nil {
				put("actions."+a.Name+".steps."+s.ID+".when_not_found", s.WhenNotFound.Error)
			}
			if s.Filter != nil {
				put("actions."+a.Name+".steps."+s.ID+".filter.error", s.Filter.Error)
				put("actions."+a.Name+".steps."+s.ID+".filter.ambiguous", s.Filter.Ambiguous)
			}
		}
	}
	return t
}

// LoadEnglish reads a plugin's i18n/en.json: a flat object, or the shape of the app's language files
// ({"strings": {...}}).
func LoadEnglish(b []byte) (map[string]string, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil, err
	}
	if raw, ok := probe["strings"]; ok {
		var s map[string]string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return s, nil
	}
	var flat map[string]string
	if err := json.Unmarshal(b, &flat); err != nil {
		return nil, err
	}
	return flat, nil
}

func lintI18n(fsys fs.FS, m *Manifest) []Finding {
	texts := userTexts(m)
	if len(texts) == 0 {
		return nil
	}
	b, err := fs.ReadFile(fsys, "i18n/en.json")
	if err != nil {
		return []Finding{{SevWarn, "i18n.missing_file", "i18n/en.json", "the manifest has Chinese text but the package has no i18n/en.json (key: the Chinese text, value: English)"}}
	}
	en, err := LoadEnglish(b)
	if err != nil {
		return []Finding{{SevError, "i18n.invalid", "i18n/en.json", err.Error()}}
	}
	var out []Finding
	keys := make([]string, 0, len(texts))
	for k := range texts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.TrimSpace(en[k]) == "" {
			out = append(out, Finding{SevWarn, "i18n.missing", texts[k], "no English for " + clip(k, 40)})
		}
	}
	return out
}

func lintTests(fsys fs.FS, m *Manifest) []Finding {
	files, _ := fs.Glob(fsys, "tests/*.y*ml")
	if len(files) == 0 {
		return []Finding{{SevWarn, "tests.none", "tests", "no tests/*.yaml: a fixture per action proves it works without the real service"}}
	}
	var out []Finding
	tested := map[string]bool{}
	names := map[string]bool{}
	for _, a := range m.Actions {
		names[a.Name] = true
	}
	for _, f := range files {
		b, err := fs.ReadFile(fsys, f)
		if err != nil {
			continue
		}
		cases, err := parseTestFile(b)
		if err != nil {
			out = append(out, Finding{SevError, "tests.invalid", f, err.Error()})
			continue
		}
		for _, c := range cases {
			if !names[c.Action] {
				out = append(out, Finding{SevError, "tests.unknown_action", f, "case " + c.Name + ": no action " + c.Action})
				continue
			}
			tested[c.Action] = true
		}
	}
	for _, a := range m.Actions {
		if !tested[a.Name] {
			out = append(out, Finding{SevInfo, "tests.action_untested", "actions." + a.Name, "no test case runs this action"})
		}
	}
	return out
}

func decodeStrict(b []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	return dec.Decode(v)
}
