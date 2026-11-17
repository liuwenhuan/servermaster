package gui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/vpsmaster/shared"
)

// Tokens is one palette from shared/design/tokens.json.
type Tokens struct {
	Dark                              bool
	Win, Panel, Sunken, Line, Line2   ui.Color
	Fg, Muted, Faint                  ui.Color
	Accent, AccentFg, AccentWeak, C2  ui.Color
	OK, OKWeak, Warn, WarnWeak        ui.Color
	Bad, BadWeak                      ui.Color
	CardHighlight, Spot, Scrim        ui.Color
	TermBg, TermFg, TermDim, TermLine ui.Color
	TermGreen, TermBlue, TermYellow   ui.Color
}

type thresholdTokens struct {
	CPUWarn     float64 `json:"cpuWarn"`
	MemWarn     float64 `json:"memWarn"`
	TrafficWarn float64 `json:"trafficWarn"`
	DueSoonDays float64 `json:"dueSoonDays"`
}

// Layout and font settings shared by both themes.
var (
	fontUI   = "Instrument Sans, PingFang SC, HarmonyOS Sans SC, Microsoft YaHei, Noto Sans CJK SC, sans-serif"
	fontMono = "JetBrains Mono, SF Mono, Menlo, Consolas, Noto Sans Mono CJK SC, monospace"
	layout   struct {
		CardMinWidth, CardMaxColumns, CardGap, SheetWidth, AISheetWidth, DockBreakpoint, CompactTitleBreakpoint float32
		WindowMinWidth, WindowMaxWidth, TerminalWidth, TerminalPanelWidth                                       float32
	}
	thresholds  thresholdTokens
	motion      motionTokens
	light, dark Tokens
)

// motionFrom is where an element starts when it comes in (shared/design/tokens.json motion.from).
type motionFrom struct {
	X, Y, Scale, Opacity float32
}

// motionTokens is the motion block of tokens.json: the one source of durations, offsets and the calm
// thresholds for both builds (see spec/design/motion.md).
type motionTokens struct {
	Duration         map[string]float64    `json:"duration"`
	From             map[string]motionFrom `json:"from"`
	ThemeRevealAlpha float32               `json:"themeRevealAlpha"`
	Calm             struct {
		BarMoveMin, TrafficMoveMin, NumberMoveMin float64
	} `json:"calm"`
}

// ms is the duration of a motion by name.
func (m motionTokens) ms(name string) time.Duration {
	v, ok := m.Duration[name]
	if !ok {
		panic("tokens.json: missing motion duration " + name)
	}
	return time.Duration(v * float64(time.Millisecond))
}

// from is where a motion starts.
func (m motionTokens) from(name string) motionFrom {
	v, ok := m.From[name]
	if !ok {
		panic("tokens.json: missing motion.from " + name)
	}
	return v
}

func init() {
	var f struct {
		Color struct {
			Light, Dark, Terminal map[string]string
		}
		Font struct {
			UI, Mono []string
		}
		Layout struct {
			CardMinWidth, CardMaxColumns, CardGap, SheetWidth, AISheetWidth, DockBreakpoint, CompactTitleBreakpoint float32
			WindowMinWidth, WindowMaxWidth, TerminalWidth, TerminalPanelWidth                                       float32
		}
		Thresholds thresholdTokens
		Motion     motionTokens
	}
	if err := json.Unmarshal(shared.Read("design/tokens.json"), &f); err != nil {
		panic("tokens.json: " + err.Error())
	}
	fontUI = strings.Join(f.Font.UI, ", ")
	fontMono = strings.Join(f.Font.Mono, ", ")
	layout = f.Layout
	thresholds = f.Thresholds
	motion = f.Motion
	light = makeTokens(f.Color.Light, f.Color.Terminal, false)
	dark = makeTokens(f.Color.Dark, f.Color.Terminal, true)
}

func makeTokens(m, term map[string]string, isDark bool) Tokens {
	c := func(src map[string]string, k string) ui.Color {
		v, ok := src[k]
		if !ok {
			panic("tokens.json: missing color " + k)
		}
		return parseColor(v)
	}
	return Tokens{
		Dark: isDark,
		Win:  c(m, "win"), Panel: c(m, "panel"), Sunken: c(m, "sunken"), Line: c(m, "line"), Line2: c(m, "line2"),
		Fg: c(m, "fg"), Muted: c(m, "muted"), Faint: c(m, "faint"),
		Accent: c(m, "accent"), AccentFg: c(m, "accentFg"), AccentWeak: c(m, "accentWeak"), C2: c(m, "c2"),
		OK: c(m, "ok"), OKWeak: c(m, "okWeak"), Warn: c(m, "warn"), WarnWeak: c(m, "warnWeak"),
		Bad: c(m, "bad"), BadWeak: c(m, "badWeak"),
		CardHighlight: c(m, "cardHighlight"), Spot: c(m, "spot"), Scrim: c(m, "scrim"),
		TermBg: c(term, "bg"), TermFg: c(term, "fg"), TermDim: c(term, "dim"), TermLine: c(term, "line"),
		TermGreen: c(term, "green"), TermBlue: c(term, "blue"), TermYellow: c(term, "yellow"),
	}
}

// parseColor reads "#RRGGBB" or "rgba(r,g,b,a)".
func parseColor(s string) ui.Color {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "rgba(") {
		var r, g, b int
		var a float32
		if _, err := fmt.Sscanf(strings.ReplaceAll(s, " ", ""), "rgba(%d,%d,%d,%f)", &r, &g, &b, &a); err != nil {
			panic("tokens.json: bad color " + s)
		}
		return ui.RGBA(uint8(r), uint8(g), uint8(b), a)
	}
	return ui.Hex(s)
}

// uiTheme maps tokens onto the built-in widget theme so inputs, menus and toasts match.
func uiTheme(tk *Tokens, prefs ui.Preferences) *ui.Theme {
	t := *ui.LightTheme()
	if tk.Dark {
		t = *ui.DarkTheme()
	}
	t = *t.WithAccent(tk.Accent)
	t.Background, t.Surface, t.Border = tk.Win, tk.Panel, tk.Line
	t.SurfaceHover, t.SurfacePressed = tk.Sunken, tk.Line
	t.Text, t.TextMuted = tk.Fg, tk.Muted
	t.AccentText, t.InactiveAccent = tk.AccentFg, tk.Accent
	t.Danger, t.Warning, t.Success = tk.Bad, tk.Warn, tk.OK
	t.Selection = tk.Accent.Alpha(0.25)
	t.Radius = 7
	t.FontSize = 13
	t.Font = fontUI
	// The desktop's accent is not followed: the app has its own (tokens). Following it made the built-in widgets
	// (primary buttons, switches, focus rings) purple on a Windows with a purple accent beside the app's blue ones.
	prefs.Accent = ui.Color{}
	return t.WithPreferences(prefs)
}

// statusColor is the color of a monitor status.
func (tk *Tokens) status(s string) (fg, weak ui.Color) {
	switch s {
	case "ok":
		return tk.OK, tk.OKWeak
	case "warn":
		return tk.Warn, tk.WarnWeak
	case "bad":
		return tk.Bad, tk.BadWeak
	case "nocred":
		return tk.Warn, tk.WarnWeak
	}
	return tk.Faint, tk.Sunken
}
