package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var cjk = regexp.MustCompile(`[\x{4e00}-\x{9fff}]`)

// Every string the code asks to translate has an English entry, and every entry still has a user in the code,
// so the dictionary neither lags behind a change of wording nor collects dead entries.
func TestEveryTranslatedStringHasEnglish(t *testing.T) {
	used := map[string]string{}
	root := ".."
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") || strings.Contains(p, "/i18n/") {
			return err
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.Ident:
				name = fn.Name
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok {
					name = x.Name + "." + fn.Sel.Name
				}
			}
			if name != "tr" && name != "i18n.Tr" && name != "i18n.Both" {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					used[s] = p
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var lack []string
	for s := range used {
		if _, ok := dicts[EN][s]; !ok && cjk.MatchString(s) {
			lack = append(lack, s)
		}
	}
	sort.Strings(lack)
	for _, s := range lack {
		t.Errorf("no English for %q (%s)", s, used[s])
	}
	var dead []string
	for k := range dicts[EN] {
		if _, ok := used[k]; !ok {
			dead = append(dead, k)
		}
	}
	sort.Strings(dead)
	if len(dead) > 0 {
		t.Logf("%d dictionary entries are not used by a tr(\"…\") call directly (dynamic uses are fine): first %q", len(dead), dead[:min(len(dead), 5)])
	}
}

// The errors that translate when read are not wrapped in a call the scan above sees.
var trErrors = []string{"导出密码不正确，或文件已损坏", "这个文件已加密，需要输入导出密码"}

func TestTranslatedErrorsHaveEnglish(t *testing.T) {
	for _, s := range trErrors {
		if _, ok := dicts[EN][s]; !ok {
			t.Errorf("no English for %q", s)
		}
	}
}

func TestLanguageFilesAddAndOverride(t *testing.T) {
	defer Set(ZH)
	dir := t.TempDir()
	write := func(name, body string) { os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644) }
	write("ja.json", `{"code":"ja","name":"日本語","strings":{"设置":"設定","取消":""}}`)
	write("en-extra.json", `{"code":"en","name":"English","strings":{"设置":"Preferences"}}`)
	write("bad.json", `{"code":"zh","name":"x","strings":{}}`)
	write("worse.json", `not json`)
	write("note.txt", `ignored`)
	loaded, errs := LoadDir(dir)
	if len(loaded) != 2 || len(errs) != 2 {
		t.Fatalf("loaded %v, errors %v", loaded, errs)
	}
	if n, ok := nameOf(Lang("ja")); !ok || n != "日本語" {
		t.Fatalf("languages %+v", Languages())
	}
	Set(Lang("ja"))
	if got := Tr("设置"); got != "設定" {
		t.Errorf("ja: %q", got)
	}
	if got := Tr("取消"); got != "Cancel" { // empty in the file: falls back to English
		t.Errorf("fallback: %q", got)
	}
	Set(EN)
	if got := Tr("设置"); got != "Preferences" { // a user file overrides a built-in string
		t.Errorf("override: %q", got)
	}
	Set(ZH)
	if got := Tr("设置"); got != "设置" {
		t.Errorf("zh: %q", got)
	}
	if b, err := Template("fr", "Français"); err != nil || !strings.Contains(string(b), `"hints"`) {
		t.Errorf("template: %v", err)
	}
	t.Setenv("LANGUAGE", "")
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	if FromEnv() != Lang("ja") {
		t.Errorf("from env: %q", FromEnv())
	}
	t.Setenv("LC_ALL", "zh_TW.UTF-8")
	if FromEnv() != ZH {
		t.Errorf("zh env: %q", FromEnv())
	}
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	if FromEnv() != EN {
		t.Errorf("unknown language: %q", FromEnv())
	}
}

func nameOf(l Lang) (string, bool) {
	for _, i := range Languages() {
		if i.Lang == l {
			return i.Name, true
		}
	}
	return "", false
}

// Windows and macOS set no LANG: the display languages of the system decide there (a Chinese Windows got English).
func TestFromSystemUsesTheDisplayLanguagesWithoutEnv(t *testing.T) {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		t.Setenv(k, "")
	}
	for _, c := range []struct {
		tags []string
		want Lang
	}{
		{[]string{"zh-Hans-CN", "en-US"}, ZH},
		{[]string{"zh-Hant-TW"}, ZH},
		{[]string{"ja-JP"}, Lang("ja")},
		{[]string{"de-DE", "zh-Hans-CN"}, ZH}, // the first language the app has
		{[]string{"de-DE"}, EN},
		{nil, EN},
	} {
		if got := FromSystem(c.tags); got != c.want {
			t.Errorf("%v: %q, want %q", c.tags, got, c.want)
		}
	}
	t.Setenv("LANG", "en_US.UTF-8") // a set variable still decides (Linux)
	if got := FromSystem([]string{"zh-Hans-CN"}); got != EN {
		t.Errorf("env ignored: %q", got)
	}
}

func TestSplitMultiSZ(t *testing.T) {
	buf := []uint16{'z', 'h', '-', 'C', 'N', 0, 'e', 'n', '-', 'U', 'S', 0, 0}
	got := splitMultiSZ(buf)
	if len(got) != 2 || got[0] != "zh-CN" || got[1] != "en-US" {
		t.Fatalf("%q", got)
	}
	if splitMultiSZ([]uint16{0, 0}) != nil || splitMultiSZ(nil) != nil {
		t.Fatal("empty list")
	}
}
