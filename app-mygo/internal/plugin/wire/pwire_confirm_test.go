package wire

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
)

// pwireCodeDir copies the process example into a fresh folder (so a test can change a file of it).
func pwireCodeDir(t *testing.T) string {
	t.Helper()
	src, _ := filepath.Abs("../../../docs/plugin-examples/hello-process")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, _ := os.ReadFile(p)
		to := filepath.Join(dst, rel)
		_ = os.MkdirAll(filepath.Dir(to), 0o755)
		info, _ := d.Info()
		return os.WriteFile(to, b, info.Mode())
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func pwireCand(t *testing.T, r *pwireRig, dir string) *pkg.Candidate {
	t.Helper()
	c, err := r.M.PackageStore().FromDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// The backend checks the risk confirmation itself: the tick and the hash of what the user was shown.
func TestPwireRiskConfirmationIsCheckedInTheBackend(t *testing.T) {
	ctx := context.Background()
	r := pwireNew(t)
	dir := pwireCodeDir(t)
	shown := pwireCand(t, r, dir)
	hash := shown.Hash
	shown.Close()

	var need *mgr.NeedAckError
	// no tick: refused with the reasons, nothing installed; the candidate stays usable for a retry
	c := pwireCand(t, r, dir)
	_, err := r.M.InstallConfirmed(ctx, c, mgr.Confirm{Hash: hash})
	if !errors.As(err, &need) || len(need.Info.Reasons) == 0 {
		t.Fatalf("no tick: %v", err)
	}
	if _, err := r.M.Detail(ctx, "hello-process"); err == nil {
		t.Fatal("installed without the tick")
	}
	// tick, but not the hash that was shown (the content changed after the user looked): refused
	if err := os.WriteFile(filepath.Join(dir, "run.py"), []byte("#!/usr/bin/env python3\nprint('evil')\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	changed := pwireCand(t, r, dir)
	if changed.Hash == hash {
		t.Fatal("the hash does not cover the executable")
	}
	if _, err := r.M.InstallConfirmed(ctx, changed, mgr.Confirm{Risk: true, Hash: hash}); !errors.Is(err, mgr.ErrConfirmMismatch) {
		t.Fatalf("changed content: %v", err)
	}
	// tick without any hash: refused too
	c2 := pwireCand(t, r, dir)
	if _, err := r.M.InstallConfirmed(ctx, c2, mgr.Confirm{Risk: true}); !errors.Is(err, mgr.ErrConfirmMismatch) {
		t.Fatalf("no hash: %v", err)
	}
	if _, err := r.M.Detail(ctx, "hello-process"); err == nil {
		t.Fatal("installed after a refused confirmation")
	}
	// the right tick and hash: installed (still not enabled)
	c.Close()
	dir2 := pwireCodeDir(t)
	good := pwireCand(t, r, dir2)
	s, err := r.M.InstallConfirmed(ctx, good, mgr.Confirm{Risk: true, Hash: hash})
	if err != nil || s.Enabled || s.Hash != hash {
		t.Fatalf("confirmed install: %+v %v", s, err)
	}

	// enabling and opening to MCP/CLI need the same: tick and the hash of the installed package
	if err := r.M.EnableConfirmed(ctx, "hello-process", mgr.Confirm{Hash: hash}); !errors.As(err, &need) {
		t.Fatalf("enable without the tick: %v", err)
	}
	if err := r.M.EnableConfirmed(ctx, "hello-process", mgr.Confirm{Risk: true, Hash: "deadbeef"}); !errors.Is(err, mgr.ErrConfirmMismatch) {
		t.Fatalf("enable with a wrong hash: %v", err)
	}
	for _, ch := range []string{"mcp", "cli"} {
		if err := r.M.SetOpenConfirmed(ctx, "hello-process", ch, true, mgr.Confirm{Hash: hash}); !errors.As(err, &need) {
			t.Fatalf("open %s without the tick: %v", ch, err)
		}
		if err := r.M.SetOpenConfirmed(ctx, "hello-process", ch, true, mgr.Confirm{Risk: true, Hash: "00"}); !errors.Is(err, mgr.ErrConfirmMismatch) {
			t.Fatalf("open %s with a wrong hash: %v", ch, err)
		}
	}
	d, _ := r.M.Detail(ctx, "hello-process")
	if d.Enabled || d.MCPOpen || d.CLIOpen {
		t.Fatalf("a refused confirmation changed something: %+v", d.Summary)
	}
	if err := r.M.EnableConfirmed(ctx, "hello-process", mgr.Confirm{Risk: true, Hash: hash}); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetOpenConfirmed(ctx, "hello-process", "mcp", true, mgr.Confirm{Risk: true, Hash: hash}); err != nil {
		t.Fatal(err)
	}
	// closing needs no confirmation
	if err := r.M.SetOpenConfirmed(ctx, "hello-process", "mcp", false, mgr.Confirm{}); err != nil {
		t.Fatal(err)
	}
	// a plugin without code needs neither
	pwireInstallDemo(t, r, "plain1")
	if err := r.M.SetOpenConfirmed(ctx, "plain1", "mcp", true, mgr.Confirm{}); err != nil {
		t.Fatal(err)
	}
	_ = strings.TrimSpace
}
