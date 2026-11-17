package nettest

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Diagnostics for probes that failed: what the host actually got back, desensitised, so that a user can paste it
// and the rule can be fixed from facts. Nothing here contains the host's IP, cookies or the full page.

var (
	diagScript = regexp.MustCompile(`(?is)<(script|style|noscript)\b.*?</(script|style|noscript)>`)
	diagTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	diagSpace  = regexp.MustCompile(`\s+`)
	diagIPv4   = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	diagIPv6   = regexp.MustCompile(`(?i)\b[0-9a-f]{0,4}(?::[0-9a-f]{0,4}){3,7}\b`)
	diagMail   = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+`)
	diagToken  = regexp.MustCompile(`[A-Za-z0-9_\-+/=]{32,}`)
)

// mediaHints recognises the pages that stand in for the real one.
var mediaHints = []struct {
	label func() string
	re    *regexp.Regexp
}{
	{func() string { return i18n.Tr("疑似 Cloudflare 质询页") }, regexp.MustCompile(`(?is)just a moment|cf-chl|challenge-platform|attention required.{0,40}cloudflare`)},
	{func() string { return i18n.Tr("疑似 Akamai 拒绝页") }, regexp.MustCompile(`(?is)errors\.edgesuite\.net|akamai|you don.t have permission to access`)},
	{func() string { return i18n.Tr("疑似验证码页") }, regexp.MustCompile(`(?is)unusual traffic|/sorry/|verify you are|are you (?:a )?(?:human|robot)|px-captcha|captcha-delivery|hcaptcha-challenge`)},
	{func() string { return i18n.Tr("疑似 JS 挑战页") }, regexp.MustCompile(`(?is)please wait\.\.\.|enable javascript|checking your browser`)},
	{func() string { return i18n.Tr("疑似 Cookie 同意页") }, regexp.MustCompile(`(?is)consent\.(?:google|youtube)\.com|before you continue`)},
}

func mediaHintsOf(p MediaResp) []string {
	var out []string
	hay := p.Header + "\n" + p.URL + "\n" + p.Body
	for _, h := range mediaHints {
		if h.re.MatchString(hay) {
			out = append(out, h.label())
		}
	}
	if p.Code != 0 && strings.TrimSpace(p.Body) == "" && p.Code != 204 && (p.Code < 300 || p.Code > 399) {
		out = append(out, i18n.Tr("响应内容为空"))
	}
	return out
}

// hostPath is "host/path" of a URL without scheme, query, fragment or credentials.
func hostPath(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Hostname() + u.EscapedPath()
}

var diagLocation = regexp.MustCompile(`(?im)^location:\s*(\S+)`)

func locationHosts(h string) []string {
	var out []string
	for _, m := range diagLocation.FindAllStringSubmatch(h, -1) {
		if u, err := url.Parse(m[1]); err == nil {
			if u.Host != "" {
				out = append(out, u.Hostname()+u.EscapedPath())
			} else {
				out = append(out, u.EscapedPath())
			}
		}
	}
	return out
}

var diagHeaderName = regexp.MustCompile(`(?m)^([A-Za-z][A-Za-z0-9-]{1,40}):`)

func headerNames(h string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range diagHeaderName.FindAllStringSubmatch(h, -1) {
		n := strings.ToLower(m[1])
		if n == "set-cookie" || n == "cookie" || n == "authorization" {
			n = n + "(…)" // the name only
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Strings(out)
	if len(out) > 24 {
		out = out[:24]
	}
	return out
}

// redactText removes what must not leave the machine in a pasted diagnosis.
func redactText(s string) string {
	s = diagMail.ReplaceAllString(s, "<email>")
	s = diagIPv4.ReplaceAllString(s, "x.x.x.x")
	s = diagIPv6.ReplaceAllString(s, "x::x")
	s = diagToken.ReplaceAllString(s, "<token>")
	return s
}

// visibleText is the first n runes of what a reader would see on the page, redacted.
func visibleText(body string, n int) string {
	t := diagScript.ReplaceAllString(body, " ")
	t = diagTag.ReplaceAllString(t, " ")
	t = html.UnescapeString(t)
	t = diagSpace.ReplaceAllString(strings.TrimSpace(t), " ")
	t = redactText(t)
	if r := []rune(t); len(r) > n {
		t = string(r[:n]) + "…"
	}
	return t
}

// mediaShortDiag is the one-line form for Detail: "spotify.com/tw/signup HTTP 200 · 疑似 Cloudflare 质询页 · 0.6s".
// ok is false when no request got a response.
func mediaShortDiag(r MediaRule, resp map[string]MediaResp) (string, bool) {
	var parts []string
	var hints []string
	var secs float64
	any := false
	for _, q := range r.Reqs {
		p := resp[q.Key]
		secs += p.Secs
		if p.Code == 0 {
			continue
		}
		any = true
		s := fmt.Sprintf("HTTP %d", p.Code)
		if hp := hostPath(p.URL); hp != "" {
			s += " " + hp
		}
		parts = append(parts, s)
		for _, h := range mediaHintsOf(p) {
			dup := false
			for _, x := range hints {
				dup = dup || x == h
			}
			if !dup {
				hints = append(hints, h)
			}
		}
	}
	if !any {
		return "", false
	}
	if len(parts) > 3 {
		parts = parts[:3]
	}
	out := strings.Join(parts, "；")
	if len(hints) > 0 {
		out += " · " + strings.Join(hints, "、")
	}
	return out + fmt.Sprintf(" · %.1fs", secs), true
}

// MediaDiagText is the full desensitised diagnosis of one rule's responses (MediaItem.Diag).
func MediaDiagText(r MediaRule, resp map[string]MediaResp) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "rule=%s checked=%s\n", r.ID, r.Checked)
	for _, q := range r.Reqs {
		p := resp[q.Key]
		fmt.Fprintf(&sb, "[%s] GET %s", q.Key, hostPath(q.URL))
		if q.Follow {
			sb.WriteString(" (follow)")
		}
		sb.WriteString("\n")
		if p.Code == 0 {
			fmt.Fprintf(&sb, "  no response, curl exit %d, %.1fs\n", p.RC, p.Secs)
			continue
		}
		fmt.Fprintf(&sb, "  HTTP %d, final %s, curl exit %d, %.1fs, body %d bytes\n", p.Code, hostPath(p.URL), p.RC, p.Secs, len(p.Body))
		if loc := locationHosts(p.Header); len(loc) > 0 {
			fmt.Fprintf(&sb, "  location: %s\n", strings.Join(loc, " -> "))
		}
		if names := headerNames(p.Header); len(names) > 0 {
			fmt.Fprintf(&sb, "  headers: %s\n", strings.Join(names, ","))
		}
		if h := mediaHintsOf(p); len(h) > 0 {
			fmt.Fprintf(&sb, "  hint: %s\n", strings.Join(h, "、"))
		}
		if t := visibleText(p.Body, 300); t != "" {
			fmt.Fprintf(&sb, "  text: %s\n", t)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}
