package mgr

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
	"github.com/vpsmaster/app-mygo/internal/store"
)

const plmgManifest = `
api: 1
id: plmgdemo
name: PlmgDemo
version: 1.0.0
description: 管理器测试插件
profiles: multiple
permissions:
  network: [api.plmg.test]
  secrets: [api_token]
settings:
  - { key: api_token, label: 令牌, type: secret, required: true }
  - { key: region, label: 区域, type: choice, choices: [eu, us], default: eu }
  - { key: debug, label: 调试, type: bool }
auth:
  - { host: api.plmg.test, header: Authorization, value: "Bearer {{secret.api_token}}" }
healthcheck:
  request: { method: GET, url: "https://api.plmg.test/ping" }
  expect: { path: ok, equals: true }
actions:
  - name: whoami
    summary: Return the name behind the token.
    describe: 查看身份
    risk: low
    steps:
      - id: r
        request: { url: "https://api.plmg.test/who", query: { region: "{{settings.region}}" } }
    result: { from: steps.r, fields: [name] }
  - name: rename
    summary: Rename the account.
    describe: 改名为 {{params.name}}
    risk: medium
    params:
      - { name: name, type: string, required: true, desc: New name }
    steps:
      - id: r
        request: { method: POST, url: "https://api.plmg.test/rename", body: { name: "{{params.name}}" } }
`

// plmgFake is the fake service: it records the Authorization header of every request.
type plmgFake struct {
	mu    sync.Mutex
	auths []string
	fn    *plugin.FakeNet
	net   plugin.NetOptions
}

func plmgNewFake(t *testing.T) *plmgFake {
	t.Helper()
	f := &plmgFake{}
	f.fn, f.net = plugin.NewFakeNet(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.auths = append(f.auths, r.Header.Get("Authorization"))
		f.mu.Unlock()
		switch r.URL.Path {
		case "/ping":
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "/who":
			json.NewEncoder(w).Encode(map[string]any{"name": "alice-" + r.Header.Get("Authorization")[len("Bearer "):][:3]})
		default:
			json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	t.Cleanup(f.fn.Close)
	return f
}

func (f *plmgFake) lastAuth() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.auths) == 0 {
		return ""
	}
	return f.auths[len(f.auths)-1]
}

type plmgHost struct {
	mu     sync.Mutex
	Events []actions.Event
}

func (h *plmgHost) Reload(context.Context) error         { return nil }
func (h *plmgHost) ReloadSettings(context.Context) error { return nil }
func (h *plmgHost) AskSecret(context.Context, string) (string, error) {
	return "", nil
}
func (h *plmgHost) Record(e actions.Event) {
	h.mu.Lock()
	h.Events = append(h.Events, e)
	h.mu.Unlock()
}

type plmgRig struct {
	M    *Manager
	Reg  *actions.Registry
	Core *core.Core
	Sec  *core.MemSecrets
	Host *plmgHost
	Fake *plmgFake
	Dir  string
}

// plmgNew makes a manager over a temporary store, keychain and plugin folder, with one built-in plugin (the demo).
func plmgNew(t *testing.T) *plmgRig {
	t.Helper()
	return plmgNewIn(t, t.TempDir(), plmgBuiltin(plmgManifest))
}

func plmgBuiltin(manifest string) fstest.MapFS {
	return fstest.MapFS{"plmgdemo/plugin.yaml": {Data: []byte(manifest)}}
}

func plmgNewIn(t *testing.T, dir string, builtin fs.FS) *plmgRig {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(c.Close)
	host := &plmgHost{}
	svcEnv := &actions.Env{Core: c, Host: host}
	reg := actions.Default(svcEnv)
	fake := plmgNewFake(t)
	m := New(Options{Core: c, Registry: reg, Dir: filepath.Join(dir, "plugins"), Builtin: builtin, Net: fake.net})
	m.pk.Builtin = nil // the manager's own rule: built-in ids and reserved ids
	m.pk.Builtin = m.isBuiltinID
	svcEnv.Plugins = m
	if err := m.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &plmgRig{M: m, Reg: reg, Core: c, Sec: sec, Host: host, Fake: fake, Dir: dir}
}

func plmgCall(r *plmgRig, source, action, args string) (actions.Result, error) {
	c := actions.Caller{Source: source, Approve: func(context.Context, actions.Request) error { return nil }}
	return r.Reg.Call(context.Background(), c, action, json.RawMessage(args))
}

// plmgInstall installs a plugin from files as the assistant's draft would.
func plmgInstall(t *testing.T, r *plmgRig, files map[string]string, ack bool) Summary {
	t.Helper()
	c, err := r.M.CandidateFromDraft(files)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.M.Install(context.Background(), c, ack)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var _ = pkg.OriginDraft
