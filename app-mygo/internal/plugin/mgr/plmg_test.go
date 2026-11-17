package mgr

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/docs"
	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/tokens"
)

var plmgCtx = context.Background()

func plmgConfigure(t *testing.T, r *plmgRig, id, profile, secret string) {
	t.Helper()
	if err := r.M.SetSecret(plmgCtx, id, profile, "api_token", secret); err != nil {
		t.Fatal(err)
	}
}

func TestPlmgStatusEnableDisable(t *testing.T) {
	r := plmgNew(t)
	s := r.M.List(plmgCtx)
	if len(s) != 1 || s[0].ID != "plmgdemo" || !s[0].Official || s[0].Status != StatusUnconfigured || len(s[0].Missing) != 1 {
		t.Fatalf("fresh plugin: %+v", s)
	}
	if err := r.M.Enable(plmgCtx, "plmgdemo", false); !errors.Is(err, plugin.ErrNotConfigured) {
		t.Fatalf("enable without a token: %v", err)
	}
	plmgConfigure(t, r, "plmgdemo", "default", "tok-AAAA")
	if st := r.M.List(plmgCtx)[0].Status; st != StatusDisabled {
		t.Fatalf("configured but off: %s", st)
	}
	if _, ok := r.Reg.Get("plmgdemo.whoami"); ok {
		t.Fatal("actions are registered before enabling")
	}
	if err := r.M.Enable(plmgCtx, "plmgdemo", false); err != nil {
		t.Fatal(err)
	}
	if a, ok := r.Reg.Get("plmgdemo.whoami"); !ok || a.Plugin != "plmgdemo" || a.PluginVersion != "1.0.0" {
		t.Fatalf("not registered: %+v", a)
	}
	if st := r.M.List(plmgCtx)[0].Status; st != StatusEnabled {
		t.Fatal(st)
	}
	// clearing the secret takes the actions away again (the plugin stays enabled, status shows the missing key)
	plmgConfigure(t, r, "plmgdemo", "default", "")
	if _, ok := r.Reg.Get("plmgdemo.whoami"); ok {
		t.Fatal("actions stay although the token is gone")
	}
	plmgConfigure(t, r, "plmgdemo", "default", "tok-AAAA")
	if _, ok := r.Reg.Get("plmgdemo.whoami"); !ok {
		t.Fatal("actions do not come back")
	}
	if err := r.M.Disable(plmgCtx, "plmgdemo"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Reg.Get("plmgdemo.whoami"); ok {
		t.Fatal("actions stay after disabling")
	}
	if !r.M.hasSecret("plmgdemo", "default", "api_token") {
		t.Fatal("disabling must keep the secret")
	}
}

func TestPlmgProfilesPickTheRightSecretAndNothingLeaks(t *testing.T) {
	r := plmgNew(t)
	plmgConfigure(t, r, "plmgdemo", "default", "AAA-first-token")
	if err := r.M.AddProfile(plmgCtx, "plmgdemo", "work"); err != nil {
		t.Fatal(err)
	}
	plmgConfigure(t, r, "plmgdemo", "work", "BBB-second-token")
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "work", "region", "us"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Enable(plmgCtx, "plmgdemo", false); err != nil {
		t.Fatal(err)
	}
	res, err := plmgCall(r, "gui", "plmgdemo.whoami", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if r.Fake.lastAuth() != "Bearer AAA-first-token" {
		t.Fatalf("default profile not used: %q", r.Fake.lastAuth())
	}
	if _, err = plmgCall(r, "gui", "plmgdemo.whoami", `{"account":"work"}`); err != nil {
		t.Fatal(err)
	}
	if r.Fake.lastAuth() != "Bearer BBB-second-token" {
		t.Fatalf("account=work not used: %q", r.Fake.lastAuth())
	}
	if err := r.M.SetDefaultProfile(plmgCtx, "plmgdemo", "work"); err != nil {
		t.Fatal(err)
	}
	if _, err = plmgCall(r, "gui", "plmgdemo.whoami", `{}`); err != nil || r.Fake.lastAuth() != "Bearer BBB-second-token" {
		t.Fatalf("new default not used: %v %q", err, r.Fake.lastAuth())
	}
	// the audit trail names plugin, version and profile, and holds no secret
	r.Host.mu.Lock()
	defer r.Host.mu.Unlock()
	if len(r.Host.Events) < 3 {
		t.Fatalf("events: %d", len(r.Host.Events))
	}
	ev := r.Host.Events[0]
	if ev.Plugin != "plmgdemo" || ev.PluginVersion != "1.0.0" || ev.Profile != "default" {
		t.Fatalf("audit fields: %+v", ev)
	}
	if last := r.Host.Events[2]; last.Profile != "work" {
		t.Fatalf("default profile in audit: %+v", last)
	}
	for _, e := range r.Host.Events {
		b, _ := json.Marshal(e)
		if strings.Contains(string(b), "first-token") || strings.Contains(string(b), "second-token") {
			t.Fatalf("secret in the audit trail: %s", b)
		}
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "first-token") {
		t.Fatalf("secret in the result: %s", b)
	}
	// the detail never carries a secret value
	d, err := r.M.Detail(plmgCtx, "plmgdemo")
	if err != nil {
		t.Fatal(err)
	}
	db, _ := json.Marshal(d)
	if strings.Contains(string(db), "first-token") || strings.Contains(string(db), "second-token") {
		t.Fatalf("secret in the detail: %s", db)
	}
	if !d.ProfileViews[0].SecretSaved["api_token"] || d.ProfileViews[1].Values["region"] != "us" {
		t.Fatalf("detail: %+v", d.ProfileViews)
	}
}

func TestPlmgProfileRenameDeleteMovesSecrets(t *testing.T) {
	r := plmgNew(t)
	plmgConfigure(t, r, "plmgdemo", "default", "AAA-token")
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "default", "region", "us"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.RenameProfile(plmgCtx, "plmgdemo", "default", "主账号"); err != nil {
		t.Fatal(err)
	}
	if !r.M.hasSecret("plmgdemo", "主账号", "api_token") || r.M.hasSecret("plmgdemo", "default", "api_token") {
		t.Fatal("secret did not move")
	}
	if v := r.Core.Store.Setting(plmgCtx, "plugin.plmgdemo.主账号.region", ""); v != "us" {
		t.Fatalf("setting did not move: %q", v)
	}
	if v := r.Core.Store.Setting(plmgCtx, "plugin.plmgdemo.default.region", "none"); v != "none" {
		t.Fatalf("old setting still there: %q", v)
	}
	if err := r.M.DeleteProfile(plmgCtx, "plmgdemo", "主账号"); err == nil {
		t.Fatal("the last profile must stay")
	}
	if err := r.M.AddProfile(plmgCtx, "plmgdemo", "b"); err != nil {
		t.Fatal(err)
	}
	if err := r.M.AddProfile(plmgCtx, "plmgdemo", "b"); err == nil {
		t.Fatal("duplicate profile accepted")
	}
	if err := r.M.AddProfile(plmgCtx, "plmgdemo", "a.b"); err == nil {
		t.Fatal("a dot in a profile name would break the setting keys")
	}
	if err := r.M.DeleteProfile(plmgCtx, "plmgdemo", "主账号"); err != nil {
		t.Fatal(err)
	}
	if r.M.hasSecret("plmgdemo", "主账号", "api_token") {
		t.Fatal("deleted profile keeps its secret")
	}
	if d := r.M.DefaultProfile("plmgdemo"); d != "b" {
		t.Fatalf("default after deleting the default: %q", d)
	}
}

func TestPlmgSettingTypesAndSecretsOnlyThroughSetSecret(t *testing.T) {
	r := plmgNew(t)
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "default", "region", "asia"); err == nil {
		t.Fatal("a choice outside the list was accepted")
	}
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "default", "debug", "maybe"); err == nil {
		t.Fatal("a bad bool was accepted")
	}
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "default", "api_token", "x"); err == nil {
		t.Fatal("a secret went into the settings table")
	}
	if err := r.M.SetSetting(plmgCtx, "plmgdemo", "default", "nope", "x"); err == nil {
		t.Fatal("an undeclared key was accepted")
	}
	if err := r.M.SetSecret(plmgCtx, "plmgdemo", "default", "region", "x"); err == nil {
		t.Fatal("a non-secret went into the keychain")
	}
	// the engine only gets declared secrets
	if _, ok, _ := (engineSources{r.M}).Secret("plmgdemo", "default", "region"); ok {
		t.Fatal("the secret source served a plain setting")
	}
}

func TestPlmgTestConnection(t *testing.T) {
	r := plmgNew(t)
	res, err := r.M.TestConnection(plmgCtx, "plmgdemo", "")
	if err != nil || res.OK || !strings.Contains(res.Message, "api_token") {
		t.Fatalf("unconfigured: %+v %v", res, err)
	}
	plmgConfigure(t, r, "plmgdemo", "default", "AAA-token")
	res, err = r.M.TestConnection(plmgCtx, "plmgdemo", "default")
	if err != nil || !res.OK {
		t.Fatalf("healthcheck: %+v %v", res, err)
	}
	if strings.Contains(res.Message, "AAA-token") {
		t.Fatal("secret in the test message")
	}
}

// --- MCP / CLI switches ---

func plmgReady(t *testing.T) *plmgRig {
	t.Helper()
	r := plmgNew(t)
	plmgConfigure(t, r, "plmgdemo", "default", "AAA-token")
	if err := r.M.Enable(plmgCtx, "plmgdemo", false); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPlmgExternalCallsAreClosedByDefault(t *testing.T) {
	r := plmgReady(t)
	for _, src := range []string{"mcp", "cli"} {
		_, err := plmgCall(r, src, "plmgdemo.whoami", `{}`)
		if err == nil || actions.Code(err) != "not_allowed" || !strings.Contains(err.Error(), "global switch") {
			t.Fatalf("%s: %v", src, err)
		}
		for _, a := range r.Reg.ListFor(src) {
			if a.Plugin != "" {
				t.Fatalf("%s is shown %s", src, a.Name())
			}
		}
	}
	// the assistant and the GUI are not external
	if _, err := plmgCall(r, "assistant", "plmgdemo.whoami", `{}`); err != nil {
		t.Fatal(err)
	}
	if n := len(r.Reg.ListFor("assistant")); n != len(r.Reg.List()) {
		t.Fatal("the assistant must see every action")
	}
}

func TestPlmgAllThreeSwitchesNeeded(t *testing.T) {
	r := plmgReady(t)
	call := func(src string) error { _, err := plmgCall(r, src, "plmgdemo.whoami", `{}`); return err }
	mustDeny := func(src, why string) {
		t.Helper()
		err := call(src)
		if err == nil || actions.Code(err) != "not_allowed" || !strings.Contains(err.Error(), why) {
			t.Fatalf("%s should be denied with %q: %v", src, why, err)
		}
	}
	// plugin switch on, global off
	if err := r.M.SetOpen(plmgCtx, "plmgdemo", "mcp", true, false); err != nil {
		t.Fatal(err)
	}
	mustDeny("mcp", "global switch")
	// global on, plugin off for the CLI: MCP works, the CLI does not
	if err := r.M.SetGlobalOpen(plmgCtx, "mcp", true); err != nil {
		t.Fatal(err)
	}
	if err := r.M.SetGlobalOpen(plmgCtx, "cli", true); err != nil {
		t.Fatal(err)
	}
	if err := call("mcp"); err != nil {
		t.Fatalf("all on for mcp: %v", err)
	}
	mustDeny("cli", "not open to the command line")
	if err := r.M.SetOpen(plmgCtx, "plmgdemo", "cli", true, false); err != nil {
		t.Fatal(err)
	}
	if err := call("cli"); err != nil {
		t.Fatalf("all on for cli: %v", err)
	}
	// listing follows the same rule
	seen := false
	for _, a := range r.Reg.ListFor("mcp") {
		seen = seen || a.Name() == "plmgdemo.whoami"
	}
	if !seen {
		t.Fatal("an open plugin is not listed")
	}
	// the global switch closes everything again
	if err := r.M.SetGlobalOpen(plmgCtx, "mcp", false); err != nil {
		t.Fatal(err)
	}
	mustDeny("mcp", "global switch")
	if err := call("cli"); err != nil {
		t.Fatalf("cli is separate from mcp: %v", err)
	}
	// disabling the plugin removes the actions, so there is nothing to call
	if err := r.M.Disable(plmgCtx, "plmgdemo"); err != nil {
		t.Fatal(err)
	}
	if err := call("cli"); err == nil || actions.Code(err) != "unknown_action" {
		t.Fatalf("disabled plugin: %v", err)
	}
}

func TestPlmgTokenScopeStillApplies(t *testing.T) {
	r := plmgReady(t)
	_ = r.M.SetGlobalOpen(plmgCtx, "mcp", true)
	_ = r.M.SetOpen(plmgCtx, "plmgdemo", "mcp", true, false)
	approve := func(context.Context, actions.Request) error { return nil }
	withToken := func(tk tokens.Token) error {
		c := actions.Caller{Source: "mcp", Token: tk.Name, Allow: tk.Allow, Approve: approve}
		_, err := r.Reg.Call(plmgCtx, c, "plmgdemo.rename", json.RawMessage(`{"name":"x"}`))
		return err
	}
	if err := withToken(tokens.Token{Name: "ro", Write: false}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("a read-only token changed something: %v", err)
	}
	if err := withToken(tokens.Token{Name: "other", Write: true, Actions: []string{"server.*"}}); err == nil || !strings.Contains(err.Error(), "may not call") {
		t.Fatalf("a token without the plugin's domain: %v", err)
	}
	if err := withToken(tokens.Token{Name: "ok", Write: true, Actions: []string{"plmgdemo.*"}}); err != nil {
		t.Fatalf("a token that lists the domain: %v", err)
	}
}

func TestPlmgAssistantCannotTouchPluginSettings(t *testing.T) {
	r := plmgReady(t)
	c := actions.Caller{Source: "assistant", Approve: func(context.Context, actions.Request) error { return nil }}
	for _, key := range []string{actions.SettingPluginsMCP, actions.SettingPluginsCLI, "pluginmeta.plmgdemo", "plugin.plmgdemo.default.region"} {
		args, _ := json.Marshal(map[string]string{"key": key, "value": "true"})
		if _, err := r.Reg.Call(plmgCtx, c, "settings.set", args); err == nil {
			t.Fatalf("settings.set changed %s", key)
		}
	}
	if mcp, cli := r.M.GlobalOpen(plmgCtx); mcp || cli {
		t.Fatal("a global switch was changed")
	}
	// the switches are registered as settings the assistant may not write
	for _, k := range []string{actions.SettingPluginsMCP, actions.SettingPluginsCLI} {
		s, ok := actions.SettingByKey(k)
		if !ok || s.AIWritable {
			t.Fatalf("%s: %+v", k, s)
		}
	}
	// and there is no action to install, enable or open a plugin
	for _, a := range r.Reg.List() {
		if a.Domain == "plugin" {
			switch a.Op {
			case "list", "describe", "schema", "validate", "submit":
			default:
				t.Fatalf("unexpected plugin action %s", a.Name())
			}
		}
	}
}

// --- dangerous plugins ---

func plmgDangerFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for p, c := range docs.PluginExamples() {
		if rest, ok := strings.CutPrefix(p, "hello-process/"); ok && !strings.HasPrefix(rest, "tests/") && !strings.HasPrefix(rest, "i18n/") {
			files[rest] = c
		}
	}
	if files["plugin.yaml"] == "" {
		t.Skip("the process example is not in the docs yet")
	}
	return files
}

func TestPlmgDangerousPluginNeedsRiskAck(t *testing.T) {
	r := plmgNew(t)
	files := plmgDangerFiles(t)
	c, err := r.M.CandidateFromDraft(files)
	if err != nil {
		t.Fatal(err)
	}
	rev := r.M.Review(c)
	if !rev.Danger || rev.Source != SourceAI {
		t.Fatalf("review: %+v", rev.Review)
	}
	_, err = r.M.Install(plmgCtx, c, false)
	var need *NeedAckError
	if !errors.As(err, &need) || !need.Info.Dangerous {
		t.Fatalf("install without ack: %v", err)
	}
	c, _ = r.M.CandidateFromDraft(files)
	s, err := r.M.Install(plmgCtx, c, true)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Dangerous || s.Enabled || s.Source != SourceAI || !s.RiskAcked {
		t.Fatalf("installed: %+v", s)
	}
	if err := r.M.SetOpen(plmgCtx, s.ID, "mcp", true, false); !errors.As(err, &need) {
		t.Fatalf("opening a dangerous plugin to MCP without ack: %v", err)
	}
	if err := r.M.Enable(plmgCtx, s.ID, false); !errors.As(err, &need) && !errors.Is(err, plugin.ErrNotConfigured) {
		t.Fatalf("enabling a dangerous plugin without ack: %v", err)
	}
	if err := r.M.SetOpen(plmgCtx, s.ID, "mcp", true, true); err != nil {
		t.Fatal(err)
	}
	if !r.M.RiskAcked(s.ID) {
		t.Fatal("risk acknowledgement not recorded")
	}
}

func TestPlmgDeleteRemovesEverythingOfAUserPlugin(t *testing.T) {
	r := plmgNew(t)
	user := strings.Replace(plmgManifest, "id: plmgdemo", "id: plmguser", 1)
	plmgInstall(t, r, map[string]string{"plugin.yaml": user}, false)
	plmgConfigure(t, r, "plmguser", "default", "USR-token")
	_ = r.M.SetSetting(plmgCtx, "plmguser", "default", "region", "us")
	if err := r.M.Enable(plmgCtx, "plmguser", false); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Delete(plmgCtx, "plmgdemo"); err == nil {
		t.Fatal("an official plugin was deleted")
	}
	if err := r.M.Delete(plmgCtx, "plmguser"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Reg.Get("plmguser.whoami"); ok {
		t.Fatal("actions of a deleted plugin")
	}
	if r.M.hasSecret("plmguser", "default", "api_token") {
		t.Fatal("secret left behind")
	}
	all, _ := r.Core.Store.Settings(plmgCtx)
	for k := range all {
		if strings.Contains(k, "plmguser") {
			t.Fatalf("setting left behind: %s", k)
		}
	}
	if _, err := r.M.Detail(plmgCtx, "plmguser"); err == nil {
		t.Fatal("deleted plugin still listed")
	}
}

func TestPlmgBuiltinIDCannotBeReplacedByAPackage(t *testing.T) {
	r := plmgNew(t)
	c, err := r.M.CandidateFromDraft(map[string]string{"plugin.yaml": plmgManifest})
	if err == nil {
		_, err = r.M.Install(plmgCtx, c, true)
	}
	if err == nil {
		t.Fatal("a package replaced an official plugin")
	}
}

func TestPlmgActionsAreBriefAndSecretFree(t *testing.T) {
	r := plmgReady(t)
	res, err := plmgCall(r, "assistant", "plugin.describe", `{"id":"plmgdemo"}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res.Data)
	if strings.Contains(string(b), "AAA-token") || !strings.Contains(string(b), "plmgdemo.rename") {
		t.Fatalf("describe: %s", b)
	}
	res, err = plmgCall(r, "assistant", "plugin.list", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(res.Data)
	if !strings.Contains(string(b), `"enabled":true`) || strings.Contains(string(b), "AAA-token") {
		t.Fatalf("list: %s", b)
	}
}

func TestPlmgPluginActionsRefuseSecretPlaceholders(t *testing.T) {
	r := plmgReady(t)
	if _, err := plmgCall(r, "assistant", "plmgdemo.rename", `{"name":"‹SECRET_1›"}`); err == nil || !strings.Contains(err.Error(), "never carry secrets") {
		t.Fatalf("placeholder in a plugin action: %v", err)
	}
	if _, err := plmgCall(r, "assistant", "plmgdemo.rename", `{"name":"fine"}`); err != nil {
		t.Fatal(err)
	}
}

func TestPlmgPromptSectionFollowsEnabling(t *testing.T) {
	r := plmgNew(t)
	if s := r.M.PromptSection(plmgCtx); s != "" {
		t.Fatalf("nothing is enabled: %q", s)
	}
	plmgConfigure(t, r, "plmgdemo", "default", "AAA-token")
	_ = r.M.Enable(plmgCtx, "plmgdemo", false)
	s := r.M.PromptSection(plmgCtx)
	if !strings.Contains(s, "plmgdemo") || strings.Contains(s, "which one") {
		t.Fatalf("single profile: %q", s)
	}
	_ = r.M.AddProfile(plmgCtx, "plmgdemo", "work")
	s = r.M.PromptSection(plmgCtx)
	if !strings.Contains(s, "ask which one") || !strings.Contains(s, "work") {
		t.Fatalf("several profiles: %q", s)
	}
	_ = r.M.Disable(plmgCtx, "plmgdemo")
	if s := r.M.PromptSection(plmgCtx); s != "" {
		t.Fatalf("disabled: %q", s)
	}
}
