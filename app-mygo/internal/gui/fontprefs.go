package gui

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
	terminal "github.com/vpsmaster/app-mygo/internal/termui"

	"github.com/vpsmaster/app-mygo/internal/actions"
)

// 字体设置：字体大小（整个界面按倍率缩放）、界面字体、等宽字体。
//
// 字体大小用 Context.SetZoom 实现：界面里的字号、图标、间距几乎都是写死的 DIP，TextScale 只改主题字号，
// 对它们没用；缩放整个内容则一切按比例变大，文字不会撑破固定高度的控件。代价是窗口内容的可用宽度变成
// 窗口宽度除以倍率，所以倍率有硬上限 maxTextScale。

// 字体大小的硬边界：设置、存储值、布局审计都以此为准。
const (
	maxTextScale float32 = 1.3
	minTextScale float32 = 0.85
)

const (
	keyTextScale = "ui.text_scale"
	keyFont      = "ui.font"
	keyFontMono  = "ui.font_mono"
)

func init() {
	actions.FontFamilyExists = fontFamilyExists
}

// textScaleLevels are the steps the settings page offers.
var textScaleLevels = []struct {
	v     float32
	label string
}{{0.9, tr("小")}, {1, tr("默认")}, {1.1, tr("中")}, {1.2, tr("大")}, {1.3, tr("特大")}}

// clampTextScale puts a scale inside [minTextScale, maxTextScale]; garbage becomes 1.
func clampTextScale(v float32) float32 {
	f := float64(v)
	if math.IsNaN(f) || math.IsInf(f, 0) || v <= 0 {
		return 1
	}
	return min(max(v, minTextScale), maxTextScale)
}

// parseTextScale reads the stored value; "" or garbage is 1, out-of-range values are clamped.
func parseTextScale(s string) float32 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 32)
	if err != nil {
		return 1
	}
	return clampTextScale(float32(f))
}

// textScalePercent is the scale as shown ("110%").
func textScalePercent(v float32) string {
	return strconv.Itoa(int(math.Round(float64(v)*100))) + "%"
}

// nearestTextScaleLevel is the index of the step closest to v.
func nearestTextScaleLevel(v float32) int {
	best := 0
	for i, l := range textScaleLevels {
		if math.Abs(float64(l.v-v)) < math.Abs(float64(textScaleLevels[best].v-v)) {
			best = i
		}
	}
	return best
}

// effectiveTextScale is what the windows zoom by: the user's choice when they made one (a stored setting other
// than the default), else the desktop's text scale (what a test passes as Preferences.TextScale too).
func (a *App) effectiveTextScale(system float32) float32 {
	if a.textScale > 0 && a.textScale != 1 {
		return a.textScale
	}
	if a.textScale == 1 && a.textScaleSet {
		return 1
	}
	return clampTextScale(system)
}

// setUITheme gives a window its theme and zoom. Every window's view calls it first.
func (a *App) setUITheme(c *ui.Context, tk *Tokens) {
	p := c.Preferences()
	sys := p.TextScale
	p.TextScale = 1 // the zoom does the scaling; the theme must not scale a second time
	c.SetTheme(uiTheme(tk, p))
	c.SetZoom(a.effectiveTextScale(sys))
}

var (
	fontBaseOnce       sync.Once
	baseFontUI         string
	baseFontMono       string
	curFontUI, curMono string // the families chosen now ("" = default)
)

// applyFontFamilies makes the chosen families the first of the interface and monospace font lists. The default
// lists stay behind them, so Chinese and other scripts the chosen family lacks fall back as before. An
// unknown family (uninstalled since, or a hand-edited value) is ignored.
func applyFontFamilies(ui_, mono string) (changed bool) {
	fontBaseOnce.Do(func() { baseFontUI, baseFontMono = fontUI, fontMono })
	if !fontFamilyExists(ui_, false) {
		ui_ = ""
	}
	if !fontFamilyExists(mono, true) {
		mono = ""
	}
	nu, nm := baseFontUI, baseFontMono
	if ui_ != "" {
		nu = fontName(ui_) + ", " + baseFontUI
	}
	if mono != "" {
		nm = fontName(mono) + ", " + baseFontMono
	}
	changed = nu != fontUI || nm != fontMono
	fontUI, fontMono = nu, nm
	curFontUI, curMono = ui_, mono
	return changed
}

// fontName quotes a family whose name holds a comma, so the list stays a list.
func fontName(n string) string { return strings.ReplaceAll(n, ",", " ") }

var (
	famOnce sync.Once
	famAll  []ui.FontFamily
)

var symbolFont = regexp.MustCompile(`(?i)symbol|icon|emoji|awesome|dingbat|wingding|webding|material|codicon|glyph|powerline|\bmath\b|cursor|^[.@#]`)

func systemFamilies() []ui.FontFamily {
	famOnce.Do(func() { famAll = ui.FontFamilies() })
	return famAll
}

// fontFamilyExists reports whether name is an installed family (and monospaced when mono); "" is always fine.
func fontFamilyExists(name string, mono bool) bool {
	if name == "" {
		return true
	}
	for _, f := range systemFamilies() {
		if f.Name == name {
			return !mono || f.Monospaced
		}
	}
	return false
}

// fontChoices lists the families the picker offers, sorted, without symbol and icon fonts.
func fontChoices(mono bool) []string {
	var out []string
	for _, f := range systemFamilies() {
		if f.Name == "" || symbolFont.MatchString(f.Name) || mono && !f.Monospaced {
			continue
		}
		out = append(out, f.Name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// loadFontPrefs reads the three settings and applies them; it reports whether anything changed.
func (a *App) loadFontPrefs() (changed bool) {
	raw := a.setting(keyTextScale, "")
	sc := parseTextScale(raw)
	set := strings.TrimSpace(raw) != ""
	if sc != a.textScale || set != a.textScaleSet {
		changed = true
	}
	a.textScale, a.textScaleSet = sc, set
	if applyFontFamilies(strings.TrimSpace(a.setting(keyFont, "")), strings.TrimSpace(a.setting(keyFontMono, ""))) {
		changed = true
	}
	return changed
}

// setTextScale changes and saves the size (clamped).
func (a *App) setTextScale(v float32) {
	v = clampTextScale(v)
	a.textScale, a.textScaleSet = v, true
	a.saveSetting(keyTextScale, strconv.FormatFloat(float64(v), 'f', -1, 32))
	a.refreshWindows()
}

// setFontFamily changes and saves a family ("" is the default).
func (a *App) setFontFamily(mono bool, name string) {
	key, ui_, m := keyFont, name, curMono
	if mono {
		key, ui_, m = keyFontMono, curFontUI, name
	}
	a.saveSetting(key, name)
	applyFontFamilies(ui_, m)
	if mono {
		a.applyTermFont()
	}
	a.refreshWindows()
}

// resetFonts puts the size and both families back to the defaults.
func (a *App) resetFonts() {
	a.textScale, a.textScaleSet = 1, true
	a.saveSetting(keyTextScale, "1")
	a.saveSetting(keyFont, "")
	a.saveSetting(keyFontMono, "")
	applyFontFamilies("", "")
	a.applyTermFont()
	a.refreshWindows()
}

// termFont is the font of the terminals: the monospaced family of 设置 › 外观 at 13 DIP (the window's zoom, 字体大小,
// scales it with the rest).
func termFont() terminal.Font {
	if onPhone() {
		return terminal.Font{Family: fontMono, Size: phoneFontSize()}
	}
	return terminal.Font{Family: fontMono, Size: 13}
}

// termSetFont gives an open terminal a font (a variable for the tests: the terminal does not say its font).
var termSetFont = func(t *terminal.Terminal, f terminal.Font) { t.SetFont(f) }

// applyTermFont gives the terminals already open the current monospaced family, so a change in the settings shows
// at once and not only in the next terminal. (A terminal's own Ctrl+= zoom goes back to the default size.)
func (a *App) applyTermFont() {
	tw := a.terms
	if tw == nil {
		return
	}
	f := termFont()
	for _, tab := range tw.tabs { // the tabs belong to the UI thread, which this runs on
		tab.mu.Lock()
		term := tab.term
		tab.mu.Unlock()
		if term != nil {
			termSetFont(term, f)
		}
	}
}

// refreshWindows redraws every window after a font change.
func (a *App) refreshWindows() {
	if a.Win != nil {
		a.Win.Invalidate()
	}
	if tw := a.terms; tw != nil {
		if w, ok := tw.snapshot(); ok && w != nil {
			w.Invalidate()
		}
	}
}
