package gui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// A phone is 340-390 DIP wide in layout units. Every settings page and every form that opens from them must fit that:
// no text outside the window, no short label broken into a column of letters. The sweep opens each page at both widths,
// in both languages, and measures what the toolkit laid out.

type sweepCase struct {
	name  string
	setup func(t *testing.T, a *App)
}

func sweepCases() []sweepCase {
	var out []sweepCase
	for _, tab := range settingsTabs() {
		label := tab.label
		out = append(out, sweepCase{"tab-" + label, func(t *testing.T, a *App) {
			if label == "代理" {
				a.px = newPxgFake()
			}
			if label == "插件" {
				a.plug = newPgFake()
				a.pg.sync = true
			}
			a.openSettings(label)
		}})
	}
	pgDetail := func(id string) func(t *testing.T, a *App) {
		return func(t *testing.T, a *App) {
			a.plug = newPgFake()
			a.pg.sync = true
			a.openSettings("插件")
			a.pguiOpenDetail(a.settings.pguiPage(), id)
		}
	}
	proxyWith := func(edit bool) func(t *testing.T, a *App) {
		return func(t *testing.T, a *App) {
			fk := newPxgFake()
			fk.mode = pxgModeCustom
			fk.list = []pxgProxy{{ID: "p1", Name: "办公室", Kind: pxgHTTPS, Host: "proxy.corp.example", Port: 443, User: "u", HasPassword: true, SSH: true, NoProxy: "localhost,.corp.example"}}
			fk.def = "p1"
			a.px = fk
			a.openSettings("代理")
			if edit {
				a.pxgOpenEdit(fk.list[0])
			}
		}
	}
	out = append(out,
		sweepCase{"model-add", func(t *testing.T, a *App) {
			a.openSettings("AI助手")
			a.settings.modelPage().edit = &modelEdit{}
		}},
		sweepCase{"tpl-new", func(t *testing.T, a *App) {
			a.openSettings("指令")
			e := newTplEdit(nil)
			e.params = append(e.params, &tplParamEdit{name: "service"})
			a.settings.tplPage().edit = e
		}},
		sweepCase{"group-rename", func(t *testing.T, a *App) {
			a.openSettings("分组")
			a.settings.renaming, a.settings.renameTo = "生产", "生产"
		}},
		sweepCase{"plugin-cloudflare", pgDetail("cloudflare")},
		sweepCase{"plugin-shellbox", pgDetail("shellbox")},
		sweepCase{"proxy-list", proxyWith(false)},
		sweepCase{"proxy-edit", proxyWith(true)},
		sweepCase{"form-new", func(t *testing.T, a *App) { a.openForm("") }},
		sweepCase{"form-edit", func(t *testing.T, a *App) { a.openForm("tokyo-web-01") }},
		sweepCase{"form-key", func(t *testing.T, a *App) {
			a.openForm("")
			a.form.authIdx = 1
		}},
		sweepCase{"form-windows", func(t *testing.T, a *App) { a.openForm("win-build") }},
	)
	for _, kind := range []string{"install", "upgrade", "uninstall", "push", "config"} {
		kind := kind
		out = append(out, sweepCase{"agent-" + kind, func(t *testing.T, a *App) {
			a.openAgentDialog(kind, []string{"tokyo-web-01"})
		}})
	}
	return out
}

// sweepProblems lists what is wrong with the laid-out frame at the given width.
func sweepProblems(tt *ui.Tester, width float32) []string {
	var out []string
	seen := map[string]bool{}
	// The strip of page tabs scrolls sideways on purpose: its tabs lie beyond the window's edge.
	strip := map[string]bool{}
	stripY := float32(-1)
	for i, tab := range settingsTabs() {
		strip[tr(tab.label)] = true
		if r, ok := tt.Find(tr(tab.label)); ok && i == 0 {
			stripY = r.Y
		}
	}
	for _, s := range tt.Texts() {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		r, ok := tt.Find(s)
		if !ok {
			continue
		}
		if strip[s] && stripY >= 0 && r.Y > stripY-6 && r.Y < stripY+6 {
			continue
		}
		if r.X < -0.5 || r.X+r.W > width+0.5 {
			out = append(out, fmt.Sprintf("%q is outside the window: x %.0f..%.0f of %.0f", s, r.X, r.X+r.W, width))
		}
		// A short label (one the user reads at a glance) that takes more than three lines is squeezed. A box taller than
		// three lines counts only when the text would not fit its width in three lines: a heading
		// stretched by a taller neighbour in its row is still one line.
		if n := utf8.RuneCountInString(s); n <= 28 && !strings.ContainsAny(s, "\n") && r.H > 3*20 && r.W > 0 {
			if lines := estTextWidth(s) / r.W; lines > 3 {
				out = append(out, fmt.Sprintf("%q is squeezed into about %.0f lines (%.0fx%.0f)", s, lines, r.W, r.H))
			}
		}
	}
	// Controls too: a button or an input that lies past the edge cannot be tapped (the tab strip excepted).
	for _, n := range tt.AccessAll() {
		b := n.Bounds
		if n.Name == "" || b.W <= 0 || strip[n.Name] || (b.X >= -0.5 && b.X+b.W <= width+0.5) {
			continue
		}
		out = append(out, fmt.Sprintf("control %q (%v) is outside the window: x %.0f..%.0f of %.0f", n.Name, n.Role, b.X, b.X+b.W, width))
	}
	return out
}

// A set of choices that cannot fit a phone's width becomes a wrapping row of chips; at a desktop's width it stays a
// segmented control (a radio group), as it always was.
func TestChoicesWrapOnlyWhenNarrow(t *testing.T) {
	for _, c := range []struct {
		width int
		chips bool
	}{{340, true}, {1100, false}} {
		a := fixture(t)
		a.setLang("en")
		a.openForm("")
		tt := ui.NewTester(a.View, c.width, 2600)
		settle(tt)
		_, isButton := tt.AccessByRole(ui.RoleButton, "Whichever is larger")
		if isButton != c.chips {
			t.Errorf("width %d: the billing basis choices as chips = %v, want %v", c.width, isButton, c.chips)
		}
	}
}

func TestSettingsAndFormsFitAPhone(t *testing.T) {
	// A user's language file adds a segment to the language choice: the page has to fit that too.
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	langDir := i18n.UserDir()
	if err := os.MkdirAll(langDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(langDir, "ja.json"), []byte(`{"code":"ja","name":"日本語","strings":{"设置":"設定"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, errs := i18n.LoadDir(langDir); len(errs) > 0 {
		t.Fatal(errs)
	}
	defer i18n.Set(i18n.ZH)
	for _, lang := range []string{"zh", "en"} {
		for _, width := range []int{340, 390} {
			for _, sc := range sweepCases() {
				sc, lang, width := sc, lang, width
				t.Run(fmt.Sprintf("%s/%s/%d", sc.name, lang, width), func(t *testing.T) {
					a := fixture(t)
					a.setLang(lang)
					sc.setup(t, a)
					tt := ui.NewTester(a.View, width, 2600)
					tt.SetInsets(28, 0, 24, 0)
					settle(tt)
					if os.Getenv("SWEEP_SHOTS") != "" {
						shot(t, tt, fmt.Sprintf("sweep-%s-%s-%d", sc.name, lang, width))
					}
					for _, p := range sweepProblems(tt, float32(width)) {
						t.Error(p)
					}
				})
			}
		}
	}
}
