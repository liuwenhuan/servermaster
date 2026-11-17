package gui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func pimpOpen(t *testing.T, w, h int) (*App, *pgFake, *ui.Tester) {
	t.Helper()
	a, f := pgApp(t)
	tt := pgOpen(t, a, w, h)
	a.pguiOpenImport(nil)
	settle(tt)
	return a, f, tt
}

func pimpZip(t *testing.T, name string) string {
	p := filepath.Join(t.TempDir(), name)
	_ = os.WriteFile(p, []byte("zip"), 0o600)
	return p
}

func pimpType(t *testing.T, tt *ui.Tester, label, s string) {
	t.Helper()
	pgFocusBelow(t, tt, label)
	tt.Type(s)
	settle(tt)
}

func TestPimpBothSourcesVisible(t *testing.T) {
	_, _, tt := pimpOpen(t, 1100, 900)
	pgWant(t, tt, "从文件导入", "从 git 链接导入", "选择文件…", "git 链接", "分支、标签或提交", "下一步")
	pgNot(t, tt, "压缩包或 git 链接 ", "已选择文件", "已填写 git 链接")
	if r, _ := tt.Find("下一步"); r.W == 0 {
		t.Fatal("no primary button")
	}
	shot(t, tt, "pimp-light")
}

func TestPimpExclusiveBothWays(t *testing.T) {
	a, _, tt := pimpOpen(t, 1100, 900)
	f := a.pg.imp

	// file chosen: git side disabled with the reason
	a.openDialog = func() string { return "/tmp/hello.zip" }
	pgClick(t, tt, "选择文件…")
	pgWant(t, tt, "hello.zip", "已选择文件，要改用 git 链接请先清除文件")
	pimpType(t, tt, "git 链接", "https://x.example/a.git")
	if f.gitURL != "" {
		t.Fatalf("git input took text while a file is chosen: %q", f.gitURL)
	}
	// clear the file: restored
	pgClick(t, tt, "清除文件")
	pgNot(t, tt, "已选择文件，要改用")
	pimpType(t, tt, "git 链接", "https://x.example/a.git")
	if f.gitURL != "https://x.example/a.git" {
		t.Fatalf("git input not restored: %q", f.gitURL)
	}
	// link filled: file side disabled with the reason
	pgWant(t, tt, "已填写 git 链接，要改用文件请先清空链接")
	_ = tt.Click("选择文件…")
	settle(tt)
	if f.path != "" {
		t.Fatalf("picked a file while a link is filled: %q", f.path)
	}
	// clear the link: restored
	f.gitURL = ""
	settle(tt)
	pgNot(t, tt, "已填写 git 链接，要改用")
	pgClick(t, tt, "选择文件…")
	if f.path == "" {
		t.Fatal("file side not restored")
	}
}

func TestPimpPrimaryButtonAndHttps(t *testing.T) {
	a, f, tt := pimpOpen(t, 1100, 900)
	w := a.pg.imp
	_ = tt.Click("下一步")
	settle(tt)
	if w.step != 0 || len(f.staged) != 0 {
		t.Fatal("next worked with no source")
	}
	pimpType(t, tt, "git 链接", "http://example.com/x.git")
	pgWant(t, tt, "只支持 https:// 开头的 git 链接")
	_ = tt.Click("下一步")
	settle(tt)
	if w.step != 0 || len(f.staged) != 0 {
		t.Fatal("next worked with a non-https link")
	}
	w.gitURL = "https://example.com/hello.git"
	settle(tt)
	pgNot(t, tt, "只支持 https:// 开头的 git 链接")
	if !w.sourceOK() {
		t.Fatal("valid link rejected")
	}
	// a ref without a link is not a source
	w.gitURL, w.gitRef = "", "v1"
	settle(tt)
	pgWant(t, tt, "请先填写 git 链接")
	if w.sourceOK() {
		t.Fatal("ref alone accepted")
	}
}

func TestPimpDropOnWindow(t *testing.T) {
	a, _, tt := pimpOpen(t, 1100, 900)
	f := a.pg.imp
	r, ok := tt.Find("从文件导入")
	if !ok {
		t.Fatal("no file block")
	}
	p1, p2 := pimpZip(t, "a.zip"), pimpZip(t, "b.zip")
	if !tt.DropFiles(r.X+10, r.Y+10, p1, p2) {
		t.Fatal("window does not take dropped files")
	}
	settle(tt)
	if f.path != p1 || f.step != 0 {
		t.Fatalf("drop: path %q step %d", f.path, f.step)
	}
	pgWant(t, tt, "一次只能导入一个文件，已取第一个：a.zip")
	// a link filled first wins over the drop
	f.path, f.note, f.gitURL = "", "", "https://example.com/x.git"
	settle(tt)
	tt.DropFiles(r.X+10, r.Y+10, p1)
	settle(tt)
	if f.path != "" {
		t.Fatalf("drop overrode the link: %q", f.path)
	}
	pgWant(t, tt, "已填写 git 链接，要改用文件请先清空链接")
}

func TestPimpNextToConfirm(t *testing.T) {
	a, f, tt := pimpOpen(t, 1100, 1000)
	a.openDialog = func() string { return "/tmp/danger.zip" }
	pgClick(t, tt, "选择文件…")
	pgClick(t, tt, "下一步")
	pgWant(t, tt, "Shellbox 2", "危险：这个插件包含会运行的代码", "我已了解风险并信任这个来源")
	_ = tt.Click("导入")
	settle(tt)
	if len(f.installs) != 0 {
		t.Fatal("installed without the tick")
	}
	pgClick(t, tt, "取消")

	a.pguiOpenImport(nil)
	settle(tt)
	pimpType(t, tt, "git 链接", "https://example.com/hello.git")
	pimpType(t, tt, "分支、标签或提交", "v1")
	pgClick(t, tt, "下一步")
	pgWant(t, tt, "https://example.com/hello.git", "分支/标签：v1")
	pgClick(t, tt, "导入")
	if len(f.installs) != 1 {
		t.Fatalf("git path not installed: %q", tt.Texts())
	}
}

func TestPimpShots(t *testing.T) {
	a, _, tt := pimpOpen(t, 1100, 900)
	a.openDialog = func() string { return "/tmp/hello.zip" }
	pgClick(t, tt, "选择文件…")
	shot(t, tt, "pimp-file-chosen")
	a.themeMode = ThemeDark
	a.themeAnimAt = a.themeAnimAt.Add(-1)
	settle(tt)
	shot(t, tt, "pimp-dark")
	a.themeMode = ThemeLight
	a.setGlass(glassRegular)
	settle(tt)
	shot(t, tt, "pimp-glass")
	a.setGlass(glassOff)
	tt.SetSize(420, 780)
	settle(tt)
	shot(t, tt, "pimp-narrow")
	a.setLang("en")
	defer a.setLang("zh")
	tt.SetSize(1100, 900)
	a.pg.imp.path = ""
	a.pg.imp.gitURL = "http://x"
	settle(tt)
	pgWant(t, tt, "Import from file", "Import from a git link", "Next")
	shot(t, tt, "pimp-en")
}
