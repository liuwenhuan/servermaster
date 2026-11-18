package nettest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Hop is one parsed route hop.
type Hop struct {
	N       int     `json:"n"`
	IP      string  `json:"ip"`       // "" for a timeout
	ASN     string  `json:"asn"`      // "AS4809", "" when unknown, private or timed out
	Tag     string  `json:"tag"`      // "CN2", "内网" for private addresses
	RTTms   float64 `json:"rtt_ms"`   // mean reply time, 0 for a timeout
	LossPct float64 `json:"loss_pct"` // 100 for a timeout
	Loc     string  `json:"loc"`      // location text (nexttrace only)
}

// Private reports whether the hop is an internal address.
func (h Hop) Private() bool { return h.Tag == TagPrivate }

// TagPrivate labels private-address hops.
const TagPrivate = "内网"

func round1(x float64) float64 { return math.Floor(x*10+0.5) / 10 }
func round2(x float64) float64 { return math.Floor(x*100+0.5) / 100 }

var (
	v4Re       = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}$`)
	numRe      = regexp.MustCompile(`^\d+(?:\.\d+)?$`)
	asnAnyRe   = regexp.MustCompile(`\bAS(\d+)\b`)
	msRe       = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*ms\b`)
	starMsRe   = regexp.MustCompile(`\*\s*ms\b`)
	bracketRe  = regexp.MustCompile(`\[[^\]]*\]`)
	asnTokRe   = regexp.MustCompile(`^AS\d+$`)
	mtrLineRe  = regexp.MustCompile(`^\s*(\d+)\.\|--\s+(.*)$`)
	numLineRe  = regexp.MustCompile(`^\s*(\d+)\s+(.*)$`)
	pathLineRe = regexp.MustCompile(`^\s*(\d+)\??:\s+(.*)$`)
	mtrASRe    = regexp.MustCompile(`^AS(\d+|\?\?\?)$`)
	tracertMs  = regexp.MustCompile(`(<?\d+)\s*ms\b`)
	pathMsRe   = regexp.MustCompile(`(\d+(?:\.\d+)?)ms\b`)
)

// IsPrivateIP reports RFC1918, 100.64/10, loopback, link-local and IPv6 unique-local/link-local addresses.
func IsPrivateIP(ip string) bool {
	if v4Re.MatchString(ip) {
		p := strings.Split(ip, ".")
		a, _ := strconv.Atoi(p[0])
		b, _ := strconv.Atoi(p[1])
		return a == 10 || a == 127 || (a == 172 && b >= 16 && b <= 31) || (a == 192 && b == 168) ||
			(a == 100 && b >= 64 && b <= 127) || (a == 169 && b == 254)
	}
	low := strings.ToLower(ip)
	if low == "::1" {
		return true
	}
	for _, p := range []string{"fe8", "fe9", "fea", "feb", "fc", "fd"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

func mkHop(n int, ip string, asn int, rtt, loss float64, loc string) Hop {
	h := Hop{N: n, IP: ip, RTTms: round2(rtt), LossPct: round1(loss), Loc: loc}
	switch {
	case ip != "" && IsPrivateIP(ip):
		h.Tag = TagPrivate
	case asn != 0:
		h.ASN = "AS" + strconv.Itoa(asn)
		if t, ok := LookupASN(asn); ok {
			h.Tag = t.Tag
		}
	}
	return h
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// ParseRoute parses the raw output of a route tool: tool is nexttrace, mtr, traceroute, tracepath or tracert.
// Lines that are not hop lines are skipped; the rules per tool are in shared/testdata/tests/README.md.
func ParseRoute(tool, raw string) ([]Hop, error) {
	loadRules()
	var hops []Hop
	lines := strings.Split(raw, "\n")
	switch tool {
	case "mtr":
		for _, line := range lines {
			m := mtrLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			tk := strings.Fields(m[2])
			asn := 0
			if len(tk) > 0 {
				if am := mtrASRe.FindStringSubmatch(tk[0]); am != nil {
					asn, _ = strconv.Atoi(am[1]) // "???" -> 0
					tk = tk[1:]
				}
			}
			if len(tk) < 5 {
				continue
			}
			ip := tk[0]
			if ip == "???" {
				ip = ""
			}
			loss, _ := strconv.ParseFloat(strings.TrimRight(tk[1], "%"), 64)
			avg, _ := strconv.ParseFloat(tk[4], 64)
			if ip == "" {
				avg = 0
			}
			hops = append(hops, mkHop(n, ip, asn, avg, loss, ""))
		}
	case "traceroute":
		for _, line := range lines {
			m := numLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			tk := strings.Fields(m[2])
			ip, asn, stars := "", 0, 0
			var rtts []float64
			for i := 0; i < len(tk); i++ {
				t := tk[i]
				switch {
				case t == "*":
					stars++
				case v4Re.MatchString(t):
					if ip == "" {
						ip = t
					}
					if i+1 < len(tk) && strings.HasPrefix(tk[i+1], "[") && strings.HasSuffix(tk[i+1], "]") {
						if a := asnAnyRe.FindStringSubmatch(tk[i+1]); a != nil && asn == 0 {
							asn, _ = strconv.Atoi(a[1])
						}
						i++
					}
				case numRe.MatchString(t) && i+1 < len(tk) && tk[i+1] == "ms":
					v, _ := strconv.ParseFloat(t, 64)
					rtts = append(rtts, v)
					i++
				}
			}
			sent := stars + len(rtts)
			if sent == 0 {
				continue
			}
			hops = append(hops, mkHop(n, ip, asn, mean(rtts), float64(stars)*100/float64(sent), ""))
		}
	case "tracert":
		for _, line := range lines {
			m := numLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			rest := m[2]
			tk := strings.Fields(rest)
			ip := ""
			if len(tk) > 0 && v4Re.MatchString(tk[len(tk)-1]) {
				ip = tk[len(tk)-1]
			}
			var rtts []float64
			for _, x := range tracertMs.FindAllStringSubmatch(rest, -1) {
				if strings.HasPrefix(x[1], "<") {
					rtts = append(rtts, 1)
				} else {
					v, _ := strconv.ParseFloat(x[1], 64)
					rtts = append(rtts, v)
				}
			}
			stars := 0
			for _, t := range tk {
				if t == "*" {
					stars++
				}
			}
			sent := stars + len(rtts)
			if sent == 0 {
				continue
			}
			hops = append(hops, mkHop(n, ip, 0, mean(rtts), float64(stars)*100/float64(sent), ""))
		}
	case "tracepath":
		seen := map[int]int{} // hop number -> index in hops
		for _, line := range lines {
			m := pathLineRe.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			n, _ := strconv.Atoi(m[1])
			rest := strings.TrimSpace(m[2])
			if strings.HasPrefix(rest, "[LOCALHOST]") {
				continue
			}
			if strings.HasPrefix(rest, "no reply") {
				if _, ok := seen[n]; !ok {
					seen[n] = len(hops)
					hops = append(hops, mkHop(n, "", 0, 0, 100, ""))
				}
				continue
			}
			tk := strings.Fields(rest)
			if len(tk) == 0 || !v4Re.MatchString(tk[0]) {
				continue
			}
			rtt := 0.0
			if mm := pathMsRe.FindStringSubmatch(rest); mm != nil {
				rtt, _ = strconv.ParseFloat(mm[1], 64)
			}
			if i, ok := seen[n]; !ok {
				seen[n] = len(hops)
				hops = append(hops, mkHop(n, tk[0], 0, rtt, 0, ""))
			} else if hops[i].IP == "" {
				hops[i] = mkHop(n, tk[0], 0, rtt, 0, "")
			}
		}
		// the python reference orders tracepath hops by number
		for i := 1; i < len(hops); i++ {
			for j := i; j > 0 && hops[j].N < hops[j-1].N; j-- {
				hops[j], hops[j-1] = hops[j-1], hops[j]
			}
		}
	case "nexttrace":
		pending := -1 // index of the last hop whose RTTs were not on its own line (nexttrace >= 1.7 prints them on the next line)
		for _, line := range lines {
			m := numLineRe.FindStringSubmatch(line)
			if m != nil && !nexttraceHopLine(m[2]) {
				m = nil
			}
			if m == nil {
				if pending >= 0 && strings.HasPrefix(line, " ") {
					var rtts []float64
					for _, x := range msRe.FindAllStringSubmatch(line, -1) {
						v, _ := strconv.ParseFloat(x[1], 64)
						rtts = append(rtts, v)
					}
					stars := len(starMsRe.FindAllString(line, -1))
					if len(rtts)+stars > 0 {
						hops[pending].RTTms = round2(mean(rtts))
						hops[pending].LossPct = round1(float64(stars) * 100 / float64(len(rtts)+stars))
						pending = -1
					}
				}
				continue
			}
			n, _ := strconv.Atoi(m[1])
			rest := strings.TrimSpace(m[2])
			tk := strings.Fields(rest)
			ip := ""
			for _, t := range tk {
				if v4Re.MatchString(t) {
					ip = t
					break
				}
			}
			if ip == "" {
				all := len(tk) > 0
				for _, t := range tk {
					if t != "*" {
						all = false
					}
				}
				if all {
					hops = append(hops, mkHop(n, "", 0, 0, 100, ""))
				}
				continue
			}
			asn := 0
			if a := asnAnyRe.FindStringSubmatch(rest); a != nil {
				asn, _ = strconv.Atoi(a[1])
			}
			var rtts []float64
			for _, x := range msRe.FindAllStringSubmatch(rest, -1) {
				v, _ := strconv.ParseFloat(x[1], 64)
				rtts = append(rtts, v)
			}
			s := msRe.ReplaceAllString(bracketRe.ReplaceAllString(rest, " "), " ")
			var parts []string
			dropped := false
			for _, t := range strings.Fields(s) {
				if t == ip && !dropped {
					dropped = true
					continue
				}
				if t == "*" || t == "/" || asnTokRe.MatchString(t) {
					continue
				}
				parts = append(parts, t)
			}
			hops = append(hops, mkHop(n, ip, asn, mean(rtts), 0, strings.Join(parts, " ")))
			pending = -1
			if len(rtts) == 0 {
				pending = len(hops) - 1
			}
		}
	default:
		return nil, fmt.Errorf("unknown route tool %q", tool)
	}
	return hops, nil
}

// nexttraceHopLine reports whether the text after a leading number is a hop, not a continuation line that happens to
// start with a number ("3 ms / 4 ms").
func nexttraceHopLine(rest string) bool {
	tk := strings.Fields(rest)
	if len(tk) == 0 || tk[0] == "ms" || (len(tk) > 1 && tk[1] == "ms") {
		return false
	}
	return true
}

// verdictStep is one network of the chain a route rides, with the first and last hop that is in it.
type verdictStep struct{ asn, first, last int }

// collapseSteps merges consecutive steps of the same network.
func collapseSteps(xs []verdictStep) []verdictStep {
	var out []verdictStep
	for _, x := range xs {
		if n := len(out); n > 0 && out[n-1].asn == x.asn {
			out[n-1].last = x.last
			continue
		}
		out = append(out, x)
	}
	return out
}

// Verdict states the return-route conclusion for hops, following shared/rules/route_verdict.yaml.
func Verdict(hops []Hop) string {
	loadRules()
	var valid []verdictStep
	for i, h := range hops {
		if n := hopASN(h); n > 0 {
			valid = append(valid, verdictStep{n, i, i})
		}
	}
	if len(valid) == 0 {
		return verdicts.NoASN
	}
	chain := collapseSteps(valid)
	var keep []verdictStep
	for _, s := range chain {
		if t, ok := tagByASN[s.asn]; ok && t.Role == "access" {
			continue
		}
		keep = append(keep, s)
	}
	chain = collapseSteps(keep)
	// the VPS provider's own networks come first and may span several ASNs (AS6134 then AS932 at one HK host)
	for len(chain) > 1 {
		if _, ok := tagByASN[chain[0].asn]; ok {
			break
		}
		chain = chain[1:]
	}
	// China Telecom's own edge in the provider's city hands the traffic to CN2 before the ocean is crossed: that 163 is
	// the way in, not a 163 route
	if cross := crossingIndex(hops); cross >= 0 && len(chain) >= 2 && chain[0].asn == 4134 && chain[1].asn == 4809 &&
		chain[0].last < cross && chain[1].first >= cross {
		chain = chain[1:]
	}
	if len(chain) == 0 {
		return verdicts.NoBackbone
	}
	if text, ok := crossCarrierVerdict(valid, chain); ok {
		return text
	}
	for _, p := range verdicts.Patterns {
		if len(p.Chain) == len(chain) {
			same := true
			for i := range chain {
				if p.Chain[i] != chain[i].asn {
					same = false
					break
				}
			}
			if same {
				return p.Text
			}
		}
	}
	tpl := verdicts.Mixed
	if len(chain) == 1 {
		tpl = verdicts.Single
	}
	return strings.ReplaceAll(tpl, "{path}", chainPath(chain))
}

// chainPath writes a chain as "AS4809(CN2) → AS4134(163)", an AS without a tag as "AS64500".
func chainPath(chain []verdictStep) string {
	parts := make([]string, len(chain))
	for i, s := range chain {
		if t, ok := tagByASN[s.asn]; ok {
			parts[i] = fmt.Sprintf("AS%d(%s)", s.asn, t.Tag)
		} else {
			parts[i] = fmt.Sprintf("AS%d", s.asn)
		}
	}
	return strings.Join(parts, " → ")
}

// isCarrier says whether a carrier name from asn_tags.yaml is one of the three the cards are about.
func isCarrier(c string) bool { return c == "电信" || c == "联通" || c == "移动" }

// crossCarrierVerdict is the verdict of a route whose last backbone belongs to one carrier and whose end to another: a
// mobile target reached over China Telecom's CN2, say. The route is judged by the networks it rides, so it says so.
func crossCarrierVerdict(valid, chain []verdictStep) (string, bool) {
	if verdicts.Cross == "" {
		return "", false
	}
	last, ok := tagByASN[chain[len(chain)-1].asn]
	if !ok || !isCarrier(last.Carrier) {
		return "", false
	}
	var dest verdictStep
	var destCarrier string
	for i := len(valid) - 1; i >= 0; i-- { // the carrier the route ends in: that of the last hop whose network is known
		if t, ok := tagByASN[valid[i].asn]; ok && isCarrier(t.Carrier) {
			destCarrier = t.Carrier
			break
		}
	}
	if destCarrier == "" || destCarrier == last.Carrier {
		return "", false
	}
	for _, s := range valid { // where it enters that carrier
		if t, ok := tagByASN[s.asn]; ok && t.Carrier == destCarrier {
			dest = s
			break
		}
	}
	text := strings.ReplaceAll(verdicts.Cross, "{path}", chainPath(chain))
	text = strings.ReplaceAll(text, "{dest}", destCarrier)
	return strings.ReplaceAll(text, "{dest_asn}", strconv.Itoa(dest.asn)), true
}

// RouteResult is a parsed return-route test (the test_result row of kind "route" without Raw).
type RouteResult struct {
	Target  string `json:"target"`            // host or address that was traced
	Name    string `json:"name,omitempty"`    // display name, e.g. 上海电信
	Tool    string `json:"tool"`              // nexttrace | mtr | traceroute | tracepath | tracert | none
	Verdict string `json:"verdict"`           // one-sentence conclusion
	Hops    []Hop  `json:"hops"`              //
	Raw     string `json:"raw,omitempty"`     // tool output; cleared before storing
	Private int    `json:"private,omitempty"` // number of private hops (convenience)
	// HopsOmitted is how many trailing no-reply hops ("* * *") Trimmed cut off; never set on stored results.
	HopsOmitted int `json:"hops_omitted,omitempty"`
}

// NoToolVerdict is the verdict when the server has no route tool.
const NoToolVerdict = "服务器上没有路由工具（nexttrace / mtr / traceroute / tracepath），可勾选「允许下载 nexttrace」后重试"

var targetRe = regexp.MustCompile(`^[A-Za-z0-9.:_-]+$`)

// ValidTarget reports whether target is acceptable as a route destination (host name or address).
func ValidTarget(target string) bool {
	return targetRe.MatchString(target) && !strings.HasPrefix(target, "-")
}

// ErrCancelled is returned when a test was cancelled through its context.
var ErrCancelled = errors.New("test cancelled")

// RunRoute runs the route script on a server toward target. allowDownload lets the script fetch nexttrace into a
// temporary directory (only when the user ticked it). A server without any tool yields Tool "none", not an error.
func RunRoute(ctx context.Context, run remote.Runner, fam remote.Family, target string, allowDownload bool) (RouteResult, error) {
	dl := "0"
	if allowDownload {
		dl = "1"
	}
	res, _, err := runRoute(ctx, run, fam, target, dl)
	return res, err
}

// RunRouteInstalling is RunRoute that, when the server has no nexttrace, downloads it, checks its SHA-256 and keeps it in
// the user's ~/.vpsmaster/bin so the later runs find it (Linux; Windows has tracert and installs nothing).
func RunRouteInstalling(ctx context.Context, run remote.Runner, fam remote.Family, target string) (RouteResult, error) {
	res, _, err := runRoute(ctx, run, fam, target, "2")
	return res, err
}

func runRoute(ctx context.Context, run remote.Runner, fam remote.Family, target, dl string) (RouteResult, string, error) {
	if !ValidTarget(target) {
		return RouteResult{}, "", fmt.Errorf("invalid route target %q", target)
	}
	sc, err := remote.SharedArgs("route", fam, remote.Arg{Var: "TARGET", Val: target}, remote.Arg{Var: "ALLOW_DOWNLOAD", Val: dl})
	if err != nil {
		return RouteResult{}, "", err
	}
	out, _, err := run(ctx, sc, nil)
	if err != nil {
		return RouteResult{}, "", err
	}
	raw, err := remote.Result(out)
	if err != nil {
		return RouteResult{}, "", err
	}
	var r struct {
		Tool   string `json:"tool"`
		Arch   string `json:"arch"`
		Target string `json:"target"`
		Raw    string `json:"raw"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return RouteResult{}, "", fmt.Errorf("route result: %w", err)
	}
	res := RouteResult{Target: target, Tool: r.Tool, Raw: r.Raw}
	switch r.Tool {
	case "none":
		res.Verdict = NoToolVerdict
		return res, r.Arch, nil
	case "error":
		return res, "", fmt.Errorf("route script rejected target %q", target)
	}
	res.Hops, err = ParseRoute(r.Tool, r.Raw)
	if err != nil {
		return res, "", err
	}
	for _, h := range res.Hops {
		if h.Private() {
			res.Private++
		}
	}
	res.Verdict = Verdict(res.Hops)
	return res, "", nil
}

// EnrichASN fills the AS number and tag of public hops from lookup (in parallel) when no hop has one yet, the case of
// tools that do not print them (Windows tracert, traceroute without -A). It reports whether anything was filled.
func EnrichASN(ctx context.Context, hops []Hop, lookup func(ctx context.Context, ip string) int) bool {
	for _, h := range hops {
		if h.ASN != "" {
			return false
		}
	}
	lctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	asns := make([]int, len(hops))
	sem := make(chan struct{}, 8)
	for i, h := range hops {
		if h.IP == "" || h.Private() || IsPrivateIP(h.IP) {
			continue
		}
		wg.Add(1)
		go func(i int, ip string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			asns[i] = lookup(lctx, ip)
		}(i, h.IP)
	}
	wg.Wait()
	any := false
	for i, a := range asns {
		if a == 0 {
			continue
		}
		any = true
		hops[i].ASN = "AS" + strconv.Itoa(a)
		if t, ok := LookupASN(a); ok {
			hops[i].Tag = t.Tag
		}
	}
	return any
}

// CymruASN looks up the origin AS of ip with Team Cymru's DNS service (the lookup the IP reputation test uses too).
func CymruASN(ctx context.Context, ip string) int {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return 0
	}
	zone := "origin.asn.cymru.com"
	if a.Is6() {
		zone = "origin6.asn.cymru.com"
	}
	txt, err := net.DefaultResolver.LookupTXT(ctx, dnsblName(a, zone))
	if err != nil || len(txt) == 0 {
		return 0
	}
	f := cymruFields(txt[0])
	if len(f) == 0 {
		return 0
	}
	return max(parseASNum(f[0]), 0)
}
