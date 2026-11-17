package gui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/agent"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/jobs"
)

// 区域 C（设置各页、主机表单、批量执行、费用、测试面板、代理/agent、插件、文件窗口、导入、结果窗口）在
// 0.85–1.3 字号下的布局矩阵。字号用 Context.SetZoom 实现（见 fontprefs.go），所以内容可用宽度是窗口宽度除以倍率：
// 窄窗口 + 大字号时，写死的宽度才是问题；高度会跟着一起放大。

func flcSetup(t *testing.T, w, h int, scale float32, lang string) (*App, *ui.Tester) {
	t.Helper()
	a := fixture(t)
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	t.Cleanup(func() { newWindow = old; i18n.Set(i18n.ZH) })
	if lang != "zh" {
		a.setLang(lang)
	}
	tt := ui.NewTesterWith(a.View, w, h, testTextScaleOpts(scale))
	settle(tt)
	return a, tt
}

// flcWidths are the window widths to try at zoom sc; the narrowest is the narrowest window that zoom allows.
func flcWidths(sc float32) []int {
	if raceOn {
		return []int{minWindowFor(sc), 900}
	}
	return []int{minWindowFor(sc), 640, 900, 1400}
}

func flcScales() []float32 {
	if raceOn {
		return []float32{maxTextScale}
	}
	return []float32{minTextScale, 1, maxTextScale}
}

func flcLangs() []string {
	if raceOn {
		return []string{"zh"}
	}
	return []string{"zh", "en"}
}

func flcOverlap(a, b ui.Rect) (float32, float32) {
	w := min(a.X+a.W, b.X+b.W) - max(a.X, b.X)
	h := min(a.Y+a.H, b.Y+b.H) - max(a.Y, b.Y)
	return w, h
}

func flcContains(outer, inner ui.Rect) bool {
	return inner.X >= outer.X-1 && inner.Y >= outer.Y-1 && inner.X+inner.W <= outer.X+outer.W+1 && inner.Y+inner.H <= outer.Y+outer.H+1
}

// flcAudit checks the frame: every visible control lies inside the window horizontally, no two controls
// (buttons, fields, switches) partly overlap, and a button's own text stays inside the button.
// flcOnly, when set, limits the audit to the controls with these names (a strip over the page, whose
// background has controls of its own that the strip hides).
var flcOnly map[string]bool

func flcAudit(t *testing.T, tt *ui.Tester, w, h int, s float32, what string) {
	t.Helper()
	win := ui.Rect{W: float32(w), H: float32(h)}
	barTop := float32(h) - statusBarHeight*s // controls scrolled under the status bar are clipped by it, not overlapped
	strip := map[string]bool{}               // the pill tabs scroll sideways by design
	for _, st := range settingsTabs() {
		strip[tr(st.label)] = true
	}
	var ctl []ui.AccessInfo
	all := tt.AccessAll()
	var scrolls []ui.Rect
	for _, in := range all {
		if in.Role == ui.RoleScroll && in.Bounds.W > 0 && in.Bounds.H > 0 {
			scrolls = append(scrolls, in.Bounds)
		}
	}
	for _, in := range all {
		if in.Offscreen || in.Bounds.W <= 0 || in.Bounds.H <= 0 || flcOnly != nil && !flcOnly[in.Name] {
			continue
		}
		switch in.Role {
		case ui.RoleButton, ui.RoleTextField, ui.RoleCheckBox, ui.RoleSwitch, ui.RoleTab, ui.RoleComboBox, ui.RoleRadio:
		default:
			continue
		}
		b, orig := in.Bounds, in.Bounds
		// Bounds are not clipped by the scroll area the control sits in: clip them here; what lies wholly outside
		// is scrolled away.
		hidden := false
		for _, sc := range scrolls {
			if w, h := flcOverlap(sc, b); w <= 0 || h <= 0 || flcContains(sc, b) {
				continue
			}
			cx, cy := b.X+b.W/2, b.Y+b.H/2
			if cx < sc.X || cx > sc.X+sc.W || cy < sc.Y || cy > sc.Y+sc.H {
				hidden = true
				break
			}
			x0, y0 := max(b.X, sc.X), max(b.Y, sc.Y)
			x1, y1 := min(b.X+b.W, sc.X+sc.W), min(b.Y+b.H, sc.Y+sc.H)
			b = ui.Rect{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
			in.Bounds = b
		}
		if hidden {
			continue
		}
		if b.Y+b.H > barTop+1 || strip[in.Name] && b.Y < 200 {
			continue
		}
		ctl = append(ctl, in)
		if orig.X < -1 || orig.X+orig.W > win.W+1 {
			t.Errorf("%s: %v %q sticks out of the window horizontally: %+v (window %d)", what, in.Role, in.Name, orig, w)
		}
		if lab, ok := tt.Find(in.Name); ok && in.Name != "" && in.Role == ui.RoleButton {
			if lab.H > 0 && lab.W > 0 && !flcContains(b, lab) && flcContains(win, lab) && strings.TrimSpace(in.Name) != "" && lab.Y >= b.Y-20 && lab.Y <= b.Y+b.H {
				// the first label of that text may belong to another element; only complain when it is clearly this one
				if lab.X >= b.X-2 && lab.X <= b.X+b.W {
					t.Errorf("%s: button %q text %+v does not fit its box %+v", what, in.Name, lab, b)
				}
			}
		}
	}
	for i := range ctl {
		for j := i + 1; j < len(ctl); j++ {
			a, b := ctl[i], ctl[j]
			ow, oh := flcOverlap(a.Bounds, b.Bounds)
			if ow <= 2 || oh <= 2 {
				continue
			}
			if flcContains(a.Bounds, b.Bounds) || flcContains(b.Bounds, a.Bounds) {
				continue // a control inside another (a field with its clear button)
			}
			t.Errorf("%s: %v %q %+v overlaps %v %q %+v", what, a.Role, a.Name, a.Bounds, b.Role, b.Name, b.Bounds)
		}
	}
}

// flcRich is an app whose services, plugins, proxies and agents have something to show, so the settings pages
// are not just their empty states.
func flcRich(t *testing.T) *App {
	t.Helper()
	a, fa := agentApp(t)
	fa.install("tokyo-web-01", agent.State{})
	a.refreshAgentStates()
	a.plug = newPgFake()
	a.pg.sync = true
	px := newPxgFake()
	px.list = []pxgProxy{
		{ID: "p1", Name: "出口A", Kind: pxgSocks5, Host: "10.0.0.2", Port: 1080, SSH: true},
		{ID: "p2", Name: "仅应用", Kind: pxgHTTP, Host: "10.0.0.3", Port: 8080, SSH: false},
	}
	a.px = px
	return a
}

func flcName(lang string, w int, s float32) string { return fmt.Sprintf("%s/w%d/s%.2f", lang, w, s) }

// 设置各页：每页都打开一遍。
func TestFontScaleSettingsPages(t *testing.T) {
	const h = 760
	for _, lang := range flcLangs() {
		for _, s := range flcScales() {
			for _, w := range flcWidths(s) {
				t.Run(flcName(lang, w, s), func(t *testing.T) {
					a, tt := flcSetup(t, w, h, s, lang)
					rich := flcRich(t)
					a.svc, a.agent, a.plug, a.px = rich.svc, rich.agent, rich.plug, rich.px
					a.pg.sync = true
					a.refreshAgentStates()
					a.openSettings("")
					settle(tt)
					for i, st := range settingsTabs() {
						a.settings.tab = i
						settle(tt)
						what := fmt.Sprintf("%s settings/%s", flcName(lang, w, s), st.label)
						flcAudit(t, tt, w, h, s, what)
						if s == maxTextScale && (w == minWindowFor(s) || w == 900) {
							shot(t, tt, fmt.Sprintf("flc-set-%s-%d-%d", lang, w, i))
						}
					}
				})
			}
		}
	}
}

// flcSurface opens one screen of the area on a fresh app.
type flcSurface struct {
	name string
	h    int
	open func(t *testing.T) *App
}

func flcSurfaces() []flcSurface {
	two := []string{"tokyo-web-01", "fra-db-01"}
	return []flcSurface{
		{"form-new", 760, func(t *testing.T) *App { a := fixture(t); a.openForm(""); return a }},
		{"form-edit", 900, func(t *testing.T) *App { a := fixture(t); a.openForm("tokyo-web-01"); return a }},
		{"batch", 760, func(t *testing.T) *App { a := fixture(t); a.openBatch(two); return a }},
		{"tests", 760, func(t *testing.T) *App { a, _, _, _ := m34App(t); a.openTests(two); return a }},
		{"billing", 760, func(t *testing.T) *App { a, _, _, _ := m34App(t); a.openBilling(); return a }},
		{"agent-install", 760, func(t *testing.T) *App { a, _ := agentApp(t); a.openAgentDialog("install", two); return a }},
		{"agent-config", 900, func(t *testing.T) *App { a, _ := agentApp(t); a.openAgentDialog("config", two[:1]); return a }},
		{"delhost", 760, func(t *testing.T) *App {
			a := fixture(t)
			a.delHost = &delHostDialog{id: "tokyo-web-01", name: "tokyo-web-01"}
			return a
		}},
		{"result-table", 760, func(t *testing.T) *App {
			a := fixture(t)
			table := "x\n__VPSM_RESULT__{\"ok\":true,\"title\":\"磁盘\",\"summary\":\"共两项挂载点，其中一项使用率偏高需要处理\",\"blocks\":[{\"kind\":\"table\",\"columns\":[\"挂载点\",\"使用率\",\"可用空间\"],\"rows\":[[\"/\",\"41%\",\"20G\"],[\"/data\",\"90%\",\"2G\"]]},{\"kind\":\"kv\",\"pairs\":[[\"版本\",\"25.1.1\"],[\"端口\",\"443\"]]},{\"kind\":\"link\",\"title\":\"分享链接\",\"url\":\"vless://id@{{host}}:443#n\",\"qr\":true}]}\n"
			b := resultBatch(t, a, "disk", table, jobs.OK)
			b.tpls[b.tplIdx].Result = true
			a.checkResult(b)
			return a
		}},
		{"newgroup", 760, func(t *testing.T) *App { a := fixture(t); a.newGrp = &newGroupDialog{}; return a }},
	}
}

func TestFontScaleSurfaces(t *testing.T) {
	for _, sf := range flcSurfaces() {
		for _, lang := range flcLangs() {
			for _, s := range flcScales() {
				for _, w := range flcWidths(s) {
					t.Run(sf.name+"/"+flcName(lang, w, s), func(t *testing.T) {
						a := sf.open(t)
						old := newWindow
						newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
						t.Cleanup(func() { newWindow = old; i18n.Set(i18n.ZH) })
						if lang != "zh" {
							a.setLang(lang)
						}
						tt := ui.NewTesterWith(a.View, w, sf.h, testTextScaleOpts(s))
						settle(tt)
						flcAudit(t, tt, w, sf.h, s, sf.name+" "+flcName(lang, w, s))
						if s == maxTextScale && lang == "zh" && (w == minWindowFor(s) || w == 900) {
							shot(t, tt, fmt.Sprintf("flc-%s-%d", sf.name, w))
						}
					})
				}
			}
		}
	}
}

func flcSwitch(t *testing.T, a *App, w, h int, s float32, lang string) *ui.Tester {
	old := newWindow
	newWindow = func(mygo.WindowOptions) *mygo.Window { return nil }
	t.Cleanup(func() { newWindow = old; i18n.Set(i18n.ZH) })
	if lang != "zh" {
		a.setLang(lang)
	}
	tt := ui.NewTesterWith(a.View, w, h, testTextScaleOpts(s))
	settle(tt)
	return tt
}

func TestFontScaleFlows(t *testing.T) {
	flows := []struct {
		name string
		h    int
		run  func(t *testing.T, w int, s float32, lang string) *ui.Tester
	}{
		{"plugin-detail", 900, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a := flcRich(t)
			a.openSettings("插件")
			tt := flcSwitch(t, a, w, 900, s, lang)
			if err := tt.Click("Cloudflare"); err != nil {
				t.Skipf("no Cloudflare row: %v", err)
			}
			settle(tt)
			return tt
		}},
		{"plugin-import", 900, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a := flcRich(t)
			a.openSettings("插件")
			tt := flcSwitch(t, a, w, 900, s, lang)
			err := tt.Click(tr("导入…"))
			for i := 0; err != nil && i < 6; i++ { // below the fold: scroll the page
				tt.Wheel(float32(w)/2, 400, 0, 600)
				settle(tt)
				err = tt.Click(tr("导入…"))
			}
			if err != nil {
				t.Fatalf("no import button: %v", err)
			}
			settle(tt)
			return tt
		}},
		{"proxy-form", 900, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a := flcRich(t)
			a.openSettings("代理")
			tt := flcSwitch(t, a, w, 900, s, lang)
			for _, b := range []string{tr("添加代理"), tr("编辑")} {
				if tt.Click(b) == nil {
					break
				}
			}
			settle(tt)
			return tt
		}},
		{"import-window", 760, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a := fixture(t)
			a.files = newFGCore(nil)
			a.igs = igPlans()
			tt := flcSwitch(t, a, w, 760, s, lang)
			dir := t.TempDir()
			if !tt.DropFiles(float32(w)/2, 750, fgTmp(t, dir, "hosts.csv", "a\n")) {
				t.Skip("window took no file")
			}
			settle(tt)
			_ = tt.Click(tr("导入主机"))
			pumpUntil(t, a, tt, "plan", func() bool { return a.ig != nil && a.ig.plan != nil && !a.ig.busy })
			settle(tt)
			return tt
		}},
		{"drop-bar", 760, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a := fixture(t)
			a.files = newFGCore(nil)
			a.igs = igPlans()
			tt := flcSwitch(t, a, w, 760, s, lang)
			dir := t.TempDir()
			if !tt.DropFiles(float32(w)/2, 750, fgTmp(t, dir, "ssh_config_of_a_rather_long_file_name.csv", "a\n")) {
				t.Skip("window took no file")
			}
			settle(tt)
			flcOnly = map[string]bool{tr("导入主机"): true, tr("在助手里打开"): true, tr("取消"): true}
			t.Cleanup(func() { flcOnly = nil })
			return tt
		}},
		{"test-panel-setup", 760, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a, _, _, _ := m34App(t)
			a.openTests([]string{"tokyo-web-01", "fra-db-01"})
			return flcSwitch(t, a, w, 760, s, lang)
		}},
		{"agent-log", 1000, func(t *testing.T, w int, s float32, lang string) *ui.Tester {
			a, _, _ := logFixture(t)
			a.openAgentLog("tokyo-web-01")
			tt := flcSwitch(t, a, w, 1000, s, lang)
			return tt
		}},
	}
	for _, fl := range flows {
		for _, lang := range flcLangs() {
			for _, s := range flcScales() {
				for _, w := range flcWidths(s) {
					t.Run(fl.name+"/"+flcName(lang, w, s), func(t *testing.T) {
						tt := fl.run(t, w, s, lang)
						flcAudit(t, tt, w, fl.h, s, fl.name+" "+flcName(lang, w, s))
						if s == maxTextScale && lang == "zh" && (w == minWindowFor(s) || w == 900) {
							shot(t, tt, fmt.Sprintf("flc-%s-%d", fl.name, w))
						}
					})
				}
			}
		}
	}
}
