package nettest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/remote"
)

// KindMedia is the test_result kind of the streaming unlock test.
const KindMedia = "media"

// MediaMaxLanes is how many requests run at the same time on the host.
const MediaMaxLanes = 4

// mediaMark prefixes every line the probe script prints (tab separated).
const mediaMark = "__VPSM_MEDIA__"

const mediaUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"

// MediaOptions selects what RunMedia probes.
type MediaOptions struct {
	IDs       []string // subset of MediaIDs(); empty = all
	IPVersion int      // 4 (default) or 6
	// OnItem, when set, is called once per service as soon as all its requests have come back (or it is skipped), with
	// how many services are done so far and how many there are. Calls are sequential; it may be nil.
	OnItem func(it MediaItem, done, total int)
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// mediaPrologue is the fixed part of the probe script: tool detection and the request function. It only reads: GET
// requests through curl (or GNU wget), a private temporary directory that is removed on exit, no root, no config.
const mediaPrologue = `LC_ALL=C; export LC_ALL
TAB=$(printf '\t')
D=$(mktemp -d 2>/dev/null) || { D=/tmp/vpsm-media.$$; mkdir -m 700 "$D" 2>/dev/null || exit 0; }
trap 'rm -rf "$D"' EXIT
trap 'exit 1' INT TERM HUP
if command -v curl >/dev/null 2>&1; then T=curl
elif command -v wget >/dev/null 2>&1 && wget --version 2>&1 </dev/null | grep -q GNU; then T=wget
else T=none; fi
if command -v base64 >/dev/null 2>&1; then B=base64
elif command -v openssl >/dev/null 2>&1; then B=openssl
else B=none; fi
printf '` + mediaMark + `\tenv\t%s\t%s\t%s\n' "$T" "$B" "$IPV"
[ "$T" = none ] && exit 0
[ "$B" = none ] && exit 0
b64() { if [ "$B" = base64 ]; then base64 | tr -d '\r\n'; else openssl base64 -A; fi; }
rq() {
  _i=$1; _k=$2; _f=$3; _kb=$4; _u=$5; shift 5
  _b="$D/$_i.$_k.b"; _h="$D/$_i.$_k.h"; : >"$_b"; : >"$_h"
  _n=$#; _rc=0; _tt=0; _code=000
  if [ "$T" = curl ]; then
    while [ "$_n" -gt 0 ]; do set -- "$@" -H "$1"; shift; _n=$((_n-1)); done
    [ "$_f" = 1 ] && set -- "$@" -L --max-redirs 6
    _m=$(curl -"$IPV" -sS -o "$_b" -D "$_h" -w '%{http_code}\t%{url_effective}\t%{time_total}' --connect-timeout 6 --max-time 10 --max-filesize 3000000 -A "$UA" "$@" "$_u" 2>/dev/null </dev/null); _rc=$?
    _code=${_m%%"$TAB"*}; _r=${_m#*"$TAB"}; _eff=${_r%%"$TAB"*}; _tt=${_r#*"$TAB"}
  else
    while [ "$_n" -gt 0 ]; do set -- "$@" "--header=$1"; shift; _n=$((_n-1)); done
    [ "$_f" = 1 ] || set -- "$@" --max-redirect=0
    wget -"$IPV" -q -S --content-on-error -O "$_b" --timeout=10 --tries=1 -U "$UA" "$@" "$_u" 2>"$_h" </dev/null; _rc=$?
    _code=$(awk '/^ *HTTP\//{c=$2} END{print c+0}' "$_h")
    _eff=$(awk 'tolower($1)=="location:"{l=$2} END{print l}' "$_h"); [ -n "$_eff" ] || _eff=$_u
    [ "$_code" = 0 ] && _code=000
  fi
  case $_code in [0-9][0-9][0-9]) ;; *) _code=000 ;; esac
  _o="$D/rec.$_i.$_k"
  printf '` + mediaMark + `\tr\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$_i" "$_k" "$_code" "$_tt" "$_rc" "$(printf %s "$_eff" | b64)" "$(head -c 8192 "$_h" | b64)" "$(head -c $((_kb*1024)) "$_b" | b64)" >"$_o.tmp" && mv "$_o.tmp" "$_o.done"
  rm -f "$_b" "$_h"
}
flush() { for _ff in "$D"/rec.*.done; do [ -f "$_ff" ] || continue; cat "$_ff"; rm -f "$_ff"; done; }
`

// ipProbe are the endpoints that tell the host's egress address; the second is the fallback.
var mediaIPProbes = []string{"https://www.cloudflare.com/cdn-cgi/trace", "https://one.one.one.one/cdn-cgi/trace"}

// BuildMediaScript returns the probe script for the given rules (ids are already validated) on IP version ipv.
// Everything in it is a constant of this package; nothing the caller passes is spliced in apart from the digit ipv.
func BuildMediaScript(rules []MediaRule, ipv int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "IPV=%d\nUA=%s\n", ipv, shq(mediaUA))
	sb.WriteString(mediaPrologue)
	call := func(id string, q MediaReq) string {
		f := "0"
		if q.Follow {
			f = "1"
		}
		kb := q.BodyKB
		if kb <= 0 {
			kb = 64
		}
		s := "rq " + shq(id) + " " + shq(q.Key) + " " + f + " " + strconv.Itoa(kb) + " " + shq(q.URL)
		for _, h := range q.Headers {
			s += " " + shq(h)
		}
		return s
	}
	// egress address first: when it fails nothing else is tried (no network / no IPv6)
	sb.WriteString(call("_ip", MediaReq{Key: "a", URL: mediaIPProbes[0], Follow: false}) + "\n")
	sb.WriteString("if [ \"$_code\" = 000 ]; then " + call("_ip", MediaReq{Key: "b", URL: mediaIPProbes[1]}) + "; fi\n")
	sb.WriteString("flush\n[ \"$_code\" = 000 ] && exit 0\n")

	type job struct {
		lines []string
		n     int
	}
	sb.WriteString("PIDS=\"\"\n")
	lanes := make([]job, MediaMaxLanes)
	for _, r := range rules {
		best := 0
		for i := range lanes {
			if lanes[i].n < lanes[best].n {
				best = i
			}
		}
		for _, q := range r.Reqs {
			c := call(r.ID, q)
			if r.needsFinalURL() { // wget cannot report the redirect target: those rules are curl-only
				c = `[ "$T" = curl ] && ` + c
			}
			lanes[best].lines = append(lanes[best].lines, c)
			lanes[best].n++
		}
	}
	for i, l := range lanes {
		if len(l.lines) == 0 {
			continue
		}
		_ = i
		fmt.Fprintf(&sb, "( %s ) >/dev/null 2>&1 </dev/null &\nPIDS=\"$PIDS $!\"\n", strings.Join(l.lines, "; "))
	}
	// records are relayed as they complete (one file per record, renamed when whole), so the caller can show progress
	sb.WriteString("while :; do flush; _al=0; for _p in $PIDS; do kill -0 \"$_p\" 2>/dev/null && _al=1; done; [ \"$_al\" = 0 ] && break; sleep 0.2 2>/dev/null || sleep 1; done\nflush\n")
	return sb.String()
}

type mediaEnv struct{ Tool, B64 string }

type mediaOut struct {
	Env  mediaEnv
	Seen bool
	Resp map[string]map[string]MediaResp // id -> key -> response
}

func b64dec(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		b, _ = base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
	}
	return string(b)
}

type mediaRec struct {
	Env     *mediaEnv
	ID, Key string
	Resp    MediaResp
}

// parseMediaLine reads one script line; ok is false for anything that is not a well-formed record.
func parseMediaLine(line string) (rec mediaRec, ok bool) {
	i := strings.Index(line, mediaMark+"\t")
	if i < 0 {
		return rec, false
	}
	f := strings.Split(strings.TrimRight(line[i+len(mediaMark)+1:], "\r"), "\t")
	switch {
	case len(f) == 4 && f[0] == "env":
		return mediaRec{Env: &mediaEnv{Tool: f[1], B64: f[2]}}, true
	case len(f) == 9 && f[0] == "r":
		c, err := strconv.Atoi(f[3])
		if err != nil || c < 100 || c > 599 {
			c = 0
		}
		secs, _ := strconv.ParseFloat(f[4], 64)
		rc, _ := strconv.Atoi(f[5])
		return mediaRec{ID: f[1], Key: f[2], Resp: MediaResp{Code: c, Secs: secs, RC: rc, URL: b64dec(f[6]), Header: b64dec(f[7]), Body: b64dec(f[8])}}, true
	}
	return rec, false
}

// ParseMediaOutput reads the script output. Lines that are malformed are ignored; a response that was cut off is
// simply missing (the rule then sees "no response").
func ParseMediaOutput(out []byte) mediaOut {
	res := mediaOut{Resp: map[string]map[string]MediaResp{}}
	for _, line := range strings.Split(string(out), "\n") {
		rec, ok := parseMediaLine(line)
		switch {
		case !ok:
		case rec.Env != nil:
			res.Env, res.Seen = *rec.Env, true
		default:
			m := res.Resp[rec.ID]
			if m == nil {
				m = map[string]MediaResp{}
				res.Resp[rec.ID] = m
			}
			m[rec.Key] = rec.Resp
		}
	}
	return res
}

func curlErr(rc int) string {
	switch rc {
	case 6:
		return i18n.Tr("域名解析失败")
	case 7:
		return i18n.Tr("连接失败")
	case 28:
		return i18n.Tr("超时")
	case 35, 51, 58, 60:
		return i18n.Tr("TLS 握手失败")
	}
	return ""
}

func skipAll(rules []MediaRule, why string) []MediaItem {
	items := make([]MediaItem, 0, len(rules))
	for _, r := range rules {
		items = append(items, MediaItem{ID: r.ID, Name: r.Name, Group: r.Group, Status: MediaSkipped, Detail: why, Checked: r.Checked})
	}
	return items
}

func selectRules(ids []string) ([]MediaRule, error) {
	all := mediaRules()
	if len(ids) == 0 {
		return all, nil
	}
	by := map[string]MediaRule{}
	var valid []string
	for _, r := range all {
		by[r.ID] = r
		valid = append(valid, r.ID)
	}
	want := map[string]bool{}
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if _, ok := by[id]; !ok {
			return nil, fmt.Errorf("unknown media id %q (valid: %s)", id, strings.Join(valid, ", "))
		}
		want[id] = true
	}
	var out []MediaRule
	for _, r := range all { // display order, no duplicates
		if want[r.ID] {
			out = append(out, r)
		}
	}
	return out, nil
}

func (r *MediaResult) summarize() {
	r.Summary.Unlocked, r.Summary.Partial, r.Summary.Blocked, r.Summary.Failed = 0, 0, 0, 0
	for _, it := range r.Items {
		switch it.Status {
		case MediaUnlocked:
			r.Summary.Unlocked++
		case MediaPartial:
			r.Summary.Partial++
		case MediaBlocked:
			r.Summary.Blocked++
		case MediaFailed:
			r.Summary.Failed++
		}
	}
}

// RunMedia probes the services on the host behind run. The result is not stored (see Tester.Media).
func RunMedia(ctx context.Context, run remote.Runner, fam remote.Family, opt MediaOptions) (MediaResult, error) {
	ipv := opt.IPVersion
	if ipv == 0 {
		ipv = 4
	}
	if ipv != 4 && ipv != 6 {
		return MediaResult{}, fmt.Errorf("ipv must be 4 or 6, got %d", ipv)
	}
	rules, err := selectRules(opt.IDs)
	if err != nil {
		return MediaResult{}, err
	}
	return runMediaRules(ctx, run, fam, rules, ipv, opt.OnItem)
}

// mediaRun collects the records of one probe as they arrive and judges every service as soon as its requests are in.
type mediaRun struct {
	mu     sync.Mutex
	rules  []MediaRule
	ipv    int
	onItem func(MediaItem, int, int)

	env      mediaEnv
	envSeen  bool
	resp     map[string]map[string]MediaResp
	items    map[string]MediaItem
	finished bool // the script ended: judge whatever is there
}

func newMediaRun(rules []MediaRule, ipv int, onItem func(MediaItem, int, int)) *mediaRun {
	return &mediaRun{rules: rules, ipv: ipv, onItem: onItem, resp: map[string]map[string]MediaResp{}, items: map[string]MediaItem{}}
}

// feed takes one line of script output. Records that were seen before are ignored (the final full output is fed again).
func (m *mediaRun) feed(line string) {
	rec, ok := parseMediaLine(line)
	if !ok {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec.Env != nil {
		if !m.envSeen {
			m.env, m.envSeen = *rec.Env, true
		}
		m.advance()
		return
	}
	if m.resp[rec.ID] == nil {
		m.resp[rec.ID] = map[string]MediaResp{}
	}
	if _, dup := m.resp[rec.ID][rec.Key]; dup {
		return
	}
	if m.env.Tool == "curl" && rec.Resp.RC != 0 { // a curl error (timeout while following a redirect, cut-off transfer) means no usable response
		rec.Resp.Code = 0
	}
	m.resp[rec.ID][rec.Key] = rec.Resp
	m.advance()
}

// egress returns the egress probe response, whether the host can reach the network at all.
func (m *mediaRun) egress() (MediaResp, bool) {
	ip := m.resp["_ip"]["a"]
	if ip.Code == 0 {
		ip = m.resp["_ip"]["b"]
	}
	return ip, ip.Code != 0
}

func (m *mediaRun) emit(it MediaItem) {
	if _, dup := m.items[it.ID]; dup {
		return
	}
	m.items[it.ID] = it
	if m.onItem != nil {
		m.onItem(it, len(m.items), len(m.rules))
	}
}

func (m *mediaRun) base(r MediaRule) MediaItem {
	return MediaItem{ID: r.ID, Name: r.Name, Group: r.Group, Checked: r.Checked}
}

// advance judges every service whose requests are all in. Called with the lock held.
func (m *mediaRun) advance() {
	if !m.envSeen || m.env.Tool == "none" || m.env.B64 == "none" {
		return
	}
	ip, ok := m.egress()
	if !ok {
		return
	}
	for _, r := range m.rules {
		if _, done := m.items[r.ID]; done {
			continue
		}
		if m.env.Tool == "wget" && r.needsFinalURL() {
			it := m.base(r)
			it.Status, it.Detail = MediaSkipped, i18n.Tr("需要 curl（wget 无法读取跳转地址）")
			m.emit(it)
			continue
		}
		complete := true
		for _, q := range r.Reqs {
			if _, got := m.resp[r.ID][q.Key]; !got {
				complete = false
			}
		}
		if complete || m.finished {
			m.emit(m.judge(r, ip))
		}
	}
}

func (m *mediaRun) judge(r MediaRule, ip MediaResp) MediaItem {
	it := m.base(r)
	resp := map[string]MediaResp{"ip": ip} // "ip" is the egress probe: rules may compare the page's idea of the country with it
	for k, v := range m.resp[r.ID] {
		resp[k] = v
	}
	var secs float64
	var errTxt string
	for _, q := range r.Reqs {
		p := resp[q.Key]
		secs += p.Secs
		if p.Code == 0 && errTxt == "" {
			errTxt = curlErr(p.RC)
		}
	}
	it.Ms = int(secs*1000 + 0.5)
	it.Status, it.Region, it.Detail = r.Judge(resp)
	if it.Status == MediaFailed {
		it.Diag = MediaDiagText(r, resp)
		if errTxt != "" && it.Detail == i18n.Tr("请求没有得到响应（超时或无法连接）") {
			it.Detail += "：" + errTxt
			if m.ipv == 6 {
				it.Detail += i18n.Tr("（该服务可能不支持 IPv6）")
			}
		}
	}
	return it
}

func (m *mediaRun) skipAll(why string) {
	for _, r := range m.rules {
		it := m.base(r)
		it.Status, it.Detail = MediaSkipped, why
		m.emit(it)
	}
}

// runMediaRules runs the probe and judges the services; with opt.OnItem it reports each one as soon as it is known.
func runMediaRules(ctx context.Context, run remote.Runner, fam remote.Family, rules []MediaRule, ipv int, onItem func(MediaItem, int, int)) (MediaResult, error) {
	res := MediaResult{Version: ipv, At: time.Now()}
	mr := newMediaRun(rules, ipv, onItem)
	finish := func() MediaResult {
		for _, r := range rules {
			res.Items = append(res.Items, mr.items[r.ID])
		}
		res.summarize()
		return res
	}
	if fam == remote.Windows {
		mr.skipAll(i18n.Tr("Windows 主机暂不支持"))
		res.Notes = append(res.Notes, i18n.Tr("Windows 主机暂不支持流媒体解锁探测，已全部跳过"))
		return finish(), nil
	}
	ls := remote.NewLineSplitter(mr.feed)
	out, _, err := run(ctx, remote.Script{Command: "sh -s", Stdin: []byte(BuildMediaScript(rules, ipv))}, func(b []byte) { ls.Write(b) })
	if err != nil {
		if ctx.Err() != nil {
			return res, ErrCancelled
		}
		return res, err
	}
	// the full output is the truth: a runner that does not stream, or a chunk that was lost, is made up for here
	for _, line := range strings.Split(string(out), "\n") {
		mr.feed(line)
	}
	mr.mu.Lock()
	defer mr.mu.Unlock()
	if !mr.envSeen {
		return res, fmt.Errorf("media probe printed no result (is /bin/sh available?)")
	}
	mr.finished = true
	switch {
	case mr.env.Tool == "none":
		mr.skipAll(i18n.Tr("主机没有 curl 或 wget"))
		res.Notes = append(res.Notes, i18n.Tr("主机没有 curl，也没有 GNU wget，已全部跳过"))
		return finish(), nil
	case mr.env.B64 == "none":
		mr.skipAll(i18n.Tr("主机没有 base64 或 openssl"))
		res.Notes = append(res.Notes, i18n.Tr("主机没有 base64，也没有 openssl，已全部跳过"))
		return finish(), nil
	}
	ip, ok := mr.egress()
	if !ok {
		why := i18n.Tr("无法访问外网")
		if ipv == 6 {
			why = i18n.Tr("IPv6 不可用")
		}
		mr.skipAll(why)
		res.Notes = append(res.Notes, why+i18n.Tr("，已全部跳过"))
		return finish(), nil
	}
	mr.advance() // services whose requests never all arrived are judged with what there is
	loc := ""
	for _, ln := range strings.Split(ip.Body, "\n") {
		ln = strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(ln, "ip="):
			res.IP = strings.TrimPrefix(ln, "ip=")
		case strings.HasPrefix(ln, "loc="):
			loc = normRegion(strings.TrimPrefix(ln, "loc="))
		}
	}
	if loc != "" {
		res.Notes = append(res.Notes, fmt.Sprintf(i18n.Tr("出口 IP 归属地（Cloudflare 判定）：%s"), loc))
	}
	if mr.env.Tool == "wget" {
		res.Notes = append(res.Notes, i18n.Tr("主机没有 curl，使用 wget：需要读取跳转地址的项目已跳过"))
	}
	return finish(), nil
}

// Media runs the streaming unlock test on a server and stores the result (kind "media"). A run that executed
// nothing (Windows, no tool, no network) is returned but not stored.
func (t *Tester) Media(ctx context.Context, serverID string, run remote.Runner, fam remote.Family, opt MediaOptions) (MediaResult, error) {
	r, err := RunMedia(ctx, run, fam, opt)
	if err != nil {
		return r, err
	}
	r.At = t.now()
	for _, it := range r.Items {
		if it.Status != MediaSkipped {
			_, err = t.save(ctx, serverID, KindMedia, r)
			return r, err
		}
	}
	return r, nil
}

// MediaSummaryLine is the one-line description of a stored media result for history lists.
func MediaSummaryLine(js string) string {
	var r MediaResult
	if json.Unmarshal([]byte(js), &r) != nil {
		return ""
	}
	return fmt.Sprintf(i18n.Tr("解锁 %d · 部分 %d · 不可用 %d · 失败 %d · IPv%d"), r.Summary.Unlocked, r.Summary.Partial, r.Summary.Blocked, r.Summary.Failed, r.Version)
}

// MediaGroups returns the groups in display order with the items of each (a helper for panels and reports).
func MediaGroups(items []MediaItem) [][]MediaItem {
	order := []string{"video", "music", "ai", "social", "other"}
	var out [][]MediaItem
	for _, g := range order {
		var l []MediaItem
		for _, it := range items {
			if it.Group == g {
				l = append(l, it)
			}
		}
		if len(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}
