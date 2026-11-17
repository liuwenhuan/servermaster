package gui

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// ---- 测试 ----

type testSetState struct {
	targets []routeTarget
	carrier []int // segmented index per target
	count   float64
	secs    float64
	maxMB   float64
	url     string
	loaded  bool
	last    string // what was last saved, to write only on change
}

func (s *settingsSheet) tsetState(a *App) *testSetState {
	if s.tst == nil {
		cfg := a.testCfg()
		t := &testSetState{count: float64(cfg.Count), secs: float64(cfg.SpeedSeconds), maxMB: float64(cfg.SpeedMaxMB), url: a.setting(keyTestURL, "")}
		t.targets = append(t.targets, a.routeTargets()...)
		t.syncCarriers()
		t.last = t.sig()
		s.tst = t
	}
	return s.tst
}

func (t *testSetState) syncCarriers() {
	t.carrier = make([]int, len(t.targets))
	for i, x := range t.targets {
		t.carrier[i] = max(0, slices.Index(carrierOrder, x.Carrier))
	}
}

func (t *testSetState) sig() string {
	b, _ := json.Marshal(t.targets)
	return fmt.Sprintf("%s|%v|%v|%v|%s", b, t.count, t.secs, t.maxMB, t.url)
}

func (a *App) pageTests(c *ui.Context, tk *Tokens) {
	t := a.settings.tsetState(a)
	pageTitle(c, tk, tr("测试"), tr("网络测试用到的节点和参数。测试只在你选中的服务器上运行，每次运行前都会让你确认。"))
	a.block(c, tk, tr("回程路由目标"), func() {
		if smallButton(c, tk, tr("恢复默认"), nil).Clicked() {
			a.saveRouteTargets(nil) // an empty list restores the shipped defaults
			t.targets = append([]routeTarget(nil), a.routeTargets()...)
			t.syncCarriers()
			t.last = t.sig()
		}
	}, func() {
		rowi(c, tk, "note", "", tr("这些是尽力而为的公共节点，没有逐个验证。哪个节点不通，改成你自己知道可用的地址即可。"), nil)
		for i := range t.targets {
			i := i
			ui.Column(c.Key(fmt.Sprintf("tg%d", i))).Gap(6).Padding(9, 12).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
				ui.Segmented(c, &t.carrier[i], tr("电信"), tr("联通"), tr("移动"))
				if i < len(t.targets) {
					t.targets[i].Carrier = carrierOrder[min(t.carrier[i], 2)]
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.TextInput(c.Key("n"), &t.targets[i].Name).Placeholder(tr("上海电信")).Grow(1).MinWidth(0)
						if a.iconButton(c, tk, iTrash, "", tr("删除这个目标"), false, 0).Clicked() {
							t.targets = slices.Delete(t.targets, i, i+1)
							t.syncCarriers()
						}
					})
				}
				if i < len(t.targets) {
					ui.TextInput(c.Key("h"), &t.targets[i].Host).Placeholder(tr("主机名或 IP")).Font(fontMono).FontSize(12.5)
				}
			})
		}
		rowCustom(c, tk, "add", func() {}, func() {
			if accentButton(c, tk, tr("添加目标"), iPlus).Clicked() {
				t.targets = append(t.targets, routeTarget{Carrier: "ct"})
				t.syncCarriers()
			}
		})
	})
	a.block(c, tk, tr("带宽测速"), nil, func() {
		rowCustom(c, tk, "url", func() {
			ui.Text(c, tr("测速文件地址")).FontSize(13)
			ui.TextInput(c, &t.url).Placeholder(a.defaultSpeedURL()).Font(fontMono).FontSize(12.5)
			ui.Text(c, tr("服务器会从这个地址下载。留空使用默认节点；默认不会自动运行。")).FontSize(11.5).TextColor(tk.Muted)
		}, nil)
		rowi(c, tk, "secs", tr("测速时长"), tr("最长下载这么多秒"), func() {
			ui.NumberInput(c, &t.secs, 3, 60, 1).Width(96)
			ui.Text(c, tr("秒")).TextColor(tk.Faint)
		})
		rowi(c, tk, "max", tr("流量上限"), tr("下载到这个大小就停止，防止耗费过多流量"), func() {
			ui.NumberInput(c, &t.maxMB, 10, 5000, 10).Width(96)
			ui.Text(c, "MB").TextColor(tk.Faint)
		})
	})
	a.block(c, tk, tr("延迟与丢包"), nil, func() {
		rowi(c, tk, "count", tr("连接次数"), tr("从本机连接服务器的 SSH 端口，每次间隔 100 毫秒"), func() {
			ui.NumberInput(c, &t.count, 5, 200, 5).Width(96)
			ui.Text(c, tr("次")).TextColor(tk.Faint)
		})
	})
	a.pageReputation(c, tk)
	if sig := t.sig(); sig != t.last {
		t.last = sig
		a.saveTestSettings(t)
	}
}

func (a *App) defaultSpeedURL() string {
	if a.svc.tests != nil {
		return a.svc.tests.DefaultSpeedURL()
	}
	return "https://"
}

func (a *App) saveTestSettings(t *testSetState) {
	var keep []routeTarget
	for _, x := range t.targets {
		if strings.TrimSpace(x.Host) != "" {
			x.Name, x.Host = strings.TrimSpace(x.Name), strings.TrimSpace(x.Host)
			keep = append(keep, x)
		}
	}
	a.saveRouteTargets(keep)
	a.saveSetting(keyTestCount, strconv.Itoa(int(t.count)))
	a.saveSetting(keyTestSecs, strconv.Itoa(int(t.secs)))
	a.saveSetting(keyTestMaxMB, strconv.Itoa(int(t.maxMB)))
	a.saveSetting(keyTestURL, strings.TrimSpace(t.url))
}

// ---- 费用 ----

type rateRow struct {
	cur string
	v   float64
}

type billSetState struct {
	base   string
	auto   bool
	rates  []rateRow
	remind map[int]bool
	warns  map[int]bool
	newCur string
	last   string
}

var warnChoices = []int{70, 80, 90, 95, 100}

func (s *settingsSheet) bsetState(a *App) *billSetState {
	if s.bil == nil {
		b := &billSetState{base: "CNY", auto: true, remind: map[int]bool{7: true, 3: true, 1: true}, warns: map[int]bool{80: true, 95: true}}
		if bs := a.svc.billing; bs != nil {
			st := bs.Settings()
			if st.Base != "" {
				b.base = st.Base
			}
			b.auto = st.AutoRates
			for _, k := range sortedKeys(st.Rates) {
				if k != st.Base {
					b.rates = append(b.rates, rateRow{k, st.Rates[k]})
				}
			}
			if len(st.RemindDays) > 0 {
				b.remind = map[int]bool{}
				for _, d := range st.RemindDays {
					b.remind[d] = true
				}
			}
			if len(st.TrafficWarns) > 0 {
				b.warns = map[int]bool{}
				for _, d := range st.TrafficWarns {
					b.warns[d] = true
				}
			}
		}
		b.last = b.sig()
		s.bil = b
	}
	return s.bil
}

func (b *billSetState) settings() billSettings {
	st := billSettings{Base: strings.ToUpper(strings.TrimSpace(b.base)), Rates: map[string]float64{}, AutoRates: b.auto}
	for _, r := range b.rates {
		if k := strings.ToUpper(strings.TrimSpace(r.cur)); k != "" && r.v > 0 && k != st.Base {
			st.Rates[k] = r.v
		}
	}
	for _, d := range remindChoices {
		if b.remind[d] {
			st.RemindDays = append(st.RemindDays, d)
		}
	}
	slices.SortFunc(st.RemindDays, func(x, y int) int { return y - x })
	for _, d := range warnChoices {
		if b.warns[d] {
			st.TrafficWarns = append(st.TrafficWarns, d)
		}
	}
	return st
}

func (b *billSetState) sig() string {
	st := b.settings()
	keys := make([]string, 0, len(st.Rates))
	for k, v := range st.Rates {
		keys = append(keys, fmt.Sprintf("%s=%v", k, v))
	}
	sort.Strings(keys)
	return fmt.Sprint(st.Base, st.AutoRates, keys, st.RemindDays, st.TrafficWarns)
}

func (a *App) pageBilling(c *ui.Context, tk *Tokens) {
	b := a.settings.bsetState(a)
	pageTitle(c, tk, tr("费用与提醒"), tr("到期和流量提醒通过系统通知发出，点通知直接打开续费页面或对应服务器。"))
	a.block(c, tk, tr("基准币种与汇率"), nil, func() {
		rowi(c, tk, "base", tr("基准币种"), tr("合计都换算成这个币种"), func() {
			ui.Combobox(c, &b.base, currencyList).Width(110)
		})
		rowi(c, tk, "fxauto", tr("自动获取汇率"), tr("每 12 小时从公开汇率源获取（Frankfurter，欧洲央行数据；备用 ExchangeRate-API），只发送基准币种代码，走网络代理设置。下面手动填写的汇率优先。"), func() {
			ui.Switch(c.Key("on"), &b.auto).Label(tr("自动获取汇率"))
		})
		a.fxRows(c, tk, b)
		for i := range b.rates {
			i := i
			rowCustom(c, tk, fmt.Sprintf("rate%d", i), func() {
				ui.Row(c).GapX(8).GapY(6).Wrap().AlignItems(ui.Center).Children(func() {
					ui.Text(c, "1").TextColor(tk.Faint)
					ui.TextInput(c.Key("c"), &b.rates[i].cur).Width(80).Font(fontMono)
					ui.Text(c, "=").TextColor(tk.Faint)
					ui.NumberInput(c.Key("v"), &b.rates[i].v, 0, 1e6, 0.01).Width(110)
					ui.Text(c, b.base).TextColor(tk.Faint)
				})
			}, func() {
				if a.iconButton(c, tk, iTrash, "", tr("删除这个汇率"), false, 0).Clicked() && i < len(b.rates) {
					b.rates = slices.Delete(b.rates, i, i+1)
				}
			})
		}
		rowCustom(c, tk, "addrate", func() {
			ui.Text(c, tr("手动汇率覆盖自动获取的值。没有汇率的币种不计入合计，费用侧栏里会提示。")).FontSize(11.5).TextColor(tk.Muted)
		}, func() {
			if accentButton(c, tk, tr("添加汇率"), iPlus).Clicked() {
				b.rates = append(b.rates, rateRow{cur: "USD", v: 7})
			}
		})
	})
	a.block(c, tk, tr("到期提醒"), nil, func() {
		rowi(c, tk, "remind", tr("新服务器默认提前"), tr("只对没开自动续费的服务器提醒；每个服务器可以在编辑页单独设置"), func() {
			for _, d := range remindChoices {
				if chip(c, tk, fmt.Sprintf("d%d", d), fmt.Sprintf(tr("%d 天"), d), b.remind[d]).Clicked() {
					b.remind[d] = !b.remind[d]
				}
			}
		})
	})
	a.block(c, tk, tr("流量提醒"), nil, func() {
		rowi(c, tk, "warn", tr("用量达到"), tr("每个计费周期每档只提醒一次"), func() {
			for _, d := range warnChoices {
				if chip(c, tk, fmt.Sprintf("w%d", d), fmt.Sprintf("%d%%", d), b.warns[d]).Clicked() {
					b.warns[d] = !b.warns[d]
				}
			}
		})
	})
	if sig := b.sig(); sig != b.last && a.svc.billing != nil {
		b.last = sig
		if err := a.svc.billing.SaveSettings(b.settings()); err != nil {
			errorBox(c, tk, tr("保存失败：")+shortErr(err.Error()))
		}
		a.refreshBilling()
	}
}

// fxRows shows the rate each currency of the servers is converted with (manual or fetched, with the source and time),
// the state of the automatic rates and 立即更新.
func (a *App) fxRows(c *ui.Context, tk *Tokens, b *billSetState) {
	sum := a.billSum
	if b.auto {
		rowCustom(c, tk, "fxstate", func() {
			switch {
			case a.fxBusy:
				ui.Text(c, tr("正在获取汇率…")).FontSize(12).TextColor(tk.Muted)
			case !sum.Fx.At.IsZero():
				ui.Text(c, tr("来源 ")+sum.Fx.Source+tr(" · 更新于 ")+fxWhen(sum.Fx.At)).FontSize(12).TextColor(tk.Muted)
			default:
				ui.Text(c, tr("还没有获取过汇率。")).FontSize(12).TextColor(tk.Muted)
			}
			if sum.Fx.Err != "" && !a.fxBusy {
				ui.Text(c, tr("最近一次获取失败：")+shortErr(sum.Fx.Err)).FontSize(11.5).TextColor(tk.Warn)
			}
			if a.fxMsg != "" && !a.fxBusy {
				ui.Text(c, a.fxMsg).FontSize(11.5).TextColor(tk.Faint)
			}
		}, func() {
			btn := smallButton(c, tk, tr("立即更新"), nil)
			if a.fxBusy {
				btn.Disabled(true)
			}
			if btn.Clicked() {
				a.refreshRates()
			}
		})
	}
	if len(sum.Rates) == 0 && len(sum.MissingFor) == 0 {
		return
	}
	rowCustom(c, tk, "fxinuse", func() {
		ui.Text(c, tr("正在使用的汇率")).FontSize(13)
		for _, r := range sum.Rates {
			from := tr("手动")
			if !r.Manual {
				from = tr("自动 · ") + r.Source
				if !r.At.IsZero() {
					from += " · " + fxWhen(r.At)
				}
			}
			ui.Text(c.Key("r-"+r.Cur), fmt.Sprintf("1 %s = %s %s · %s", r.Cur, rateText(r.Rate), sum.Base, from)).FontSize(12).FontFeatures("tnum").TextColor(tk.Muted)
		}
		for _, m := range sum.MissingFor {
			ui.Text(c.Key("m-"+m), m+tr(" · 没有汇率，不计入合计")).FontSize(12).TextColor(tk.Warn)
		}
	}, nil)
}
