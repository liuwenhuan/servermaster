package transfer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sleepMs(n int) { time.Sleep(time.Duration(n) * time.Millisecond) }

// Two fake types: ftr-pre checks the candidate before the swap, ftr-in checks the installed file after it. Both reject
// content containing BAD; reload fails for content containing RELOADFAIL and records every reload in a log file.
func ftrRegister(t *testing.T, log string) {
	RegisterConfigType(ConfigType{Name: "ftr-pre", Title: "t", Validate: `! grep -q BAD {file} || { echo "bad content"; false; }`,
		Reload: `if grep -q RELOADFAIL "$DST"; then echo "reload refused"; false; else echo reloaded >> ` + log + `; fi`, Mode: 0o600})
	RegisterConfigType(ConfigType{Name: "ftr-in", Title: "t", InPlace: true, Validate: `! grep -q BAD {file} || { echo "bad content"; false; }`,
		Reload: `if grep -q RELOADFAIL "$DST"; then echo "reload refused"; false; else echo reloaded >> ` + log + `; fi`})
}

func TestFtrDeploy(t *testing.T) {
	for _, typ := range []string{"ftr-pre", "ftr-in"} {
		t.Run(typ, func(t *testing.T) {
			rem := &ftrLocal{}
			dir := t.TempDir()
			log := filepath.Join(dir, "reload.log")
			ftrRegister(t, log)
			dst := filepath.Join(dir, "app.conf")
			ftrWrite(t, dst, "v1 good", 0o644)
			ctx := context.Background()

			// success
			res, err := Deploy(ctx, rem, BytesSource("c", []byte("v2 good")), dst, DeployOptions{Type: typ})
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "ok" || !res.Validated || !res.Replaced || !res.Reloaded || res.RolledBack || res.BackupPath == "" {
				t.Fatalf("%+v", res)
			}
			if ftrRead(t, dst) != "v2 good" || ftrRead(t, res.BackupPath) != "v1 good" || !strings.Contains(ftrRead(t, log), "reloaded") {
				t.Error("content, backup or reload")
			}
			backup1 := res.BackupPath

			// validation fails: the old configuration stays (or comes back), nothing reloaded
			os.Remove(log)
			res, err = Deploy(ctx, rem, BytesSource("c", []byte("v3 BAD")), dst, DeployOptions{Type: typ})
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "validate_failed" || res.Reloaded || res.Replaced || !strings.Contains(res.ValidateOutput, "bad content") {
				t.Fatalf("%+v", res)
			}
			if (typ == "ftr-in") != res.RolledBack {
				t.Errorf("RolledBack=%v for %s", res.RolledBack, typ)
			}
			if ftrRead(t, dst) != "v2 good" {
				t.Errorf("config after failed validation: %q", ftrRead(t, dst))
			}
			if _, err := os.Stat(log); err == nil {
				t.Error("service reloaded after a failed validation")
			}
			ftrNoLeftovers(t, dir)

			// reload fails: roll back and reload again
			res, err = Deploy(ctx, rem, BytesSource("c", []byte("v4 RELOADFAIL")), dst, DeployOptions{Type: typ})
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != "reload_failed" || !res.RolledBack || res.Replaced || !strings.Contains(res.ValidateOutput, "reload refused") {
				t.Fatalf("%+v", res)
			}
			if ftrRead(t, dst) != "v2 good" {
				t.Errorf("config after failed reload: %q", ftrRead(t, dst))
			}
			if strings.Count(ftrRead(t, log), "reloaded") != 1 {
				t.Errorf("the restored config should have been reloaded once, log: %q", ftrRead(t, log))
			}
			_ = backup1
		})
	}
}

func TestFtrDeployNewFileAndMode(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	ftrRegister(t, filepath.Join(dir, "log"))
	dst := filepath.Join(dir, "new.conf")
	res, err := Deploy(context.Background(), rem, BytesSource("c", []byte("first")), dst, DeployOptions{Type: "ftr-pre"})
	if err != nil || res.Status != "ok" || res.BackupPath != "" {
		t.Fatalf("%v %+v", err, res)
	}
	if fi, _ := os.Stat(dst); fi.Mode().Perm() != 0o600 {
		t.Errorf("type mode not applied: %v", fi.Mode().Perm())
	}
	// a new file whose in-place validation fails is removed again
	res, err = Deploy(context.Background(), rem, BytesSource("c", []byte("BAD")), filepath.Join(dir, "new2.conf"), DeployOptions{Type: "ftr-in"})
	if err != nil || res.Status != "validate_failed" || !res.RolledBack {
		t.Fatalf("%v %+v", err, res)
	}
	if _, err := os.Stat(filepath.Join(dir, "new2.conf")); err == nil {
		t.Error("rejected new file left in place")
	}
}

func TestFtrDeployUnknownType(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "x.conf")
	ftrWrite(t, dst, "old", 0o644)
	res, err := Deploy(context.Background(), rem, BytesSource("c", []byte("new")), dst, DeployOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "unvalidated" || res.Validated || res.Reloaded || res.BackupPath == "" || ftrRead(t, dst) != "new" {
		t.Errorf("%+v", res)
	}
	if _, err := Deploy(context.Background(), rem, BytesSource("c", []byte("new")), dst, DeployOptions{Type: "no-such-type"}); err == nil {
		t.Error("unknown type name accepted")
	}
	if ftrRead(t, dst) != "new" {
		t.Error("touched on error")
	}
}

func TestFtrDeployHashMismatchKeepsOld(t *testing.T) {
	rem := &ftrLocal{}
	dir := t.TempDir()
	dst := filepath.Join(dir, "x.conf")
	ftrWrite(t, dst, "old", 0o644)
	_, err := Deploy(context.Background(), rem, BytesSource("c", []byte("new")), dst, DeployOptions{Uploader: ftrBadUploader{}})
	if err == nil || ftrRead(t, dst) != "old" {
		t.Fatalf("%v", err)
	}
	ftrNoLeftovers(t, dir)
}
