package actions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/risk"
)

// fcoreResolver is a FileResolver for tests.
type fcoreResolver struct {
	paths  map[string]string
	save   string
	inputs []string
	saved  []string
	err    error
}

func (r *fcoreResolver) Input(_ context.Context, id string) (string, error) {
	r.inputs = append(r.inputs, id)
	if r.err != nil {
		return "", r.err
	}
	p, ok := r.paths[id]
	if !ok {
		return "", errors.New("no such attachment " + id)
	}
	return p, nil
}

func (r *fcoreResolver) Output(_ context.Context, suggest string) (string, error) {
	r.saved = append(r.saved, suggest)
	if r.save == "" {
		return "", errors.New("cancelled")
	}
	return r.save, nil
}

func fcoreCall(t *testing.T, env *Env, source, name string, args map[string]any) (Result, error, []Request) {
	t.Helper()
	raw, _ := json.Marshal(args)
	var asked []Request
	c := Caller{Source: source, Approve: func(_ context.Context, r Request) error { asked = append(asked, r); return nil }}
	res, err := Default(env).Call(context.Background(), c, name, raw)
	return res, err, asked
}

func TestFcoreFileRefAssistant(t *testing.T) {
	env, _, _ := testEnv(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "saved.json")
	res := &fcoreResolver{paths: map[string]string{"f1": filepath.Join(dir, "x")}, save: out}
	env.Files = res

	// a path is refused for reading and for writing, and the resolver is never asked
	for _, c := range []struct {
		name string
		args map[string]any
	}{
		{"data.import", map[string]any{"path": "/etc/passwd"}},
		{"data.import", map[string]any{"path": "@save"}},
		{"data.inspect", map[string]any{"path": filepath.Join(dir, "x")}},
		{"data.export", map[string]any{"path": filepath.Join(dir, "o.json")}},
		{"data.export", map[string]any{"path": "f1"}},
		{"server.list_ssh_config", map[string]any{"path": "~/.ssh/config"}},
		{"server.import_ssh_config", map[string]any{"path": "../f1"}},
	} {
		_, err, asked := fcoreCall(t, env, "assistant", c.name, c.args)
		if err == nil || Code(err) != "bad_args" || len(asked) != 0 {
			t.Errorf("%s %v: err %v asked %d", c.name, c.args, err, len(asked))
		}
	}
	if len(res.inputs)+len(res.saved) != 0 {
		t.Errorf("resolver was called: %v %v", res.inputs, res.saved)
	}

	// an attachment id is resolved after the approval, and Run sees the path
	os.WriteFile(filepath.Join(dir, "x"), []byte("not an export"), 0o600)
	_, err, asked := fcoreCall(t, env, "assistant", "data.import", map[string]any{"path": "f1"})
	if err == nil || !strings.Contains(err.Error(), "not a ServerMaster") && !strings.Contains(err.Error(), "import failed") {
		t.Errorf("import of garbage: %v", err)
	}
	if len(asked) != 1 || asked[0].Level != risk.High || asked[0].Args.Str("path") != "f1" {
		t.Errorf("approval: %+v", asked)
	}
	if len(res.inputs) != 1 || res.inputs[0] != "f1" {
		t.Errorf("inputs %v", res.inputs)
	}
	// an unknown id
	if _, err, _ = fcoreCall(t, env, "assistant", "data.inspect", map[string]any{"path": "f9"}); err == nil || Code(err) != "bad_args" {
		t.Errorf("unknown id: %v", err)
	}

	// output: the save dialog decides, after the approval; the approval text does not claim a path
	r, err, asked := fcoreCall(t, env, "assistant", "data.export", map[string]any{"path": "@save"})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if _, serr := os.Stat(out); serr != nil || !strings.Contains(r.Summary, out) {
		t.Errorf("export result %q (%v)", r.Summary, serr)
	}
	if len(asked) != 1 || !strings.Contains(asked[0].Describe, "保存对话框") || strings.Contains(asked[0].Describe, "@save") {
		t.Errorf("describe: %+v", asked)
	}
	if len(res.saved) != 1 || res.saved[0] != "servermaster-export.json" {
		t.Errorf("suggest %v", res.saved)
	}
	// the user confirmed the overwrite in the dialog
	if _, err, _ = fcoreCall(t, env, "assistant", "data.export", map[string]any{"path": "@save"}); err != nil {
		t.Errorf("export over an existing file chosen in the dialog: %v", err)
	}
	// cancelling the dialog
	res.save = ""
	if _, err, _ = fcoreCall(t, env, "assistant", "data.export", map[string]any{"path": "@save"}); err == nil || Code(err) != "denied" {
		t.Errorf("cancelled dialog: %v", err)
	}
	// no resolver at all
	env.Files = nil
	if _, err, _ = fcoreCall(t, env, "assistant", "data.import", map[string]any{"path": "f1"}); err == nil {
		t.Error("assistant call without attachments should fail")
	}
}

func TestFcoreFileRefExternal(t *testing.T) {
	env, _, _ := testEnv(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "e.json")
	// export (Medium) from outside with a path asks for the highest approval
	for _, src := range []string{"mcp", "cli"} {
		_, err, asked := fcoreCall(t, env, src, "data.export", map[string]any{"path": out, "overwrite": true})
		if err != nil {
			t.Fatalf("%s export: %v", src, err)
		}
		if len(asked) != 1 || asked[0].Level != risk.High {
			t.Errorf("%s: approval level %+v", src, asked)
		}
	}
	// read-only inspect is lifted to High as well
	_, _, asked := fcoreCall(t, env, "mcp", "data.inspect", map[string]any{"path": out})
	if len(asked) != 1 || asked[0].Level != risk.High {
		t.Errorf("inspect from mcp: %+v", asked)
	}
	// no path given: unchanged (Low, no question)
	_, err, asked := fcoreCall(t, env, "mcp", "server.list_ssh_config", map[string]any{})
	if len(asked) != 0 {
		t.Errorf("default ssh config: %v asked %d", err, len(asked))
	}
	// the path of an ssh config from outside: High, and the path reaches Run as it is
	cfg := filepath.Join(dir, "config")
	os.WriteFile(cfg, []byte("Host a\n  HostName 1.2.3.4\n"), 0o600)
	r, err, asked := fcoreCall(t, env, "cli", "server.list_ssh_config", map[string]any{"path": cfg})
	if err != nil || len(asked) != 1 || asked[0].Level != risk.High || !strings.Contains(r.Summary, "1") {
		t.Errorf("ssh config from cli: %v %+v %q", err, asked, r.Summary)
	}
	// @save works for the outside too (no raise: the user picks the place)
	env.Files = &fcoreResolver{save: filepath.Join(dir, "chosen.json")}
	_, err, asked = fcoreCall(t, env, "mcp", "data.export", map[string]any{"path": "@save"})
	if err != nil || len(asked) != 1 || asked[0].Level != risk.Medium {
		t.Errorf("mcp @save: %v %+v", err, asked)
	}
	// @save for a file that is read is nonsense
	if _, err, _ = fcoreCall(t, env, "mcp", "data.import", map[string]any{"path": "@save"}); err == nil || Code(err) != "bad_args" {
		t.Errorf("@save for import: %v", err)
	}
	// local sources (gui, tests) keep their old behaviour: a path, no raise
	_, _, asked = fcoreCall(t, env, "gui", "data.export", map[string]any{"path": filepath.Join(dir, "g.json")})
	if len(asked) != 1 || asked[0].Level != risk.Medium {
		t.Errorf("gui export: %+v", asked)
	}
}

func TestFcoreFileRefSchemaAndSettings(t *testing.T) {
	env, _, _ := testEnv(t)
	a, _ := Default(env).Get("data.export")
	var sch map[string]any
	json.Unmarshal(Schema(a), &sch)
	p := sch["properties"].(map[string]any)["path"].(map[string]any)
	if p["type"] != "string" || !strings.Contains(p["description"].(string), "@save") {
		t.Errorf("export path schema %v", p)
	}
	a, _ = Default(env).Get("data.import")
	json.Unmarshal(Schema(a), &sch)
	p = sch["properties"].(map[string]any)["path"].(map[string]any)
	if !strings.Contains(p["description"].(string), "attachment") {
		t.Errorf("import path schema %v", p)
	}
	for _, k := range []string{"files.max_file_mb", "files.max_total_mb", "files.max_dir_files", "files.backup_before_overwrite", "files.upload_dir"} {
		s, ok := SettingByKey(k)
		if !ok || s.AIWritable {
			t.Errorf("setting %s: %+v %v", k, s, ok)
		}
	}
}
