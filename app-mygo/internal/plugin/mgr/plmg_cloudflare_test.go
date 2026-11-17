package mgr

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/plugin"
	"github.com/vpsmaster/app-mygo/internal/plugin/builtin"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// A stand-in for the Cloudflare API v4 that is as strict as the real one about what this plugin gets wrong in the
// field: the shape of the Authorization header, user tokens versus account tokens, and filters. The answers copy the
// real ones (errors with code and error_chain, result_info with total_count).

const (
	cfUserTok    = "UserTok0123456789abcdefghijABCDEFGHIJ0123"
	cfAccountTok = "AcctTok0123456789abcdefghijABCDEFGHIJ0123"
)

// The shape of the account name Cloudflare gives a personal account: "<e-mail>'s Account".
const cfAccountName = "owner@example.com's Account"

var cfTokRx = regexp.MustCompile(`^Bearer [A-Za-z0-9_-]{30,}$`)

type cfFake struct {
	mu   sync.Mutex
	urls []string
}

func (f *cfFake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.urls...)
}

func cfReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func cfErr(w http.ResponseWriter, status, code int, msg string, chain ...any) {
	e := map[string]any{"code": code, "message": msg}
	if len(chain) == 2 {
		e["error_chain"] = []any{map[string]any{"code": chain[0], "message": chain[1]}}
	}
	cfReply(w, status, map[string]any{"success": false, "errors": []any{e}, "messages": []any{}, "result": nil})
}

func (f *cfFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.urls = append(f.urls, r.URL.RequestURI())
	f.mu.Unlock()
	auth, has := r.Header["Authorization"]
	switch {
	case !has:
		cfErr(w, 400, 1001, `Missing "Authorization" header`)
		return
	case !cfTokRx.MatchString(auth[0]):
		cfErr(w, 400, 6003, "Invalid request headers", 6111, "Invalid format for Authorization header")
		return
	}
	tok := strings.TrimPrefix(auth[0], "Bearer ")
	if tok != cfUserTok && tok != cfAccountTok {
		if r.URL.Path == "/client/v4/user/tokens/verify" {
			cfErr(w, 401, 1000, "Invalid API Token")
		} else {
			cfErr(w, 403, 9109, "Invalid access token")
		}
		return
	}
	ok := func(result any, info map[string]any) {
		body := map[string]any{"success": true, "errors": []any{}, "messages": []any{}, "result": result}
		if info != nil {
			body["result_info"] = info
		}
		cfReply(w, 200, body)
	}
	q := r.URL.Query()
	switch r.URL.Path {
	case "/client/v4/user/tokens/verify":
		if tok == cfAccountTok { // what Cloudflare answers for a token that belongs to an account
			cfErr(w, 401, 1000, "Invalid API Token")
			return
		}
		ok(map[string]any{"id": "t1", "status": "active"}, nil)
	case "/client/v4/accounts/acc1/tokens/verify":
		ok(map[string]any{"id": "t2", "status": "active"}, nil)
	case "/client/v4/accounts":
		// like the real token of the report: no Account Settings Read, so the list is empty
		ok([]any{}, map[string]any{"page": 1, "per_page": 20, "count": 0, "total_count": 0, "total_pages": 0})
	case "/client/v4/zones":
		zones := []map[string]any{
			{"id": "z1", "name": "example.com", "status": "active", "plan": map[string]any{"name": "Free Website"}, "account": map[string]any{"id": "acc1", "name": cfAccountName}},
			{"id": "z2", "name": "example.org", "status": "active", "plan": map[string]any{"name": "Pro Website"}, "account": map[string]any{"id": "acc1", "name": cfAccountName}},
		}
		var out []any
		for _, z := range zones {
			// A filter that is present matches exactly, as on Cloudflare: "?name=" matches no zone.
			if v, has := q["name"]; has && v[0] != z["name"] {
				continue
			}
			if v, has := q["account.name"]; has && v[0] != z["account"].(map[string]any)["name"] {
				continue
			}
			if v, has := q["status"]; has && v[0] != z["status"] {
				continue
			}
			out = append(out, z)
		}
		if out == nil {
			out = []any{}
		}
		total := len(out)
		if q.Get("per_page") == "1" && len(out) > 1 {
			out = out[:1]
		}
		ok(out, map[string]any{"page": 1, "per_page": 50, "count": len(out), "total_count": total, "total_pages": 1})
	default:
		cfErr(w, 404, 7003, "Could not route to "+r.URL.Path+", perhaps your object identifier is invalid?")
	}
}

type cfRig struct {
	M    *Manager
	Reg  *actions.Registry
	Fake *cfFake
}

// cfNew is a manager with the real built-in plugins, a temporary store and keychain, and the fake Cloudflare.
func cfNew(t *testing.T) *cfRig {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(core.Options{Store: st, Secrets: &core.MemSecrets{}, Background: time.Hour})
	t.Cleanup(c.Close)
	env := &actions.Env{Core: c, Host: &plmgHost{}}
	reg := actions.Default(env)
	f := &cfFake{}
	fn, nopt := plugin.NewFakeNet(f)
	t.Cleanup(fn.Close)
	m := New(Options{Core: c, Registry: reg, Dir: filepath.Join(dir, "plugins"), Builtin: builtin.FS, Net: nopt})
	env.Plugins = m
	if err := m.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &cfRig{M: m, Reg: reg, Fake: f}
}

func (r *cfRig) call(t *testing.T, action, args string) (actions.Result, error) {
	t.Helper()
	c := actions.Caller{Source: "assistant", Approve: func(context.Context, actions.Request) error { return nil }}
	return r.Reg.Call(context.Background(), c, action, json.RawMessage(args))
}

func (r *cfRig) setup(t *testing.T, token string) {
	t.Helper()
	if err := r.M.SetSecret(plmgCtx, "cloudflare", "default", "api_token", token); err != nil {
		t.Fatal(err)
	}
	if err := r.M.Enable(plmgCtx, "cloudflare", false); err != nil {
		t.Fatal(err)
	}
}

func cfItems(t *testing.T, res actions.Result) []any {
	t.Helper()
	b, _ := json.Marshal(res.Data)
	var d struct {
		Count int   `json:"count"`
		Items []any `json:"items"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("result %s: %v", b, err)
	}
	return d.Items
}

// The token pasted from the Cloudflare page with a line break (or a "Bearer " in front) still works: before, the
// header was "Bearer tok\n" (refused by the HTTP library) or "Bearer Bearer tok" (6003 from Cloudflare).
func TestPlmgCloudflarePastedTokenIsCleaned(t *testing.T) {
	for _, tok := range []string{cfUserTok + "\n", "  " + cfUserTok + " \r\n", "Bearer " + cfUserTok} {
		r := cfNew(t)
		r.setup(t, tok)
		res, err := r.call(t, "cloudflare.zones", `{}`)
		if err != nil {
			t.Fatalf("%q: %v", tok, err)
		}
		if n := len(cfItems(t, res)); n != 2 {
			t.Fatalf("%q: %d zones, want 2: %+v", tok, n, res)
		}
	}
}

// An account API token: /user/tokens/verify answers "Invalid API Token" although the token works. The connection
// test must pass (with a note), and the actions work.
func TestPlmgCloudflareAccountTokenPassesTheTest(t *testing.T) {
	r := cfNew(t)
	r.setup(t, cfAccountTok)
	res, err := r.M.TestConnection(plmgCtx, "cloudflare", "")
	if err != nil || !res.OK {
		t.Fatalf("test connection with an account token: %+v %v", res, err)
	}
	for _, want := range []string{"账户令牌", "Invalid API Token (code 1000)", "令牌能看到的域名数量：2"} {
		if !strings.Contains(res.Message, want) {
			t.Errorf("message %q lacks %q", res.Message, want)
		}
	}
	if strings.Contains(res.Message, cfAccountTok) {
		t.Fatal("token in the message")
	}
	z, err := r.call(t, "cloudflare.zone_get", `{"zone":"example.com"}`)
	if err != nil || !strings.Contains(asJSON(z.Data), `"z1"`) {
		t.Fatalf("zone_get: %+v %v", z, err)
	}
}

// A user token: the test says the status and how many zones it sees.
func TestPlmgCloudflareUserTokenTestShowsStatusAndZones(t *testing.T) {
	r := cfNew(t)
	r.setup(t, cfUserTok)
	res, err := r.M.TestConnection(plmgCtx, "cloudflare", "")
	if err != nil || !res.OK || !strings.Contains(res.Message, "active") || !strings.Contains(res.Message, "令牌能看到的域名数量：2") {
		t.Fatalf("test connection: %+v %v", res, err)
	}
	if !strings.Contains(res.Message, "使用的账户："+cfAccountName) {
		t.Fatalf("account line: %q", res.Message)
	}
	// a wrong default account: the test says so and lists the account the token sees
	if err := r.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", "Wrong Name"); err != nil {
		t.Fatal(err)
	}
	res, _ = r.M.TestConnection(plmgCtx, "cloudflare", "")
	if !res.OK || !strings.Contains(res.Message, "没有匹配到") || !strings.Contains(res.Message, "可选："+cfAccountName) {
		t.Fatalf("wrong account: %+v", res)
	}
}

// A bad token: the test fails and names what Cloudflare said for each check, with the codes.
func TestPlmgCloudflareBadTokenShowsCloudflareErrors(t *testing.T) {
	r := cfNew(t)
	r.setup(t, "NotAToken0123456789abcdefghijABCDEFGHIJ")
	res, err := r.M.TestConnection(plmgCtx, "cloudflare", "")
	if err != nil || res.OK {
		t.Fatalf("bad token: %+v %v", res, err)
	}
	for _, want := range []string{"/client/v4/user/tokens/verify", "Invalid API Token (code 1000)", "Invalid access token (code 9109)"} {
		if !strings.Contains(res.Message, want) {
			t.Errorf("message %q lacks %q", res.Message, want)
		}
	}
	// the same reason reaches the assistant
	_, err = r.call(t, "cloudflare.zones", `{}`)
	if err == nil || !strings.Contains(err.Error(), "Invalid access token (code 9109)") {
		t.Fatalf("zones with a bad token: %v", err)
	}
	// a malformed header: the cause in error_chain is shown, not only "Invalid request headers"
	r2 := cfNew(t)
	r2.setup(t, "short token")
	_, err = r2.call(t, "cloudflare.zones", `{}`)
	if err == nil || !strings.Contains(err.Error(), "Invalid format for Authorization header") || !strings.Contains(err.Error(), "6003") {
		t.Fatalf("malformed token: %v", err)
	}
}

// Optional filters passed as "" or " " (models do that) and a blank default account must not be sent: "?name=" or
// "?name=+" matches nothing on Cloudflare. ("" was already treated as missing; blank text was sent.)
func TestPlmgCloudflareEmptyFiltersAreNotSent(t *testing.T) {
	r := cfNew(t)
	r.setup(t, cfUserTok)
	if err := r.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", "   "); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{`{"name":""}`, `{"name":" "}`} {
		res, err := r.call(t, "cloudflare.zones", args)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(cfItems(t, res)); n != 2 {
			t.Fatalf("zones %s: %d items %+v", args, n, res)
		}
	}
	for _, u := range r.Fake.seen() {
		if strings.Contains(u, "name=&") || strings.HasSuffix(u, "name=") || strings.Contains(u, "name=+") {
			t.Fatalf("an empty filter was sent: %s", u)
		}
	}
	if _, err := r.call(t, "cloudflare.zone_get", `{"zone":"example.org"}`); err != nil {
		t.Fatal(err)
	}
}

// The default account is matched on this side, case-insensitively, by full name, by the e-mail in it or by id.
// Cloudflare's own account.name filter is exact and case-sensitive: the user's "only the e-mail" or a different case
// gave 0 zones without a word. /accounts is empty (no permission) and must not matter.
func TestPlmgCloudflareDefaultAccountMatching(t *testing.T) {
	r := cfNew(t)
	r.setup(t, cfUserTok)
	for _, acc := range []string{cfAccountName, strings.ToUpper(cfAccountName), "owner@example.com", "OWNER@EXAMPLE.COM", "acc1", ""} {
		if err := r.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", acc); err != nil {
			t.Fatal(err)
		}
		res, err := r.call(t, "cloudflare.zones", `{}`)
		if err != nil {
			t.Fatalf("%q: %v", acc, err)
		}
		if n := len(cfItems(t, res)); n != 2 {
			t.Fatalf("%q: %d zones", acc, n)
		}
	}
	for _, u := range r.Fake.seen() {
		if strings.Contains(u, "account.name") {
			t.Fatalf("the account filter was sent to Cloudflare: %s", u)
		}
	}
	// accounts: empty because of the permission, with an explanation, and zones still work
	res, err := r.call(t, "cloudflare.accounts", `{}`)
	if err != nil || !strings.Contains(res.Summary, "Account Settings") {
		t.Fatalf("accounts: %+v %v", res, err)
	}
}

// A default account that matches nothing: an error that lists what the token sees (not an empty list); zone actions
// by domain name do not depend on it.
func TestPlmgCloudflareUnmatchedAccountExplains(t *testing.T) {
	r := cfNew(t)
	r.setup(t, cfUserTok)
	if err := r.M.SetSetting(plmgCtx, "cloudflare", "default", "default_account", "Nobody"); err != nil {
		t.Fatal(err)
	}
	_, err := r.call(t, "cloudflare.zones", `{}`)
	if err == nil || !strings.Contains(err.Error(), "Nobody") || !strings.Contains(err.Error(), cfAccountName) {
		t.Fatalf("unmatched account: %v", err)
	}
	if _, err := r.call(t, "cloudflare.zone_get", `{"zone":"example.com"}`); err != nil {
		t.Fatalf("zone_get must not depend on the default account: %v", err)
	}
	_, err = r.call(t, "cloudflare.dns_list", `{"zone":"nope.example"}`)
	if err == nil || !strings.Contains(err.Error(), "Zone Resources") {
		t.Fatalf("zone not found: %v", err)
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
