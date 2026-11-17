package wire

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/ipc"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/plugin/mgr"
	"github.com/vpsmaster/app-mygo/internal/plugin/pkg"
	"github.com/vpsmaster/app-mygo/internal/portable"
	"github.com/vpsmaster/app-mygo/internal/templates"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// --- MCP and the command line ---

type pwireBackend struct {
	reg  *actions.Registry
	toks *tokens.Store
}

func (b pwireBackend) Registry() *actions.Registry { return b.reg }
func (b pwireBackend) Caller(token string) (actions.Caller, error) {
	t, ok := b.toks.Verify(token)
	if !ok {
		return actions.Caller{}, errors.New("unknown token")
	}
	return actions.Caller{Source: "mcp", Token: t.Name, Allow: t.Allow, Auto: func(actions.Request) bool { return true }}, nil
}

func pwireHas(l []ipc.ActionInfo, name string) bool {
	for _, a := range l {
		if a.Name == name {
			return true
		}
	}
	return false
}

// Plugin actions are closed to MCP and the command line until the global switch, the plugin's switch and the token
// all say yes (and the plugin is on).
func TestPwireExternalChannels(t *testing.T) {
	r := pwireNew(t)
	ctx := context.Background()
	r.configureCF("default", pwireTokA)
	if err := r.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	toks := tokens.New(r.St)
	all, err := toks.Create("all", tokens.Options{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	narrow, err := toks.Create("narrow", tokens.Options{Write: true, Actions: []string{"cloudflare.zones"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(pwireBackend{r.Reg, toks})
	sock := filepath.Join(t.TempDir(), "c.sock")
	if err := srv.Listen(sock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	cl := func(token, channel string) *ipc.Client {
		c := ipc.NewClient(sock, token)
		c.Channel = channel
		return c
	}
	denied := func(token, channel, action, args string) bool {
		_, err := cl(token, channel).Call(ctx, action, json.RawMessage(args))
		if err == nil {
			return false
		}
		var ie *ipc.Error
		if errors.As(err, &ie) {
			return ie.Code == "not_allowed"
		}
		t.Fatalf("%s %s %s: unexpected error %v", channel, action, args, err)
		return false
	}
	visible := func(token, channel string) bool {
		l, err := cl(token, channel).List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return pwireHas(l, "cloudflare.zones")
	}

	// default: everything closed, in lists, describe and call
	for _, ch := range []string{"mcp", "cli"} {
		if visible(all, ch) {
			t.Fatalf("%s lists plugin actions by default", ch)
		}
		if _, err := cl(all, ch).Describe(ctx, "cloudflare.zones"); err == nil {
			t.Fatalf("%s may describe a closed plugin action", ch)
		}
		if !denied(all, ch, "cloudflare.zones", `{}`) {
			t.Fatalf("%s may call a plugin action by default", ch)
		}
	}
	if r.CF.count("GET", "/zones") != 0 {
		t.Fatal("a denied call reached the service")
	}

	// the global switch alone is not enough
	if err := r.M.SetGlobalOpen(ctx, "mcp", true); err != nil {
		t.Fatal(err)
	}
	if !denied(all, "mcp", "cloudflare.zones", `{}`) {
		t.Fatal("the global switch alone opened the plugin")
	}
	// plus the plugin's switch: MCP works, the command line (global off) still does not
	if err := r.M.SetOpen(ctx, "cloudflare", "mcp", true, false); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetOpen(ctx, "cloudflare", "cli", true, false); err != nil {
		t.Fatal(err)
	}
	if !visible(all, "mcp") || visible(all, "cli") {
		t.Fatal("visibility does not follow the switches")
	}
	if _, err := cl(all, "mcp").Call(ctx, "cloudflare.zones", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("open MCP call: %v", err)
	}
	if !denied(all, "cli", "cloudflare.zones", `{}`) {
		t.Fatal("the command line is open although its global switch is off")
	}
	// the token's scope: the narrow token only gets zones
	if _, err := cl(narrow, "mcp").Call(ctx, "cloudflare.zones", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("narrow token, allowed action: %v", err)
	}
	if _, err := cl(narrow, "mcp").Call(ctx, "cloudflare.dns_list", json.RawMessage(`{"zone":"example.com"}`)); err == nil {
		t.Fatal("the narrow token reached another action")
	}
	// global CLI on: the CLI works too
	if err := r.M.SetGlobalOpen(ctx, "cli", true); err != nil {
		t.Fatal(err)
	}
	if _, err := cl(all, "cli").Call(ctx, "cloudflare.zones", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("open CLI call: %v", err)
	}
	// a switch of one plugin off again, and the global one
	if err := r.M.SetOpen(ctx, "cloudflare", "mcp", false, false); err != nil {
		t.Fatal(err)
	}
	if !denied(all, "mcp", "cloudflare.zones", `{}`) {
		t.Fatal("closing the plugin's switch did not close MCP")
	}
	if err := r.M.SetGlobalOpen(ctx, "cli", false); err != nil {
		t.Fatal(err)
	}
	if !denied(all, "cli", "cloudflare.zones", `{}`) {
		t.Fatal("closing the global switch did not close the CLI")
	}
	// the plugin off: closed whatever the switches say
	if err := r.M.SetGlobalOpen(ctx, "cli", true); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Disable(ctx, "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if visible(all, "cli") {
		t.Fatal("a disabled plugin is listed")
	}
	// the app's own actions are never gated
	if _, err := cl(all, "mcp").Call(ctx, "plugin.list", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("plugin.list through MCP: %v", err)
	}
}

// --- a plugin that runs code ---

func TestPwireProcessPluginNeedsTheUsersRiskConfirmation(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	r := pwireNew(t)
	ctx := context.Background()
	src, _ := filepath.Abs("../../../docs/plugin-examples/hello-process")
	cand := func() *pkg.Candidate {
		c, err := r.M.PackageStore().FromDir(src)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}

	// the review says what it is
	c := cand()
	rv := r.M.Review(c)
	if !rv.Danger || len(rv.Executables) == 0 {
		c.Close()
		t.Fatalf("review of a code plugin: %+v", rv.Review)
	}
	c.Close()
	// no confirmation, no install
	_, err := r.M.Install(ctx, cand(), false)
	var ack *mgr.NeedAckError
	if !errors.As(err, &ack) || !ack.Info.Dangerous {
		t.Fatalf("install without the tick: %v", err)
	}
	if _, err := r.M.Detail(ctx, "hello-process"); err == nil {
		t.Fatal("installed although the user did not confirm")
	}
	sum, err := r.M.Install(ctx, cand(), true)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Enabled || !sum.Dangerous || sum.Source == "builtin" {
		t.Fatalf("after install: %+v", sum)
	}
	if _, ok := r.Reg.Get("hello-process.greet"); ok {
		t.Fatal("actions of a plugin that is installed but not enabled")
	}
	// enabling asks again, opening it to MCP asks too
	if err := r.M.Enable(ctx, "hello-process", false); !errors.As(err, &ack) {
		t.Fatalf("enable without the tick: %v", err)
	}
	if err := r.M.SetOpen(ctx, "hello-process", "mcp", true, false); !errors.As(err, &ack) {
		t.Fatalf("open to MCP without the tick: %v", err)
	}
	if err := r.M.Enable(ctx, "hello-process", true); err != nil {
		t.Fatal(err)
	}
	// the real process runs; the approval says it is third-party code
	var q actions.Request
	res, err := r.call("assistant", "hello-process.greet", `{"who":"Ann"}`, func(req actions.Request) error { q = req; return nil })
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if !strings.Contains(string(b), "Ann") {
		t.Fatalf("result: %s", b)
	}
	if q.Level.String() == "low" || !strings.Contains(q.Describe, "第三方代码") {
		t.Fatalf("approval of a process action: level %v, %q", q.Level, q.Describe)
	}
	// an error of the plugin comes back as an error, not a crash
	if _, err := r.call("assistant", "hello-process.greet", `{"who":" "}`, nil); err == nil {
		t.Fatal("the plugin's refusal was swallowed")
	}
}

// --- the assistant writes a plugin ---

func TestPwireAssistantSubmitsAPlugin(t *testing.T) {
	r := pwireNew(t)
	ctx := context.Background()
	s := r.session()
	files := pwireDemoFiles("aidemo")
	fv := map[string]any{}
	for k, v := range files {
		fv[k] = v
	}
	tl := s.turn("write me a plugin", pwireYes,
		pwireStep{calls: []llm.ToolCall{pwireCall("p1", "plugin", "validate", map[string]any{"files": fv})}},
		pwireStep{calls: []llm.ToolCall{pwireCall("p2", "plugin", "submit", map[string]any{"files": fv})}},
		pwireStep{text: "submitted"})
	for _, e := range tl.results("plugin") {
		if e.IsError {
			t.Fatalf("plugin tool failed: %s %s", e.ErrCode, e.Summary)
		}
	}
	if len(tl.Confirms) != 0 { // no ordinary approval card: the plugin card of the app is the only gate
		t.Fatalf("submit asked %d times", len(tl.Confirms))
	}
	// the draft went to the app; nothing is installed or on
	r.Host.mu.Lock()
	drafts := append([]actions.PluginDraft(nil), r.Host.Drafts...)
	r.Host.mu.Unlock()
	if len(drafts) != 1 || drafts[0].ID != "aidemo" {
		t.Fatalf("drafts: %+v", drafts)
	}
	if _, err := r.M.Detail(ctx, "aidemo"); err == nil {
		t.Fatal("the plugin is installed before the user confirmed")
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "plugins", "aidemo")); err == nil {
		t.Fatal("files were written before the user confirmed")
	}
	// the user confirms in the chat card: review, install (installed, not enabled)
	c, err := r.M.CandidateFromDraft(drafts[0].Files)
	if err != nil {
		t.Fatal(err)
	}
	if rv := r.M.Review(c); rv.Source != mgr.SourceAI || rv.Danger {
		t.Fatalf("review: %+v", rv)
	}
	sum, err := r.M.Install(ctx, c, false)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Source != mgr.SourceAI || sum.Enabled {
		t.Fatalf("installed: %+v", sum)
	}
	// the assistant cannot turn it on: no such action, and the settings page's keys are refused
	if _, ok := r.Reg.Get("aidemo.whoami"); ok {
		t.Fatal("a new plugin is on")
	}
	_, err = r.call("assistant", "settings.set", `{"key":"pluginmeta.aidemo","value":"{\"enabled\":true}"}`, nil)
	if err == nil {
		t.Fatal("the assistant turned a plugin on through settings")
	}
	// a draft with errors is refused with the findings, and a code plugin is flagged
	bad := map[string]any{"plugin.yaml": "api: 1\nid: broken\n"}
	if _, err := r.call("assistant", "plugin.submit", mustJSON(map[string]any{"files": bad}), nil); err == nil {
		t.Fatal("a broken draft was submitted")
	}
	code := pwireDemoFiles("aicode")
	code["plugin.yaml"] = strings.Replace(code["plugin.yaml"], "profiles: multiple", "profiles: single\nruntime: process", 1)
	d, err := r.M.PluginDraft(code)
	if err == nil && !d.Dangerous {
		t.Fatalf("a process draft is not flagged dangerous: %+v", d)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// --- export of one plugin ---

func pwireInstallDemo(t *testing.T, r *pwireRig, id string) {
	t.Helper()
	c, err := r.M.CandidateFromDraft(pwireDemoFiles(id))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.M.Install(context.Background(), c, false); err != nil {
		t.Fatal(err)
	}
}

const pwireDemoKey = "pwire-demo-key-SECRET-9999"

func pwireConfigureDemo(t *testing.T, r *pwireRig, id, region string) {
	t.Helper()
	ctx := context.Background()
	if err := r.M.SetSetting(ctx, id, "default", "region", region); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetSecret(ctx, id, "default", "api_key", pwireDemoKey); err != nil {
		t.Fatal(err)
	}
}

func TestPwirePluginExportHasNoConfiguration(t *testing.T) {
	r := pwireNew(t)
	ctx := context.Background()
	pwireInstallDemo(t, r, "expdemo")
	pwireConfigureDemo(t, r, "expdemo", "us-west-zzz")
	data, err := r.M.ExportPlugin(ctx, "expdemo")
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		if strings.Contains(string(b), pwireDemoKey) || strings.Contains(string(b), "us-west-zzz") {
			t.Errorf("%s holds the user's configuration", f.Name)
		}
	}
	if !names["plugin.yaml"] || len(names) > 6 {
		t.Fatalf("zip entries: %v", names)
	}
	// another machine imports it: same plugin, not configured, not enabled
	r2 := pwireNew(t)
	c, err := r2.M.CandidateFromArchive("expdemo.zip", data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.M.Install(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	d, err := r2.M.Detail(ctx, "expdemo")
	if err != nil || d.Enabled || len(d.Missing) == 0 {
		t.Fatalf("imported plugin: %+v %v", d.Summary, err)
	}
}

// --- backup: servers, settings, plugins, commands ---

func TestPwireBackupRoundTrip(t *testing.T) {
	ctx := context.Background()
	a := pwireNew(t)
	pwireInstallDemo(t, a, "bkone")
	pwireConfigureDemo(t, a, "bkone", "ap-south-q")
	pwireInstallDemo(t, a, "bktwo")
	pwireConfigureDemo(t, a, "bktwo", "eu-north-q")
	if err := a.M.Enable(ctx, "bkone", false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"pwire-new", "pwire-same", "pwire-skip"} {
		if err := templates.Save(ctx, a.St, templates.Template{ID: id, Name: id, Risk: "low", Scripts: map[string]string{"linux": "echo " + id}}); err != nil {
			t.Fatal(err)
		}
	}
	a.configureCF("default", pwireTokA)
	if err := a.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}

	// plain export: plugin packages and settings, never a secret; the built-in plugin is not in it
	cfg, err := portable.ExportWith(ctx, a.St, portable.ExportOptions{Plugins: a.M})
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := portable.Marshal(cfg)
	for _, bad := range []string{pwireDemoKey, pwireTokA} {
		if strings.Contains(string(plain), bad) {
			t.Fatalf("a secret is in the plain export: %s", bad)
		}
	}
	if !strings.Contains(string(plain), "ap-south-q") {
		t.Fatal("the plain export lacks the plugin settings")
	}
	// the official plugin's package is not exported, its configuration is
	for _, b := range cfg.Plugins {
		if b.ID == "cloudflare" && (!b.Builtin || len(b.Package) != 0) {
			t.Fatalf("the official plugin must travel without its package: %+v", b)
		}
	}
	if strings.Contains(string(plain), "pluginmeta.") || strings.Contains(string(plain), "plugin.bkone") {
		t.Fatal("plugin keys travel as plain settings")
	}

	// encrypted export: the secrets are in, and not readable without the password
	sealed, _, err := portable.ExportSecureWith(ctx, a.St, a.Sec, "pw-long-enough-1", portable.ExportOptions{Plugins: a.M})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(pwireDemoKey)) || bytes.Contains(sealed, []byte("ap-south-q")) {
		t.Fatal("the encrypted export is readable")
	}

	// another machine, a command with the same id already there
	b := pwireNew(t)
	if err := templates.Save(ctx, b.St, templates.Template{ID: "pwire-same", Name: "mine", Risk: "low", Scripts: map[string]string{"linux": "echo local"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := portable.PreviewFile(ctx, b.St, sealed, "wrong-password-xx", portable.PreviewOptions{Plugins: b.M}); !errors.Is(err, portable.ErrBadPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if len(b.M.List(ctx)) != len(a.M.List(ctx))-2 {
		t.Fatal("a wrong password changed something")
	}
	pv, err := portable.PreviewFile(ctx, b.St, sealed, "pw-long-enough-1", portable.PreviewOptions{Plugins: b.M})
	if err != nil {
		t.Fatal(err)
	}
	items := map[string]portable.PluginItem{}
	for _, p := range pv.Plugins {
		items[p.ID] = p
	}
	if len(items) != 3 || !items["cloudflare"].ConfigOnly || !items["cloudflare"].HasSecrets || !items["bkone"].HasSecrets || !items["bkone"].HasConfig || items["bkone"].Installed {
		t.Fatalf("preview plugins: %+v", pv.Plugins)
	}
	cmds := map[string]portable.CommandItem{}
	for _, c := range pv.Commands {
		cmds[c.ID] = c
	}
	if !cmds["pwire-same"].Exists || cmds["pwire-new"].Exists {
		t.Fatalf("preview commands: %+v", pv.Commands)
	}

	// choose: bkone with config and secrets, bktwo not at all; commands: new yes, same renamed, skip not chosen
	rep, err := portable.ImportSelected(ctx, b.St, sealed, "pw-long-enough-1",
		portable.ImportOptions{Secrets: b.Sec, KeyDir: t.TempDir(), Plugins: b.M},
		&portable.Selection{
			Plugins:  map[string]portable.PluginChoice{"bkone": {Restore: true, Config: true, Secrets: true}},
			Commands: map[string]portable.CommandChoice{"pwire-new": {Import: true}, "pwire-same": {Import: true, OnConflict: "rename"}},
		})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.PluginsRestored) != 1 || rep.PluginsRestored[0] != "bkone" {
		t.Fatalf("restored: %+v", rep)
	}
	if _, err := b.M.Detail(ctx, "bktwo"); err == nil {
		t.Fatal("an unchosen plugin was restored")
	}
	d, err := b.M.Detail(ctx, "bkone")
	if err != nil {
		t.Fatal(err)
	}
	if d.Enabled {
		t.Fatal("a restored plugin is on: enabling stays with the user")
	}
	pvw := d.ProfileViews[0]
	if pvw.Values["region"] != "ap-south-q" || !pvw.SecretSaved["api_key"] {
		t.Fatalf("restored profile: %+v", pvw)
	}
	if got, _ := b.Sec.Get("plugin:bkone:default:api_key"); string(got) != pwireDemoKey {
		t.Fatal("the secret did not come back to the keychain")
	}
	if rep.CommandsRenamed["pwire-same"] == "" {
		t.Fatalf("conflict was not renamed: %+v", rep.CommandsRenamed)
	}
	us, _ := templates.User(ctx, b.St)
	have := map[string]string{}
	for _, u := range us {
		have[u.ID] = u.Scripts["linux"]
	}
	if have["pwire-new"] == "" || have["pwire-same"] != "echo local" || have["pwire-skip"] != "" {
		t.Fatalf("commands after import: %v", have)
	}
	// the plain file restores a plugin without its config on request and never brings secrets
	c := pwireNew(t)
	if _, err := portable.ImportSelected(ctx, c.St, plain, "", portable.ImportOptions{Secrets: c.Sec, KeyDir: t.TempDir(), Plugins: c.M},
		&portable.Selection{Plugins: map[string]portable.PluginChoice{"bktwo": {Restore: true, Config: false, Secrets: true}}}); err != nil {
		t.Fatal(err)
	}
	d2, err := c.M.Detail(ctx, "bktwo")
	if err != nil {
		t.Fatal(err)
	}
	if d2.ProfileViews[0].Values["region"] == "eu-north-q" || d2.ProfileViews[0].SecretSaved["api_key"] {
		t.Fatalf("config or secret restored although not asked/possible: %+v", d2.ProfileViews[0])
	}
	// an old backup without plugin fields and no selection: servers etc. as before, plugins not restored
	d3 := pwireNew(t)
	if _, err := portable.ImportFile(ctx, d3.St, plain, "", portable.ImportOptions{Secrets: d3.Sec, KeyDir: t.TempDir(), Plugins: d3.M}); err != nil {
		t.Fatal(err)
	}
	if _, err := d3.M.Detail(ctx, "bkone"); err == nil {
		t.Fatal("ImportFile restored plugins without a selection")
	}
}
