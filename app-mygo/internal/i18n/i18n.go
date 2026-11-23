// Package i18n translates the app's text. The source language is Chinese: every user-visible string is written
// once in the code in Chinese and wrapped in Tr, which looks it up in the language chosen and falls back to
// English, then to the Chinese text itself.
//
// The translations are files, one per language: lang/<code>.json, embedded in the program, and the same kind of
// file in the user's own directory (see LoadDir), which adds languages or overrides single strings of the
// embedded ones without rebuilding anything. A file looks like
//
//	{ "code": "en", "name": "English", "strings": { "设置": "Settings", ... } }
//
// where the keys are the Chinese source strings (see Template).
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Lang is a language code: "zh" (the source language), "en", or the code of any language file.
type Lang string

const (
	ZH Lang = "zh" // 简体中文, the language of the source text
	EN Lang = "en"
)

// Info describes a language for the settings page.
type Info struct {
	Lang    Lang
	Name    string // the language's own name
	Builtin bool   // false: it comes from a file in the user's directory
}

//go:embed lang/*.json
var embedded embed.FS

type file struct {
	Code    string            `json:"code"`
	Name    string            `json:"name"`
	Strings map[string]string `json:"strings"`
}

var (
	current atomic.Value // Lang
	mu      sync.Mutex
	dicts   = map[Lang]map[string]string{}
	names   = map[Lang]string{}
	user    = map[Lang]bool{} // languages that exist only as user files
	missing = map[string]bool{}
)

var codeRx = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

func init() {
	current.Store(ZH)
	ents, _ := embedded.ReadDir("lang")
	for _, e := range ents {
		b, err := embedded.ReadFile("lang/" + e.Name())
		if err != nil {
			panic(err)
		}
		if _, err := load(b, false); err != nil {
			panic(fmt.Sprintf("i18n: embedded %s: %v", e.Name(), err))
		}
	}
}

// load parses one language file and merges it into the dictionaries.
func load(b []byte, fromUser bool) (Lang, error) {
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return "", err
	}
	if !codeRx.MatchString(f.Code) || f.Code == string(ZH) {
		return "", fmt.Errorf("bad language code %q", f.Code)
	}
	if strings.TrimSpace(f.Name) == "" {
		return "", fmt.Errorf("the language file has no name")
	}
	l := Lang(f.Code)
	mu.Lock()
	defer mu.Unlock()
	if dicts[l] == nil {
		dicts[l] = map[string]string{}
		user[l] = fromUser
	}
	names[l] = f.Name
	for k, v := range f.Strings {
		if v != "" { // an empty value is "not translated yet"
			dicts[l][k] = v
		}
	}
	return l, nil
}

// LoadDir reads every *.json language file in dir. A file for a language the program has adds to it, replacing
// the strings it names; a file for any other code adds a language. A bad file is reported and skipped; a missing
// directory is not an error.
func LoadDir(dir string) (loaded []Lang, errs []error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if fi, err := e.Info(); err != nil || fi.Size() > 4<<20 {
			errs = append(errs, fmt.Errorf("%s: unreadable or larger than 4 MB", p))
			continue
		}
		b, err := os.ReadFile(p)
		if err == nil {
			var l Lang
			if l, err = load(b, true); err == nil {
				loaded = append(loaded, l)
				continue
			}
		}
		errs = append(errs, fmt.Errorf("%s: %w", p, err))
	}
	return loaded, errs
}

// UserDir is where the user's own language files go: <config dir>/servermaster/lang.
func UserDir() string {
	d, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "servermaster", "lang")
}

// Languages lists the languages in the order the settings show them: Chinese, English, then the others by code.
func Languages() []Info {
	mu.Lock()
	defer mu.Unlock()
	out := []Info{{ZH, "简体中文", true}}
	var codes []string
	for l := range dicts {
		codes = append(codes, string(l))
	}
	sort.Slice(codes, func(i, j int) bool {
		if (codes[i] == "en") != (codes[j] == "en") {
			return codes[i] == "en"
		}
		return codes[i] < codes[j]
	})
	for _, c := range codes {
		out = append(out, Info{Lang(c), names[Lang(c)], !user[Lang(c)]})
	}
	return out
}

// Register adds strings to a language (tests, and code that has a few of its own).
func Register(l Lang, d map[string]string) {
	mu.Lock()
	defer mu.Unlock()
	if dicts[l] == nil {
		dicts[l] = map[string]string{}
	}
	for k, v := range d {
		dicts[l][k] = v
	}
}

// Set chooses the language Tr translates to.
func Set(l Lang) { current.Store(l) }

// Get is the language in use.
func Get() Lang { return current.Load().(Lang) }

// Valid reports whether l is a language the app has.
func Valid(l Lang) bool {
	if l == ZH {
		return true
	}
	mu.Lock()
	defer mu.Unlock()
	_, ok := dicts[l]
	return ok
}

// FromEnv picks the language of the desktop ($LANGUAGE, $LC_ALL, $LC_MESSAGES, $LANG): Chinese for zh_*, a
// language the app has a file for, otherwise English.
func FromEnv() Lang {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		val := os.Getenv(k)
		if val == "" {
			continue
		}
		// The first variable that is set decides; LANGUAGE may list several languages in order of preference.
		for _, v := range strings.Split(strings.ToLower(val), ":") {
			if i := strings.IndexAny(v, "_.@"); i >= 0 {
				v = v[:i]
			}
			switch {
			case v == "" || v == "c" || v == "posix":
			case v == "zh":
				return ZH
			case Valid(Lang(v)):
				return Lang(v)
			}
		}
		return EN
	}
	return EN
}

// FromSystem picks the language of the desktop: the environment variables when one is set (Linux), else the
// languages the system reports, most preferred first, as BCP 47 tags (Windows and macOS set no LANG: their display
// languages come from mygo's PreferredLanguages, e.g. ["zh-Hans-CN", "en-US"]). Chinese for zh, a language the app
// has a file for, otherwise English.
func FromSystem(tags []string) Lang {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if os.Getenv(k) != "" {
			return FromEnv()
		}
	}
	for _, t := range tags {
		v := strings.ToLower(strings.TrimSpace(t))
		if i := strings.IndexAny(v, "-_"); i >= 0 {
			v = v[:i]
		}
		switch {
		case v == "":
		case v == "zh":
			return ZH
		case Valid(Lang(v)):
			return Lang(v)
		}
	}
	return EN
}

// Tr translates a Chinese source string. A language without an entry falls back to English, then to the Chinese.
func Tr(zh string) string {
	l := Get()
	if l == ZH || zh == "" {
		return zh
	}
	mu.Lock()
	defer mu.Unlock()
	if v, ok := dicts[l][zh]; ok {
		return v
	}
	missing[zh] = true
	if v, ok := dicts[EN][zh]; ok {
		return v
	}
	return zh
}

// Both is for text shown to a person on the far side of a connection whose language this program cannot know, a
// server's terminal: the English text first, then the text in the current language (when that is not English).
func Both(zh string) []string {
	en := ""
	if zh != "" {
		mu.Lock()
		en = dicts[EN][zh]
		mu.Unlock()
	}
	if en == "" {
		en = zh
	}
	if l := Get(); l == EN || zh == "" {
		return []string{en}
	}
	if loc := Tr(zh); loc != en {
		return []string{en, loc}
	}
	return []string{en}
}

// Missing lists the strings asked for that the current language has no entry for.
func Missing() []string {
	mu.Lock()
	defer mu.Unlock()
	out := make([]string, 0, len(missing))
	for k := range missing {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Entries is how many strings a language has.
func Entries(l Lang) int {
	mu.Lock()
	defer mu.Unlock()
	return len(dicts[l])
}

// Template is a starting point for a new language: a language file with every source string as a key with an
// empty value (empty means "not translated yet"), and the English of each in "hints", which loading ignores.
func Template(code, name string) ([]byte, error) {
	mu.Lock()
	en := dicts[EN]
	out := struct {
		Code    string            `json:"code"`
		Name    string            `json:"name"`
		Strings map[string]string `json:"strings"`
		Hints   map[string]string `json:"hints"`
	}{code, name, make(map[string]string, len(en)), make(map[string]string, len(en))}
	for k, v := range en {
		out.Strings[k], out.Hints[k] = "", v
	}
	mu.Unlock()
	return json.MarshalIndent(out, "", "  ")
}
