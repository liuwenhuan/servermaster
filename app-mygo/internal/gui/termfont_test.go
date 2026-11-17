package gui

import (
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// Changing the monospaced font (or resetting the fonts) gives the terminals already open the new family at once.
func TestOpenTerminalsFollowTheMonoFont(t *testing.T) {
	a, _, _ := aiApp(t, say("ok"))
	t.Cleanup(func() { applyFontFamilies("", "") })
	var got []terminal.Font
	old := termSetFont
	termSetFont = func(_ *terminal.Terminal, f terminal.Font) { got = append(got, f) }
	t.Cleanup(func() { termSetFont = old })

	t1, err := terminal.New(terminal.Options{Conn: &fakeConn{done: make(chan struct{})}, Font: termFont()})
	if err != nil {
		t.Skipf("terminal library not available: %v", err)
	}
	t.Cleanup(func() { t1.Close() })
	a.terms = &TermWindow{app: a}
	a.terms.tabs = []*termTab{{id: 1, term: t1}, {id: 2}} // the second is still connecting: no terminal yet

	a.setFontFamily(false, "Noto Sans") // the interface font leaves the terminals alone
	if len(got) != 0 {
		t.Fatalf("the interface font changed the terminal: %+v", got)
	}
	a.setFontFamily(true, "DejaVu Sans Mono")
	if len(got) != 1 || got[0].Family != fontMono || got[0].Size != 13 {
		t.Fatalf("the open terminal did not get the new monospaced font: %+v (fontMono %q)", got, fontMono)
	}
	if fontMono == "" || fontMono[:len("DejaVu Sans Mono")] != "DejaVu Sans Mono" {
		t.Fatalf("fontMono does not start with the chosen family: %q", fontMono)
	}
	a.resetFonts()
	if len(got) != 2 || got[1].Family != fontMono {
		t.Fatalf("resetting the fonts did not reach the open terminal: %+v", got)
	}
}
