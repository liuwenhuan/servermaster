package nettest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

type R = map[string]MediaResp

func ok(url, body string, hdr ...string) MediaResp {
	return MediaResp{Code: 200, URL: url, Body: body, Header: strings.Join(hdr, "\n")}
}
func ipLoc(loc string) MediaResp {
	return ok("https://www.cloudflare.com/cdn-cgi/trace", "fl=1\nip=1.2.3.4\nloc="+loc+"\n")
}
func rc(c int, url, body string) MediaResp { return MediaResp{Code: c, URL: url, Body: body} }

func ruleByID(t *testing.T, id string) MediaRule {
	t.Helper()
	for _, r := range mediaRules() {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no rule %q", id)
	return MediaRule{}
}

// Fixtures: the "blocked" ones for CN were captured from a live host on 2026-11-14 (see spec/design/ip-quality.md);
// the "unlocked" ones are written from the documented shape of the page.
func TestMediaRuleFixtures(t *testing.T) {
	cfTrace := "fl=1\nip=1.2.3.4\nloc=JP\n"
	nf := func(path string) string { return "https://www.netflix.com" + path + "/title/80018499" }
	cases := []struct {
		id     string
		resp   R
		status MediaStatus
		region string
	}{
		{"netflix", R{"orig": ok(nf("/jp"), "x"), "lic1": ok("https://www.netflix.com/jp/title/81280792", "x"), "lic2": rc(404, "", "")}, MediaUnlocked, "JP"},
		{"netflix", R{"orig": ok(nf(""), "x"), "lic1": rc(404, "", ""), "lic2": ok("https://www.netflix.com/title/70143836", "x")}, MediaUnlocked, "US"},
		{"netflix", R{"orig": ok(nf("/sg"), "x"), "lic1": rc(404, "", ""), "lic2": rc(404, "", "")}, MediaPartial, "SG"},
		{"netflix", R{"orig": rc(403, "", "Not Available"), "lic1": rc(403, "", ""), "lic2": rc(403, "", "")}, MediaBlocked, ""},
		{"netflix", R{"orig": rc(404, "", ""), "lic1": rc(404, "", ""), "lic2": rc(404, "", "")}, MediaBlocked, ""},
		{"netflix", R{"orig": rc(500, "", ""), "lic1": rc(500, "", ""), "lic2": rc(500, "", "")}, MediaFailed, ""},
		{"netflix", R{}, MediaFailed, ""},

		{"disney", R{"home": ok("https://www.disneyplus.com/welcome/unavailable", "x")}, MediaBlocked, ""},
		{"disney", R{"home": ok("https://www.disneyplus.com/en-gb/", "x")}, MediaUnlocked, "GB"},
		{"disney", R{"home": ok("https://www.disneyplus.com/home", "x")}, MediaUnlocked, ""},
		{"disney", R{"home": rc(500, "https://www.disneyplus.com/", "")}, MediaFailed, ""},

		{"prime", R{"home": ok("https://www.primevideo.com/region/eu/servicerestricted", `"currentTerritory":"CN"`)}, MediaBlocked, "CN"},
		{"prime", R{"home": ok("https://www.primevideo.com/", `{"currentTerritory&#34;:&#34;US&#34;}`)}, MediaUnlocked, "US"},
		{"prime", R{"home": rc(503, "https://www.primevideo.com/", "")}, MediaFailed, ""},

		{"max", R{"home": ok("https://www.hbomax.com/", `"availableLocales":["us/en","gb/en"]`, "set-cookie: countryCode=GB; path=/")}, MediaUnlocked, "GB"},
		{"max", R{"home": ok("https://www.hbomax.com/", `\"availableLocales\":[\"us/en\",\"gb/en\"]`, "set-cookie: countryCode=GB; path=/")}, MediaUnlocked, "GB"},
		{"max", R{"home": ok("https://www.hbomax.com/", `"availableLocales":["us/en","gb/en"]`, "set-cookie: countryCode=CN; path=/")}, MediaBlocked, "CN"},
		{"max", R{"home": ok("https://www.hbomax.com/", `<html>`, "set-cookie: countryCode=CN; path=/")}, MediaFailed, ""}, // list gone: do not guess

		{"hulu", R{"home": ok("https://www.disneyplus.com/welcome/unavailable", "x")}, MediaBlocked, ""},
		{"hulu", R{"home": ok("https://www.hulu.com/welcome", "x")}, MediaUnlocked, "US"},
		// real HK exit 2026-11-14: hulu.com/welcome -> 302 -> disneyplus.com/ (200, Disney+ home page)
		{"hulu", R{"home": ok("https://www.disneyplus.com/", `<title>Disney+ | Stream Movies</title> window.langRegionRedirectProps = {"availableLocales":["zh-hk","en-hk"]}`)}, MediaBlocked, ""},

		// peacock: unavailable page (new), Akamai refusal (old/other), normal page; a blocked page must not read as unlocked
		{"peacock", R{"home": ok("https://www.peacocktv.com/unavailable", "x")}, MediaBlocked, ""},
		{"peacock", R{"home": rc(403, "https://www.peacocktv.com/", "<TITLE>Access Denied</TITLE> errors.edgesuite.net")}, MediaBlocked, ""},
		{"peacock", R{"home": ok("https://www.peacocktv.com/", "<html>watch</html>")}, MediaUnlocked, ""},
		{"peacock", R{"home": ok("https://www.peacocktv.com/", "Peacock is not available in your country")}, MediaBlocked, ""},
		{"peacock", R{"home": ok("https://www.peacocktv.com/", "Access Denied")}, MediaFailed, ""},
		{"peacock", R{}, MediaFailed, ""},

		{"paramount", R{"home": rc(406, "https://www.paramountplus.com/", "Not Acceptable")}, MediaBlocked, ""},
		{"paramount", R{"home": rc(403, "https://www.paramountplus.com/", "")}, MediaBlocked, ""},
		{"paramount", R{"home": ok("https://www.paramountplus.com/unavailable", "x")}, MediaBlocked, ""},
		{"paramount", R{"home": ok("https://www.paramountplus.com/", "Paramount+ is not available in your country yet")}, MediaBlocked, ""},
		{"paramount", R{"home": ok("https://www.paramountplus.com/", "<html>ok</html>")}, MediaUnlocked, ""},
		{"paramount", R{"home": rc(502, "", "")}, MediaFailed, ""},

		// spotify: geoCountry counts for US only when the exit country agrees (a mainland-China IP is given US)
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `"minimumAge":13,"geoCountry":"JP","geoCountryMarket":"jp"}`), "ip": ipLoc("JP")}, MediaUnlocked, "JP"},
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `"geoCountry":"JP","geoCountryMarket":"jp"`), "ip": ipLoc("SG")}, MediaUnlocked, "JP"},
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `"geoCountry":"UA"`), "ip": ipLoc("UA")}, MediaUnlocked, "UA"},
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `"geoCountry": "US","geoCountryMarket":"us"`), "ip": ipLoc("US")}, MediaUnlocked, "US"},
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `"geoCountry":"US","geoCountryMarket":"us"`), "ip": ipLoc("CN")}, MediaFailed, ""}, // measured: CN IP gets US
		{"spotify", R{"signup": ok("https://www.spotify.com/tw/signup", `<html>new layout</html>`), "ip": ipLoc("JP")}, MediaFailed, ""},
		{"spotify", R{"signup": rc(403, "https://www.spotify.com/tw/signup", "Just a moment..."), "ip": ipLoc("JP")}, MediaFailed, ""},
		{"spotify", R{"ip": ipLoc("JP")}, MediaFailed, ""},

		// gemini: availability flag (old and new layouts of the country token), text, flag-less page, consent page
		{"gemini", R{"app": ok("https://gemini.google.com/app", `x,45631641,null,true,y,2,1,200,"JPN",z`)}, MediaUnlocked, "JP"},
		{"gemini", R{"app": ok("https://gemini.google.com/", `{"45631641,null,true"}`)}, MediaUnlocked, ""},
		// real HK exit 2026-11-14: flag table with the flag off (quote-escaped inside a JS string), no country in the first 128 KB
		{"gemini", R{"app": ok("https://gemini.google.com/", `x,\"45692685\":true,\"45772048\":false,\"45631641\":false,\"45841483\":true,y`)}, MediaBlocked, ""},
		{"gemini", R{"app": ok("https://gemini.google.com/", `x,\"45772048\":false,\"45631641\":true,\"45841483\":true,y`)}, MediaUnlocked, ""},
		{"gemini", R{"app": ok("https://gemini.google.com/", `Gemini isn't currently supported in your country`)}, MediaBlocked, ""},
		{"gemini", R{"app": ok("https://gemini.google.com/", `Gemini is not available in your region`)}, MediaBlocked, ""},
		{"gemini", R{"app": ok("https://gemini.google.com/", `Gemini 目前不支持您所在的地区`)}, MediaBlocked, ""},
		{"gemini", R{"app": ok("https://gemini.google.com/", `45631641,null,true "not available in your country" (translation string on a supported page) ,2,1,200,"USA"`)}, MediaUnlocked, "US"},
		{"gemini", R{"app": ok("https://gemini.google.com/", `x,2,1,200,"SGP",y`)}, MediaFailed, "SG"},
		{"gemini", R{"app": ok("https://consent.google.com/m?continue=x", `Before you continue`)}, MediaFailed, ""},
		{"gemini", R{"app": rc(429, "https://www.google.com/sorry/index", "captcha")}, MediaFailed, ""},

		// tiktok: region in the page (home or explore, when the home page is a JS challenge), redirect to the about page
		{"tiktok", R{"home": ok("https://www.tiktok.com/", `..."region":"SG"...`)}, MediaUnlocked, "SG"},
		{"tiktok", R{"home": ok("https://www.tiktok.com/", `Please wait...`), "explore": ok("https://www.tiktok.com/explore", `{"region": "us"}`)}, MediaUnlocked, "US"},
		{"tiktok", R{"home": ok("https://www.tiktok.com/about", `region":"CN`)}, MediaBlocked, ""},
		{"tiktok", R{"home": ok("https://www.tiktok.com/", "x"), "explore": ok("https://www.tiktok.com/status", "x")}, MediaBlocked, ""},
		{"tiktok", R{"home": ok("https://www.tiktok.com/", "TikTok is not available in your region")}, MediaBlocked, ""},
		{"tiktok", R{"home": ok("https://www.tiktok.com/", `{"region":"JP"} "not available in your region" in a string table`)}, MediaUnlocked, "JP"},
		{"tiktok", R{"home": ok("https://www.tiktok.com/", `Please wait...`), "explore": ok("https://www.tiktok.com/explore", `Please wait...`)}, MediaFailed, ""},
		{"tiktok", R{"home": rc(403, "https://www.tiktok.com/", "Access Denied errors.edgesuite.net"), "explore": rc(403, "https://www.tiktok.com/explore", "")}, MediaFailed, ""},
		{"tiktok", R{}, MediaFailed, ""},

		{"youtube-premium", R{"prem": ok("u", `..."INNERTUBE_CONTEXT_GL":"HK"... YouTube Premium is not available in your country`)}, MediaBlocked, "HK"},
		{"youtube-premium", R{"prem": ok("u", `..."INNERTUBE_CONTEXT_GL":"JP"...`)}, MediaUnlocked, "JP"},
		// real HK exit 2026-11-14: GL says US (Google's geo of the netblock), the landing header says not available
		{"youtube-premium", R{"prem": ok("https://www.youtube.com/premium", `"INNERTUBE_CONTEXT_GL":"US","INNERTUBE_CONTEXT_HL":"en" ... "title":{"content":"YouTube Premium is not available in your country","styleRuns":[]}`)}, MediaBlocked, "US"},
		{"youtube-premium", R{"prem": ok("https://consent.youtube.com/", `consent`)}, MediaFailed, ""},

		{"bilibili-hmt", R{"play": ok("u", `{"code":0,"message":"success"}`)}, MediaUnlocked, ""},
		{"bilibili-hmt", R{"play": ok("u", `{"code":-10403,"message":"抱歉您所在地区不可观看！"}`)}, MediaBlocked, ""},
		{"bilibili-hmt", R{"play": ok("u", `{"code":-412}`)}, MediaFailed, ""},

		{"chatgpt", R{"trace": ok("u", cfTrace), "api": rc(403, "u", `{"error":{"code":"unsupported_country"}}`)}, MediaBlocked, "JP"},
		{"chatgpt", R{"trace": ok("u", cfTrace), "api": rc(403, "u", `<title>Just a moment...</title>`)}, MediaPartial, "JP"},
		{"chatgpt", R{"trace": ok("u", cfTrace), "api": rc(401, "u", `{"error":"x"}`)}, MediaUnlocked, "JP"},
		{"chatgpt", R{"trace": {}, "api": {}}, MediaFailed, ""},

		{"claude", R{"api": rc(403, "u", `{"error":{"type":"forbidden","message":"Request not allowed"}}`), "web": ok("https://claude.com/app-unavailable-in-region#_", "x")}, MediaBlocked, ""},
		{"claude", R{"api": rc(403, "u", `{"error":{"type":"forbidden","message":"Request not allowed"}}`), "web": {}}, MediaBlocked, ""},
		{"claude", R{"api": rc(401, "u", `{"error":{"type":"authentication_error"}}`), "web": ok("https://claude.ai/login", "x")}, MediaUnlocked, ""},
		{"claude", R{"api": rc(401, "u", `{"error":{"type":"authentication_error"}}`), "web": rc(403, "https://claude.ai/", "Just a moment")}, MediaPartial, ""},
		{"claude", R{"api": rc(500, "u", ``), "web": rc(500, "u", "")}, MediaFailed, ""},

		{"steam", R{"store": ok("u", "x", "Set-Cookie: steamCountry=CN%7Cd54; path=/")}, MediaUnlocked, "CN"},
		{"steam", R{"store": ok("u", "x")}, MediaFailed, ""},

		{"google-search", R{"q": ok("https://www.google.com/sorry/index?continue=x", "x")}, MediaBlocked, ""},
		{"google-search", R{"q": rc(429, "https://www.google.com/search", "")}, MediaBlocked, ""},
		{"google-search", R{"q": ok("https://www.google.com/search?q=test&hl=en", "results")}, MediaUnlocked, ""},
		{"google-search", R{"q": ok("https://www.google.com/search?q=test", "our systems have detected unusual traffic")}, MediaFailed, ""},

		{"wikipedia", R{"ui": ok("u", `{"query":{"userinfo":{"id":0,"name":"1.2.3.4","anon":"","rights":["createaccount","read","edit"]}}}`)}, MediaUnlocked, ""},
		{"wikipedia", R{"ui": ok("u", `{"query":{"userinfo":{"blockid":12,"blockedby":"x","rights":["read","edit"]}}}`)}, MediaBlocked, ""},
		{"wikipedia", R{"ui": ok("u", `{"query":{"userinfo":{"rights":["read"]}}}`)}, MediaPartial, ""},
		{"wikipedia", R{"ui": ok("u", `<html>`)}, MediaFailed, ""},
	}
	seen := map[string]bool{}
	for i, c := range cases {
		st, region, detail := ruleByID(t, c.id).Judge(c.resp)
		if st != c.status || region != c.region {
			t.Errorf("case %d %s: got %s/%q (%s), want %s/%q", i, c.id, st, region, detail, c.status, c.region)
		}
		if detail == "" || strings.Contains(detail, "{region}") {
			t.Errorf("case %d %s: bad detail %q", i, c.id, detail)
		}
		seen[c.id] = true
	}
	if _, _, d := ruleByID(t, "prime").Judge(R{"home": ok("https://www.primevideo.com/region/eu/servicerestricted", "no territory here")}); d != "该地区不可用" {
		t.Errorf("empty region brackets: %q", d)
	}
	for _, r := range mediaRules() {
		if !seen[r.ID] {
			t.Errorf("rule %s has no fixture", r.ID)
		}
	}
}

func TestMediaRulesWellFormed(t *testing.T) {
	ids := map[string]bool{}
	groups := map[string]bool{"video": true, "music": true, "ai": true, "social": true, "other": true}
	idRe := regexp.MustCompile(`^[a-z0-9-]+$`)
	for _, r := range mediaRules() {
		if !idRe.MatchString(r.ID) || ids[r.ID] || r.Name == "" || !groups[r.Group] || r.Checked == "" || len(r.Reqs) == 0 || len(r.Clauses) == 0 {
			t.Errorf("rule %+v", r.ID)
		}
		ids[r.ID] = true
		keys := map[string]bool{}
		for _, q := range r.Reqs {
			if !regexp.MustCompile(`^[a-z0-9]+$`).MatchString(q.Key) || keys[q.Key] || !strings.HasPrefix(q.URL, "https://") {
				t.Errorf("%s: request %+v", r.ID, q)
			}
			keys[q.Key] = true
		}
		check := func(rx string) {
			if rx != "" {
				if _, err := regexp.Compile("(?is)" + rx); err != nil {
					t.Errorf("%s: %v", r.ID, err)
				}
			}
		}
		for _, c := range r.Clauses {
			if c.Status == "" || c.Detail == "" || len(c.All) == 0 {
				t.Errorf("%s: clause %+v", r.ID, c)
			}
			for _, m := range c.All {
				if !keys[m.Req] && m.Req != "ip" {
					t.Errorf("%s: clause refers to unknown request %q", r.ID, m.Req)
				}
				check(m.URL)
				check(m.Body)
				check(m.NoBody)
				check(m.Header)
			}
			if c.Region != nil {
				check(c.Region.Re)
				if !keys[c.Region.Req] && c.Region.Req != "ip" && c.Region.Req != "" {
					t.Errorf("%s: region request %q", r.ID, c.Region.Req)
				}
			}
			if c.RegionIn != "" && c.Region == nil {
				t.Errorf("%s: RegionIn without Region", r.ID)
			}
		}
	}
	if len(ids) < 15 {
		t.Errorf("only %d services", len(ids))
	}
}

func TestMediaAllRequestsFailed(t *testing.T) {
	for _, r := range mediaRules() {
		st, _, d := r.Judge(R{})
		if st != MediaFailed || !strings.Contains(d, "没有得到响应") {
			// rules with a Fail clause may decide otherwise; none do today
			t.Errorf("%s: %s %q", r.ID, st, d)
		}
	}
}

func TestSelectRulesWhitelist(t *testing.T) {
	rs, err := selectRules([]string{"spotify", "Netflix", "spotify"})
	if err != nil || len(rs) != 2 || rs[0].ID != "netflix" || rs[1].ID != "spotify" {
		t.Fatalf("%v %v", rs, err)
	}
	for _, bad := range []string{"x'; rm -rf /; '", "netflix;id", "$(id)", "", "../etc"} {
		if bad == "" {
			continue
		}
		if _, err := selectRules([]string{"netflix", bad}); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	all, _ := selectRules(nil)
	if len(all) != len(mediaRules()) {
		t.Fatal("empty ids must mean all")
	}
}

func TestBuildMediaScript(t *testing.T) {
	sc := BuildMediaScript(mediaRules(), 4)
	if !strings.HasPrefix(sc, "IPV=4\nUA='Mozilla/5.0") {
		t.Fatalf("script start: %.80s", sc)
	}
	if got := strings.Count(sc, "</dev/null &\n"); got < 1 || got > MediaMaxLanes {
		t.Errorf("%d background lanes, max %d", got, MediaMaxLanes)
	}
	for _, bad := range []string{"sudo", " rm -rf /", "-X POST", "--data", "--upload-file", "-T ", "chmod", "> /etc"} {
		if strings.Contains(sc, bad) {
			t.Errorf("script contains %q", bad)
		}
	}
	// only the ones we ship are requested: every URL in the script comes from a rule or the egress probes
	urls := map[string]bool{mediaIPProbes[0]: true, mediaIPProbes[1]: true}
	for _, r := range mediaRules() {
		for _, q := range r.Reqs {
			urls[q.URL] = true
		}
	}
	for _, m := range regexp.MustCompile(`'(https?://[^']*)'`).FindAllStringSubmatch(sc, -1) {
		if !urls[m[1]] {
			t.Errorf("unexpected URL %s", m[1])
		}
	}
	if !strings.Contains(sc, `-H "$1"`) || !strings.Contains(sc, "--max-time 10") || !strings.Contains(sc, "--connect-timeout 6") {
		t.Error("timeouts or headers missing")
	}
	// quoting: a value with a single quote stays one word
	r := MediaRule{ID: "x", Reqs: []MediaReq{{Key: "a", URL: "https://e.test/?q=it's", Headers: []string{"X: a'b"}}}}
	s2 := BuildMediaScript([]MediaRule{r}, 6)
	if !strings.Contains(s2, `'https://e.test/?q=it'\''s'`) || !strings.Contains(s2, `'X: a'\''b'`) || !strings.HasPrefix(s2, "IPV=6\n") {
		t.Errorf("quoting:\n%s", s2)
	}
	// wget cannot report redirect targets: such rules only run under curl
	if !strings.Contains(sc, `[ "$T" = curl ] && rq 'netflix'`) {
		t.Error("final-URL rules not guarded for wget")
	}
	if strings.Contains(sc, `[ "$T" = curl ] && rq 'steam'`) == false {
		// steam reads a header, not the URL, so it must not be guarded
	} else {
		t.Error("steam wrongly guarded")
	}
}

func line(f ...string) string { return mediaMark + "\t" + strings.Join(f, "\t") + "\n" }
func b(s string) string       { return base64.StdEncoding.EncodeToString([]byte(s)) }
func rline(id, key string, code int, secs string, rcode int, url, hdr, body string) string {
	return line("r", id, key, fmt.Sprint(code), secs, fmt.Sprint(rcode), b(url), b(hdr), b(body))
}

func TestParseMediaOutput(t *testing.T) {
	out := "noise before\n" +
		line("env", "curl", "base64", "4") +
		rline("spotify", "home", 200, "0.5", 0, "https://www.spotify.com/hk/", "HTTP/2 200", "<html>") +
		mediaMark + "\tr\tbroken\n" + // too few fields
		mediaMark + "\tr\ta\tb\tNaN\tx\ty\t!!!\t@@@\t###\n" + // bad numbers and base64
		"__VPSM_MEDIA__\tr\tsteam\tstore\t200\t0.2\t0\t" + b("u") + "\t" + b("h") + "\t" + b("body-long")[:6] // truncated, no newline
	p := ParseMediaOutput([]byte(out))
	if !p.Seen || p.Env.Tool != "curl" || p.Env.B64 != "base64" {
		t.Fatalf("%+v", p.Env)
	}
	s := p.Resp["spotify"]["home"]
	if s.Code != 200 || s.URL != "https://www.spotify.com/hk/" || s.Body != "<html>" || s.Secs != 0.5 {
		t.Fatalf("%+v", s)
	}
	if a := p.Resp["a"]["b"]; a.Code != 0 || a.Body != "" {
		t.Fatalf("garbage line produced %+v", a)
	}
	// order does not matter
	rev := rline("b", "k", 404, "1", 0, "u", "h", "x") + rline("a", "k", 200, "1", 0, "u", "h", "y") + line("env", "wget", "openssl", "6")
	p = ParseMediaOutput([]byte(rev))
	if p.Resp["a"]["k"].Code != 200 || p.Resp["b"]["k"].Code != 404 || p.Env.Tool != "wget" {
		t.Fatalf("%+v", p)
	}
	if p := ParseMediaOutput(nil); p.Seen || len(p.Resp) != 0 {
		t.Fatal("empty output")
	}
	// out-of-range codes count as no response
	if c := ParseMediaOutput([]byte(rline("a", "k", 0, "1", 7, "u", "h", "b"))).Resp["a"]["k"]; c.Code != 0 || c.RC != 7 {
		t.Fatalf("%+v", c)
	}
}

// fakeRun serves a canned script output and records the script.
func fakeRun(out string, script *string) remote.Runner {
	return func(ctx context.Context, sc remote.Script, _ func([]byte)) ([]byte, int, error) {
		if script != nil {
			*script = string(sc.Stdin)
		}
		return []byte(out), 0, nil
	}
}

func cfTraceLine(key string) string {
	return rline("_ip", key, 200, "0.1", 0, "https://x", "", "ip=203.0.113.9\nloc=JP\n")
}

func TestRunMediaOutcomes(t *testing.T) {
	ctx := context.Background()
	// full run with two services answered, the others missing from the output (cut off)
	out := line("env", "curl", "base64", "4") + cfTraceLine("a") +
		rline("steam", "store", 200, "0.25", 0, "https://store.steampowered.com/", "Set-Cookie: steamCountry=JP%7Cx", "x") +
		rline("spotify", "home", 0, "6.0", 28, "https://www.spotify.com/", "", "")
	var script string
	res, err := RunMedia(ctx, fakeRun(out, &script), remote.Linux, MediaOptions{IDs: []string{"steam", "spotify", "wikipedia"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IP != "203.0.113.9" || res.Version != 4 || len(res.Items) != 3 {
		t.Fatalf("%+v", res)
	}
	by := map[string]MediaItem{}
	for _, it := range res.Items {
		by[it.ID] = it
	}
	if s := by["steam"]; s.Status != MediaUnlocked || s.Region != "JP" || s.Ms != 250 || s.Checked == "" || s.Group != "other" {
		t.Errorf("steam %+v", s)
	}
	if s := by["spotify"]; s.Status != MediaFailed || !strings.Contains(s.Detail, "超时") {
		t.Errorf("spotify %+v", s)
	}
	if s := by["wikipedia"]; s.Status != MediaFailed {
		t.Errorf("missing output must be failed, got %+v", s)
	}
	if res.Summary.Unlocked != 1 || res.Summary.Failed != 2 {
		t.Errorf("summary %+v", res.Summary)
	}
	if strings.Contains(script, "'netflix'") || !strings.Contains(script, "'steam'") {
		t.Error("ids subset not honoured in the script")
	}
	if len(res.Notes) == 0 || !strings.Contains(strings.Join(res.Notes, "|"), "JP") {
		t.Errorf("notes %v", res.Notes)
	}

	skipped := func(res MediaResult, note string) {
		t.Helper()
		if len(res.Items) == 0 || len(res.Notes) == 0 || !strings.Contains(strings.Join(res.Notes, "|"), note) {
			t.Fatalf("notes %v", res.Notes)
		}
		for _, it := range res.Items {
			if it.Status != MediaSkipped || it.Detail == "" {
				t.Fatalf("%+v", it)
			}
		}
		if res.Summary != (struct{ Unlocked, Partial, Blocked, Failed int }{}) {
			t.Fatalf("summary of skipped %+v", res.Summary)
		}
	}
	// no curl and no wget
	res, err = RunMedia(ctx, fakeRun(line("env", "none", "base64", "4"), nil), remote.Linux, MediaOptions{})
	if err != nil {
		t.Fatal(err)
	}
	skipped(res, "没有 curl")
	// no base64 and no openssl
	res, _ = RunMedia(ctx, fakeRun(line("env", "curl", "none", "4"), nil), remote.Linux, MediaOptions{})
	skipped(res, "base64")
	// IPv6 unavailable: the egress probe failed on both endpoints
	dead := line("env", "curl", "base64", "6") + rline("_ip", "a", 0, "6", 7, "", "", "") + rline("_ip", "b", 0, "6", 7, "", "", "")
	res, _ = RunMedia(ctx, fakeRun(dead, nil), remote.Linux, MediaOptions{IPVersion: 6})
	skipped(res, "IPv6 不可用")
	if res.Version != 6 {
		t.Error("version")
	}
	// IPv4 without any network
	res, _ = RunMedia(ctx, fakeRun(strings.ReplaceAll(dead, "\t6\n", "\t4\n"), nil), remote.Linux, MediaOptions{})
	skipped(res, "无法访问外网")
	// the fallback endpoint answered
	res, _ = RunMedia(ctx, fakeRun(line("env", "curl", "base64", "4")+rline("_ip", "a", 0, "6", 28, "", "", "")+cfTraceLine("b"), nil), remote.Linux, MediaOptions{IDs: []string{"steam"}})
	if res.IP != "203.0.113.9" || res.Items[0].Status != MediaFailed {
		t.Fatalf("%+v", res)
	}
	// curl failed while following a redirect (the last hop answered 301, then the connection timed out): no response
	cut := line("env", "curl", "base64", "4") + cfTraceLine("a") + rline("spotify", "home", 301, "6", 28, "https://open.spotify.com/", "", "")
	res, _ = RunMedia(ctx, fakeRun(cut, nil), remote.Linux, MediaOptions{IDs: []string{"spotify"}})
	if it := res.Items[0]; it.Status != MediaFailed || !strings.Contains(it.Detail, "超时") {
		t.Errorf("%+v", it)
	}
	// Windows is skipped without running anything
	called := false
	res, err = RunMedia(ctx, func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
		called = true
		return nil, 0, nil
	}, remote.Windows, MediaOptions{})
	if err != nil || called {
		t.Fatalf("windows ran: %v %v", called, err)
	}
	skipped(res, "Windows")
	// wget: rules that need the redirect target are skipped, the others judged
	wg := line("env", "wget", "base64", "4") + cfTraceLine("a") + rline("steam", "store", 200, "0", 0, "u", "Set-Cookie: steamCountry=DE%7Cx", "x")
	res, _ = RunMedia(ctx, fakeRun(wg, nil), remote.Linux, MediaOptions{IDs: []string{"steam", "netflix"}})
	by = map[string]MediaItem{}
	for _, it := range res.Items {
		by[it.ID] = it
	}
	if by["netflix"].Status != MediaSkipped || by["steam"].Status != MediaUnlocked || !strings.Contains(strings.Join(res.Notes, "|"), "wget") {
		t.Fatalf("%+v %v", res.Items, res.Notes)
	}
	// bad options and runner errors
	for _, o := range []MediaOptions{{IPVersion: 5}, {IDs: []string{"nope"}}} {
		if _, err := RunMedia(ctx, fakeRun("", nil), remote.Linux, o); err == nil {
			t.Errorf("%+v accepted", o)
		}
	}
	if _, err := RunMedia(ctx, fakeRun("garbage\n", nil), remote.Linux, MediaOptions{}); err == nil {
		t.Error("output without an env line must be an error")
	}
	boom := func(context.Context, remote.Script, func([]byte)) ([]byte, int, error) {
		return nil, -1, fmt.Errorf("ssh down")
	}
	if _, err := RunMedia(ctx, boom, remote.Linux, MediaOptions{}); err == nil || !strings.Contains(err.Error(), "ssh down") {
		t.Errorf("err %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := RunMedia(cctx, boom, remote.Linux, MediaOptions{}); err != ErrCancelled {
		t.Errorf("cancel: %v", err)
	}
}

// The script is run for real with the local curl against a local server (nothing leaves the machine): redirects,
// headers, error codes, truncation, concurrency, and no leftovers in the temporary directory.
func TestMediaScriptLocalCurl(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	run := localRunner(t)
	var active, maxActive int32
	mu := make(chan struct{}, 1)
	track := func(f func(w http.ResponseWriter, r *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			mu <- struct{}{}
			active++
			if active > maxActive {
				maxActive = active
			}
			<-mu
			time.Sleep(60 * time.Millisecond)
			f(w, r)
			mu <- struct{}{}
			active--
			<-mu
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/trace", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ip=198.51.100.7\nloc=DE\n") })
	mux.HandleFunc("/redir", track(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/de/final", http.StatusFound) }))
	mux.HandleFunc("/de/final", track(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "countryCode", Value: "DE"})
		fmt.Fprintf(w, "hello it's \"quoted\" ; $(id) `x`\ttab\n%s", r.Header.Get("X-Test"))
	}))
	mux.HandleFunc("/big", track(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, strings.Repeat("A", 200000)) }))
	mux.HandleFunc("/nf", track(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	mux.HandleFunc("/ua", track(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.UserAgent()) }))
	for i := 0; i < 8; i++ {
		mux.HandleFunc(fmt.Sprintf("/s%d", i), track(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") }))
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := mediaIPProbes
	mediaIPProbes = []string{srv.URL + "/trace", srv.URL + "/trace"}
	defer func() { mediaIPProbes = old }()

	rules := []MediaRule{
		{ID: "r1", Name: "r1", Group: "other", Checked: "x", Reqs: []MediaReq{
			{Key: "a", URL: srv.URL + "/redir", Follow: true, Headers: []string{"X-Test: it's-ok"}}, {Key: "b", URL: srv.URL + "/redir"}, {Key: "c", URL: srv.URL + "/big"}, {Key: "d", URL: srv.URL + "/nf"}, {Key: "e", URL: srv.URL + "/ua"},
			{Key: "f", URL: "http://127.0.0.1:1/refused"}, {Key: "g", URL: srv.URL + "/big", BodyKB: 128}}},
	}
	for i := 0; i < 8; i++ {
		rules = append(rules, MediaRule{ID: fmt.Sprintf("s%d", i), Reqs: []MediaReq{{Key: "k", URL: fmt.Sprintf("%s/s%d", srv.URL, i)}}})
	}
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	out, _, err := run(context.Background(), remote.Script{Command: "sh -s", Stdin: []byte(BuildMediaScript(rules, 4))}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := ParseMediaOutput(out)
	if !p.Seen || p.Env.Tool != "curl" {
		t.Fatalf("env %+v\n%s", p.Env, out)
	}
	r1 := p.Resp["r1"]
	if a := r1["a"]; a.Code != 200 || !strings.HasSuffix(a.URL, "/de/final") || !strings.Contains(a.Header, "countryCode=DE") ||
		!strings.Contains(a.Body, "it's \"quoted\" ; $(id) `x`\ttab") || !strings.HasSuffix(a.Body, "it's-ok") || a.Secs <= 0 {
		t.Errorf("a: %+v", a)
	}
	if b := r1["b"]; b.Code != 302 || !strings.HasSuffix(b.URL, "/redir") {
		t.Errorf("no-follow: %+v", b)
	}
	if c := r1["c"]; c.Code != 200 || len(c.Body) != 65536 {
		t.Errorf("body not truncated to 64 KB: %d bytes (code %d)", len(c.Body), c.Code)
	}
	if g := r1["g"]; len(g.Body) != 131072 {
		t.Errorf("BodyKB=128 gave %d bytes", len(g.Body))
	}
	if d := r1["d"]; d.Code != 404 {
		t.Errorf("d: %+v", d)
	}
	if e := r1["e"]; !strings.Contains(e.Body, "Chrome/130") {
		t.Errorf("user agent %q", e.Body)
	}
	if f := r1["f"]; f.Code != 0 || f.RC != 7 {
		t.Errorf("refused: %+v", f)
	}
	for i := 0; i < 8; i++ {
		if p.Resp[fmt.Sprintf("s%d", i)]["k"].Body != "ok" {
			t.Errorf("s%d missing", i)
		}
	}
	if maxActive > MediaMaxLanes || maxActive < 2 {
		t.Errorf("max concurrent requests %d, want 2..%d", maxActive, MediaMaxLanes)
	}
	if ents, _ := os.ReadDir(tmp); len(ents) != 0 {
		t.Errorf("temporary files left behind: %v", ents)
	}
	// end to end through RunMedia: rules judged, egress parsed
	res, err := runMediaRules(context.Background(), run, remote.Linux, rules[1:3], 4, nil)
	if err != nil || res.IP != "198.51.100.7" || len(res.Items) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMediaScriptNoTool(t *testing.T) {
	// a PATH without curl, wget and base64: the script says so and stops
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	for _, tool := range []string{"mktemp", "mkdir", "rm"} { // what any host has; curl, wget and base64 stay out
		if p, err := exec.LookPath(tool); err == nil {
			_ = os.Symlink(p, filepath.Join(dir, tool))
		}
	}
	cmd := exec.Command(sh, "-s")
	cmd.Env = []string{"PATH=" + dir, "TMPDIR=" + dir}
	cmd.Stdin = strings.NewReader(BuildMediaScript(mediaRules(), 4))
	out, _ := cmd.CombinedOutput()
	if p := ParseMediaOutput(out); !p.Seen || p.Env.Tool != "none" {
		t.Fatalf("%q", out)
	}
	if _, err := filepath.Glob(dir + "/*"); err != nil {
		t.Fatal(err)
	}
}

func TestTesterMediaStores(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveServer(ctx, store.Server{ID: "s1", Alias: "a", Host: "203.0.113.9", Username: "root", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	tt := &Tester{Store: st, Now: func() time.Time { return clock }}
	out := line("env", "curl", "base64", "4") + cfTraceLine("a") + rline("steam", "store", 200, "0.1", 0, "u", "Set-Cookie: steamCountry=US%7Cx", "x")
	res, err := tt.Media(ctx, "s1", fakeRun(out, nil), remote.Linux, MediaOptions{IDs: []string{"steam"}})
	if err != nil || res.Summary.Unlocked != 1 || !res.At.Equal(clock) {
		t.Fatalf("%+v %v", res, err)
	}
	rs, err := tt.History(ctx, "s1", KindMedia, 5)
	if err != nil || len(rs) != 1 {
		t.Fatalf("%v %v", rs, err)
	}
	var back MediaResult
	if err := json.Unmarshal([]byte(rs[0].JSON), &back); err != nil || back.Items[0].Region != "US" || back.IP != "203.0.113.9" {
		t.Fatalf("%+v %v", back, err)
	}
	if s := MediaSummaryLine(rs[0].JSON); !strings.Contains(s, "解锁 1") && !strings.Contains(s, "1") {
		t.Errorf("summary line %q", s)
	}
	// nothing executed: not stored
	if _, err := tt.Media(ctx, "s1", fakeRun(line("env", "none", "base64", "4"), nil), remote.Linux, MediaOptions{}); err != nil {
		t.Fatal(err)
	}
	if rs, _ := tt.History(ctx, "s1", KindMedia, 5); len(rs) != 1 {
		t.Errorf("skipped run stored: %d", len(rs))
	}
}

func TestMediaGroupsAndCatalog(t *testing.T) {
	cat := MediaCatalog()
	if len(cat) != len(MediaIDs()) || cat[0].ID != "netflix" {
		t.Fatalf("%v", cat)
	}
	gs := MediaGroups([]MediaItem{{ID: "a", Group: "ai"}, {ID: "b", Group: "video"}, {ID: "c", Group: "video"}})
	if len(gs) != 2 || gs[0][0].Group != "video" || len(gs[0]) != 2 {
		t.Fatalf("%v", gs)
	}
}

func TestMediaDiagnosis(t *testing.T) {
	body := `<html><head><style>a{}</style><script>var secret="x"</script></head><body><h1>Just a moment...</h1><p>Your IP 203.0.113.9 and 2001:db8::1 mail me@example.com token ` +
		strings.Repeat("A", 40) + `</p>` + strings.Repeat("filler ", 200) + `</body></html>`
	hdr := "HTTP/2 403\nServer: cloudflare\nSet-Cookie: session=SECRETVALUE; Path=/\nLocation: https://www.spotify.com/int/?utm=1\nContent-Type: text/html"
	rule := ruleByID(t, "spotify")
	resp := R{"signup": {Code: 403, URL: "https://www.spotify.com/tw/signup?token=abc", Header: hdr, Body: body, Secs: 1.25}, "ip": ipLoc("JP")}
	st, _, detail := rule.Judge(resp)
	if st != MediaFailed || !strings.Contains(detail, "HTTP 403") || !strings.Contains(detail, "www.spotify.com/tw/signup") || !strings.Contains(detail, "Cloudflare") ||
		strings.Contains(detail, "token=abc") || strings.Contains(detail, "?") {
		t.Errorf("detail %q", detail)
	}
	d := MediaDiagText(rule, resp)
	for _, want := range []string{"rule=spotify", "HTTP 403", "www.spotify.com/tw/signup", "location: www.spotify.com/int/", "server", "set-cookie(…)", "Just a moment"} {
		if !strings.Contains(d, want) {
			t.Errorf("diag lacks %q:\n%s", want, d)
		}
	}
	for _, leak := range []string{"203.0.113.9", "2001:db8", "me@example.com", "SECRETVALUE", "token=abc", "utm=1", "secret", strings.Repeat("A", 40)} {
		if strings.Contains(d, leak) {
			t.Errorf("diag leaks %q:\n%s", leak, d)
		}
	}
	if i := strings.Index(d, "text: "); i < 0 || len([]rune(d[i:])) > 330 {
		t.Errorf("visible text not capped: %d", len(d[i:]))
	}
	// timeouts are diagnosed too
	d = MediaDiagText(rule, R{"signup": {RC: 28, Secs: 10}})
	if !strings.Contains(d, "no response") || !strings.Contains(d, "curl exit 28") {
		t.Errorf("%s", d)
	}
	// through RunMedia: failed items carry Diag, others do not
	out := line("env", "curl", "base64", "4") + cfTraceLine("a") +
		rline("spotify", "signup", 403, "0.5", 0, "https://www.spotify.com/tw/signup", hdr, body) +
		rline("steam", "store", 200, "0.1", 0, "u", "Set-Cookie: steamCountry=US%7Cx", "x")
	res, err := RunMedia(context.Background(), fakeRun(out, nil), remote.Linux, MediaOptions{IDs: []string{"spotify", "steam"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range res.Items {
		if (it.Status == MediaFailed) != (it.Diag != "") {
			t.Errorf("%s: status %s diag %q", it.ID, it.Status, it.Diag)
		}
		if strings.Contains(it.Diag, "203.0.113.9") {
			t.Error("exit IP in diag")
		}
	}
}

// The "ip" pseudo request (the egress probe) reaches the rules end to end.
func TestMediaRulesSeeEgressCountry(t *testing.T) {
	page := rline("spotify", "signup", 200, "0.3", 0, "https://www.spotify.com/tw/signup", "", `"geoCountry":"US","geoCountryMarket":"us"`)
	for _, c := range []struct {
		loc string
		st  MediaStatus
	}{{"US", MediaUnlocked}, {"CN", MediaFailed}} {
		trace := rline("_ip", "a", 200, "0.1", 0, "https://x", "", "ip=203.0.113.9\nloc="+c.loc+"\n")
		res, err := RunMedia(context.Background(), fakeRun(line("env", "curl", "base64", "4")+trace+page, nil), remote.Linux, MediaOptions{IDs: []string{"spotify"}})
		if err != nil || res.Items[0].Status != c.st {
			t.Errorf("loc %s: %+v %v", c.loc, res.Items, err)
		}
	}
}

type progressEv struct {
	id          string
	done, total int
}

// streamRun feeds out to the callback in odd-sized chunks (lines are split in the middle), then returns it whole.
func streamRun(out string, chunk int) remote.Runner {
	return func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		if on != nil {
			for i := 0; i < len(out); i += chunk {
				on([]byte(out[i:min(i+chunk, len(out))]))
			}
		}
		return []byte(out), 0, nil
	}
}

func TestMediaProgressStreaming(t *testing.T) {
	ctx := context.Background()
	ids := []string{"steam", "wikipedia", "spotify", "bilibili-hmt"}
	out := line("env", "curl", "base64", "4") + cfTraceLine("a") +
		// out of order: bilibili first, then steam; wikipedia times out; spotify's only request is cut off
		rline("bilibili-hmt", "play", 200, "0.2", 0, "u", "", `{"code":-10403}`) +
		"garbage line\n" +
		rline("steam", "store", 200, "0.1", 0, "u", "Set-Cookie: steamCountry=US%7Cx", "x") +
		rline("wikipedia", "ui", 0, "10", 28, "", "", "") +
		"__VPSM_MEDIA__\tr\tspotify\tsignup\t200\t0.3\t0\t" + b("u")[:4] // truncated, no newline
	var evs []progressEv
	var items []MediaItem
	opt := MediaOptions{IDs: ids, OnItem: func(it MediaItem, d, n int) { evs = append(evs, progressEv{it.ID, d, n}); items = append(items, it) }}
	res, err := RunMedia(ctx, streamRun(out, 7), remote.Linux, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 4 {
		t.Fatalf("callbacks %v", evs)
	}
	// completion order, counts 1..4 of 4; the cut-off service is judged last, from what there is
	want := []string{"bilibili-hmt", "steam", "wikipedia", "spotify"}
	for i, e := range evs {
		if e.id != want[i] || e.done != i+1 || e.total != 4 {
			t.Errorf("event %d: %+v, want %s %d/4", i, e, want[i], i+1)
		}
	}
	if items[0].Status != MediaBlocked || items[1].Status != MediaUnlocked || items[1].Region != "US" || items[2].Status != MediaFailed || items[2].Diag == "" || !strings.Contains(items[2].Detail, "超时") || items[3].Status != MediaFailed {
		t.Errorf("items %+v", items)
	}
	// same result as without streaming, and Items stay in display order
	plain, err := RunMedia(ctx, fakeRun(out, nil), remote.Linux, MediaOptions{IDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	plain.At, res.At = time.Time{}, time.Time{}
	a, _ := json.Marshal(res)
	bb, _ := json.Marshal(plain)
	if string(a) != string(bb) {
		t.Errorf("streamed and plain results differ:\n%s\n%s", a, bb)
	}
	// every service reported once even when the runner streams nothing (fakeRun)
	n := 0
	RunMedia(ctx, fakeRun(out, nil), remote.Linux, MediaOptions{IDs: ids, OnItem: func(MediaItem, int, int) { n++ }})
	if n != 4 {
		t.Errorf("non-streaming runner: %d callbacks", n)
	}
	// skipped runs report every service too
	var skips []progressEv
	RunMedia(ctx, fakeRun(line("env", "none", "base64", "4"), nil), remote.Linux, MediaOptions{IDs: ids, OnItem: func(it MediaItem, d, n int) {
		if it.Status != MediaSkipped {
			t.Errorf("%+v", it)
		}
		skips = append(skips, progressEv{it.ID, d, n})
	}})
	if len(skips) != 4 || skips[3].done != 4 {
		t.Errorf("skips %v", skips)
	}
	// wget: the curl-only services are reported as skipped right away
	var first MediaItem
	wg := line("env", "wget", "base64", "4") + cfTraceLine("a")
	RunMedia(ctx, streamRun(wg, 5), remote.Linux, MediaOptions{IDs: []string{"netflix", "steam"}, OnItem: func(it MediaItem, d, n int) {
		if d == 1 {
			first = it
		}
	}})
	if first.ID != "netflix" || first.Status != MediaSkipped {
		t.Errorf("wget first item %+v", first)
	}
}

func TestMediaProgressCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	run := func(ctx context.Context, sc remote.Script, on func([]byte)) ([]byte, int, error) {
		on([]byte(line("env", "curl", "base64", "4") + cfTraceLine("a") + rline("steam", "store", 200, "0.1", 0, "u", "Set-Cookie: steamCountry=US%7Cx", "x")))
		cancel() // the user cancels while the rest is still running
		return nil, -1, ctx.Err()
	}
	var got []string
	_, err := RunMedia(ctx, run, remote.Linux, MediaOptions{IDs: []string{"steam", "spotify"}, OnItem: func(it MediaItem, d, n int) { got = append(got, it.ID) }})
	if err != ErrCancelled {
		t.Fatalf("err %v", err)
	}
	if len(got) != 1 || got[0] != "steam" {
		t.Errorf("items reported before the cancel: %v", got)
	}
}

// With the real script and curl, a fast service is reported while a slow one is still running.
func TestMediaProgressRealScript(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("no curl")
	}
	run := localRunner(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/trace", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ip=198.51.100.7\nloc=DE\n") })
	mux.HandleFunc("/fast", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) { time.Sleep(1500 * time.Millisecond); fmt.Fprint(w, "ok") })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := mediaIPProbes
	mediaIPProbes = []string{srv.URL + "/trace", srv.URL + "/trace"}
	defer func() { mediaIPProbes = old }()
	rule := func(id, path string) MediaRule {
		return MediaRule{ID: id, Name: id, Group: "other", Checked: "x", Reqs: []MediaReq{{Key: "k", URL: srv.URL + path}},
			Clauses: []MediaClause{{All: []MediaMatch{{Req: "k", Codes: []int{200}}}, Status: MediaUnlocked, Detail: "ok"}}}
	}
	start := time.Now()
	var at = map[string]time.Duration{}
	res, err := runMediaRules(context.Background(), run, remote.Linux, []MediaRule{rule("slow", "/slow"), rule("fast", "/fast")}, 4,
		func(it MediaItem, d, n int) { at[it.ID] = time.Since(start) })
	if err != nil || res.Summary.Unlocked != 2 || res.Items[0].ID != "slow" {
		t.Fatalf("%+v %v", res, err)
	}
	if at["fast"] >= 1200*time.Millisecond || at["slow"] < 1400*time.Millisecond {
		t.Errorf("not streamed: fast at %v, slow at %v", at["fast"], at["slow"])
	}
}
