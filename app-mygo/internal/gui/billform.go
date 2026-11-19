package gui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// The 费用 group of the server form: price, cycle, due date, reminders and the traffic quota.
// It reads and writes the billing row of the server through the store.

var (
	cycleChoices = []struct {
		label  string
		months int
	}{{tr("月"), 1}, {tr("季"), 3}, {tr("半年"), 6}, {tr("年"), 12}, {tr("一次性"), 0}}
	modeChoices   = []struct{ label, id string }{{tr("进出合计"), "both"}, {tr("只算出站"), "out"}, {tr("取较大者"), "max"}}
	remindChoices = []int{14, 7, 3, 1} // what the settings page offers
	formRemind    = []int{7, 3, 1}     // the server form leaves out 14 days (one already chosen is kept when saving)
	currencyList  = []string{"CNY", "USD", "EUR", "GBP", "JPY", "HKD"}
)

const (
	mbyte = int64(1e6)
	gbyte = int64(1e9) // providers quote decimal units (traffic.FormatBytes)
	tbyte = int64(1e12)
)

type billForm struct {
	exists   bool
	price    float64
	cur      string
	cycleIdx int
	due      string
	auto     bool
	remind   map[int]bool
	quota    float64
	unitIdx  int // 0 GB, 1 TB
	billDay  float64
	modeIdx  int
}

func (a *App) initBillingForm(f *serverForm) {
	b := &billForm{cur: "CNY", cycleIdx: 0, remind: map[int]bool{7: true, 3: true, 1: true}, billDay: 1}
	if st := a.svc.billing; st != nil {
		if s := st.Settings(); s.Base != "" {
			b.cur = s.Base
		}
		if len(st.Settings().RemindDays) > 0 {
			b.remind = map[int]bool{}
			for _, d := range st.Settings().RemindDays {
				b.remind[d] = true
			}
		}
	}
	f.bill = b
	if !f.editing || a.Core == nil || a.Core.Store == nil {
		return
	}
	all, err := a.Core.Store.AllBilling(context.Background())
	if err != nil {
		return
	}
	row, ok := all[f.sv.ID]
	if !ok {
		return
	}
	b.exists = true
	b.price, b.cur, b.due, b.auto = row.Price, row.Currency, row.NextDue, row.AutoRenew
	for i, c := range cycleChoices {
		if c.months == row.CycleMonths {
			b.cycleIdx = i
		}
	}
	if row.RemindDays != nil {
		b.remind = map[int]bool{}
		for _, d := range row.RemindDays {
			b.remind[d] = true
		}
	}
	switch {
	case row.TrafficQuota >= tbyte && row.TrafficQuota%tbyte == 0:
		b.quota, b.unitIdx = float64(row.TrafficQuota/tbyte), 1
	case row.TrafficQuota > 0:
		b.quota = float64(row.TrafficQuota) / float64(gbyte)
	}
	if row.BillingDay > 0 {
		b.billDay = float64(row.BillingDay)
	}
	for i, m := range modeChoices {
		if m.id == row.TrafficMode {
			b.modeIdx = i
		}
	}
}

// blank reports whether every field of the group is empty.
func (b *billForm) blank() bool { return b.price == 0 && b.due == "" && b.quota == 0 }

// empty reports whether there is nothing to validate or save: blank, and no row to clear.
func (b *billForm) empty() bool { return !b.exists && b.blank() }

// validate checks the group; "" means fine.
func (b *billForm) validate() string {
	if b.empty() {
		return ""
	}
	if b.price < 0 {
		return tr("价格不能是负数")
	}
	if strings.TrimSpace(b.due) != "" {
		due, ok := parseDue(b.due, time.Now())
		if !ok {
			return fmt.Sprintf(tr("无法识别到期日，推荐写成 %s"), dueExample(time.Now()))
		}
		b.due = due // written as year-month-day from here on
	}
	if b.quota < 0 {
		return tr("流量额度不能是负数")
	}
	if b.billDay < 1 || b.billDay > 31 {
		return tr("计费日要在 1 到 31 之间")
	}
	return ""
}

// row builds the store row; the server id is filled in by the caller.
func (b *billForm) row(id string) store.Billing {
	var days []int
	for _, d := range remindChoices {
		if b.remind[d] {
			days = append(days, d)
		}
	}
	slices.SortFunc(days, func(x, y int) int { return y - x })
	unit := gbyte
	if b.unitIdx == 1 {
		unit = tbyte
	}
	return store.Billing{
		ServerID: id, Price: b.price, Currency: b.cur, CycleMonths: cycleChoices[b.cycleIdx].months,
		NextDue: b.due, AutoRenew: b.auto, RemindDays: days,
		TrafficQuota: int64(b.quota * float64(unit)), TrafficMode: modeChoices[b.modeIdx].id, BillingDay: int(b.billDay),
	}
}

func (a *App) billingFields(c *ui.Context, tk *Tokens, f *serverForm) {
	b := f.bill
	if b == nil {
		return
	}
	field := func(label, hint string, build func()) { fieldRow(c, tk, label, hint, build) }
	ui.Text(c, tr("费用（可选）")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).Margin(6, 0, 0, 0)
	cur := append([]string(nil), currencyList...)
	if !slices.Contains(cur, b.cur) {
		cur = append(cur, b.cur)
	}
	ui.Row(c.Key("bill-price")).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("价格"), "", func() { ui.NumberInput(c, &b.price, 0, 1e9, 1) })
		})
		ui.Column(c).Width(100).Children(func() {
			field(tr("币种"), "", func() { ui.Combobox(c, &b.cur, cur) })
		})
		ui.Column(c).Shrink(0).Children(func() {
			field(tr("自动续费"), "", func() {
				// As tall as the inputs beside it, with the switch in the middle of that height.
				ui.Row(c.Key("auto-sw")).MinHeight(billInputH).AlignItems(ui.Center).Children(func() { ui.Switch(c, &b.auto) })
			})
		})
	})
	labels := make([]string, len(cycleChoices))
	for i, ch := range cycleChoices {
		labels[i] = tr(ch.label)
	}
	field(tr("周期"), "", func() { a.segmentedFit(c, tk, "bill-cycle", &b.cycleIdx, a.formInnerWidth(), true, labels...) })
	ui.Row(c.Key("bill-due")).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
			field(tr("下次到期日"), "", func() {
				in := ui.TextInput(c, &b.due).Font(fontMono).FontSize(12.5)
				// Whatever way it was written, it becomes year-month-day once the field is left; what cannot be
				// read is said under the field, with the way to write it.
				if due, ok := parseDue(b.due, time.Now()); ok {
					if in.FocusLeft() && due != b.due {
						b.due = due
					}
				} else if strings.TrimSpace(b.due) != "" {
					ui.Text(c, fmt.Sprintf(tr("无法识别这个日期，推荐写成 %s"), dueExample(time.Now()))).FontSize(11.5).TextColor(tk.Warn)
				}
			})
		})
		if !b.auto {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				field(tr("提前提醒"), "", func() {
					ui.Row(c).Gap(6).Wrap().Children(func() {
						for _, d := range formRemind {
							if chip(c, tk, fmt.Sprintf("r%d", d), fmt.Sprintf(tr("%d 天"), d), b.remind[d]).Clicked() {
								b.remind[d] = !b.remind[d]
							}
						}
					})
				})
			})
		}
	})
	ui.Text(c, tr("流量额度（可选）")).FontSize(11.5).FontWeight(650).TextColor(tk.Faint).Margin(6, 0, 0, 0)
	ui.Row(c.Key("bill-quota")).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).Width(130).Shrink(0).Children(func() {
			field(tr("每月额度"), "", func() { plainNumber(c, &b.quota, 130, 9) })
		})
		ui.Column(c).Width(96).Shrink(0).Children(func() {
			field(tr("单位"), "", func() { ui.Segmented(c, &b.unitIdx, "GB", "TB").FillEqually() })
		})
		ui.Column(c).Width(56).Shrink(0).Children(func() {
			field(tr("计费日"), "", func() { plainNumber(c, &b.billDay, 56, 2) })
		})
	})
	ml := make([]string, len(modeChoices))
	for i, m := range modeChoices {
		ml[i] = tr(m.label)
	}
	field(tr("计费口径"), "", func() { a.segmentedFit(c, tk, "bill-mode", &b.modeIdx, a.formInnerWidth(), true, ml...) })
}

// saveBilling stores the group after the server is saved. It runs on the save goroutine.
func (a *App) saveBilling(f *serverForm, id string) error {
	if a.viewOnly() {
		return errViewOnly()
	}
	if f.bill == nil || a.Core == nil || a.Core.Store == nil {
		return nil
	}
	ctx := context.Background()
	switch {
	case f.bill.blank():
		if f.bill.exists { // the user cleared the whole group
			return a.Core.BillingDelete(ctx, id)
		}
		return nil
	case f.bill.due == "":
		// A traffic plan without a renewal date: the core's validated path needs a date, the store does not.
		return a.Core.Store.SaveBilling(ctx, f.bill.row(id))
	}
	return a.Core.BillingSave(ctx, f.bill.row(id))
}

// billInputH is the height of the form's single-line inputs; the switch of 自动续费 is centred in a box that tall.
const billInputH = 34
