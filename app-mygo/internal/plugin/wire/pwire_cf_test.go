package wire

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/plugin"
)

// The whole way of the Cloudflare plugin: token into the keychain, connection test, enable, the assistant reads (no
// approval), changes (approval card with the real object), several profiles, and what must never leak.
func TestPwireCloudflareThroughTheAssistant(t *testing.T) {
	r := pwireNew(t)
	ctx := context.Background()

	// not configured: cannot be enabled, and there are no actions
	if err := r.M.Enable(ctx, "cloudflare", false); !errors.Is(err, plugin.ErrNotConfigured) {
		t.Fatalf("enable without a token: %v", err)
	}
	if _, ok := r.Reg.Get("cloudflare.zones"); ok {
		t.Fatal("actions of a plugin that is not enabled")
	}

	// settings page: the token goes to the keychain, then the connection test
	r.configureCF("default", pwireTokA)
	tr, err := r.M.TestConnection(ctx, "cloudflare", "default")
	if err != nil || !tr.OK {
		t.Fatalf("test connection: %+v %v", tr, err)
	}
	if strings.Contains(tr.Message, pwireTokA) {
		t.Fatal("the token is in the test message")
	}
	if got, err := r.Sec.Get("plugin:cloudflare:default:api_token"); err != nil || string(got) != pwireTokA {
		t.Fatalf("the token is not in the keychain: %v", err)
	}
	if err := r.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Reg.Get("cloudflare.dns_create"); !ok {
		t.Fatal("enabled, but no actions")
	}
	if r.Change == 0 {
		t.Fatal("OnChange was never called")
	}

	s := r.session()

	// reads run without asking
	tl := s.turn("list my domains and the records of example.com", pwireYes,
		pwireStep{calls: []llm.ToolCall{
			pwireCall("c1", "cloudflare", "zones", nil),
			pwireCall("c2", "cloudflare", "dns_list", map[string]any{"zone": "example.com"}),
			pwireCall("c3", "cloudflare", "analytics", map[string]any{"zone": "example.com", "days": 3}),
		}}, pwireStep{text: "done"})
	if len(tl.Confirms) != 0 {
		t.Fatalf("a read asked for approval: %+v", tl.Confirms)
	}
	for _, e := range tl.results("cloudflare") {
		if e.IsError {
			t.Fatalf("read failed: %s %s", e.ErrCode, e.Summary)
		}
	}
	if n := len(tl.results("cloudflare")); n != 3 {
		t.Fatalf("results: %d", n)
	}
	if rq, ok := r.CF.last("GET", "/dns_records"); !ok || rq.Auth != "Bearer "+pwireTokA {
		t.Fatalf("dns_list request: %+v %v", rq, ok)
	}
	if rq, ok := r.CF.last("POST", "/graphql"); !ok || rq.Auth != "Bearer "+pwireTokA || !strings.Contains(rq.Body, "httpRequests1dGroups") {
		t.Fatalf("analytics request: %+v %v", rq, ok)
	}
	if !strings.Contains(s.Model.allSent(), "www.example.com") {
		t.Fatal("the model did not get the DNS records")
	}

	// a change: the card shows what will happen, the request is sent after the approval only
	var card assistant.Event
	tl = s.turn("add www2", func(ev assistant.Event) bool { card = ev; return true },
		pwireStep{calls: []llm.ToolCall{pwireCall("c4", "cloudflare", "dns_create", map[string]any{
			"zone": "example.com", "type": "A", "name": "www2", "content": "5.6.7.8", "proxied": true})}},
		pwireStep{text: "added"})
	if len(tl.Confirms) != 1 {
		t.Fatalf("confirms: %d", len(tl.Confirms))
	}
	if !strings.Contains(card.Command, "example.com") || !strings.Contains(card.Command, "5.6.7.8") {
		t.Fatalf("card text: %q", card.Command)
	}
	pp := card.Preview
	if pp == nil || pp.Plugin == nil || pp.Plugin.ID != "cloudflare" || pp.Plugin.Method != "POST" || pp.Plugin.Host != "api.cloudflare.com" || pp.Plugin.Account != "default" {
		t.Fatalf("card preview: %+v", pp)
	}
	rq, ok := r.CF.last("POST", "/dns_records")
	if !ok {
		t.Fatal("the approved change was not sent")
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(rq.Body), &body)
	if rq.Auth != "Bearer "+pwireTokA || body["type"] != "A" || body["name"] != "www2" || body["content"] != "5.6.7.8" || body["proxied"] != true {
		t.Fatalf("create request: %+v", rq)
	}

	// delete: the card shows the real record; denied = nothing sent; approved = one DELETE
	newID := ""
	for _, rec := range r.CF.recs["example.com"] {
		if rec["name"] == "www2" {
			newID = rec["id"].(string)
		}
	}
	if newID == "" {
		t.Fatal("record not created")
	}
	del := func(ok bool) assistant.Event {
		var c assistant.Event
		s.turn("delete it", func(ev assistant.Event) bool { c = ev; return ok },
			pwireStep{calls: []llm.ToolCall{pwireCall("d"+newID[:2], "cloudflare", "dns_delete", map[string]any{"zone": "example.com", "record_id": newID})}},
			pwireStep{text: "ok"})
		return c
	}
	c := del(false)
	if r.CF.count("DELETE", "/dns_records/") != 0 {
		t.Fatal("DELETE sent although the user said no")
	}
	if c.Risk.String() != "high" {
		t.Fatalf("delete risk: %v", c.Risk)
	}
	all := strings.Join(c.Preview.Plugin.Objects, "\n")
	if !strings.Contains(all, "www2") || !strings.Contains(all, "5.6.7.8") {
		t.Fatalf("the card does not show the real record: %q", all)
	}
	del(true)
	if r.CF.count("DELETE", "/dns_records/") != 1 {
		t.Fatal("approved DELETE not sent")
	}

	// a second profile with another token; `account` picks it
	if err := r.M.AddProfile(ctx, "cloudflare", "work"); err != nil {
		t.Fatal(err)
	}
	r.configureCF("work", pwireTokB)
	tl = s.turn("records of other.org on the work account", pwireYes,
		pwireStep{calls: []llm.ToolCall{
			pwireCall("w1", "cloudflare", "dns_list", map[string]any{"zone": "other.org", "account": "work"}),
			pwireCall("w2", "cloudflare", "dns_list", map[string]any{"zone": "other.org"}),                 // default profile cannot see it
			pwireCall("w3", "cloudflare", "dns_list", map[string]any{"zone": "x.org", "account": "ghost"}), // no such profile
		}}, pwireStep{text: "ok"})
	res := tl.results("cloudflare")
	if len(res) != 3 || res[0].IsError || !res[1].IsError || !res[2].IsError {
		t.Fatalf("profile results: %+v", res)
	}
	if rq, ok := r.CF.last("GET", "/zones"); !ok || rq.Auth == "" {
		t.Fatal("no zone request")
	}
	sawB := false
	for _, q := range r.CF.seen() {
		if q.Auth == "Bearer "+pwireTokB {
			sawB = true
		}
	}
	if !sawB {
		t.Fatal("the work profile's token was never used")
	}
	// a GraphQL refusal (HTTP 200, errors in the body) is an error for the assistant, not an empty result
	if _, err := r.call("assistant", "cloudflare.analytics", `{"zone":"other.org","account":"work"}`, nil); err == nil || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("analytics refused by GraphQL: %v", err)
	}
	var wcard assistant.Event
	s.turn("add on work", func(ev assistant.Event) bool { wcard = ev; return true },
		pwireStep{calls: []llm.ToolCall{pwireCall("w4", "cloudflare", "dns_create", map[string]any{
			"zone": "other.org", "type": "TXT", "name": "t", "content": "hello", "account": "work"})}},
		pwireStep{text: "ok"})
	if !strings.Contains(wcard.Command, "work") || wcard.Preview == nil || wcard.Preview.Plugin == nil || wcard.Preview.Plugin.Account != "work" {
		t.Fatalf("the card does not name the profile: %q %+v", wcard.Command, wcard.Preview)
	}

	// the token is nowhere but the keychain and the Authorization header
	for _, tok := range []string{pwireTokA, pwireTokB} {
		evj, _ := json.Marshal(r.Host.events())
		lst, _ := json.Marshal(r.M.List(ctx))
		det, _ := json.Marshal(mustDetail(t, r, "cloudflare"))
		for name, hay := range map[string]string{"audit": string(evj), "assistant context": s.Model.allSent(), "database": r.dbText(),
			"prompt": r.M.PromptSection(ctx), "list": string(lst), "detail": string(det)} {
			if strings.Contains(hay, tok) {
				t.Errorf("the token is in the %s", name)
			}
		}
	}
	if !strings.Contains(r.dbText(), "pluginmeta.cloudflare") {
		t.Fatal("the database scan sees nothing: the leak check would be blind")
	}
	// the audit names plugin, version and profile
	found := false
	for _, ev := range r.Host.events() {
		if ev.Action == "cloudflare.dns_create" && ev.Plugin == "cloudflare" && ev.PluginVersion != "" && ev.Profile == "work" {
			found = true
		}
	}
	if !found {
		t.Error("the audit trail lacks plugin/version/profile of the work change")
	}

	// turned off: the tool and the prompt section go at the next turn
	n := len(s.Model.tools)
	if err := r.M.Disable(ctx, "cloudflare"); err != nil {
		t.Fatal(err)
	}
	s.turn("hello", nil)
	if s.Model.hasTool(n, "cloudflare") {
		t.Fatal("the tool is still offered after disabling")
	}
	if strings.Contains(r.M.PromptSection(ctx), "cloudflare") {
		t.Fatal("the prompt still mentions the plugin")
	}
	if _, ok := r.Reg.Get("cloudflare.zones"); ok {
		t.Fatal("actions are still registered")
	}
	// enabling again brings it back; the settings were kept
	if err := r.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	s.turn("again", nil)
	if !s.Model.hasTool(n+1, "cloudflare") {
		t.Fatal("the tool did not come back")
	}
}

func mustDetail(t *testing.T, r *pwireRig, id string) any {
	t.Helper()
	d, err := r.M.Detail(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The assistant cannot reach the plugin switches, settings or secrets.
func TestPwireAssistantCannotTouchPluginState(t *testing.T) {
	r := pwireNew(t)
	r.configureCF("default", pwireTokA)
	ctx := context.Background()
	if err := r.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	for _, a := range r.Reg.List() {
		n := a.Name()
		if a.Plugin != "" {
			continue
		}
		if strings.HasPrefix(n, "plugin.") {
			switch n {
			case "plugin.list", "plugin.describe", "plugin.schema", "plugin.validate", "plugin.submit":
			default:
				t.Errorf("an assistant action that manages plugins: %s", n)
			}
		}
	}
	for _, name := range []string{"plugin.enable", "plugin.install", "plugin.set_secret", "plugin.open_mcp"} {
		if _, ok := r.Reg.Get(name); ok {
			t.Errorf("%s exists", name)
		}
	}
	for _, key := range []string{"plugins.mcp_open", "pluginmeta.cloudflare", "plugin.cloudflare.default.default_account"} {
		_, err := r.call("assistant", "settings.set", `{"key":"`+key+`","value":"true"}`, nil)
		if err == nil {
			t.Errorf("settings.set accepted %s", key)
		}
	}
	// secrets cannot even be spelled as arguments of a plugin action
	if _, err := r.call("assistant", "cloudflare.dns_list", `{"zone":"‹SECRET_1›"}`, nil); err == nil {
		t.Error("a secret placeholder was accepted as plugin argument")
	}
}
