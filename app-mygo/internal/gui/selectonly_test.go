package gui

import "testing"

func TestSelectOnlyReplacesSelection(t *testing.T) {
	a := &App{sel: map[string]bool{"a": true, "b": true}}
	a.selectOnly("c")
	if len(a.sel) != 1 || !a.sel["c"] {
		t.Fatalf("selection = %v, want only c", a.sel)
	}
	a.selectOnly("c")
	if len(a.sel) != 1 || !a.sel["c"] {
		t.Fatalf("selection = %v after repeat", a.sel)
	}
}
