package gui

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

var currencySymbol = map[string]string{"CNY": "¥", "USD": "$", "EUR": "€", "GBP": "£", "JPY": "JP¥", "HKD": "HK$", "SGD": "S$", "CAD": "C$", "AUD": "A$", "RUB": "₽"}

func moneySym(cur string) string {
	if s, ok := currencySymbol[cur]; ok {
		return s
	}
	return cur + " "
}

// money formats n in the currency: ¥1,234.56.
func money(cur string, n float64) string {
	neg := ""
	if n < 0 {
		neg, n = "-", -n
	}
	return neg + moneySym(cur) + num2(n)
}

// num2 is a non-negative amount with two decimals and thousands separators: 1,234.56.
func num2(n float64) string {
	s := strconv.FormatFloat(n, 'f', 2, 64)
	i := strings.IndexByte(s, '.')
	ip, fp := s[:i], s[i:]
	var b strings.Builder
	for k, r := range ip {
		if k > 0 && (len(ip)-k)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String() + fp
}

// rateText writes a rate with as many decimals as it needs: 7.1234, 0.047761, 152.37.
func rateText(r float64) string {
	d := 6
	switch {
	case r >= 100:
		d = 2
	case r >= 1:
		d = 4
	}
	s := strconv.FormatFloat(r, 'f', d, 64)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// fxWhen is the time rates were fetched, in local time: 2026-11-17 08:00.
func fxWhen(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// fxLine says where the rates come from: "汇率：Frankfurter (ECB) · 更新于 2026-11-17 08:00", the manual-only and the
// failed cases included. Empty when no rate is in use.
func fxLine(sum billSummary) string {
	auto, manual := false, false
	for _, r := range sum.Rates {
		auto = auto || !r.Manual
		manual = manual || r.Manual
	}
	var parts []string
	switch {
	case auto && sum.Fx.Source != "":
		parts = append(parts, tr("汇率：")+sum.Fx.Source+tr(" · 更新于 ")+fxWhen(sum.Fx.At))
	case manual:
		parts = append(parts, tr("汇率：手动填写"))
	}
	if auto && manual {
		parts = append(parts, tr("手动填写的优先"))
	}
	if sum.Fx.Auto && sum.Fx.Err != "" {
		if sum.Fx.At.IsZero() {
			parts = append(parts, tr("自动获取失败"))
		} else {
			parts = append(parts, tr("最近一次获取失败，使用上次的汇率"))
		}
	}
	return strings.Join(parts, tr("；"))
}

// billTip is the tooltip of the status-bar entry: the monthly total in the base currency, the cost in every currency
// the servers are billed in with what it comes to, and where the rates come from.
func billTip(sum billSummary) string {
	if sum.Base == "" {
		return tr("费用与续费")
	}
	lines := []string{fmt.Sprintf(tr("每月合计 %s（按当前汇率折算为 %s）"), money(sum.Base, sum.Month), sum.Base)}
	if len(sum.ByCur) > 0 {
		lines = append(lines, tr("按币种："))
	}
	for _, t := range sum.ByCur {
		l := t.Cur + " " + num2(t.Monthly) + tr("/月")
		switch {
		case t.Cur == sum.Base:
		case t.NoRate:
			l += tr(" · 缺少汇率，未计入合计")
		default:
			kind := tr("自动")
			if t.Manual {
				kind = tr("手动")
			}
			l += " ≈ " + money(sum.Base, t.MonthlyBase) + fmt.Sprintf(tr("（1 %s = %s，%s）"), t.Cur, rateText(t.Rate), kind)
		}
		if t.OneOff > 0 {
			l += fmt.Sprintf(tr(" · 另有一次性 %s %s"), t.Cur, num2(t.OneOff))
		}
		lines = append(lines, "  "+l)
	}
	if fl := fxLine(sum); fl != "" {
		lines = append(lines, fl)
	}
	if len(sum.MissingFor) > 0 {
		lines = append(lines, tr("缺少 ")+strings.Join(sum.MissingFor, tr("、"))+tr(" 的汇率，可在设置 › 费用里填写。"))
	}
	return strings.Join(lines, "\n")
}

// fetchRatesIfDue fetches the exchange rates in the background when the summary says they are due (a server in a new
// currency, or rates older than 12 hours), then re-reads the totals.
func (a *App) fetchRatesIfDue() {
	bs := a.svc.billing
	if bs == nil || !a.billSum.NeedFx || a.fxBusy || (a.Win == nil && a.testUpdate == nil) {
		return
	}
	a.fxBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		fetched, _ := bs.RefreshRatesIfStale(ctx)
		a.update(func() {
			a.fxBusy = false
			if fetched {
				a.billSum.NeedFx = false // a failure is recorded and waits; never loop
				a.refreshBilling()
			}
		})
	}()
}

// refreshRates is 立即更新 of the billing settings.
func (a *App) refreshRates() {
	bs := a.svc.billing
	if bs == nil || a.fxBusy {
		return
	}
	a.fxBusy, a.fxMsg = true, ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		err := bs.RefreshRates(ctx)
		a.update(func() {
			a.fxBusy = false
			if err != nil {
				a.fxMsg = tr("更新失败：") + shortErr(err.Error())
			} else {
				a.fxMsg = tr("汇率已更新")
			}
			a.refreshBilling()
		})
	}()
}

// price is a short list price: $6 or ¥29.89.
func price(cur string, n float64) string {
	return moneySym(cur) + strconv.FormatFloat(n, 'f', -1, 64)
}

func cycleLabel(months int) string {
	switch months {
	case 0:
		return tr("一次性")
	case 1:
		return tr("月")
	case 3:
		return tr("季")
	case 6:
		return tr("半年")
	case 12:
		return tr("年")
	}
	return fmt.Sprintf(tr("%d 个月"), months)
}

// billPanel is the 费用与续费 sidebar.
type billPanel struct {
	sum billSummary
	err string
}

// refreshBilling reloads the totals shown in the title bar and the sidebar. It reads the store, so
// it is called from handlers (open, save, settings), never from the view.
func (a *App) refreshBilling() {
	if a.svc.billing == nil {
		return
	}
	sum, err := a.svc.billing.Summary(time.Now())
	if err != nil {
		a.billErr = err.Error()
		return
	}
	a.billErr = ""
	a.billSum = sum
	a.billByID = make(map[string]billRow, len(sum.Rows))
	for _, r := range sum.Rows {
		a.billByID[r.ServerID] = r
	}
	if a.bill != nil {
		a.bill.sum = sum
	}
	a.fetchRatesIfDue()
	// The quota and the billing day live in the billing row, and the cards' traffic bars and the list's columns read
	// them through the traffic cache: whenever billing is re-read, that is re-read too.
	a.refreshTraffic()
}

// BillingChanged tells the window that billing data moved (a reminder tick advanced a due date, say).
func (a *App) BillingChanged() {
	a.update(a.refreshBilling)
}

func (a *App) openBilling() {
	a.takeSlot()
	a.refreshBilling()
	a.bill = &billPanel{sum: a.billSum, err: a.billErr}
}

// billNarrow is the window width under which the status-bar entry drops its "费用 · 本月" words.
const billNarrow = 560

// billShort is the window width under which the button with no costs yet says just 费用: under it the status bar
// keeps all three labels only so.
const billShort = 400

// billingButton is the status-bar entry at the bottom left: "费用 · 本月 ¥1,234" (the monthly total in the base
// currency, at the current rates; "¥1,234/月" in a narrow window). Its tooltip breaks the total down by currency.
func (a *App) billingButton(c *ui.Context, tk *Tokens) {
	if a.svc.billing == nil {
		return
	}
	label := tr("费用与续费")
	if w := a.sizes().winW; w > 0 && w < billShort {
		label = tr("费用") // the tip still says it all; the terminals and the assistant keep their labels too
	}
	if len(a.billSum.Rows) > 0 {
		label = tr("费用 · 本月 ") + money(a.billSum.Base, a.billSum.Month)
		if w := a.sizes().winW; w > 0 && w < billNarrow {
			label = money(a.billSum.Base, a.billSum.Month) + tr("/月")
		}
	}
	if a.iconButtonTone(c, tk, iWallet, label, billTip(a.billSum), a.bill != nil, 0, len(a.billSum.MissingFor) > 0).Clicked() {
		if a.bill != nil {
			a.bill = nil
		} else {
			a.openBilling()
		}
	}
}

func (a *App) billSheet(c *ui.Context, tk *Tokens, width float32, docked bool) {
	b := a.bill
	sum := b.sum
	sub := ""
	if len(sum.Rates) > 0 {
		var parts []string
		for _, r := range sum.Rates {
			parts = append(parts, fmt.Sprintf("1 %s = %s", r.Cur, rateText(r.Rate)))
		}
		sub = strings.Join(parts, " · ") + " " + sum.Base
	} else if bs := a.svc.billing; bs != nil {
		st := bs.Settings()
		var parts []string
		for _, cur := range sortedKeys(st.Rates) {
			if cur != st.Base {
				parts = append(parts, fmt.Sprintf("1 %s = %s", cur, strconv.FormatFloat(st.Rates[cur], 'f', -1, 64)))
			}
		}
		if len(parts) > 0 {
			sub = strings.Join(parts, " · ") + " " + st.Base
		}
	}
	a.sheetFrame(c, tk, "billing", width, docked, func() { a.bill = nil },
		func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, tr("费用与续费")).FontWeight(650).FontSize(14).SingleLine()
				if sub != "" {
					ui.Text(c, sub).FontSize(11.5).TextColor(tk.Muted).SingleLine()
				}
			})
		}, nil,
		func() {
			if a.bill == nil {
				return
			}
			ui.Scroll(c).Grow(1).Basis(0).Children(func() {
				ui.Column(c).Padding(14).Gap(14).Children(func() {
					if a.svc.billing == nil {
						ui.Text(c, tr("费用功能还没有就绪。")).TextColor(tk.Muted)
						return
					}
					errorBox(c, tk, b.err)
					a.billTotals(c, tk, sum)
					if len(sum.Rows) == 0 {
						ui.Text(c, tr("还没有填写费用。在服务器的编辑页里填写价格和到期日后，这里会列出续费。")).FontSize(12.5).TextColor(tk.Muted)
					}
					groups := []struct{ id, title string }{{"expired", tr("已过期")}, {"7d", tr("7 天内")}, {"30d", tr("30 天内")}, {"later", tr("之后")}, {"nodue", tr("未填到期日")}}
					for _, g := range groups {
						var rows []billRow
						for _, r := range sum.Rows {
							if r.Group == g.id {
								rows = append(rows, r)
							}
						}
						if len(rows) == 0 {
							continue
						}
						section(c, tk, g.title, func() {
							ui.Column(c).Children(func() {
								for i, r := range rows {
									a.billRow(c, tk, r, i > 0)
								}
							})
						})
					}
				})
			})
			ui.Row(c).Padding(10, 14).GapX(8).GapY(8).Wrap().Shrink(0).BorderWidth(1, 0, 0, 0).BorderColor(tk.Line).Children(func() {
				if ui.Button(c, tr("提醒与汇率")).Clicked() {
					a.openSettings(tr("费用"))
					return
				}
				ui.Spacer(c)
				if ui.Button(c, tr("导出 CSV")).Clicked() {
					a.exportBillingCSV()
				}
			})
		})
}

func (a *App) billTotals(c *ui.Context, tk *Tokens, sum billSummary) {
	ui.Row(c.Key("bsum")).Radius(9).Border(1, tk.Line).Clip().Children(func() {
		cell := func(i int, label, val string) {
			cl := ui.Column(c.Key(label)).Grow(1).Basis(0).Padding(10, 12).Gap(1)
			if i > 0 {
				cl.BorderWidth(0, 0, 0, 1).BorderColor(tk.Line)
			}
			cl.Children(func() {
				ui.Text(c, val).FontSize(19).FontWeight(600).FontFeatures("tnum")
				ui.Text(c, label).FontSize(11.5).TextColor(tk.Muted)
			})
		}
		cell(0, tr("每月合计"), money(sum.Base, sum.Month))
		cell(1, tr("全年预计"), money(sum.Base, sum.Year))
	})
	if fl := fxLine(sum); fl != "" {
		ui.Text(c, fl).FontSize(11.5).TextColor(tk.Faint)
	}
	if sum.OneOff > 0 {
		ui.Text(c, tr("另有一次性费用 ")+money(sum.Base, sum.OneOff)+tr("，不计入月均。")).FontSize(11.5).TextColor(tk.Faint)
	}
	if len(sum.MissingFor) > 0 {
		ui.Row(c.Key("miss")).Gap(8).Padding(8, 10).Radius(8).Background(tk.WarnWeak).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iInfo).FontSize(14).TextColor(tk.Warn).Shrink(0)
			ui.Text(c, tr("缺少 ")+strings.Join(sum.MissingFor, tr("、"))+tr(" 的汇率，这些服务器没有计入合计。")).FontSize(12).Grow(1).Basis(0).MinWidth(0)
			if smallButton(c, tk, tr("去设置"), nil).Clicked() {
				a.openSettings(tr("费用"))
			}
		})
	}
}

// billRow is one renewal: date badge, name and price line, and the renew button.
func (a *App) billRow(c *ui.Context, tk *Tokens, r billRow, sep bool) {
	noDue := r.Due.IsZero()
	soon := r.DaysLeft <= 7 && !r.Auto && !noDue
	row := ui.Row(c.Key("bill-"+r.ServerID)).Gap(10).Padding(9, 0).AlignItems(ui.Center)
	if sep {
		row.BorderWidth(1, 0, 0, 0).BorderColor(tk.Line)
	}
	row.Children(func() {
		badge := ui.Column(c).Width(42).Shrink(0).AlignItems(ui.Center).Padding(4, 0).Radius(7).Border(1, tk.Line)
		if soon {
			badge.BorderColor(tk.Warn).Background(tk.WarnWeak)
		}
		badge.Children(func() {
			col := tk.Fg
			if soon {
				col = tk.Warn
			}
			if noDue {
				ui.Text(c, "—").FontSize(15).FontWeight(600).TextColor(tk.Faint)
				ui.Text(c, tr("无日期")).FontSize(10).TextColor(tk.Faint)
				return
			}
			ui.Textf(c, "%d", r.Due.Day()).FontSize(15).FontWeight(600).FontFeatures("tnum").TextColor(col)
			ui.Textf(c, tr("%d 月"), int(r.Due.Month())).FontSize(10).TextColor(tk.Faint)
		})
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			ui.Text(c, r.Alias).FontWeight(600).SingleLine()
			status := fmt.Sprintf(tr("还有 %d 天"), r.DaysLeft)
			switch {
			case noDue:
				status = tr("未填到期日")
			case r.Auto:
				status = tr("自动续费")
			case r.DaysLeft < 0:
				status = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
			case r.DaysLeft == 0:
				status = tr("今天到期")
			}
			prov := ""
			if r.Provider != "" {
				prov = r.Provider + " · "
			}
			line := fmt.Sprintf("%s%s/%s · %s", prov, price(r.Currency, r.Price), cycleLabel(r.CycleMonths), status)
			ui.Text(c, line).FontSize(11.5).TextColor(map[bool]ui.Color{true: tk.Bad, false: tk.Faint}[r.DaysLeft < 0 && !r.Auto && !noDue]).SingleLine()
		})
		switch {
		case noDue && r.RenewURL == "":
		case r.Auto:
			ui.Text(c, tr("自动")).FontSize(11).FontWeight(600).Padding(1, 8).Radius(999).Background(tk.OKWeak).TextColor(tk.OK).Shrink(0)
		default:
			var btn ui.Element
			if soon {
				btn = accentButton(c, tk, tr("续费"), iExt)
			} else {
				btn = smallButton(c, tk, tr("续费"), iExt)
			}
			btn.Label(tr("续费 ") + r.Alias)
			if btn.Clicked() {
				a.renew(r.ServerID, r.RenewURL)
			}
		}
	})
}

func sortedKeys(m map[string]float64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// renew opens the renewal page, or the server's detail when it has none.
func (a *App) renew(id, url string) {
	if url != "" {
		a.open(url)
		return
	}
	a.openDetail(id)
}

func (a *App) exportBillingCSV() {
	bs := a.svc.billing
	if bs == nil {
		return
	}
	data, err := bs.CSV(time.Now())
	if err != nil {
		a.bill.err = tr("导出失败：") + shortErr(err.Error())
		return
	}
	name := tr("servermaster-费用-") + time.Now().Format("20060102") + ".csv"
	a.pickSaveExt(tr("导出费用"), name, "csv", func(path string) {
		if path == "" {
			return
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			if a.bill != nil {
				a.bill.err = tr("保存失败：") + shortErr(err.Error())
			}
			return
		}
		a.toastMsg = tr("已导出到 ") + path
	})
}

// dueCard is the detail sheet's 费用: price, next due date and the renew button.
func (a *App) dueCard(c *ui.Context, tk *Tokens, id string) {
	r, ok := a.billByID[id]
	if !ok {
		return
	}
	section(c, tk, tr("费用与到期"), func() {
		rows := [][2]string{{tr("价格"), price(r.Currency, r.Price) + " / " + cycleLabel(r.CycleMonths)}}
		if !r.Due.IsZero() {
			left := fmt.Sprintf(tr("还有 %d 天"), r.DaysLeft)
			switch {
			case r.Auto:
				left = tr("自动续费")
			case r.DaysLeft < 0:
				left = fmt.Sprintf(tr("已过期 %d 天"), -r.DaysLeft)
			}
			rows = append(rows, [2]string{tr("下次到期"), r.Due.Format("2006-01-02") + tr("（") + left + tr("）")})
		}
		var links []kvLink
		if !r.Auto && !r.Due.IsZero() {
			l := kvLink{Row: 0, Text: tr("去续费"), Tip: tr("没有填写续费页面，可在编辑连接信息里添加")}
			if r.RenewURL != "" {
				l.Tip, l.Click = tr("打开服务商的续费页面"), func() { a.renew(id, r.RenewURL) }
			}
			links = append(links, l)
		}
		kvListLinks(c, tk, rows, links...)
	})
}
