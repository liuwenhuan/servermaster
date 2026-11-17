package wire

// Read-only check against the real Cloudflare API. Opt in with PWIRE_REAL_CF=1 and the files holding two tokens in
// PWIRE_CF_TOKEN (analytics, read) and PWIRE_CF_TOKEN_DNS (DNS, read). Only the read-only actions are called (GET and
// the literal GraphQL query of analytics); any approval request fails the test. The tokens are read from the files,
// stored in the test keychain only, and neither they nor the zone names, ids or records are ever printed.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/llm"
	"github.com/vpsmaster/app-mygo/internal/plugin"
)

var pwireHexID = regexp.MustCompile(`[0-9a-fA-F]{20,}`)

func pwireTokenFile(t *testing.T, env string) string {
	p := os.Getenv(env)
	if p == "" {
		t.Skip(env + " is not set")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Skip("cannot read the token file")
	}
	return strings.TrimSpace(string(b))
}

// pwireShape says what a result looks like without its values.
func pwireShape(v any) string {
	switch x := v.(type) {
	case map[string]any:
		var keys []string
		for k, e := range x {
			keys = append(keys, k+":"+pwireShape(e))
		}
		if len(keys) > 8 {
			keys = keys[:8]
		}
		return "{" + strings.Join(keys, ",") + "}"
	case []any:
		if len(x) == 0 {
			return "[0]"
		}
		return "[" + itoa(len(x)) + " of " + pwireShape(x[0]) + "]"
	case string:
		return "str"
	case float64:
		return "num"
	case bool:
		return "bool"
	case nil:
		return "null"
	}
	return "?"
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestPwireRealCloudflareReadOnly(t *testing.T) {
	if os.Getenv("PWIRE_REAL_CF") != "1" {
		t.Skip("PWIRE_REAL_CF=1 to run against the real Cloudflare API")
	}
	tokA := pwireTokenFile(t, "PWIRE_CF_TOKEN")
	tokD := pwireTokenFile(t, "PWIRE_CF_TOKEN_DNS")
	pwireRealNet = &plugin.NetOptions{Proxy: http.ProxyFromEnvironment}
	t.Cleanup(func() { pwireRealNet = nil })
	r := pwireNew(t)
	ctx := context.Background()
	if err := r.M.AddProfile(ctx, "cloudflare", "dns"); err != nil {
		t.Fatal(err)
	}
	r.configureCF("default", tokA)
	r.configureCF("dns", tokD)
	secrets := []string{tokA, tokD}
	scrub := func(s string, extra ...string) string {
		for _, x := range append(secrets, extra...) {
			if x != "" {
				s = strings.ReplaceAll(s, x, "<hidden>")
			}
		}
		s = pwireHexID.ReplaceAllString(s, "<id>")
		if len(s) > 90 {
			s = s[:90]
		}
		return s
	}
	for _, prof := range []string{"default", "dns"} {
		tr, err := r.M.TestConnection(ctx, "cloudflare", prof)
		t.Logf("profile %-7s test connection: ok=%v err=%v msg=%q", prof, tr.OK, err != nil, scrub(tr.Message))
	}
	if err := r.M.Enable(ctx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
	noApproval := func(q actions.Request) error {
		t.Errorf("an approval was asked for %s: the real test must stay read-only", q.Action.Name())
		return actions.ErrDenied
	}
	run := func(prof, action, args string, zone string) (map[string]any, bool) {
		a := args
		if prof != "default" {
			a = strings.Replace(args, "{", `{"account":"`+prof+`",`, 1)
			a = strings.Replace(a, ",}", "}", 1)
		}
		res, err := r.call("assistant", action, a, noApproval)
		if err != nil {
			t.Logf("%-7s %-30s FAIL: %s", prof, action, scrub(err.Error(), zone))
			return nil, false
		}
		b, _ := json.Marshal(res.Data)
		var v any
		_ = json.Unmarshal(b, &v)
		m, _ := v.(map[string]any)
		t.Logf("%-7s %-30s ok  shape=%s", prof, action, scrub(pwireShape(v), zone))
		return m, true
	}
	zoneOf := func(prof string) string {
		m, ok := run(prof, "cloudflare.zones", `{}`, "")
		if !ok {
			return ""
		}
		items, _ := m["items"].([]any)
		if len(items) == 0 {
			return ""
		}
		z, _ := items[0].(map[string]any)
		n, _ := z["name"].(string)
		return n
	}
	for _, prof := range []string{"default", "dns"} {
		run(prof, "cloudflare.verify_token", `{}`, "")
		zone := zoneOf(prof)
		if zone == "" {
			t.Logf("%-7s no zone visible: the zone actions are skipped", prof)
			continue
		}
		z := mustJSON(zone)
		run(prof, "cloudflare.zone_get", `{"zone":`+z+`}`, zone)
		run(prof, "cloudflare.dns_list", `{"zone":`+z+`}`, zone)
		run(prof, "cloudflare.settings_get", `{"zone":`+z+`}`, zone)
		run(prof, "cloudflare.analytics", `{"zone":`+z+`,"days":3}`, zone)
	}
	// the same read through the assistant layer: tool results are not errors, no approval card
	zone := zoneOf("default")
	if zone != "" {
		s := r.session()
		tl := s.turn("what domains do I have", func(assistant.Event) bool { t.Error("approval asked"); return false },
			pwireStep{calls: []llm.ToolCall{pwireCall("r1", "cloudflare", "zones", nil),
				pwireCall("r2", "cloudflare", "dns_list", map[string]any{"zone": zone})}},
			pwireStep{text: "ok"})
		for _, e := range tl.results("cloudflare") {
			t.Logf("assistant tool result: error=%v code=%s", e.IsError, e.ErrCode)
		}
		for _, tok := range secrets {
			if strings.Contains(s.Model.allSent(), tok) {
				t.Error("a token reached the assistant context")
			}
		}
	}
	evj, _ := json.Marshal(r.Host.events())
	for _, tok := range secrets {
		if strings.Contains(string(evj), tok) || strings.Contains(r.dbText(), tok) {
			t.Error("a token leaked into the audit trail or the database")
		}
	}
	for _, q := range r.Host.events() {
		if q.Verdict == "approved" || q.Verdict == "auto" {
			t.Errorf("a changing call ran: %s", q.Action)
		}
	}
}
