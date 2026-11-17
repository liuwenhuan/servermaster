package nettest

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// A media rule is declarative: a list of read-only requests the host makes, and an ordered list of clauses. The
// first clause whose conditions all hold decides the outcome. When none holds the item is "failed" (the page changed
// or the request did not go through) — a rule never guesses "unlocked" from silence.

// MediaReq is one GET request made on the host.
type MediaReq struct {
	Key     string // unique inside the rule: letters and digits
	URL     string
	Follow  bool     // follow redirects (the final URL is then part of the answer)
	Headers []string // extra request headers, "Name: value"
	BodyKB  int      // how much of the body to bring back (default 64)
}

// MediaMatch is a condition on one response; every field that is set must hold. A request that got no response
// (timeout, connection error) only satisfies Fail.
type MediaMatch struct {
	Req    string
	Fail   bool   // true: the request got no HTTP response
	Codes  []int  // the status code is one of these
	URL    string // regexp on the final URL
	Body   string // regexp on the (truncated) body
	NoBody string // regexp that must NOT match the body
	Header string // regexp on the response headers (all hops)
}

// MediaFrom says where a clause reads the region from: the first capture group of Re applied to the URL, the body
// or the headers of request Req. Default is used when Re does not match ("" = no region).
type MediaFrom struct {
	Req     string
	From    string // "url" | "body" | "header"
	Re      string
	Default string
}

// MediaClause is one decision.
type MediaClause struct {
	All    []MediaMatch
	Status MediaStatus
	Region *MediaFrom
	// RegionIn, when set, must match the body of RegionFrom.Req after "%s" is replaced by the lower-case region (used
	// where the page lists the countries the service launched in). A region that is not found fails the clause.
	RegionIn string
	Detail   string // Chinese one-liner, already translated; "{region}" is replaced by the region
}

// MediaRule describes how one service is probed.
type MediaRule struct {
	ID, Name, Group string
	Checked         string // the day the rule was last checked against the live service
	Reqs            []MediaReq
	Clauses         []MediaClause
}

// needsFinalURL reports whether a rule reads the redirect target (wget cannot report it reliably).
func (r MediaRule) needsFinalURL() bool {
	for _, c := range r.Clauses {
		for _, m := range c.All {
			if m.URL != "" {
				return true
			}
		}
		if c.Region != nil && c.Region.From == "url" {
			return true
		}
	}
	return false
}

// MediaResp is what the host brought back for one request.
type MediaResp struct {
	Code   int // 0: no response
	URL    string
	Header string
	Body   string
	Secs   float64
	RC     int // curl exit code (0 = ok)
}

var rxCache sync.Map

func mediaRx(p string) *regexp.Regexp {
	if v, ok := rxCache.Load(p); ok {
		return v.(*regexp.Regexp)
	}
	re := regexp.MustCompile("(?is)" + p)
	rxCache.Store(p, re)
	return re
}

func (m MediaMatch) holds(resp map[string]MediaResp) bool {
	r, ok := resp[m.Req]
	if !ok {
		r = MediaResp{}
	}
	if m.Fail {
		return r.Code == 0
	}
	if r.Code == 0 {
		return false
	}
	if len(m.Codes) > 0 {
		found := false
		for _, c := range m.Codes {
			if c == r.Code {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	if m.URL != "" && !mediaRx(m.URL).MatchString(r.URL) {
		return false
	}
	if m.Body != "" && !mediaRx(m.Body).MatchString(r.Body) {
		return false
	}
	if m.NoBody != "" && mediaRx(m.NoBody).MatchString(r.Body) {
		return false
	}
	if m.Header != "" && !mediaRx(m.Header).MatchString(r.Header) {
		return false
	}
	return true
}

// iso3 maps the three-letter codes some pages use to ISO 3166-1 alpha-2.
var iso3 = map[string]string{"USA": "US", "GBR": "GB", "JPN": "JP", "KOR": "KR", "SGP": "SG", "HKG": "HK", "TWN": "TW", "MAC": "MO",
	"DEU": "DE", "FRA": "FR", "NLD": "NL", "CAN": "CA", "AUS": "AU", "IND": "IN", "BRA": "BR", "MEX": "MX", "ITA": "IT", "ESP": "ES",
	"SWE": "SE", "NOR": "NO", "DNK": "DK", "FIN": "FI", "POL": "PL", "TUR": "TR", "RUS": "RU", "UKR": "UA", "THA": "TH", "VNM": "VN",
	"MYS": "MY", "IDN": "ID", "PHL": "PH", "ARE": "AE", "ISR": "IL", "ZAF": "ZA", "CHE": "CH", "AUT": "AT", "BEL": "BE", "IRL": "IE",
	"PRT": "PT", "ROU": "RO", "CZE": "CZ", "HUN": "HU", "GRC": "GR", "ARG": "AR", "CHL": "CL", "COL": "CO", "PER": "PE", "NZL": "NZ", "CHN": "CN", "SAU": "SA", "EGY": "EG", "NGA": "NG", "KEN": "KE", "PAK": "PK", "BGD": "BD", "LKA": "LK", "KAZ": "KZ", "QAT": "QA", "KWT": "KW", "BHR": "BH", "OMN": "OM", "JOR": "JO", "LUX": "LU", "ISL": "IS", "SVK": "SK", "SVN": "SI", "HRV": "HR", "BGR": "BG", "SRB": "RS", "LTU": "LT", "LVA": "LV", "EST": "EE", "CYP": "CY", "MLT": "MT", "URY": "UY", "ECU": "EC", "CRI": "CR", "PAN": "PA", "DOM": "DO", "GTM": "GT", "KHM": "KH", "MNG": "MN", "MAR": "MA", "TUN": "TN", "DZA": "DZ", "GEO": "GE", "ARM": "AM", "AZE": "AZ"}

func normRegion(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if v, ok := iso3[s]; ok {
		return v
	}
	if len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z' {
		return s
	}
	return ""
}

func (f *MediaFrom) extract(resp map[string]MediaResp) string {
	r := resp[f.Req]
	src := map[string]string{"url": r.URL, "body": r.Body, "header": r.Header}[f.From]
	if f.Re != "" {
		if m := mediaRx(f.Re).FindStringSubmatch(src); len(m) > 1 {
			if v := normRegion(m[1]); v != "" {
				return v
			}
		}
	}
	return normRegion(f.Default)
}

// Judge applies the rule to the responses of its requests.
func (r MediaRule) Judge(resp map[string]MediaResp) (MediaStatus, string, string) {
	for _, c := range r.Clauses {
		ok := true
		for _, m := range c.All {
			if !m.holds(resp) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		region := ""
		if c.Region != nil {
			region = c.Region.extract(resp)
		}
		if c.RegionIn != "" {
			if region == "" || !mediaRx(fmt.Sprintf(c.RegionIn, strings.ToLower(region))).MatchString(resp[c.Region.Req].Body) {
				continue
			}
		}
		d := c.Detail
		if region == "" { // no region found: drop the "（{region}）" part instead of printing empty brackets
			d = strings.NewReplacer("（{region}）", "", " ({region})", "").Replace(d)
		}
		d = strings.ReplaceAll(d, "{region}", region)
		return c.Status, region, d
	}
	short, anyResp := mediaShortDiag(r, resp)
	if !anyResp {
		return MediaFailed, "", i18n.Tr("请求没有得到响应（超时或无法连接）")
	}
	return MediaFailed, "", fmt.Sprintf(i18n.Tr("页面内容无法识别，可能已改版（%s）"), short)
}

func get(key, url string, follow bool, hdr ...string) MediaReq {
	return MediaReq{Key: key, URL: url, Follow: follow, Headers: hdr}
}

func code(req string, codes ...int) MediaMatch { return MediaMatch{Req: req, Codes: codes} }

// unavailableText is the wording pages use when a service is not offered in the visitor's country (English and Chinese).
const unavailableText = `(?:isn.t|is not|are not|aren.t|not|un)\s*(?:yet |currently )?(?:supported|available|offered|launched)\s+(?:in|for|to)\s+(?:your|this)\s+(?:country|region|location|area)|所在(?:的)?(?:国家|地区).{0,16}(?:不支持|无法使用|不可用|暂未开放)|(?:不支持|暂未开放).{0,12}(?:你|您)所在`

// geminiOn / geminiOff read Gemini's availability flag 45631641: the old layout was `45631641,null,true`, the 2026
// page has a JSON flag table (`\"45631641\":false`, quote-escaped) about 65 KB into a 900 KB page.
const (
	geminiOn  = `45631641,null,true|45631641\\?"\s*:\s*true`
	geminiOff = `45631641\\?"\s*:\s*false`
)

// tiktokRegion reads the visitor's region out of the page's embedded data.
const tiktokRegion = `"region"\s*:\s*"([A-Za-z]{2})"`

var tiktokHeaders = []string{"Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", "Accept-Language: en-US,en;q=0.9"}

// mediaChecked is the day the rules below were last checked against the live services.
const mediaChecked = "2026-11-14"

// mediaRules builds the rule list. It is a function (not a variable) so that the details are translated when used.
func mediaRules() []MediaRule {
	const (
		nfRegion = `netflix\.com/([a-z]{2})(?:-[a-z]{2})?/title/`
		cfLoc    = `(?m)^loc=([A-Z]{2})\s*$`
	)
	cfBlock := `just a moment|cf-chl|attention required|challenge-platform`
	return []MediaRule{
		{
			ID: "netflix", Name: "Netflix", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("orig", "https://www.netflix.com/title/80018499", true), get("lic1", "https://www.netflix.com/title/81280792", true),
				get("lic2", "https://www.netflix.com/title/70143836", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{code("lic1", 200)}, Status: MediaUnlocked, Region: &MediaFrom{Req: "lic1", From: "url", Re: nfRegion, Default: "US"}, Detail: i18n.Tr("完整解锁（{region}）")},
				{All: []MediaMatch{code("lic2", 200)}, Status: MediaUnlocked, Region: &MediaFrom{Req: "lic2", From: "url", Re: nfRegion, Default: "US"}, Detail: i18n.Tr("完整解锁（{region}）")},
				{All: []MediaMatch{code("orig", 200), code("lic1", 404), code("lic2", 404)}, Status: MediaPartial, Region: &MediaFrom{Req: "orig", From: "url", Re: nfRegion, Default: "US"}, Detail: i18n.Tr("仅解锁自制剧（{region}）")},
				{All: []MediaMatch{code("orig", 403)}, Status: MediaBlocked, Detail: i18n.Tr("访问被拒绝（HTTP 403），该地区或该 IP 不可用")},
				{All: []MediaMatch{code("orig", 404), code("lic1", 404), code("lic2", 404)}, Status: MediaBlocked, Detail: i18n.Tr("该地区不可用")},
			},
		},
		{
			ID: "disney", Name: "Disney+", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("home", "https://www.disneyplus.com/", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", URL: `/unavailable`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区不可用")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `disneyplus\.com`}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "home", From: "url", Re: `disneyplus\.com/[a-z]{2}-([a-z]{2})(?:/|$)`},
					Detail: i18n.Tr("地区可用（{region}）；仅按页面判断，账号级限制未验证")},
			},
		},
		{
			ID: "prime", Name: "Prime Video", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{{Key: "home", URL: "https://www.primevideo.com/", Follow: true, BodyKB: 128}}, // currentTerritory sits ~66 KB into the page
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", URL: `servicerestricted`}}, Status: MediaBlocked, Region: &MediaFrom{Req: "home", From: "body", Re: `currentTerritory(?:&#34;|\\?")\s*:\s*(?:&#34;|\\?")([A-Z]{2})`}, Detail: i18n.Tr("该地区不可用（{region}）")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `primevideo\.com`, NoBody: `servicerestricted`}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "home", From: "body", Re: `currentTerritory(?:&#34;|\\?")\s*:\s*(?:&#34;|\\?")([A-Z]{2})`}, Detail: i18n.Tr("地区可用（{region}）")},
			},
		},
		{
			ID: "max", Name: "HBO Max", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("home", "https://www.hbomax.com/", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, Header: `countryCode=[A-Za-z]{2}`}}, Status: MediaUnlocked,
					Region: &MediaFrom{Req: "home", From: "header", Re: `countryCode=([A-Za-z]{2})`}, RegionIn: `"%s/[a-z]{2}\\?"`, Detail: i18n.Tr("该地区已上线（{region}）")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, Header: `countryCode=[A-Za-z]{2}`, Body: `availableLocales`}}, Status: MediaBlocked,
					Region: &MediaFrom{Req: "home", From: "header", Re: `countryCode=([A-Za-z]{2})`}, Detail: i18n.Tr("该地区未上线（{region}）")},
			},
		},
		{
			ID: "hulu", Name: "Hulu (US)", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("home", "https://www.hulu.com/welcome", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", URL: `/unavailable`}}, Status: MediaBlocked, Detail: i18n.Tr("仅限美国，当前地区不可用")},
				// outside the US hulu.com/welcome bounces to the Disney+ home page (2026-11-14, seen from HK)
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `^https?://[^/]*disneyplus\.com/?(?:[?#].*)?$`}}, Status: MediaBlocked, Detail: i18n.Tr("仅限美国，当前地区被跳转到 Disney+ 首页")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `^https?://[^/]*hulu\.com`, NoBody: `not available in your region`}}, Status: MediaUnlocked,
					Region: &MediaFrom{Req: "home", Default: "US"}, Detail: i18n.Tr("美国地区可访问；仅按页面判断，账号级限制未验证")},
			},
		},
		{
			ID: "paramount", Name: "Paramount+", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("home", "https://www.paramountplus.com/", true, "Accept: text/html,application/xhtml+xml,*/*;q=0.8", "Accept-Language: en-US,en;q=0.9")},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", Body: unavailableText}}, Status: MediaBlocked, Detail: i18n.Tr("页面提示该地区不可用")},
				{All: []MediaMatch{{Req: "home", URL: `paramountplus\.com/(?:unavailable|geo|not-available)`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区不可用")},
				{All: []MediaMatch{code("home", 403, 406)}, Status: MediaBlocked, Detail: i18n.Tr("访问被拒绝（HTTP 403/406），该地区或该 IP 不可用")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `paramountplus\.com`}}, Status: MediaUnlocked, Detail: i18n.Tr("页面可访问；仅按页面判断，地区与账号限制未验证")},
			},
		},
		{
			ID: "peacock", Name: "Peacock", Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("home", "https://www.peacocktv.com/", true, "Accept: text/html,application/xhtml+xml,*/*;q=0.8", "Accept-Language: en-US,en;q=0.9")},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", URL: `peacocktv\.com/unavailable`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区不可用")},
				{All: []MediaMatch{{Req: "home", Body: unavailableText}}, Status: MediaBlocked, Detail: i18n.Tr("页面提示该地区不可用")},
				{All: []MediaMatch{{Req: "home", Codes: []int{403}, Body: `access denied`}}, Status: MediaBlocked, Detail: i18n.Tr("访问被拒绝（HTTP 403），该地区或该 IP 不可用")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, URL: `peacocktv\.com`, NoBody: unavailableText + `|access denied`}}, Status: MediaUnlocked, Detail: i18n.Tr("页面可访问；仅按页面判断，地区与账号限制未验证")},
			},
		},
		{
			ID: "youtube-premium", Name: "YouTube Premium", Group: "video", Checked: mediaChecked,
			// the "not available in your country" header sits ~860 KB into a 880 KB page (the GL near 60 KB), so read 1 MB
			Reqs: []MediaReq{{Key: "prem", URL: "https://www.youtube.com/premium", Follow: true, Headers: []string{"Accept-Language: en-US,en;q=0.9", "Cookie: CONSENT=YES+1"}, BodyKB: 1024}},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "prem", Codes: []int{200}, Body: `Premium is not available in your country`}}, Status: MediaBlocked,
					Region: &MediaFrom{Req: "prem", From: "body", Re: `"INNERTUBE_CONTEXT_GL"\s*:\s*"([A-Z]{2})"`}, Detail: i18n.Tr("该地区不提供 Premium（{region}）")},
				{All: []MediaMatch{{Req: "prem", Codes: []int{200}, Body: `INNERTUBE_CONTEXT_GL`, NoBody: `Premium is not available in your country`}}, Status: MediaUnlocked,
					Region: &MediaFrom{Req: "prem", From: "body", Re: `"INNERTUBE_CONTEXT_GL"\s*:\s*"([A-Z]{2})"`}, Detail: i18n.Tr("该地区提供 Premium（{region}）")},
			},
		},
		{
			ID: "bilibili-hmt", Name: i18n.Tr("哔哩哔哩 港澳台"), Group: "video", Checked: mediaChecked,
			Reqs: []MediaReq{get("play", "https://api.bilibili.com/pgc/player/web/playurl?avid=18281381&cid=29892777&qn=0&type=&otype=json&ep_id=183799&fourk=1&fnver=0&fnval=16", false)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "play", Codes: []int{200}, Body: `"code"\s*:\s*0\b`}}, Status: MediaUnlocked, Detail: i18n.Tr("可观看港澳台限定内容")},
				{All: []MediaMatch{{Req: "play", Body: `-10403`}}, Status: MediaBlocked, Detail: i18n.Tr("当前地区不可观看港澳台限定内容")},
			},
		},
		{
			// geoCountry is the market the Spotify edge assigned to the IP. An IP of a region without Spotify still gets a
			// geoCountry ("US" for a mainland-China IP, measured 2026-11-14), so US counts only when the exit country agrees.
			ID: "spotify", Name: "Spotify", Group: "music", Checked: mediaChecked,
			Reqs: []MediaReq{{Key: "signup", URL: "https://www.spotify.com/tw/signup", Follow: true, Headers: []string{"Accept-Language: en-US,en;q=0.9"}, BodyKB: 128}},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "signup", Codes: []int{200}, Body: `"geoCountry"\s*:\s*"US"`}, {Req: "ip", Body: `(?m)^loc=US\s*$`}}, Status: MediaUnlocked, Region: &MediaFrom{Default: "US"}, Detail: i18n.Tr("美国市场（与出口归属地一致）；注册与付款未验证")},
				{All: []MediaMatch{{Req: "signup", Codes: []int{200}, Body: `"geoCountry"\s*:\s*"US"`}}, Status: MediaFailed, Detail: i18n.Tr("Spotify 把该 IP 归为美国市场，但出口归属地不是美国：可能是不受支持地区的默认值，也可能只是归属库不一致，无法确认")},
				{All: []MediaMatch{{Req: "signup", Codes: []int{200}, Body: `"geoCountry"\s*:\s*"(?:[A-TV-Z][A-Z]|U[A-RT-Z])"`}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "signup", From: "body", Re: `"geoCountry"\s*:\s*"([A-Z]{2})"`}, Detail: i18n.Tr("所在地区有 Spotify（{region}）；注册与付款未验证")},
			},
		},
		{
			ID: "chatgpt", Name: "ChatGPT", Group: "ai", Checked: mediaChecked,
			Reqs: []MediaReq{get("trace", "https://chatgpt.com/cdn-cgi/trace", false), get("api", "https://api.openai.com/compliance/cookie_requirements", false, "Authorization: Bearer null")},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "api", Body: `unsupported_country`}}, Status: MediaBlocked, Region: &MediaFrom{Req: "trace", From: "body", Re: cfLoc}, Detail: i18n.Tr("该地区不受支持（{region}）")},
				{All: []MediaMatch{{Req: "api", Body: cfBlock}}, Status: MediaPartial, Region: &MediaFrom{Req: "trace", From: "body", Re: cfLoc}, Detail: i18n.Tr("地区受支持，但该 IP 被 Cloudflare 质询（{region}）")},
				{All: []MediaMatch{{Req: "api", Codes: []int{200, 401}, NoBody: `unsupported_country|` + cfBlock}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "trace", From: "body", Re: cfLoc}, Detail: i18n.Tr("该地区受支持（{region}）")},
			},
		},
		{
			// 45631641 is the page's availability flag (the same one the public checkers read); the country sits next to it.
			ID: "gemini", Name: "Google Gemini", Group: "ai", Checked: mediaChecked,
			Reqs: []MediaReq{{Key: "app", URL: "https://gemini.google.com/", Follow: true, Headers: []string{"Accept-Language: en-US,en;q=0.9", "Cookie: SOCS=CAI"}, BodyKB: 128}},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "app", Codes: []int{200}, Body: geminiOn}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "app", From: "body", Re: `,2,1,200,"([A-Z]{3})"`}, Detail: i18n.Tr("该地区受支持（{region}）")},
				{All: []MediaMatch{{Req: "app", Codes: []int{200}, URL: `gemini\.google\.com`, Body: geminiOff}}, Status: MediaBlocked, Detail: i18n.Tr("页面的开通标记为关闭：该地区不受支持")},
				{All: []MediaMatch{{Req: "app", Body: unavailableText, NoBody: geminiOn}}, Status: MediaBlocked, Detail: i18n.Tr("页面提示该地区不受支持")},
				{All: []MediaMatch{{Req: "app", Codes: []int{200}, URL: `gemini\.google\.com`, Body: `,2,1,200,"[A-Z]{3}"`, NoBody: geminiOn}}, Status: MediaFailed, Region: &MediaFrom{Req: "app", From: "body", Re: `,2,1,200,"([A-Z]{3})"`}, Detail: i18n.Tr("页面能打开但没有找到开通标记（{region}）：可能该地区未开放，也可能 Google 更换了标记，无法确认")},
			},
		},
		{
			ID: "claude", Name: "Claude", Group: "ai", Checked: mediaChecked,
			Reqs: []MediaReq{get("api", "https://api.anthropic.com/v1/models", false), get("web", "https://claude.ai/", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "web", URL: `app-unavailable-in-region`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区不受支持（网页跳转到不可用页）")},
				{All: []MediaMatch{{Req: "api", Codes: []int{403}, Body: `Request not allowed`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区不受支持（API 拒绝请求）")},
				{All: []MediaMatch{{Req: "api", Codes: []int{401}, Body: `authentication_error`}, {Req: "web", Codes: []int{200}, URL: `claude\.(?:ai|com)`}}, Status: MediaUnlocked, Detail: i18n.Tr("该地区受支持（网页与 API 均可访问）")},
				{All: []MediaMatch{{Req: "api", Codes: []int{401}, Body: `authentication_error`}}, Status: MediaPartial, Detail: i18n.Tr("API 可访问，但网页被拦截或无法打开")},
			},
		},
		{
			ID: "tiktok", Name: "TikTok", Group: "social", Checked: mediaChecked,
			Reqs: []MediaReq{
				{Key: "home", URL: "https://www.tiktok.com/", Follow: true, Headers: tiktokHeaders, BodyKB: 256},
				{Key: "explore", URL: "https://www.tiktok.com/explore", Follow: true, Headers: tiktokHeaders, BodyKB: 256}, // the home page may be a JS challenge: the explore page carries the same data
			},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "home", URL: `tiktok\.com/(?:about|status|landing)`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区未开放（跳转到介绍页）")},
				{All: []MediaMatch{{Req: "explore", URL: `tiktok\.com/(?:about|status|landing)`}}, Status: MediaBlocked, Detail: i18n.Tr("该地区未开放（跳转到介绍页）")},
				{All: []MediaMatch{{Req: "home", Codes: []int{200}, Body: tiktokRegion}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "home", From: "body", Re: tiktokRegion}, Detail: i18n.Tr("该地区可用（{region}）")},
				{All: []MediaMatch{{Req: "explore", Codes: []int{200}, Body: tiktokRegion}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "explore", From: "body", Re: tiktokRegion}, Detail: i18n.Tr("该地区可用（{region}）")},
				{All: []MediaMatch{{Req: "home", Body: unavailableText, NoBody: tiktokRegion}}, Status: MediaBlocked, Detail: i18n.Tr("页面提示该地区不可用")},
			},
		},
		{
			ID: "steam", Name: "Steam", Group: "other", Checked: mediaChecked,
			Reqs: []MediaReq{get("store", "https://store.steampowered.com/", true)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "store", Codes: []int{200}, Header: `steamCountry=[A-Z]{2}`}}, Status: MediaUnlocked, Region: &MediaFrom{Req: "store", From: "header", Re: `steamCountry=([A-Z]{2})`}, Detail: i18n.Tr("商店货币区：{region}")},
			},
		},
		{
			ID: "google-search", Name: i18n.Tr("Google 搜索"), Group: "other", Checked: mediaChecked,
			Reqs: []MediaReq{get("q", "https://www.google.com/search?q=test&hl=en", true, "Accept-Language: en-US,en;q=0.9")},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "q", URL: `/sorry/`}}, Status: MediaBlocked, Detail: i18n.Tr("被要求输入验证码")},
				{All: []MediaMatch{code("q", 429, 403)}, Status: MediaBlocked, Detail: i18n.Tr("被限制访问（HTTP 429/403），通常需要验证码")},
				{All: []MediaMatch{{Req: "q", Codes: []int{200}, URL: `google\.[a-z.]+/search`, NoBody: `unusual traffic|recaptcha`}}, Status: MediaUnlocked, Detail: i18n.Tr("可正常搜索，没有验证码")},
			},
		},
		{
			ID: "wikipedia", Name: "Wikipedia", Group: "other", Checked: mediaChecked,
			Reqs: []MediaReq{get("ui", "https://en.wikipedia.org/w/api.php?action=query&meta=userinfo&uiprop=blockinfo%7Crights&format=json", false)},
			Clauses: []MediaClause{
				{All: []MediaMatch{{Req: "ui", Codes: []int{200}, Body: `"blockid"|"blockedby"|"blockreason"`}}, Status: MediaBlocked, Detail: i18n.Tr("该 IP 被封禁，不能编辑")},
				{All: []MediaMatch{{Req: "ui", Codes: []int{200}, Body: `"rights"\s*:\s*\[[^\]]*"edit"`, NoBody: `"blockid"`}}, Status: MediaUnlocked, Detail: i18n.Tr("可编辑")},
				{All: []MediaMatch{{Req: "ui", Codes: []int{200}, Body: `"rights"\s*:\s*\[`, NoBody: `"edit"`}}, Status: MediaPartial, Detail: i18n.Tr("可阅读，但没有编辑权限")},
			},
		},
	}
}

// MediaInfo is the public description of one probe.
type MediaInfo struct{ ID, Name, Group, Checked string }

// MediaCatalog lists the services the media test knows, in display order.
func MediaCatalog() []MediaInfo {
	var out []MediaInfo
	for _, r := range mediaRules() {
		out = append(out, MediaInfo{r.ID, r.Name, r.Group, r.Checked})
	}
	return out
}

// MediaIDs lists the valid ids.
func MediaIDs() []string {
	var ids []string
	for _, r := range mediaRules() {
		ids = append(ids, r.ID)
	}
	return ids
}
