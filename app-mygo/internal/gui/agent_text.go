package gui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// The sentences of the history are written here from the structured detail of each event (contract section 4); the
// English summary the host wrote is only a tooltip.

type evNet struct {
	Started   int64             `json:"started"`
	Targets   map[string]string `json:"targets"`
	Tool      string            `json:"tool"`
	DurationS int64             `json:"duration_s"`
}

type evHop struct {
	N   int      `json:"n"`
	IP  string   `json:"ip"`
	RTT *float64 `json:"rtt"`
}

type evChange struct {
	Hop  int    `json:"hop"`
	From string `json:"from"`
	To   string `json:"to"`
}

type evRoute struct {
	Hops       []evHop    `json:"hops"`
	Reached    *bool      `json:"reached"`
	Old        []evHop    `json:"old"`
	OldReached *bool      `json:"old_reached"`
	Changes    []evChange `json:"changes"`
	OldLen     int        `json:"old_len"`
	NewLen     int        `json:"new_len"`
	Flaps      int        `json:"flaps"`
	Tool       string     `json:"tool"`
}

type evThreshold struct {
	Value     float64 `json:"value"`
	Threshold float64 `json:"threshold"`
	Peak      float64 `json:"peak"`
	DurationS int64   `json:"duration_s"`
}

type evBoot struct {
	PrevUptimeS int64 `json:"prev_uptime_s"`
	GapS        int64 `json:"gap_s"`
	Unclean     bool  `json:"unclean"`
}

type evStart struct {
	Version   int    `json:"version"`
	Scheduler string `json:"scheduler"`
}

type evMissing struct {
	Missing string `json:"missing"`
}

func detailOf(e agent.Event, v any) bool {
	if len(e.Detail) == 0 || string(e.Detail) == "null" {
		return false
	}
	return json.Unmarshal(e.Detail, v) == nil
}

// humanDur is a duration in the two coarsest units: "2 小时 5 分钟", "3 天 4 小时", "40 秒".
func humanDur(sec int64) string {
	if sec < 0 {
		sec = 0
	}
	d := time.Duration(sec) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf(tr("%d 秒"), sec)
	case d < time.Hour:
		m, s := int(d.Minutes()), int(d.Seconds())%60
		if m < 5 && s > 0 {
			return fmt.Sprintf(tr("%d 分 %d 秒"), m, s)
		}
		return fmt.Sprintf(tr("%d 分钟"), m)
	case d < 48*time.Hour:
		h, m := int(d.Hours()), int(d.Minutes())%60
		if m == 0 {
			return fmt.Sprintf(tr("%d 小时"), h)
		}
		return fmt.Sprintf(tr("%d 小时 %d 分钟"), h, m)
	}
	days, h := int(d.Hours())/24, int(d.Hours())%24
	if h == 0 {
		return fmt.Sprintf(tr("%d 天"), days)
	}
	return fmt.Sprintf(tr("%d 天 %d 小时"), days, h)
}

// metricName is the name of what a threshold event watches (its target).
func metricName(t string) string {
	switch t {
	case "cpu":
		return "CPU"
	case "mem":
		return tr("内存")
	case "disk":
		return tr("磁盘")
	case "load":
		return tr("负载")
	}
	return t
}

func metricUnit(t string) string {
	if t == "load" {
		return ""
	}
	return "%"
}

func fmtMetric(t string, v float64) string {
	if t == "load" {
		return fmt.Sprintf("%.2f", v)
	}
	return fmt.Sprintf("%.0f%%", v)
}

// failReason says why a target did not answer.
func failReason(r string) string {
	switch r {
	case "timeout":
		return tr("超时，没有回应")
	case "refused":
		return tr("拒绝连接")
	case "dns_fail":
		return tr("域名解析失败")
	case "unreachable":
		return tr("网络不可达")
	}
	if r == "" {
		return tr("不通")
	}
	return r
}

// eventFilters are the kinds each filter chip of the history stands for.
var (
	kindsAlert   = []string{agent.EvThresholdStart, agent.EvThresholdEnd}
	kindsNet     = []string{agent.EvNetDown, agent.EvNetUp, agent.EvTargetDown, agent.EvTargetUp}
	kindsRoute   = []string{agent.EvRouteChange, agent.EvRouteBaseline}
	kindsClosing = []string{agent.EvNetUp, agent.EvTargetUp, agent.EvThresholdEnd}
)

// eventTitle is the one-line sentence of an event.
func eventTitle(e agent.Event, end *agent.Event) string {
	switch e.Kind {
	case agent.EvNetDown:
		var d evNet
		detailOf(e, &d)
		if n := len(d.Targets); n > 0 {
			return fmt.Sprintf(tr("互联网中断（%d 个检查目标都不通）"), n)
		}
		return tr("互联网中断")
	case agent.EvNetUp:
		var d evNet
		if detailOf(e, &d) && d.DurationS > 0 {
			return fmt.Sprintf(tr("互联网恢复（中断了 %s）"), humanDur(d.DurationS))
		}
		return tr("互联网恢复")
	case agent.EvTargetDown:
		return fmt.Sprintf(tr("目标 %s 不通"), e.Target)
	case agent.EvTargetUp:
		var d evNet
		if detailOf(e, &d) && d.DurationS > 0 {
			return fmt.Sprintf(tr("目标 %s 恢复（不通了 %s）"), e.Target, humanDur(d.DurationS))
		}
		return fmt.Sprintf(tr("目标 %s 恢复"), e.Target)
	case agent.EvRouteBaseline:
		var d evRoute
		detailOf(e, &d)
		return fmt.Sprintf(tr("记录了到 %s 的初始路径（%d 跳）"), e.Target, len(d.Hops))
	case agent.EvRouteChange:
		var d evRoute
		detailOf(e, &d)
		if d.Flaps >= 3 {
			return fmt.Sprintf(tr("到 %s 的路径在两条路径间摆动了 %d 次"), e.Target, d.Flaps)
		}
		o, n := d.OldLen, d.NewLen
		if o == 0 {
			o = len(d.Old)
		}
		if n == 0 {
			n = len(d.Hops)
		}
		if o > 0 && n > 0 && o != n {
			return fmt.Sprintf(tr("到 %s 的路径变了（%d 跳 → %d 跳）"), e.Target, o, n)
		}
		return fmt.Sprintf(tr("到 %s 的路径变了"), e.Target)
	case agent.EvThresholdStart:
		var d evThreshold
		detailOf(e, &d)
		s := fmt.Sprintf(tr("%s 超过 %s"), metricName(e.Target), fmtMetric(e.Target, d.Threshold))
		if d.Value > 0 {
			s += fmt.Sprintf(tr("（达到 %s）"), fmtMetric(e.Target, d.Value))
		}
		return s
	case agent.EvThresholdEnd:
		var d evThreshold
		detailOf(e, &d)
		s := fmt.Sprintf(tr("%s 回落"), metricName(e.Target))
		if d.Peak > 0 && d.DurationS > 0 {
			s += fmt.Sprintf(tr("（峰值 %s，持续 %s）"), fmtMetric(e.Target, d.Peak), humanDur(d.DurationS))
		}
		return s
	case agent.EvBoot:
		var d evBoot
		if detailOf(e, &d) && d.Unclean {
			return tr("主机重启（疑似异常重启）")
		}
		return tr("主机重启")
	case agent.EvAgentStart:
		var d evStart
		if detailOf(e, &d) && d.Version > 0 {
			return fmt.Sprintf(tr("主机监控服务启动（版本 %d）"), d.Version)
		}
		return tr("主机监控服务启动")
	case agent.EvNetToolMissing:
		var d evMissing
		if detailOf(e, &d) && d.Missing != "" {
			return fmt.Sprintf(tr("缺少探测工具：%s，联网检查没有运行"), d.Missing)
		}
		return tr("缺少探测工具，联网检查没有运行")
	}
	return e.Kind
}

// eventDuration is how long what the event started lasted, when it is known ("" otherwise): the paired closing event.
func eventDuration(e agent.Event, end *agent.Event) string {
	switch e.Kind {
	case agent.EvNetDown, agent.EvTargetDown, agent.EvThresholdStart:
		if end == nil {
			return tr("尚未恢复")
		}
		var d evNet
		if detailOf(*end, &d) && d.DurationS > 0 {
			return humanDur(d.DurationS)
		}
		var t evThreshold
		if detailOf(*end, &t) && t.DurationS > 0 {
			return humanDur(t.DurationS)
		}
		return humanDur(int64(end.TS.Sub(e.TS).Seconds()))
	}
	return ""
}

// pairEvents finds, for every opening event (outage, threshold), the event that closed it: the first closing event of
// the same target at or after it (in the same second counts, the contract allows several per second).
func pairEvents(shown, closing []agent.Event) map[string]*agent.Event {
	sort.SliceStable(closing, func(i, j int) bool { return closing[i].TS.Before(closing[j].TS) }) // oldest first
	out := map[string]*agent.Event{}
	taken := map[int]bool{}
	open := append([]agent.Event(nil), shown...)
	sort.SliceStable(open, func(i, j int) bool { return open[i].TS.Before(open[j].TS) })
	for _, e := range open {
		var want string
		switch e.Kind {
		case agent.EvNetDown:
			want = agent.EvNetUp
		case agent.EvTargetDown:
			want = agent.EvTargetUp
		case agent.EvThresholdStart:
			want = agent.EvThresholdEnd
		default:
			continue
		}
		for i := range closing {
			x := closing[i]
			if taken[i] || x.Kind != want || x.Target != e.Target || x.TS.Before(e.TS) {
				continue
			}
			taken[i] = true
			out[eventKey(e)] = &closing[i]
			break
		}
	}
	return out
}

func eventKey(e agent.Event) string {
	return fmt.Sprintf("%d|%s|%s", e.TS.Unix(), e.Kind, e.Target)
}

// ---- routes ----

// hopChanged is whether two hops differ: both known and not the same address ("*" matches anything; a hop that is
// missing on one side (the other path is longer) counts as changed).
func hopChanged(o, n *evHop) bool {
	switch {
	case o == nil && n == nil:
		return false
	case o == nil || n == nil:
		return true
	case o.IP == "*" || n.IP == "*" || o.IP == "" || n.IP == "":
		return false
	}
	return o.IP != n.IP
}

// hopAt is the hop with number n (1-based), nil when the path is shorter.
func hopAt(h []evHop, n int) *evHop {
	if n >= 1 && n <= len(h) && h[n-1].N == n {
		return &h[n-1]
	}
	for i := range h {
		if h[i].N == n {
			return &h[i]
		}
	}
	return nil
}

// diffHops lists the hops that differ between two paths (used when the event carries no list of changes).
func diffHops(old, nw []evHop) []evChange {
	var out []evChange
	n := max(len(old), len(nw))
	for i := 1; i <= n; i++ {
		o, x := hopAt(old, i), hopAt(nw, i)
		if hopChanged(o, x) {
			ch := evChange{Hop: i}
			if o != nil {
				ch.From = o.IP
			}
			if x != nil {
				ch.To = x.IP
			}
			out = append(out, ch)
		}
	}
	return out
}

func hopIPText(ip string) string {
	if ip == "" {
		return "—"
	}
	if ip == "*" {
		return tr("无响应")
	}
	return ip
}

// routeExplanation is the paragraph under the hop table: which hops changed, the hop count, whether the target is
// reached, whether the route is flapping.
func routeExplanation(d evRoute) string {
	changes := d.Changes
	if len(changes) == 0 {
		changes = diffHops(d.Old, d.Hops)
	}
	var parts []string
	if len(changes) > 0 {
		var hops []string
		for _, c := range changes {
			hops = append(hops, fmt.Sprint(c.Hop))
		}
		first := changes
		if len(first) > 3 {
			first = first[:3]
		}
		var det []string
		for _, c := range first {
			det = append(det, fmt.Sprintf(tr("第 %d 跳 %s → %s"), c.Hop, hopIPText(c.From), hopIPText(c.To)))
		}
		s := strings.Join(det, "；")
		if len(changes) > 3 {
			s += fmt.Sprintf(tr("；等共 %d 跳不同"), len(changes))
		}
		parts = append(parts, s)
	} else {
		parts = append(parts, tr("经过的节点没有明显不同（只有部分跳从无响应变成有响应）"))
	}
	o, n := d.OldLen, d.NewLen
	if o == 0 {
		o = len(d.Old)
	}
	if n == 0 {
		n = len(d.Hops)
	}
	switch {
	case o > 0 && n > 0 && o != n:
		parts = append(parts, fmt.Sprintf(tr("跳数 %d → %d"), o, n))
	case n > 0:
		parts = append(parts, fmt.Sprintf(tr("跳数不变（%d 跳）"), n))
	}
	if d.Reached != nil {
		switch {
		case !*d.Reached:
			parts = append(parts, tr("目标现在无法到达"))
		case d.OldReached != nil && !*d.OldReached:
			parts = append(parts, tr("目标恢复可达"))
		default:
			parts = append(parts, tr("目标仍可达"))
		}
	}
	s := strings.Join(parts, "；") + "。"
	if d.Flaps >= 3 {
		s += " " + fmt.Sprintf(tr("这条线路在两条路径间来回摆动了 %d 次，已合并成一条记录。"), d.Flaps)
	}
	return s
}

// schedulerName: how the host runs the service.
func schedulerName(s string) string {
	switch s {
	case "systemd":
		return tr("systemd 定时器")
	case "cron":
		return "cron"
	case "task":
		return tr("Windows 计划任务")
	}
	return s
}
