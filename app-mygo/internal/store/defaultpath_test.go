package store

import (
	"path/filepath"
	"testing"
)

func TestDefaultPathIsTheServerMasterDatabase(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_DATA_HOME", d)
	if got, want := DefaultPath(), filepath.Join(d, "servermaster", "servermaster.db"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
