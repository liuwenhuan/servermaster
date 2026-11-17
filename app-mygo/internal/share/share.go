// Package share renders test and batch results as Markdown or plain text for sharing (F9).
// The output is pinned by snapshots in shared/testdata/share; both clients must match them exactly.
package share

import (
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"regexp"
	"strconv"
	"strings"
)

// Options select format, content and privacy.
type Options struct {
	Format string `json:"format"` // "md" | "txt"
	// Test report sections.
	Latency bool `json:"latency"`
	Route   bool `json:"route"`
	Speed   bool `json:"speed"`
	Bench   bool `json:"bench"`
	// Batch report output: "fail" (only failed items) | "all" | "none".
	Output string `json:"output"`
	// Privacy.
	HideIP  bool `json:"hide_ip"`  // omit the server's own address
	HideLAN bool `json:"hide_lan"` // drop private-address hops from routes
	Alias   bool `json:"alias"`    // replace server names with 服务器 A, B, …
	Mask    bool `json:"mask"`     // mask IPs and secrets in command output
}

// Server describes the tested server.
type Server struct {
	Alias    string `json:"alias"`
	City     string `json:"city"`
	Provider string `json:"provider"`
	OS       string `json:"os"`
	IP       string `json:"ip"`
}

// Hop is one traceroute hop.
type Hop struct {
	IP       string  `json:"ip"`
	ASN      string  `json:"asn"`
	Location string  `json:"location"`
	Ms       float64 `json:"ms"`
}

// Route is the return path to one carrier.
type Route struct {
	Target  string `json:"target"`  // 上海电信
	Verdict string `json:"verdict"` // one-sentence conclusion
	Hops    []Hop  `json:"hops"`
	Omitted int    `json:"hops_omitted,omitempty"` // trailing no-reply hops left out of Hops
}

// SpeedRow is one speed test node.
type SpeedRow struct {
	Node string  `json:"node"`
	Down float64 `json:"down"`
	Up   float64 `json:"up"`
	Ping float64 `json:"ping"`
}

// TestReport is the input for a single-server test report.
type TestReport struct {
	Server  Server `json:"server"`
	Time    string `json:"time"` // already formatted, e.g. "2026-11-12 10:14（UTC+8）"
	Latency *struct {
		Avg    float64 `json:"avg"`
		Jitter float64 `json:"jitter"`
		Lost   int     `json:"lost"`
		Sent   int     `json:"sent"`
	} `json:"latency"`
	Routes []Route `json:"routes"`
	Speed  *struct {
		Time string     `json:"time"`
		Tool string     `json:"tool"`
		Rows []SpeedRow `json:"rows"`
	} `json:"speed"`
	Bench *struct {
		Time      string `json:"time"`
		CPUSingle int    `json:"cpu_single"`
		CPUMulti  int    `json:"cpu_multi"`
		Disk4K    string `json:"disk_4k"`
		DiskSeq   string `json:"disk_seq"`
	} `json:"bench"`
}

// BatchItem is one server's result in a batch.
type BatchItem struct {
	Alias    string  `json:"alias"`
	OS       string  `json:"os"`
	Status   string  `json:"status"` // ok | failed | skipped | cancelled
	Reboot   bool    `json:"reboot"`
	ExitCode *int    `json:"exit_code"`
	Seconds  float64 `json:"seconds"`
	Output   string  `json:"output"`
	Reason   string  `json:"reason"` // for skipped
}

// BatchReport is the input for a batch report.
type BatchReport struct {
	Title string      `json:"title"` // template name or the command
	Time  string      `json:"time"`
	Items []BatchItem `json:"items"`
}

const tool = "ServerMaster"

func isLAN(ip string) bool {
	return strings.HasPrefix(ip, "10.") || strings.HasPrefix(ip, "192.168.") || strings.HasPrefix(ip, "127.") ||
		regexp.MustCompile(`^172\.(1[6-9]|2[0-9]|3[01])\.`).MatchString(ip) || strings.HasPrefix(ip, "100.64.")
}

func code(c *int) string {
	if c == nil {
		return "—"
	}
	return strconv.Itoa(*c)
}

func secs(s float64) string {
	if s <= 0 {
		return "—"
	}
	return strconv.FormatFloat(s, 'f', 1, 64) + " s"
}

// thousands formats 1182 as 1,182.
func thousands(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	pre := len(s) % 3
	b.WriteString(s[:pre])
	for i := pre; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Test renders a test report.
func Test(r TestReport, o Options) string {
	name := r.Server.Alias
	if o.Alias {
		name = i18n.Tr("服务器 A")
	}
	hops := func(rt Route) []Hop {
		var out []Hop
		for _, h := range rt.Hops {
			if o.HideLAN && isLAN(h.IP) {
				continue
			}
			out = append(out, h)
		}
		return out
	}
	var L []string
	add := func(s ...string) { L = append(L, s...) }
	if o.Format == "md" {
		add("## "+name+i18n.Tr(" 网络测试"), "", i18n.Tr("测试时间：")+r.Time+i18n.Tr("　生成：")+tool, "",
			i18n.Tr("- 位置：")+r.Server.City+" · "+r.Server.Provider, i18n.Tr("- 系统：")+r.Server.OS)
		if !o.HideIP && r.Server.IP != "" {
			add(i18n.Tr("- 地址：") + r.Server.IP)
		}
		if o.Latency && r.Latency != nil {
			add("", i18n.Tr("### 延迟与丢包（本机 → 服务器）"), "", i18n.Tr("| 平均延迟 | 抖动 | 丢包 |"), "|--:|--:|--:|",
				fmt.Sprintf("| %.1f ms | %.1f ms | %d / %d |", r.Latency.Avg, r.Latency.Jitter, r.Latency.Lost, r.Latency.Sent))
		}
		if o.Route && len(r.Routes) > 0 {
			add("", i18n.Tr("### 回程路由"))
			for _, rt := range r.Routes {
				add("", "**"+rt.Target+i18n.Tr("**：")+rt.Verdict, "", i18n.Tr("| # | 地址 | 网络 | 位置 | 延迟 |"), "|--:|---|---|---|--:|")
				for i, h := range hops(rt) {
					add(fmt.Sprintf("| %d | %s | %s | %s | %.2f ms |", i+1, h.IP, h.ASN, h.Location, h.Ms))
				}
				if rt.Omitted > 0 {
					add("", fmt.Sprintf(i18n.Tr("之后 %d 跳无响应，已省略"), rt.Omitted))
				}
			}
		}
		if o.Speed && r.Speed != nil {
			add("", i18n.Tr("### 带宽测速（")+r.Speed.Tool+i18n.Tr("，")+r.Speed.Time+i18n.Tr("）"), "", i18n.Tr("| 节点 | 下载 Mbps | 上传 Mbps | 延迟 ms |"), "|---|--:|--:|--:|")
			for _, x := range r.Speed.Rows {
				add("| " + x.Node + " | " + num(x.Down) + " | " + num(x.Up) + " | " + num(x.Ping) + " |")
			}
		}
		if o.Bench && r.Bench != nil {
			add("", i18n.Tr("### 性能基准（")+r.Bench.Time+i18n.Tr("）"), "", i18n.Tr("| CPU 单核 | CPU 多核 | 磁盘 4K 随机读 | 磁盘顺序写 |"), "|--:|--:|--:|--:|",
				"| "+thousands(r.Bench.CPUSingle)+" | "+thousands(r.Bench.CPUMulti)+" | "+r.Bench.Disk4K+" | "+r.Bench.DiskSeq+" |")
		}
		return strings.Join(L, "\n") + "\n"
	}
	add(name+i18n.Tr(" 网络测试"), i18n.Tr("测试时间 ")+r.Time+" · "+tool, strings.Repeat("=", 56),
		i18n.Tr("位置  ")+r.Server.City+" · "+r.Server.Provider, i18n.Tr("系统  ")+r.Server.OS)
	if !o.HideIP && r.Server.IP != "" {
		add(i18n.Tr("地址  ") + r.Server.IP)
	}
	if o.Latency && r.Latency != nil {
		add("", i18n.Tr("[延迟与丢包] 本机 → 服务器"),
			fmt.Sprintf(i18n.Tr("  平均 %.1f ms    抖动 %.1f ms    丢包 %d/%d"), r.Latency.Avg, r.Latency.Jitter, r.Latency.Lost, r.Latency.Sent))
	}
	if o.Route && len(r.Routes) > 0 {
		add("", i18n.Tr("[回程路由]"))
		for i, rt := range r.Routes {
			if i > 0 {
				add("")
			}
			add("  " + rt.Target + i18n.Tr("：") + rt.Verdict)
			for j, h := range hops(rt) {
				add("  " + Pad(strconv.Itoa(j+1), 3, true) + "  " + Pad(h.IP, 16, false) + Pad(h.ASN, 10, false) +
					Pad(h.Location, 16, false) + Pad(fmt.Sprintf("%.2f ms", h.Ms), 9, true))
			}
			if rt.Omitted > 0 {
				add("  " + fmt.Sprintf(i18n.Tr("之后 %d 跳无响应，已省略"), rt.Omitted))
			}
		}
	}
	if o.Speed && r.Speed != nil {
		add("", i18n.Tr("[带宽测速] ")+r.Speed.Tool+" · "+r.Speed.Time,
			"  "+Pad(i18n.Tr("节点"), 10, false)+Pad(i18n.Tr("下载"), 9, true)+Pad(i18n.Tr("上传"), 9, true)+Pad(i18n.Tr("延迟"), 7, true))
		for _, x := range r.Speed.Rows {
			add("  " + Pad(x.Node, 10, false) + Pad(num(x.Down), 9, true) + Pad(num(x.Up), 9, true) + Pad(num(x.Ping), 7, true))
		}
		add(i18n.Tr("  单位 Mbps / ms"))
	}
	if o.Bench && r.Bench != nil {
		add("", i18n.Tr("[性能基准] ")+r.Bench.Time,
			i18n.Tr("  CPU 单核 ")+thousands(r.Bench.CPUSingle)+i18n.Tr("   CPU 多核 ")+thousands(r.Bench.CPUMulti),
			i18n.Tr("  磁盘 4K 随机读 ")+r.Bench.Disk4K+i18n.Tr("   顺序写 ")+r.Bench.DiskSeq)
	}
	return strings.Join(L, "\n") + "\n"
}

var (
	maskIPRx  = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}\b`)
	maskKeyRx = regexp.MustCompile(`(?i)(password|passwd|token|secret|api_key)(\s*[=:]\s*)\S+`)
)

// MaskOutput hides the last two octets of IPv4 addresses and the values of key=secret pairs.
func MaskOutput(s string) string {
	s = maskIPRx.ReplaceAllString(s, "$1.$2.x.x")
	return maskKeyRx.ReplaceAllString(s, "$1$2••••")
}

func resultText(it BatchItem) string {
	switch it.Status {
	case "ok":
		if it.Reboot {
			return i18n.Tr("成功，需要重启")
		}
		return i18n.Tr("成功")
	case "failed":
		return i18n.Tr("失败")
	case "skipped":
		return i18n.Tr("跳过")
	}
	return i18n.Tr("未完成")
}

// Batch renders a batch report.
func Batch(r BatchReport, o Options) string {
	names := map[int]string{}
	ok, fail := 0, 0
	for i, it := range r.Items {
		names[i] = it.Alias
		if o.Alias {
			names[i] = i18n.Tr("服务器 ") + string(rune('A'+i))
		}
		switch it.Status {
		case "ok":
			ok++
		case "failed":
			fail++
		}
	}
	var withOut []int
	for i, it := range r.Items {
		if o.Output == "all" || (o.Output == "fail" && it.Status == "failed") {
			if strings.TrimSpace(it.Output) != "" {
				withOut = append(withOut, i)
			}
		}
	}
	lines := func(s string) []string {
		s = strings.TrimRight(s, "\n")
		if o.Mask {
			s = MaskOutput(s)
		}
		return strings.Split(s, "\n")
	}
	var L []string
	add := func(s ...string) { L = append(L, s...) }
	summary := fmt.Sprintf(i18n.Tr("%d 台 · %d 成功 · %d 失败"), len(r.Items), ok, fail)
	if o.Format == "md" {
		add(i18n.Tr("## 批量执行：")+r.Title, "", i18n.Tr("时间：")+r.Time+i18n.Tr("　")+summary+i18n.Tr("　生成：")+tool, "",
			i18n.Tr("| 服务器 | 系统 | 结果 | 退出码 | 用时 |"), "|---|---|---|--:|--:|")
		for i, it := range r.Items {
			add("| " + names[i] + " | " + it.OS + " | " + resultText(it) + " | " + code(it.ExitCode) + " | " + secs(it.Seconds) + " |")
		}
		if len(withOut) > 0 {
			h := i18n.Tr("### 输出")
			if o.Output == "fail" {
				h = i18n.Tr("### 失败的输出")
			}
			add("", h)
			for _, i := range withOut {
				add("", "**"+names[i]+"**", "", "```")
				add(lines(r.Items[i].Output)...)
				add("```")
			}
		}
		return strings.Join(L, "\n") + "\n"
	}
	add(i18n.Tr("批量执行：")+r.Title, i18n.Tr("时间 ")+r.Time+" · "+summary+" · "+tool, strings.Repeat("=", 56),
		Pad(i18n.Tr("服务器"), 16, false)+Pad(i18n.Tr("结果"), 16, false)+Pad(i18n.Tr("退出码"), 8, true)+Pad(i18n.Tr("用时"), 9, true))
	for i, it := range r.Items {
		add(Pad(names[i], 16, false) + Pad(resultText(it), 16, false) + Pad(code(it.ExitCode), 8, true) + Pad(secs(it.Seconds), 9, true))
	}
	for _, i := range withOut {
		add("", "--- "+names[i]+" ---")
		add(lines(r.Items[i].Output)...)
	}
	return strings.Join(L, "\n") + "\n"
}

// Width is the display width in a monospace font: East Asian wide and fullwidth characters count 2.
func Width(s string) int {
	w := 0
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) int {
	switch {
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0x303E, r >= 0x3041 && r <= 0x33FF,
		r >= 0x3400 && r <= 0x4DBF, r >= 0x4E00 && r <= 0x9FFF, r >= 0xA000 && r <= 0xA4CF,
		r >= 0xAC00 && r <= 0xD7A3, r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE4F,
		r >= 0xFF00 && r <= 0xFF60, r >= 0xFFE0 && r <= 0xFFE6:
		return 2
	}
	return 1
}

// Pad pads s with spaces to display width n (on the left when right is true).
func Pad(s string, n int, right bool) string {
	sp := strings.Repeat(" ", max(0, n-Width(s)))
	if right {
		return sp + s
	}
	return s + sp
}
