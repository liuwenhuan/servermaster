package gui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// The built-in widgets take the app's accent, not the desktop's: a Windows with a purple accent made the primary
// buttons, switches and focus rings purple beside the app's blue buttons (seen over RDP on Windows 11).
func TestUIThemeKeepsTheAppAccentOverTheDesktops(t *testing.T) {
	purple := ui.RGBA(136, 23, 152, 1)
	for _, tk := range []*Tokens{&light, &dark} {
		th := uiTheme(tk, ui.Preferences{Accent: purple, TextScale: 1})
		if th.Accent != tk.Accent.Alpha(1) && th.Accent != tk.Accent {
			t.Errorf("dark=%v: accent %v, want the app's %v", tk.Dark, th.Accent, tk.Accent)
		}
		if th.Focus == purple || th.AccentHover == purple {
			t.Errorf("dark=%v: desktop accent leaked into %v / %v", tk.Dark, th.Focus, th.AccentHover)
		}
	}
	// High contrast is still followed.
	hc := uiTheme(&light, ui.Preferences{HighContrast: true, TextScale: 1})
	if hc.Border == uiTheme(&light, ui.Preferences{TextScale: 1}).Border {
		t.Error("high contrast not followed")
	}
}
