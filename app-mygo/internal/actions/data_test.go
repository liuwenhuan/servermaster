package actions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

const dataPw = "export-pass-123"

func callData(t *testing.T, env *Env, name string, args map[string]any) (Result, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	asked := 0
	return Default(env).Call(context.Background(), approveAll(&asked), name, raw)
}

func TestDataRisk(t *testing.T) {
	env, _, _ := testEnv(t)
	reg := Default(env)
	for name, c := range map[string]struct {
		args Args
		want risk.Level
	}{
		"data.inspect": {Args{"path": "/x"}, risk.Low},
		"data.export":  {Args{"path": "/x"}, risk.Medium},
		"data.import":  {Args{"path": "/x"}, risk.High},
	} {
		a, _ := reg.Get(name)
		if got := a.Level(c.args); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	a, _ := reg.Get("data.export")
	if got := a.Level(Args{"path": "/x", "password": dataPw}); got != risk.High {
		t.Errorf("encrypted export: %v, want High", got)
	}
}

func TestDataPlainRoundTrip(t *testing.T) {
	env, _, _ := testEnv(t)
	out := filepath.Join(t.TempDir(), "plain.json")
	res, err := callData(t, env, "data.export", map[string]any{"path": out})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), "web-1") {
		t.Errorf("result carries content: %s", b)
	}
	fi, err := os.Stat(out)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", fi, err)
	}
	ins, err := callData(t, env, "data.inspect", map[string]any{"path": out})
	if err != nil {
		t.Fatal(err)
	}
	if m := ins.Data.(map[string]any); m["encrypted"] != false || m["servers"] != 2 {
		t.Errorf("inspect: %v", m)
	}

	env2, host2, _ := testEnv(t)
	// remove the second env's own servers so the import is visible
	for _, id := range []string{"web-1", "db-1"} {
		if _, err := env2.Core.DeleteServer(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	res, err = callData(t, env2, "data.import", map[string]any{"path": out})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.Data.(map[string]any); m["servers_added"] != 2 {
		t.Errorf("import: %v", m)
	}
	if host2.Reloads != 1 || host2.Settings != 1 {
		t.Errorf("reloads %d settings %d", host2.Reloads, host2.Settings)
	}
	svs, _ := env2.Core.Store.Servers(context.Background())
	if len(svs) != 2 {
		t.Errorf("servers after import: %d", len(svs))
	}
}

func TestDataEncryptedRoundTrip(t *testing.T) {
	env, host, sec := testEnv(t)
	svs, _ := env.Core.Store.Servers(context.Background())
	for _, s := range svs {
		if err := sec.Set(core.SecretKey(s.ID, "password"), []byte("pw-of-"+s.Alias)); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "all.vpsm")
	res, err := callData(t, env, "data.export", map[string]any{"path": out, "password": dataPw})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.Data.(map[string]any); m["encrypted"] != true || m["credentials"] != 2 {
		t.Errorf("export: %v", m)
	}
	raw, _ := os.ReadFile(out)
	if strings.Contains(string(raw), "pw-of-web-1") || strings.Contains(string(raw), "web-1") {
		t.Error("the encrypted file shows its content")
	}

	// inspect: without a password only says it is encrypted
	ins, err := callData(t, env, "data.inspect", map[string]any{"path": out})
	if err != nil {
		t.Fatal(err)
	}
	if m := ins.Data.(map[string]any); m["encrypted"] != true || m["servers"] != nil {
		t.Errorf("inspect without password: %v", m)
	}
	ins, err = callData(t, env, "data.inspect", map[string]any{"path": out, "password": dataPw})
	if err != nil {
		t.Fatal(err)
	}
	if m := ins.Data.(map[string]any); m["servers"] != 2 || m["credentials"] != 2 {
		t.Errorf("inspect with password: %v", m)
	}
	if _, err := callData(t, env, "data.inspect", map[string]any{"path": out, "password": "wrong-password"}); err == nil {
		t.Error("inspect with a wrong password worked")
	}

	// a second, empty environment
	env2, host2, sec2 := testEnv(t)
	for _, id := range []string{"web-1", "db-1"} {
		if _, err := env2.Core.DeleteServer(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := env2.Core.Store.Servers(context.Background())

	// no password, wrong password: nothing changes
	for _, args := range []map[string]any{{"path": out}, {"path": out, "password": "wrong-password"}} {
		_, err := callData(t, env2, "data.import", args)
		if err == nil {
			t.Fatalf("import %v worked", args)
		}
		if strings.Contains(err.Error(), "wrong-password") {
			t.Errorf("error repeats the password: %v", err)
		}
		after, _ := env2.Core.Store.Servers(context.Background())
		if len(after) != len(before) || host2.Reloads != 0 {
			t.Fatalf("a failed import changed things: %d servers, %d reloads", len(after), host2.Reloads)
		}
	}
	if c := Code(func() error {
		_, e := callData(t, env2, "data.import", map[string]any{"path": out, "password": "wrong-password"})
		return e
	}()); c != "bad_password" {
		t.Errorf("code %q", c)
	}

	// right password: servers and credentials come back
	res, err = callData(t, env2, "data.import", map[string]any{"path": out, "password": dataPw})
	if err != nil {
		t.Fatal(err)
	}
	if m := res.Data.(map[string]any); m["servers_added"] != 2 || m["secrets_restored"] != 2 {
		t.Errorf("import: %v", m)
	}
	after, _ := env2.Core.Store.Servers(context.Background())
	for _, s := range after {
		b, err := sec2.Get(core.SecretKey(s.ID, "password"))
		if err != nil || string(b) != "pw-of-"+s.Alias {
			t.Errorf("%s: password %q %v", s.Alias, b, err)
		}
	}

	// restore_secrets false: the keychain stays empty
	env3, _, sec3 := testEnv(t)
	if _, err := callData(t, env3, "data.import", map[string]any{"path": out, "password": dataPw, "restore_secrets": false}); err != nil {
		t.Fatal(err)
	}
	s3, _ := env3.Core.Store.Servers(context.Background())
	for _, s := range s3 {
		if _, err := sec3.Get(core.SecretKey(s.ID, "password")); err == nil {
			t.Errorf("%s: a credential was restored", s.Alias)
		}
	}

	// the password is not in the audit trail
	for _, h := range []*fakeHost{host, host2} {
		for _, e := range h.Events {
			if strings.Contains(e.Args, dataPw) || strings.Contains(e.Err, dataPw) {
				t.Errorf("secret in audit event %+v", e)
			}
		}
	}
	a, _ := Default(env).Get("data.export")
	if d := a.Describe(Args{"path": out, "password": dataPw}); strings.Contains(d, dataPw) {
		t.Error("secret in the approval text")
	}
}

func TestDataOverwrite(t *testing.T) {
	env, _, _ := testEnv(t)
	out := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(out, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := callData(t, env, "data.export", map[string]any{"path": out}); err == nil {
		t.Fatal("overwrote without permission")
	}
	if b, _ := os.ReadFile(out); string(b) != "old" {
		t.Error("the file changed")
	}
	if _, err := callData(t, env, "data.export", map[string]any{"path": out, "overwrite": true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), "web-1") {
		t.Error("not replaced")
	}
	if fi, _ := os.Stat(out); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if _, err := callData(t, env, "data.export", map[string]any{"path": filepath.Join(t.TempDir(), "s.vpsm"), "password": "short"}); err == nil {
		t.Error("a short password was accepted")
	}
}

func TestDataPathRules(t *testing.T) {
	env, _, _ := testEnv(t)
	dir := t.TempDir()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("XDG_DATA_HOME", filepath.Join(cfg, "data"))

	bad := map[string]string{
		"relative":          "rel/out.json",
		"empty":             "",
		"config dir":        filepath.Join(cfg, "vpsmaster", "out.json"),
		"config dir via ..": filepath.Join(dir, "..", filepath.Base(cfg), "vpsmaster", "x.json"),
		"database dir":      filepath.Join(filepath.Dir(env.Core.Store.Path()), "out.json"),
		"missing folder":    filepath.Join(dir, "nope", "out.json"),
	}
	os.MkdirAll(filepath.Join(cfg, "vpsmaster"), 0o700)
	for name, p := range bad {
		if _, err := callData(t, env, "data.export", map[string]any{"path": p}); err == nil {
			t.Errorf("export: %s accepted", name)
		}
	}
	// reading the database or socket through import/inspect is refused too
	if _, err := callData(t, env, "data.inspect", map[string]any{"path": env.Core.Store.Path()}); err == nil {
		t.Error("inspect read the database")
	}
	if _, err := callData(t, env, "data.import", map[string]any{"path": env.Core.Store.Path()}); err == nil {
		t.Error("import read the database")
	}

	// a symlink as the target, and a link to the config dir as the folder
	real := filepath.Join(dir, "real.json")
	os.WriteFile(real, []byte("{}"), 0o600)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symlinks")
	}
	for _, op := range []string{"data.export", "data.inspect", "data.import"} {
		if _, err := callData(t, env, op, map[string]any{"path": link, "overwrite": true}); err == nil {
			t.Errorf("%s followed a symlink", op)
		}
	}
	dlink := filepath.Join(dir, "cfglink")
	os.Symlink(filepath.Join(cfg, "vpsmaster"), dlink)
	if _, err := callData(t, env, "data.export", map[string]any{"path": filepath.Join(dlink, "out.json")}); err == nil {
		t.Error("export wrote through a linked folder")
	}
	if b, _ := os.ReadFile(real); string(b) != "{}" {
		t.Error("the link target changed")
	}

	// a folder, a file that is not an export, and a file over the cap
	if _, err := callData(t, env, "data.inspect", map[string]any{"path": dir}); err == nil {
		t.Error("inspect a directory")
	}
	if _, err := callData(t, env, "data.inspect", map[string]any{"path": real}); err == nil {
		t.Error("inspect of a non-export")
	}
	big := filepath.Join(dir, "big.json")
	f, _ := os.Create(big)
	f.Truncate(maxImportBytes + 1)
	f.Close()
	if _, err := callData(t, env, "data.import", map[string]any{"path": big}); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("big file: %v", err)
	}
}
