package gui

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/assistant"
)

// The assistant's tool calls as they run (spec/design/ai-running.md): a row with a readable title, a running indicator,
// a live timer and, for several servers, how many are done; opened, the full command and each server's output as it
// arrives. A command that streams output opens by itself and closes again when it ends; a row the user opened or
// closed stays as the user left it.

// aiLive is what a tool row knows while its call runs in this session (not saved).
type aiLive struct {
	started  time.Time // when it began to run; zero while it waits for the user's approval
	ended    time.Time
	waiting  bool // a confirmation card waits for the user
	hosts    []*aiHost
	sel      string // the server tab the user picked ("" follows the output)
	recent   string // the server that wrote last
	step     *assistant.StepLive
	autoOpen bool   // opened by itself: closes by itself when the call ends
	touched  bool   // the user opened or closed it: no more automatic opening or closing
	confirm  *aiMsg // the confirmation card of this call
}

// aiHost is one server of a running call.
type aiHost struct {
	name, state string
	exit        int
	hasExit     bool
	err         string
	out         liveBuf
}

func (h *aiHost) final() bool {
	switch h.state {
	case "ok", "failed", "cancelled", "skipped":
		return true
	}
	return false
}

// liveBuf keeps a server's output for the screen: the first liveHeadMax bytes and the last liveTailMax.
type liveBuf struct {
	head, tail string
	split, cut bool
}

const (
	liveHeadMax = 2 << 10
	liveTailMax = 30 << 10
)

func (b *liveBuf) write(s string) {
	if !b.split {
		if len(b.head)+len(s) <= liveHeadMax+liveTailMax {
			b.head += s
			return
		}
		all := b.head + s
		n := liveHeadMax
		for n > 0 && all[n]&0xC0 == 0x80 { // not in the middle of a character
			n--
		}
		b.head, b.tail, b.split = all[:n], all[n:], true
	} else {
		b.tail += s
	}
	if len(b.tail) > liveTailMax {
		b.tail, b.cut = tailText(b.tail, liveTailMax), true
	}
}

func (b *liveBuf) reset() { *b = liveBuf{} }

func (b *liveBuf) String() string {
	if !b.cut {
		return b.head + b.tail
	}
	return b.head + tr("\n… 中间省略 …\n") + b.tail
}

func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for i := 0; i < len(s) && i < 4; i++ {
		if s[i]&0xC0 != 0x80 {
			return s[i:]
		}
	}
	return s
}

// clock is the time the panel goes by (tests set nowFn).
func (p *aiPanel) clock() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

// ---- events

// findTool is the row of a tool call: by its id, else the latest unfinished row of that tool.
func (p *aiPanel) findTool(call, name string) *aiMsg {
	for i := len(p.msgs) - 1; i >= 0; i-- {
		m := p.msgs[i]
		if m.kind != aiTool || m.done {
			continue
		}
		if call != "" && m.call == call || call == "" && m.name == name {
			return m
		}
	}
	return nil
}

func (p *aiPanel) toolStarted(ev assistant.Event) {
	p.msgs = append(p.msgs, &aiMsg{kind: aiTool, name: ev.Name, args: ev.Args, call: ev.Call, live: &aiLive{started: p.clock()}})
}

// toolProgress applies the servers' state and output of a running call.
func (p *aiPanel) toolProgress(ev assistant.Event) {
	m := p.findTool(ev.Call, ev.Name)
	if m == nil || m.live == nil || m.state == "stopped" {
		return
	}
	lv := m.live
	if lv.started.IsZero() {
		lv.started, lv.waiting = p.clock(), false
	}
	if ev.Step != nil {
		lv.step = ev.Step
	}
	for _, h := range ev.Hosts {
		var x *aiHost
		for _, o := range lv.hosts {
			if o.name == h.Server {
				x = o
			}
		}
		if x == nil {
			x = &aiHost{name: h.Server, state: "queued"}
			lv.hosts = append(lv.hosts, x)
		}
		if h.Replace {
			x.out.reset()
		}
		if h.Output != "" {
			x.out.write(h.Output)
			lv.recent = x.name
			if !m.open && !lv.touched && !lv.autoOpen {
				m.open, lv.autoOpen = true, true // a command that writes output shows it while it runs
			}
		}
		if h.State != "" {
			x.state, x.exit, x.hasExit, x.err = h.State, h.ExitCode, h.HasExit, h.Err
		}
	}
}

// toolResult ends a row: the summary, the time it took, and the confirmation card says how it went.
func (p *aiPanel) toolResult(ev assistant.Event) bool {
	m := p.findTool(ev.Call, ev.Name)
	if m == nil {
		return false
	}
	m.done, m.summary, m.isErr, m.redacted = true, ev.Summary, ev.IsError, ev.Redacted
	lv := m.live
	if lv == nil {
		m.open = ev.IsError
		return true
	}
	lv.waiting = false
	for _, h := range lv.hosts {
		if h.state == "failed" {
			m.hostFail = true
		}
	}
	if m.state != "stopped" {
		p.endTool(m)
	}
	failed := m.isErr || m.hostFail
	if !lv.touched {
		switch {
		case failed && ev.ErrCode != assistant.CodeDenied:
			m.open = true // an error stays in view
		case lv.autoOpen:
			m.open = false
		}
	}
	if c := lv.confirm; c != nil && c.state == "approved" && m.state != "stopped" {
		c.state, c.elapsed = "ran", m.elapsed
		if failed {
			c.state = "runfail"
		}
	}
	return true
}

// endTool stops the timer of a row.
func (p *aiPanel) endTool(m *aiMsg) {
	lv := m.live
	if lv == nil || !lv.ended.IsZero() {
		return
	}
	lv.ended = p.clock()
	if !lv.started.IsZero() {
		m.elapsed = lv.ended.Sub(lv.started)
	}
}

// toolConfirm ties a confirmation card to the row of its call: the row waits, and its timer starts at the approval.
func (p *aiPanel) toolConfirm(ev assistant.Event, card *aiMsg) {
	m := p.findTool(ev.Call, "")
	if m == nil && ev.Call == "" {
		for i := len(p.msgs) - 1; i >= 0; i-- {
			if x := p.msgs[i]; x.kind == aiTool && !x.done {
				m = x
				break
			}
		}
	}
	if m == nil {
		return
	}
	m.manual = true
	card.tool = m
	if m.live != nil {
		m.live.waiting, m.live.started, m.live.confirm = true, time.Time{}, card
	}
}

// toolApproved starts the timer of the card's call.
func (p *aiPanel) toolApproved(card *aiMsg) {
	if m := card.tool; m != nil && m.live != nil && m.live.waiting {
		m.live.waiting, m.live.started = false, p.clock()
	}
}

// stopTools marks what is still running as stopped (the user pressed stop, or the turn ended without its result).
func (p *aiPanel) stopTools() {
	for _, m := range p.msgs {
		if m.kind != aiTool || m.done || m.state == "stopped" {
			continue
		}
		m.state = "stopped"
		p.endTool(m)
		if m.live != nil {
			m.live.waiting = false
			if c := m.live.confirm; c != nil && c.state == "approved" {
				c.state, c.elapsed = "stopped", m.elapsed
			}
		}
	}
}

// ---- what a row shows

// toolPhase is the state of a row: waiting running ok failed stopped.
func toolPhase(m *aiMsg) string {
	switch {
	case m.state == "stopped":
		return "stopped"
	case !m.done && m.live != nil && m.live.waiting:
		return "waiting"
	case !m.done:
		return "running"
	case m.isErr || m.hostFail:
		return "failed"
	}
	return "ok"
}

// toolElapsed is how long the call has run (still running: until now).
func (p *aiPanel) toolElapsed(m *aiMsg) time.Duration {
	lv := m.live
	if lv == nil || lv.started.IsZero() {
		return m.elapsed
	}
	end := lv.ended
	if end.IsZero() {
		end = p.clock()
	}
	return max(end.Sub(lv.started), 0)
}

// fmtElapsed is "8s", "1m05s", "1h02m".
func fmtElapsed(d time.Duration) string {
	s := int(d / time.Second)
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm%02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh%02dm", s/3600, s/60%60)
}

// toolArgs is what a row needs from the call's arguments.
type toolArgs struct {
	Servers  []string       `json:"servers"`
	Command  string         `json:"command"`
	Template string         `json:"template"`
	Kind     string         `json:"kind"`
	Text     string         `json:"text"`
	Op       string         `json:"op"`
	Action   string         `json:"action"`
	Params   map[string]any `json:"params"`
}

func parseToolArgs(raw string) toolArgs {
	var a toolArgs
	_ = json.Unmarshal([]byte(raw), &a)
	return a
}

// toolTitle is the readable title of a row: a verb (it says whether it runs), what (a command, monospaced) and where.
func (p *aiPanel) toolTitle(m *aiMsg) (verb, what string, mono bool, where string) {
	a := parseToolArgs(m.args)
	ph := toolPhase(m)
	run := ph == "running" || ph == "waiting"
	pick := func(running, done string) string {
		if ph == "waiting" {
			return tr("等待确认")
		}
		if run {
			return running
		}
		return done
	}
	switch len(a.Servers) {
	case 0:
		where = p.server
	case 1:
		where = a.Servers[0]
	default:
		where = fmt.Sprintf(tr("%d 台"), len(a.Servers))
	}
	switch m.name {
	case "run_command":
		return pick(tr("正在执行"), tr("执行了")), oneLineGUI(a.Command, 300), true, where
	case "run_template":
		return pick(tr("正在运行模板"), tr("运行了模板")), a.Template, true, where
	case "get_status":
		return pick(tr("正在读取状态"), tr("读取了状态")), "", false, where
	case "get_traffic":
		return pick(tr("正在读取流量"), tr("读取了流量")), "", false, where
	case "get_billing":
		return pick(tr("正在读取费用"), tr("读取了费用")), "", false, where
	case "list_servers":
		return pick(tr("正在列出服务器"), tr("列出了服务器")), "", false, ""
	case "run_test":
		return pick(tr("正在测试"), tr("测试了")), testKindLabel(a.Kind), false, where
	case "terminal_type":
		return pick(tr("正在输入到终端"), tr("输入到了终端")), oneLineGUI(a.Text, 200), true, ""
	case "terminal_read":
		return pick(tr("正在读取终端"), tr("读取了终端")), "", false, ""
	case "list_actions":
		return pick(tr("正在查看能做的操作"), tr("查看了能做的操作")), "", false, ""
	case "describe_action":
		return pick(tr("正在查看操作说明"), tr("查看了操作说明")), a.Action, true, ""
	case "ask_secret":
		return pick(tr("正在请你输入密码"), tr("请你输入了密码")), "", false, ""
	}
	if a.Command != "" {
		return pick(tr("正在执行"), tr("执行了")), oneLineGUI(a.Command, 300), true, where
	}
	op := m.name
	if a.Op != "" {
		op += "." + a.Op
	}
	return pick(tr("正在调用"), tr("调用了")), op, true, where
}

func testKindLabel(k string) string {
	switch k {
	case "latency":
		return tr("延迟")
	case "route":
		return tr("路由")
	case "speed":
		return tr("带宽测速")
	case "bench":
		return tr("性能基准")
	}
	return k
}

// runIndicator is the running mark: the spinner, or a still ring when the desktop asks for less motion.
func runIndicator(c *ui.Context, tk *Tokens) {
	if c.Preferences().ReduceMotion {
		ui.Box(c.Key("still")).Size(11, 11).Margin(1).Radius(6).Border(2, tk.Accent).Shrink(0)
		return
	}
	ui.Spinner(c).Size(13, 13)
}

// aiTool is a tool call: the row, and what it holds when opened.
func (a *App) aiTool(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	ph := toolPhase(m)
	border := tk.Line
	if ph == "running" {
		border = tk.Accent.Alpha(0.45)
	}
	el := p.toolElapsed(m)
	if ph == "running" {
		c.After(time.Second - el%time.Second + time.Millisecond) // the timer moves once a second, not every frame
	}
	auto := m.autoLv == "medium" // approved by the conversation's level (ai-composer.md: amber bar and pill)
	ui.Column(c).Radius(8).Border(1, border).Clip().Children(func() {
		if auto {
			ui.Box(c.Key("autobar")).Absolute().Left(0).Top(0).Bottom(0).Width(2).Background(tk.Warn)
		}
		h := ui.ButtonBase(c.Key("head")).Padding(6, 9).Row().AlignItems(ui.Center).Gap(7).Cursor(ui.CursorPointer).Label(m.name)
		if h.Hovered() {
			h.Background(tk.Sunken.Alpha(0.6))
		}
		h.Children(func() {
			switch ph {
			case "running":
				runIndicator(c, tk)
			case "waiting":
				ui.Icon(c, iShield).FontSize(13).TextColor(tk.Warn)
			case "stopped":
				ui.Icon(c, iStop).FontSize(13).TextColor(tk.Muted)
			case "failed":
				ui.Icon(c, iX).FontSize(13).TextColor(tk.Bad)
			default:
				ui.Icon(c, iCheck).FontSize(13).TextColor(tk.OK)
			}
			verb, what, mono, where := p.toolTitle(m)
			vcol := tk.Fg
			if ph != "running" && ph != "waiting" {
				vcol = tk.Muted
			}
			ui.Text(c, verb).FontSize(12).FontWeight(600).TextColor(vcol).SingleLine().Shrink(0)
			if what != "" {
				// The command gets three parts of the room to the host's one: on a narrow panel a long host name must not
				// squeeze the command down to "…".
				t := ui.Text(c, what).FontSize(11.5).SingleLine().Grow(3).Basis(0).MinWidth(0)
				if mono {
					t.Font(fontMono)
				}
			}
			// On a narrow panel (the design's 380 breakpoint) a command's host is left to the header's scope chip: there
			// is no room for both, and a host squeezed down to "…" says nothing.
			if where != "" && what != "" && p.comp.width > 0 && p.comp.width < 380 && p.scope.Kind == 1 {
				where = ""
			}
			if where != "" {
				w := ui.Text(c, "· "+where).FontSize(11.5).TextColor(tk.Muted).SingleLine().MinWidth(0)
				if what == "" {
					w.Grow(1).Basis(0)
				} else {
					w.Grow(1).Basis(0).MaxWidth(150)
				}
			} else if what == "" {
				ui.Spacer(c)
			}
			if done, total := p.toolCount(m); total > 1 {
				ui.Textf(c, tr("%d/%d 台完成"), done, total).FontSize(11).FontFeatures("tnum").TextColor(tk.Muted).SingleLine().Shrink(0)
			} else if st := m.liveStep(); st != nil && st.Total > 0 && ph == "running" {
				ui.Textf(c, "%d/%d", st.Done, st.Total).FontSize(11).FontFeatures("tnum").TextColor(tk.Muted).Shrink(0)
			}
			if el > 0 || ph == "running" {
				ui.Text(c, fmtElapsed(el)).FontSize(11).FontFeatures("tnum").TextColor(tk.Faint).SingleLine().Shrink(0)
			}
			switch {
			case ph == "stopped":
				pillLabel(c, tr("已停止"), tk.Muted, tk.Sunken)
			case ph == "failed":
				pillLabel(c, tr("失败"), tk.Bad, tk.BadWeak)
			case auto && p.comp.width > 0 && p.comp.width < 380: // narrow (as the design's mock): the bar and a bolt
				ui.Icon(c, iBoltF).FontSize(12).TextColor(tk.Warn).Shrink(0).Tooltip(tr("中风险 · 本对话自动")).Label(tr("中风险 · 本对话自动"))
			case auto:
				pillLabel(c, tr("中风险 · 本对话自动"), tk.Warn, tk.WarnWeak)
			case ph == "running" || ph == "waiting":
			case m.manual:
				pillLabel(c, tr("已确认"), tk.Warn, tk.WarnWeak)
			default:
				pillLabel(c, tr("只读 · 自动"), tk.Muted, tk.Sunken)
			}
			ic := iChev
			if m.open {
				ic = iDown
			}
			ui.Icon(c, ic).FontSize(12).TextColor(tk.Faint).Shrink(0)
		})
		if h.Clicked() {
			m.open = !m.open
			if m.live != nil {
				m.live.touched, m.live.autoOpen = true, false
			}
		}
		if m.open {
			a.aiToolBody(c, tk, p, m, ph)
		}
	})
}

func (m *aiMsg) liveStep() *assistant.StepLive {
	if m.live == nil {
		return nil
	}
	return m.live.step
}

// toolCount is how many of the call's servers are done, of how many.
func (p *aiPanel) toolCount(m *aiMsg) (done, total int) {
	if m.live == nil {
		return 0, 0
	}
	for _, h := range m.live.hosts {
		total++
		if h.final() {
			done++
		}
	}
	return done, total
}

// aiToolBody is the opened row: the command, the servers, their output, the result.
func (a *App) aiToolBody(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg, ph string) {
	ui.Column(c.Key("body")).Padding(8, 10).Background(tk.Sunken.Alpha(0.5)).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Gap(6).Children(func() {
		args := parseToolArgs(m.args)
		switch {
		case args.Command != "":
			ui.Text(c, args.Command).Font(fontMono).FontSize(11.5).Selectable()
		case m.args != "" && m.args != "{}":
			ui.Text(c, m.args).Font(fontMono).FontSize(11).TextColor(tk.Muted).Selectable()
		}
		if len(args.Servers) > 1 {
			ui.Text(c, tr("目标：")+strings.Join(args.Servers, tr("、"))).FontSize(11.5).TextColor(tk.Muted).Selectable()
		}
		if lv := m.live; lv != nil {
			if st := lv.step; st != nil && st.Item != "" && ph == "running" {
				ui.Text(c, st.Item).FontSize(11.5).TextColor(tk.Muted).SingleLine()
			}
			a.aiToolOutput(c, tk, m, ph)
		}
		if m.summary != "" {
			ui.Text(c, m.summary).Font(fontMono).FontSize(11.5).Selectable()
		}
		if m.redacted > 0 {
			ui.Text(c, fmt.Sprintf(tr("回传给模型前替换了 %d 处"), m.redacted)).FontSize(11).TextColor(tk.Faint)
		}
		// the open row ends with its own "收起", so a long output is closed where reading it ends
		l := ui.ButtonBase(c.Key("fold")).Padding(2, 0).Row().Gap(4).AlignItems(ui.Center).AlignSelf(ui.Start).Cursor(ui.CursorPointer).Label(tr("收起详情"))
		l.Children(func() {
			ui.Icon(c, iChevUp).FontSize(12).TextColor(tk.Accent)
			ui.Text(c, tr("收起详情")).FontSize(11.5).TextColor(tk.Accent)
		})
		if l.Clicked() {
			m.open = false
			if m.live != nil {
				m.live.touched, m.live.autoOpen = true, false
			}
		}
	})
}

// liveLines is how many lines of output a row that opened by itself shows while the command runs.
const liveLines = 8

// aiToolOutput is the servers' output: tabs for several servers, then the selected one's output and how it ended.
func (a *App) aiToolOutput(c *ui.Context, tk *Tokens, m *aiMsg, ph string) {
	lv := m.live
	if len(lv.hosts) == 0 {
		if ph == "running" {
			ui.Text(c, tr("等待输出…")).FontSize(11.5).TextColor(tk.Faint)
		}
		return
	}
	cur := lv.hosts[0]
	want := lv.sel
	if want == "" {
		want = lv.recent
	}
	for _, h := range lv.hosts {
		if h.name == want {
			cur = h
		}
	}
	if len(lv.hosts) > 1 {
		ui.Row(c.Key("tabs")).Gap(4).Wrap().Children(func() {
			for _, h := range lv.hosts {
				b := ui.ButtonBase(c.Key("tab-"+h.name)).Height(22).Padding(0, 8).Radius(999).Row().Gap(5).AlignItems(ui.Center).Cursor(ui.CursorPointer).Label(fmt.Sprintf(tr("查看 %s 的输出"), h.name))
				if h == cur {
					b.Background(tk.AccentWeak)
				} else if b.Hovered() {
					b.Background(tk.Sunken)
				}
				b.Children(func() {
					ui.Box(c).Size(7, 7).Radius(4).Background(hostColor(tk, h))
					col := tk.Muted
					if h == cur {
						col = tk.Accent
					}
					ui.Text(c, h.name).FontSize(11.5).TextColor(col).SingleLine()
				})
				if b.Clicked() {
					lv.sel = h.name
				}
			}
		})
	}
	text := strings.TrimRight(cleanOutput(cur.out.String()), "\n")
	switch {
	case text == "" && !cur.final():
		ui.Text(c, tr("等待输出…")).FontSize(11.5).TextColor(tk.Faint)
	case text == "":
	case lv.autoOpen && ph == "running":
		// the tail, like a terminal: the last lines as they come
		lines := strings.Split(text, "\n")
		if len(lines) > liveLines {
			lines = lines[len(lines)-liveLines:]
		}
		ui.Text(c.Key("tail"), strings.Join(lines, "\n")).Font(fontMono).FontSize(11).LineHeight(1.4).TextColor(tk.Fg).Selectable().
			Padding(6, 8).Radius(6).Background(tk.Sunken)
	default:
		a.outputView(c, tk, "tool-"+m.call+"-"+cur.name, cur.name, tailLines(text, 400), 260)
	}
	if cur.final() {
		label, col := hostEnd(tk, cur)
		ui.Text(c, label).FontSize(11.5).TextColor(col).Selectable()
	}
}

func hostColor(tk *Tokens, h *aiHost) ui.Color {
	switch h.state {
	case "ok":
		return tk.OK
	case "failed":
		return tk.Bad
	case "running":
		return tk.Accent
	}
	return tk.Faint
}

// hostEnd says how a server's run ended.
func hostEnd(tk *Tokens, h *aiHost) (string, ui.Color) {
	switch h.state {
	case "ok":
		return tr("成功 · 退出码 0"), tk.OK
	case "failed":
		if h.hasExit {
			return fmt.Sprintf(tr("失败 · 退出码 %d"), h.exit), tk.Bad
		}
		if h.err != "" {
			return tr("没有执行成功：") + h.err, tk.Bad
		}
		return tr("失败"), tk.Bad
	case "cancelled":
		return tr("未执行"), tk.Muted
	case "skipped":
		if h.err != "" {
			return tr("跳过：") + h.err, tk.Muted
		}
		return tr("跳过"), tk.Muted
	}
	return "", tk.Muted
}

// confirmStatus is the bottom line of an answered confirmation card.
func (a *App) confirmStatus(c *ui.Context, tk *Tokens, p *aiPanel, m *aiMsg) {
	switch m.state {
	case "approved":
		if t := m.tool; t != nil && toolPhase(t) == "running" {
			el := p.toolElapsed(t)
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				runIndicator(c, tk)
				ui.Text(c, tr("正在执行…")).FontSize(12).TextColor(tk.Accent)
				ui.Text(c, fmtElapsed(el)).FontSize(12).FontFeatures("tnum").TextColor(tk.Muted)
			})
			return
		}
		status(c, tk, iCheck, tr("已批准"), tk.OK)
	case "ran":
		status(c, tk, iCheck, fmt.Sprintf(tr("已执行 · 用时 %s"), fmtElapsed(m.elapsed)), tk.OK)
	case "runfail":
		status(c, tk, iX, fmt.Sprintf(tr("执行失败 · 用时 %s"), fmtElapsed(m.elapsed)), tk.Bad)
	case "stopped":
		status(c, tk, iStop, tr("已停止"), tk.Muted)
	}
}
