// Code generated from spec/design/vpsmaster-design-v5.html (const I). DO NOT EDIT.

package gui

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func icon(body, extra string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" ` + extra + `>` + body + `</svg>`))
}

var (
	iCards    = icon(`<rect x="2.5" y="2.5" width="4.5" height="4.5" rx="1"/><rect x="9" y="2.5" width="4.5" height="4.5" rx="1"/><rect x="2.5" y="9" width="4.5" height="4.5" rx="1"/><rect x="9" y="9" width="4.5" height="4.5" rx="1"/>`, ``)
	iList     = icon(`<path d="M2.5 4h11M2.5 8h11M2.5 12h11"/>`, ``)
	iTerm     = icon(`<rect x="2" y="3" width="12" height="10" rx="1.5"/><path d="m4.5 6.5 2 1.5-2 1.5M8 10h3"/>`, ``)
	iPlay     = icon(`<path d="M3 3.5h6M3 6.5h4M3 9.5h3"/><path d="m9.5 8 4 2.5-4 2.5z"/>`, ``)
	iRoute    = icon(`<circle cx="3.5" cy="12.5" r="1.5"/><circle cx="12.5" cy="3.5" r="1.5"/><path d="M5 12.5h4.5a2 2 0 0 0 0-4h-3a2 2 0 0 1 0-4H11"/>`, ``)
	iWallet   = icon(`<rect x="2" y="4" width="12" height="9" rx="1.5"/><path d="M2 6.5h12M10.5 9.5h1.5"/><path d="M4 4 11 2v2"/>`, ``)
	iGear     = icon(`<path d="M 6.45 2.93L6.87 0.89 L9.13 0.89 L9.55 2.93A5.3 5.3 0 0 1 10.49 3.32L12.23 2.18 L13.82 3.77 L12.68 5.51A5.3 5.3 0 0 1 13.07 6.45L15.11 6.87 L15.11 9.13 L13.07 9.55A5.3 5.3 0 0 1 12.68 10.49L13.82 12.23 L12.23 13.82 L10.49 12.68A5.3 5.3 0 0 1 9.55 13.07L9.13 15.11 L6.87 15.11 L6.45 13.07A5.3 5.3 0 0 1 5.51 12.68L3.77 13.82 L2.18 12.23 L3.32 10.49A5.3 5.3 0 0 1 2.93 9.55L0.89 9.13 L0.89 6.87 L2.93 6.45A5.3 5.3 0 0 1 3.32 5.51L2.18 3.77 L3.77 2.18 L5.51 3.32Z"/><circle cx="8" cy="8" r="2.2"/>`, ``)
	iMore     = icon(`<path d="M4 8h.01M8 8h.01M12 8h.01" stroke-width="2.4"/>`, ``)
	iExt      = icon(`<path d="M9 3h4v4M13 3 7.5 8.5"/><path d="M11 9.5V13H3V5h3.5"/>`, ``)
	iCheck    = icon(`<path d="m3 8.5 3 3 7-7"/>`, `stroke-width="2.4"`)
	iX        = icon(`<path d="m4 4 8 8M12 4l-8 8"/>`, ``)
	iPlus     = icon(`<path d="M8 3v10M3 8h10"/>`, ``)
	iEye      = icon(`<path d="M1.5 8S4 3.5 8 3.5 14.5 8 14.5 8 12 12.5 8 12.5 1.5 8 1.5 8z"/><circle cx="8" cy="8" r="2"/>`, ``)
	iRdp      = icon(`<rect x="2" y="2.5" width="12" height="8.5" rx="1.2"/><path d="M5.5 13.5h5M8 11v2.5"/>`, ``)
	iChat     = icon(`<path d="M2.5 3.5h11v7h-6l-3 2.5v-2.5h-2z"/>`, ``)
	iSearch   = icon(`<circle cx="7" cy="7" r="4.5"/><path d="m10.5 10.5 3 3"/>`, ``)
	iSend     = icon(`<path d="M8 13V3M4 7l4-4 4 4"/>`, `stroke-width="1.8"`)
	iShield   = icon(`<path d="M8 1.8 13 3.5v4c0 3-2.2 5.3-5 6.7-2.8-1.4-5-3.7-5-6.7v-4z"/>`, ``)
	iLock     = icon(`<rect x="3.5" y="7" width="9" height="6.5" rx="1.2"/><path d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"/>`, ``)
	iRefresh  = icon(`<path d="M13 8a5 5 0 1 1-1.5-3.5M13 2.5v3h-3"/>`, ``)
	iChev     = icon(`<path d="m6 4 4 4-4 4"/>`, ``)
	iChevUp   = icon(`<path d="m4 10 4-4 4 4"/>`, ``)
	iLeft     = icon(`<path d="m10 4-4 4 4 4"/>`, ``)
	iDown     = icon(`<path d="m4 6 4 4 4-4"/>`, ``)
	iInfo     = icon(`<circle cx="8" cy="8" r="6"/><path d="M8 7.5v3.5M8 5h.01"/>`, ``)
	iEdit     = icon(`<path d="M10.5 2.5 13.5 5.5 6 13H3v-3z"/>`, ``)
	iFolder   = icon(`<path d="M2 4.5h4l1.5 1.5H14v7H2z"/>`, ``)
	iTrash    = icon(`<path d="M3 4.5h10M6.5 4.5V3h3v1.5M4.5 4.5l.7 9h5.6l.7-9"/>`, ``)
	iBell     = icon(`<path d="M4 11V7a4 4 0 0 1 8 0v4l1 1.5H3z"/><path d="M6.5 14h3"/>`, ``)
	iGlass    = icon(`<path d="M8 2c2.6 3 4.2 5 4.2 7.2a4.2 4.2 0 0 1-8.4 0C3.8 7 5.4 5 8 2z"/><path d="M6 9.6a2.2 2.2 0 0 0 1.6 2"/>`, ``)
	iTheme    = icon(`<circle cx="8" cy="8" r="5.5"/><path d="M8 2.5a5.5 5.5 0 0 1 0 11z" fill="currentColor"/>`, ``)
	iType     = icon(`<rect x="1.5" y="4" width="13" height="8" rx="1.5"/><path d="M4 7h.01M6.5 7h.01M9 7h.01M11.5 7h.01M5 9.5h6"/>`, ``)
	iBolt     = icon(`<path d="M9 1.5 3.5 9H8l-1 5.5L12.5 7H8z"/>`, ``)
	iSnip     = icon(`<path d="M3 3.5h10M3 6.5h10M3 9.5h6M3 12.5h4"/>`, ``)
	iMin      = icon(`<path d="M3.5 8h9"/>`, ``)
	iMax      = icon(`<rect x="3.5" y="3.5" width="9" height="9" rx="1"/>`, ``)
	iShare    = icon(`<circle cx="4" cy="8" r="1.8"/><circle cx="12" cy="4" r="1.8"/><circle cx="12" cy="12" r="1.8"/><path d="m5.6 7.1 4.8-2.3M5.6 8.9l4.8 2.3"/>`, ``)
	iDockIn   = icon(`<rect x="2.5" y="2.5" width="11" height="11" rx="1.5"/><path d="M6 6l4 4M6 10V6h4"/>`, ``)
	iExternal = icon(`<path d="M9 2.5h4.5V7M13.5 2.5 7.5 8.5"/><path d="M11.5 9.5v3a1 1 0 0 1-1 1h-7a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1h3"/>`, ``)
	iCmd      = icon(`<path d="M5.5 2.5c-1.5 0-2 .6-2 2v1.8c0 .8-.4 1.2-1.2 1.7.8.5 1.2.9 1.2 1.7v1.8c0 1.4.5 2 2 2M10.5 2.5c1.5 0 2 .6 2 2v1.8c0 .8.4 1.2 1.2 1.7-.8.5-1.2.9-1.2 1.7v1.8c0 1.4-.5 2-2 2"/>`, ``)
	iLink     = icon(`<path d="M6.5 9.5 9.5 6.5"/><path d="M7 4.5 8.2 3.3a2.6 2.6 0 0 1 3.7 3.7L10.7 8.2M9 11.5l-1.2 1.2a2.6 2.6 0 0 1-3.7-3.7L5.3 7.8"/>`, ``)
	iCopy     = icon(`<rect x="5" y="5" width="8.5" height="8.5" rx="1.2"/><path d="M3 10.5V3.5a1 1 0 0 1 1-1h6.5"/>`, ``)
	iSave     = icon(`<path d="M8 2.5v7.5M5 7l3 3 3-3M3 12.5h10"/>`, ``)
)

var menuIcons = map[*ui.SVG]ui.MenuIcon{}

// menuIcon converts an icon for menu items (cached; template so it takes the menu's text color).
func menuIcon(s *ui.SVG) ui.MenuIcon {
	if m, ok := menuIcons[s]; ok {
		return m
	}
	m, err := mygo.NewMenuIconSVG(s, true)
	if err != nil {
		return nil
	}
	menuIcons[s] = m
	return m
}
