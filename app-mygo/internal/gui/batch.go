package gui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/jobs"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/share"
	"github.com/vpsmaster/app-mygo/internal/sshx"
	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

// batchItem is the live state of one server in a run.
type batchItem struct {
	status   jobs.Status
	output   []byte
	exit     int
	dur      time.Duration
	err      string
	skip     string
	canary   bool
	lastLine string
}

// batchSheet is the "执行指令" panel (F5): pick a template or a custom command, run it on the selection.
type batchSheet struct {
	targets []string
	tpls    []templates.Template
	tplIdx  int // len(tpls) = custom command
	custom  string
	strVals map[string]*string
	boolVal map[string]*bool

	concurrency float64
	canary      bool
	pauseOnFail bool
	confirmHigh bool
	err         string

	run         *jobs.Run
	jobID       string // history id of this run
	title       string
	started     time.Time
	items       map[string]*batchItem
	phase       string // "", running, canary, paused, done
	minimized   bool
	expanded    map[string]bool
	resultShown bool // the result window has been considered for this run

	unseen bool    // finished while it was not shown: the run bar keeps it until it is opened
	view   string  // "" the panel, "hist" its history list, "job" a run from the history (cmdhist.go)
	hist   cmdHist // the history of the target servers
}

// openBatch shows the command panel of these servers: the one left earlier (running, finished or half filled in) when
// there is one, else a new one (spec/design/cmd-history.md §1).
func (a *App) openBatch(ids []string) {
	if a.denyView() {
		return
	}
	if len(ids) == 0 {
		return
	}
	b := a.liveBatch(ids)
	if b == nil {
		b = a.newBatch(ids)
	}
	a.showBatch(b)
}

func (b *batchSheet) template() (templates.Template, bool) {
	if b.tplIdx < len(b.tpls) {
		return b.tpls[b.tplIdx], true
	}
	return templates.Template{}, false
}

func (b *batchSheet) values(t templates.Template) map[string]any {
	v := map[string]any{}
	for _, p := range t.Params {
		switch p.Type {
		case "bool":
			if bp := b.boolVal[p.Name]; bp != nil {
				v[p.Name] = *bp
			}
		case "int":
			if sp := b.strVals[p.Name]; sp != nil && strings.TrimSpace(*sp) != "" {
				if n, err := strconv.Atoi(strings.TrimSpace(*sp)); err == nil {
					v[p.Name] = n
				} else {
					v[p.Name] = *sp
				}
			}
		default:
			if sp := b.strVals[p.Name]; sp != nil {
				v[p.Name] = *sp
			}
		}
	}
	return v
}

// plan renders the command for every target. Errors in parameters come back as err.
func (a *App) plan(b *batchSheet) (items []jobs.Item, lvl risk.Level, err error) {
	rules, err := risk.Default()
	if err != nil {
		return nil, 0, err
	}
	t, isTpl := b.template()
	for _, id := range b.targets {
		sv, ok := a.Core.Server(id)
		if !ok {
			continue
		}
		it := jobs.Item{ServerID: id}
		windows := sv.OSFamily == "windows"
		var script string
		if isTpl {
			fam := ""
			if sn := a.snap(id); sn.Sysinfo != nil {
				fam = sn.Sysinfo.PkgFamily()
			} else if windows {
				fam = "windows"
			}
			_, s, ok := t.ScriptFor(fam)
			switch {
			case fam == "" && !windows:
				it.Skip = tr("尚未识别系统，等第一次采集完成")
			case !ok:
				it.Skip = tr("这个系统不适用")
			default:
				script, err = t.Render(s, b.values(t), windows)
				if err != nil {
					return nil, 0, err
				}
			}
		} else {
			script = strings.TrimSpace(b.custom)
			if script == "" {
				return nil, 0, errors.New(tr("请输入要执行的命令"))
			}
		}
		if it.Skip == "" {
			if windows {
				it.Command, it.Stdin = remote.PowerShellAuto(script)
			} else {
				it.Command, it.Stdin = "sh -s", []byte(script+"\n")
				it.Root = isTpl && t.Root
				lvl = max(lvl, rules.Classify(script))
			}
		}
		items = append(items, it)
	}
	if isTpl {
		if d, e := risk.ParseLevel(t.Risk); e == nil {
			lvl = max(lvl, d)
		}
	}
	return items, lvl, nil
}

func (a *App) startBatch(b *batchSheet) {
	if a.denyView() {
		return
	}
	items, _, err := a.plan(b)
	if err != nil {
		b.err = err.Error()
		return
	}
	// Resolve targets (keychain) before starting; a failure becomes a failed item, not a crash.
	ctx := context.Background()
	for i := range items {
		if items[i].Skip != "" {
			continue
		}
		if a.batchExec != nil {
			items[i].Target = sshx.Target{ID: items[i].ServerID}
			continue
		}
		t, err := a.Core.Resolve(ctx, items[i].ServerID)
		if err != nil {
			items[i].Skip = tr("无法连接：") + err.Error()
			continue
		}
		items[i].Target = t
	}
	b.err, b.confirmHigh = "", false
	b.items = map[string]*batchItem{}
	for _, it := range items {
		bi := &batchItem{status: jobs.Queued, skip: it.Skip}
		if it.Skip != "" {
			bi.status = jobs.Skipped
		}
		b.items[it.ServerID] = bi
	}
	if t, ok := b.template(); ok {
		b.title = t.Name
	} else {
		b.title = firstLine(b.custom)
	}
	b.started = time.Now()
	b.phase = "running"
	timeout := 30 * time.Minute
	if t, ok := b.template(); ok && t.Timeout > 0 {
		timeout = time.Duration(t.Timeout) * time.Second
	}
	pool := a.Core.Pool
	exec := func(ctx context.Context, t sshx.Target, cmd string, stdin []byte, out func([]byte)) (sshx.ExecResult, error) {
		return pool.Exec(ctx, t, cmd, stdin, out)
	}
	if a.batchExec != nil {
		exec = a.batchExec
	}
	b.run = jobs.Start(exec, items, jobs.Options{Concurrency: int(b.concurrency), Canary: b.canary, PauseOnFail: b.pauseOnFail,
		Timeout: timeout})
	events := b.run.Events()
	if rec := a.recordJob(b, items); rec != nil {
		b.jobID = rec.JobID()
		events = rec.Wrap(events)
	}
	a.histChanged()
	go a.pumpBatch(b, events)
}

// recordJob writes the job header into the execution history. History must never block a run: errors → nil.
func (a *App) recordJob(b *batchSheet, items []jobs.Item) *jobs.Recorder {
	job := store.Job{ID: fmt.Sprintf("job-%d", time.Now().UnixNano()), Kind: "command", Title: b.title, Command: strings.TrimSpace(b.custom), Source: "user"}
	if t, ok := b.template(); ok {
		job.Kind, job.TemplateID, job.Command = "template", t.ID, ""
		job.Params = b.values(t)
		for _, n := range t.SecretNames() {
			delete(job.Params, n) // a secret never goes into the history
		}
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ServerID
	}
	rec, err := jobs.NewRecorder(context.Background(), a.Core.Store, job, ids)
	if err != nil {
		log.Printf("record job: %v", err)
		return nil
	}
	return rec
}

// pumpBatch moves run events to the UI in batches (output can arrive in thousands of small chunks).
func (a *App) pumpBatch(b *batchSheet, events <-chan jobs.Event) {
	var mu sync.Mutex
	var pending []jobs.Event
	flush := func() {
		mu.Lock()
		evs := pending
		pending = nil
		mu.Unlock()
		if len(evs) > 0 {
			a.update(func() {
				b.apply(evs)
				if b.phase == "done" {
					a.histChanged()
					if a.batch != b {
						b.unseen = true // ended in the background: the run bar shows it until it is opened
					}
				}
				a.checkResult(b)
			})
		}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(120 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				flush()
			case <-done:
				flush()
				return
			}
		}
	}()
	for ev := range events {
		mu.Lock()
		pending = append(pending, ev)
		mu.Unlock()
	}
	close(done)
}

func (b *batchSheet) apply(evs []jobs.Event) {
	for _, ev := range evs {
		it := b.items[ev.ServerID]
		switch ev.Kind {
		case jobs.EvStatus:
			if it == nil {
				continue
			}
			it.status, it.canary = ev.Status, ev.Canary
			if ev.Status != jobs.Running && ev.Status != jobs.Queued {
				it.exit, it.dur, it.err = ev.ExitCode, ev.Duration, ev.Err
				if ev.Output != nil {
					it.output = ev.Output
				}
			}
			if ev.Canary && ev.Status == jobs.Running {
				b.phase = "canary"
			}
		case jobs.EvOutput:
			if it == nil {
				continue
			}
			it.output = append(it.output, ev.Output...)
			if len(it.output) > 256<<10 {
				it.output = it.output[len(it.output)-128<<10:]
			}
			if l := lastLine(ev.Output); l != "" {
				it.lastLine = l
			}
		case jobs.EvCanaryDone:
			b.phase = "gate"
		case jobs.EvPaused:
			b.phase = "paused"
		case jobs.EvDone:
			b.phase = "done"
		}
	}
	if b.phase == "gate" || b.phase == "paused" || b.phase == "done" {
		b.minimized = false
	}
}

func lastLine(b []byte) string {
	s := strings.TrimRight(string(b), "\r\n ")
	if i := strings.LastIndexAny(s, "\r\n"); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return strings.TrimSpace(s)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	return s
}

func (b *batchSheet) counts() (done, ok, fail int) {
	for _, it := range b.items {
		switch it.status {
		case jobs.OK:
			ok++
			done++
		case jobs.Failed, jobs.Cancelled:
			fail++
			done++
		case jobs.Skipped:
			done++
		}
	}
	return
}

func riskLabel(tk *Tokens, l risk.Level) (string, ui.Color, ui.Color) {
	switch l {
	case risk.High:
		return tr("高风险"), tk.Bad, tk.BadWeak
	case risk.Medium:
		return tr("中风险"), tk.Warn, tk.WarnWeak
	}
	return tr("只读"), tk.OK, tk.OKWeak
}

func pill(c *ui.Context, text string, fg, bg ui.Color) {
	ui.Text(c, text).FontSize(11).FontWeight(600).Padding(1, 7).Radius(999).Background(bg).TextColor(fg).Shrink(0)
}

// fingerH gives a button its height: h on a desktop (0 keeps the default), at least 38 DIPs on a phone.
func fingerH(b ui.Element, h float32) ui.Element {
	if onPhone() {
		return b.Height(max(h, 38))
	}
	if h > 0 {
		return b.Height(h)
	}
	return b
}

func (a *App) batchPanel(c *ui.Context, tk *Tokens, width float32, docked bool) {
	b := a.batch
	sheet := a.surface(ui.Column(c.Key("batch")).Width(width).Shrink(0), tk)
	if docked {
		sheet.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line).Transition(dockIn(true))
	} else {
		sheet.Grow(1).Transition(dockIn(false))
	}
	nl, nw := 0, 0
	for _, id := range b.targets {
		if s, _ := a.Core.Server(id); s.OSFamily == "windows" {
			nw++
		} else {
			nl++
		}
	}
	sheet.Children(func() {
		ui.Row(c).Height(48).Padding(0, 8, 0, 14).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(tk.Line).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, tr("执行指令")).FontWeight(650).FontSize(14)
				sub := fmt.Sprintf(tr("%d 台 · %d Linux"), len(b.targets), nl)
				if nw > 0 {
					sub += fmt.Sprintf(" · %d Windows", nw)
				}
				ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted)
			})
			if b.running() && b.view == "" {
				if ui.Button(c, tr("收起")).Height(28).Tooltip(tr("收起，看卡片上的进度")).Clicked() {
					b.minimized = true
				}
			}
			if a.iconButton(c, tk, iHist, "", tr("执行历史"), b.view != "", 0).Clicked() {
				b.toggleHist()
			}
			if a.iconButton(c, tk, iX, "", tr("关闭"), false, 0).Clicked() {
				a.closeBatch()
			}
		})
		ui.Scroll(c).Grow(1).Basis(0).Children(func() {
			ui.Column(c).Padding(14).Gap(14).Children(func() {
				switch {
				case b.view != "":
					a.cmdHistBody(c, tk, b)
				case b.run == nil:
					a.batchSetup(c, tk, b)
					a.recentRuns(c, tk, b)
				default:
					a.batchProgress(c, tk, b)
				}
			})
		})
		if b.view != "" {
			return // the history has its buttons in the body
		}
		// The bar wraps: on a phone or in a narrow panel its buttons do not fit one line, and the rest goes under.
		ui.Row(c).Padding(10, 14).Gap(8).Wrap().BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
			if b.run == nil {
				_, lvl, err := a.plan(b)
				label := fmt.Sprintf(tr("在 %d 台上执行"), len(b.targets))
				if lvl == risk.High && b.confirmHigh {
					label = tr("确认执行（高风险）")
				}
				btn := fingerH(ui.PrimaryButton(c, label), 0).Grow(1).Basis(120).MinWidth(0).Disabled(err != nil && b.tplIdx < len(b.tpls) && false)
				if lvl == risk.High && b.confirmHigh {
					btn.Background(tk.Bad)
				}
				if btn.Clicked() {
					switch {
					case err != nil:
						b.err = err.Error()
					case lvl == risk.High && !b.confirmHigh:
						b.confirmHigh = true
					default:
						a.startBatch(b)
					}
				}
				return
			}
			if b.phase == "done" {
				// two groups: the second goes under the first when both do not fit, and keeps to the right
				ui.Row(c.Key("done-a")).Gap(8).Wrap().Children(func() {
					if fingerH(ui.Button(c, tr("复制结果")), 0).Tooltip(tr("Markdown 格式，可直接贴到聊天或工单里")).Clicked() {
						c.WriteClipboard(a.batchReport(b))
						c.Toast(tr("已复制执行结果（Markdown）"))
					}
					if fingerH(ui.Button(c, tr("执行历史")), 0).Tooltip(tr("这些主机以前的执行记录")).Clicked() {
						b.toggleHist()
					}
				})
				ui.Row(c.Key("done-b")).Gap(8).Wrap().Grow(1).Justify(ui.End).Children(func() {
					if fingerH(ui.Button(c, tr("重新设置")), 0).Clicked() {
						b.run, b.items, b.phase = nil, nil, ""
					}
					if fingerH(ui.PrimaryButton(c, tr("完成")), 0).Clicked() {
						a.closeBatch()
					}
				})
				return
			}
			if fingerH(ui.Button(c, tr("停止")), 0).Clicked() {
				b.run.Cancel()
			}
		})
	})
}

// closeBatch puts the panel away. A running one keeps going (the run bar brings it back); any other stays in
// a.batches, so opening the panel of these servers again shows it as it was.
func (a *App) closeBatch() {
	b := a.batch
	if b != nil && b.running() {
		b.minimized = true
		return
	}
	a.batch = nil
}

func (a *App) batchSetup(c *ui.Context, tk *Tokens, b *batchSheet) {
	section(c, tk, tr("常用指令"), func() {
		ui.Row(c).Wrap().Gap(6).Children(func() {
			chip := func(i int, name string) {
				on := b.tplIdx == i
				ch := ui.ButtonBase(c.Key("tpl-"+name)).Height(28).Padding(0, 10).Radius(999).Border(1, tk.Line).Cursor(ui.CursorPointer).Center()
				if on {
					ch.Background(tk.AccentWeak).BorderColor(tk.Accent)
				} else if ch.Hovered() {
					ch.Background(tk.Sunken)
				}
				ch.Children(func() {
					col := tk.Fg
					if on {
						col = tk.Accent
					}
					ui.Text(c, name).FontSize(12.5).TextColor(col)
				})
				if ch.Clicked() {
					b.tplIdx, b.confirmHigh, b.err = i, false, ""
				}
			}
			for i, t := range b.tpls {
				chip(i, t.Name)
			}
			chip(len(b.tpls), tr("自定义命令"))
		})
	})
	t, isTpl := b.template()
	_, lvl, perr := a.plan(b)
	title := tr("自定义命令")
	if isTpl {
		title = t.Name
	}
	ui.Column(c.Key("tpl-body")).Gap(8).Children(func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(11.5).FontWeight(650).TextColor(tk.Faint)
			l, fg, bg := riskLabel(tk, lvl)
			pill(c, l, fg, bg)
		})
		if isTpl {
			ui.Column(c).Radius(8).Border(1, tk.Line).Clip().Children(func() {
				i := 0
				for _, key := range []string{"apt", "dnf", "apk", "linux", "windows"} {
					s, ok := t.Scripts[key]
					if !ok {
						continue
					}
					row := ui.Row(c.Key(key)).Padding(7, 10).Gap(10).AlignItems(ui.Start)
					if i > 0 {
						row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
					}
					i++
					row.Children(func() {
						ui.Text(c, map[string]string{"apt": "Debian/Ubuntu", "dnf": "RHEL/Rocky", "apk": "Alpine", "linux": "Linux", "windows": "Windows"}[key]).
							Width(92).Shrink(0).FontSize(11.5).TextColor(tk.Muted)
						ui.Text(c, strings.TrimSpace(s)).Font(fontMono).FontSize(11.5).Grow(1).MinWidth(0).MaxLines(4).Selectable()
					})
				}
			})
			shown := b.values(t)
			for _, p := range t.Params {
				p := p
				if !t.Visible(p, shown) {
					continue // its `when` is false for the values chosen so far
				}
				ui.Column(c.Key("p-" + p.Name)).Gap(4).Children(func() {
					switch p.Type {
					case "bool":
						bp := b.boolVal[p.Name]
						if bp == nil {
							v := p.Default == true
							bp = &v
							b.boolVal[p.Name] = bp
						}
						ui.Row(c).Gap(8).Children(func() {
							ui.Column(c).Grow(1).Children(func() {
								ui.Text(c, tr(p.Name)).FontSize(12.5)
								if p.Help != "" {
									ui.Text(c, p.Help).FontSize(11.5).TextColor(tk.Faint)
								}
							})
							ui.Switch(c, bp).Label(tr(p.Name))
						})
					case "choice":
						sp := b.strVals[p.Name]
						if sp == nil {
							v := ""
							if p.Default != nil {
								v = fmt.Sprint(p.Default)
							}
							sp = &v
							b.strVals[p.Name] = sp
						}
						ui.Text(c, tr(p.Name)).FontSize(12).FontWeight(600).TextColor(tk.Muted)
						ui.Row(c).Wrap().Gap(6).Children(func() {
							for _, o := range p.Options {
								if chip(c, tk, "c-"+o, o, *sp == o).Clicked() {
									*sp = o
								}
							}
						})
						if p.Help != "" {
							ui.Text(c, p.Help).FontSize(11.5).TextColor(tk.Faint)
						}
					case "secret":
						sp := b.strVals[p.Name]
						if sp == nil {
							v := ""
							sp = &v
							b.strVals[p.Name] = sp
						}
						ui.Text(c, tr(p.Name)).FontSize(12).FontWeight(600).TextColor(tk.Muted)
						ui.TextInput(c, sp).Placeholder(p.Help).Font(fontMono).FontSize(12.5).Password()
					default:
						sp := b.strVals[p.Name]
						if sp == nil {
							v := ""
							if p.Default != nil {
								v = fmt.Sprint(p.Default)
							}
							sp = &v
							b.strVals[p.Name] = sp
						}
						ui.Text(c, tr(p.Name)).FontSize(12).FontWeight(600).TextColor(tk.Muted)
						ui.TextInput(c, sp).Placeholder(p.Help).Font(fontMono).FontSize(12.5)
						if len(p.Options) > 0 {
							ui.Row(c).Wrap().Gap(6).Children(func() {
								for _, o := range p.Options {
									if chip(c, tk, "o-"+o, o, strings.TrimSpace(*sp) == o).Clicked() {
										*sp = o
									}
								}
							})
						}
					}
				})
			}
			ui.Row(c).Gap(6).Children(func() {
				ui.Icon(c, iInfo).FontSize(13).TextColor(tk.Faint)
				ui.Text(c, tr("按每台机器的系统自动选用对应写法")).FontSize(11.5).TextColor(tk.Faint)
			})
		} else {
			ui.TextArea(c, &b.custom).Placeholder(tr("例如：systemctl status nginx --no-pager")).Height(90).Font(fontMono).FontSize(12.5)
			ui.Text(c, tr("Linux 用 sh 执行，Windows 用 PowerShell 执行；风险等级按共享规则自动判断。")).FontSize(11.5).TextColor(tk.Faint)
		}
	})
	section(c, tk, tr("目标"), func() {
		ui.Row(c).Wrap().Gap(6).Children(func() {
			for _, id := range b.targets {
				s, _ := a.Core.Server(id)
				fg, _ := tk.status(string(a.snap(id).Status))
				ui.Row(c.Key(id)).Gap(6).Padding(3, 8).Radius(6).Background(tk.Sunken).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(fg)
					ui.Text(c, s.Alias).FontSize(12)
				})
			}
		})
	})
	section(c, tk, tr("执行方式"), func() {
		ui.Row(c).Gap(8).Children(func() {
			ui.Column(c).Grow(1).Children(func() {
				ui.Text(c, tr("同时执行")).FontSize(12.5)
				ui.Text(c, tr("每次最多几台")).FontSize(11.5).TextColor(tk.Faint)
			})
			ui.NumberInput(c, &b.concurrency, 1, 20, 1).Width(110)
		})
		if len(b.targets) > 1 {
			ui.Row(c).Gap(8).Children(func() {
				ui.Column(c).Grow(1).Children(func() {
					ui.Text(c, tr("先试运行 1 台")).FontSize(12.5)
					first, _ := a.Core.Server(b.targets[0])
					ui.Textf(c, tr("%s 成功后再继续"), first.Alias).FontSize(11.5).TextColor(tk.Faint)
				})
				ui.Switch(c, &b.canary).Label(tr("先试运行 1 台"))
			})
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Text(c, tr("出现失败时暂停")).FontSize(12.5).Grow(1)
			ui.Switch(c, &b.pauseOnFail).Label(tr("出现失败时暂停"))
		})
	})
	if msg := firstNonEmpty(b.err, errText(perr)); msg != "" && (b.err != "" || b.tplIdx == len(b.tpls) && b.custom != "") {
		ui.Text(c, msg).FontSize(12.5).TextColor(tk.Bad).Padding(8, 10).Radius(8).Background(tk.BadWeak)
	}
	if lvl == risk.High && b.confirmHigh {
		ui.Text(c, tr("这是高风险操作，可能中断服务或无法撤销。再点一次确认执行。")).FontSize(12.5).TextColor(tk.Bad).
			Padding(8, 10).Radius(8).Background(tk.BadWeak)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (a *App) batchProgress(c *ui.Context, tk *Tokens, b *batchSheet) {
	done, ok, fail := b.counts()
	n := max(len(b.items), 1)
	section(c, tk, b.title+tr(" · 进度"), func() {
		progressBar(c, tk, float32(ok)/float32(n), float32(fail)/float32(n))
		ui.Textf(c, tr("%d / %d 完成 · %d 成功 · %d 失败"), done, len(b.items), ok, fail).FontSize(12).TextColor(tk.Muted).FontFeatures("tnum")
	})
	switch b.phase {
	case "gate":
		first, _ := a.Core.Server(b.targets[0])
		ui.Column(c).Gap(8).Padding(10, 12).Radius(8).Background(tk.AccentWeak).Children(func() {
			ui.RichText(c, ui.Span{Text: tr("试运行成功"), Weight: 650}, ui.Span{Text: fmt.Sprintf(tr(" · %s 已完成。继续执行其余 %d 台？"), first.Alias, len(b.targets)-1)}).FontSize(12.5)
			ui.Row(c).Gap(8).Wrap().Children(func() {
				if fingerH(ui.PrimaryButton(c, tr("继续执行")), 28).Clicked() {
					b.run.Continue(true)
					b.phase = "running"
				}
				if fingerH(ui.Button(c, tr("停止")), 28).Clicked() {
					b.run.Continue(false)
				}
			})
		})
	case "paused":
		ui.Column(c).Gap(8).Padding(10, 12).Radius(8).Background(tk.WarnWeak).Children(func() {
			ui.Text(c, tr("有机器执行失败，已暂停：不再启动新的任务，正在执行的会继续完成。")).FontSize(12.5).TextColor(tk.Warn)
			ui.Row(c).Gap(8).Wrap().Children(func() {
				if fingerH(ui.Button(c, tr("继续其余")), 28).Clicked() {
					b.run.Continue(true)
					b.phase = "running"
				}
				if fingerH(ui.Button(c, tr("停止剩余")), 28).Clicked() {
					b.run.Continue(false)
				}
			})
		})
	}
	ui.Column(c).Gap(6).Children(func() {
		for _, id := range b.targets {
			it := b.items[id]
			if it == nil {
				continue
			}
			s, _ := a.Core.Server(id)
			// a single server's output is the point of the run: open; with several, the failed and the canary
			open, set := b.expanded[id]
			if !set {
				open = len(b.targets) == 1 || it.status == jobs.Failed || it.canary && it.status == jobs.Running
			}
			box := ui.Column(c.Key(id)).Radius(8).Border(1, tk.Line).Clip()
			box.Children(func() {
				head := ui.ButtonBase(c).Row().AlignItems(ui.Center).Gap(8).Padding(7, 10).Cursor(ui.CursorPointer)
				head.Children(func() {
					ui.Icon(c, iDown).FontSize(12).TextColor(tk.Faint).Rotate(map[bool]float32{true: 0, false: -90}[open])
					ui.Text(c, s.Alias).FontSize(12.5).FontWeight(600).Grow(1).SingleLine()
					statusPill(c, tk, it)
					if it.dur > 0 {
						ui.Text(c, fmtDur(it.dur)).FontSize(11).TextColor(tk.Faint).FontFeatures("tnum").Width(44).TextAlign(ui.End)
					}
				})
				if head.Clicked() {
					b.expanded[id] = !open
				}
				if open {
					out := strings.TrimRight(string(it.output), "\n")
					switch {
					case it.skip != "":
						out = it.skip
					case out == "" && it.err != "":
						out = it.err
					case out == "":
						out = tr("等待输出…")
					}
					ui.Column(c.Key("o-"+id)).Padding(0, 8, 6, 8).Children(func() {
						a.outputView(c, tk, id, s.Alias, tailLines(cleanOutput(out), 400), 260)
					})
					if it.status == jobs.Failed {
						ui.Row(c).Gap(6).Padding(6, 10).Children(func() {
							if ui.Button(c, tr("打开终端")).Height(26).Clicked() {
								a.openTerminal(id)
							}
						})
					}
				}
			})
		}
	})
}

func statusPill(c *ui.Context, tk *Tokens, it *batchItem) {
	switch it.status {
	case jobs.Queued:
		pill(c, tr("排队"), tk.Muted, tk.Sunken)
	case jobs.Running:
		if it.canary {
			pill(c, tr("试运行"), tk.Accent, tk.AccentWeak)
		} else {
			pill(c, tr("执行中"), tk.Accent, tk.AccentWeak)
		}
	case jobs.OK:
		pill(c, tr("成功"), tk.OK, tk.OKWeak)
	case jobs.Failed:
		label := tr("失败")
		if it.exit > 0 {
			label = fmt.Sprintf(tr("失败 · 退出码 %d"), it.exit)
		}
		pill(c, label, tk.Bad, tk.BadWeak)
	case jobs.Skipped:
		pill(c, tr("跳过"), tk.Muted, tk.Sunken)
	case jobs.Cancelled:
		pill(c, tr("已停止"), tk.Muted, tk.Sunken)
	}
}

func tailLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return fmt.Sprintf(tr("… 省略 %d 行\n"), len(lines)-n) + strings.Join(lines[len(lines)-n:], "\n")
}

// progressBar shows ok (green) and failed (red) fractions; widths tween.
func progressBar(c *ui.Context, tk *Tokens, ok, fail float32) {
	box := ui.Box(c.Key("prog")).Height(6).FillWidth().Radius(3).Background(tk.Sunken)
	o := box.AnimateTo("ok", ok, ui.Animation{Duration: motion.ms("progress"), Ease: ease()})
	f := box.AnimateTo("fail", fail, ui.Animation{Duration: motion.ms("progress"), Ease: ease()})
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		p.Clip(r, 3, func() {
			p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * o, H: r.H}, tk.OK, 0)
			p.Fill(ui.Rect{X: r.X + r.W*o, Y: r.Y, W: r.W * f, H: r.H}, tk.Bad, 0)
		})
	})
}

// runBar is a command run that is not shown, at the bottom of the overview: running, waiting for the user, or
// finished in the background and not looked at yet.
func (a *App) runBar(c *ui.Context, tk *Tokens, b *batchSheet) {
	done, ok, fail := b.counts()
	n := max(len(b.items), 1)
	bar := a.surface(ui.Column(c).Shrink(0).Margin(0, 14, 12, 14).Padding(8, 8, 8, 14).Gap(6).Radius(12), tk).
		Border(1, tk.Line).Shadow(0, 8, 24, -8, ui.RGBA(0, 0, 0, 0.25))
	bar.Children(func() {
		ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.RichText(c, ui.Span{Text: b.title, Weight: 650}, ui.Span{Text: fmt.Sprintf(tr(" · %d/%d 完成"), done, len(b.items))}).FontSize(12.5).Grow(1).Basis(120).MinWidth(0)
			ui.Row(c.Key("rb-end")).Gap(8).Shrink(0).AlignItems(ui.Center).Children(func() {
				if fail > 0 {
					ui.Textf(c, tr("%d 失败"), fail).FontSize(12).TextColor(tk.Bad)
				}
				switch b.phase {
				case "gate":
					ui.Text(c, tr("等你确认")).FontSize(12).TextColor(tk.Accent)
				case "paused":
					ui.Text(c, tr("已暂停")).FontSize(12).TextColor(tk.Warn)
				case "done":
					ui.Text(c, tr("已结束")).FontSize(12).TextColor(tk.Muted)
				}
				if fingerH(ui.Button(c, tr("展开")), 26).Clicked() {
					a.showBatch(b)
				}
				if !b.running() && a.iconButton(c, tk, iX, "", tr("知道了"), false, 0).Clicked() {
					b.unseen = false
					if a.batch == b {
						a.batch = nil
					}
				}
			})
		})
		progressBar(c, tk, float32(ok)/float32(n), float32(fail)/float32(n))
	})
}

// cardRunLine replaces a card's footer while the server is part of a batch.
func (a *App) cardRunLine(c *ui.Context, tk *Tokens, id string) bool {
	b := a.cardBatch(id)
	if b == nil {
		return false
	}
	it := b.items[id]
	ui.Row(c).Gap(8).Padding(8, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).MinHeight(38).Children(func() {
		statusPill(c, tk, it)
		line := it.lastLine
		switch it.status {
		case jobs.Queued:
			line = tr("等待中")
		case jobs.OK:
			line = tr("退出码 0 · ") + fmtDur(it.dur)
		case jobs.Skipped:
			line = it.skip
		}
		ui.Text(c, line).Font(fontMono).FontSize(11).TextColor(tk.Muted).SingleLine().Grow(1).MinWidth(0)
	})
	return true
}

// batchReport renders the finished run with the shared share module (Markdown, failed output only, masked).
func (a *App) batchReport(b *batchSheet) string {
	rep := share.BatchReport{Title: b.title, Time: b.started.Format("2006-01-02 15:04")}
	for _, id := range b.targets {
		it := b.items[id]
		if it == nil {
			continue
		}
		s, _ := a.Core.Server(id)
		os := osLabel(a.snap(id), s)
		bi := share.BatchItem{Alias: s.Alias, OS: os, Status: string(it.status), Seconds: it.dur.Seconds(), Output: string(it.output), Reason: it.skip}
		if it.status == jobs.OK || it.status == jobs.Failed {
			code := it.exit
			bi.ExitCode = &code
		}
		rep.Items = append(rep.Items, bi)
	}
	return share.Batch(rep, share.Options{Format: "md", Output: "fail", Mask: true})
}

func fmtDur(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1f s", d.Seconds())
}
