package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/attention"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

func attnCount(tt *ui.Tester, s string) int {
	n := 0
	for _, x := range tt.Texts() {
		if x == s {
			n++
		}
	}
	return n
}

func attnApp(t *testing.T, w, h int) (*App, *ui.Tester) {
	t.Helper()
	a, _, _, _ := m34App(t)
	a.attn.graceSet, a.attn.grace = true, 0
	tt := ui.NewTesterWith(a.View, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	if err := tt.Click("需要处理"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	return a, tt
}

func attnStored(a *App) *attention.State { return attention.Load(context.Background(), a.Core.Store) }

func attnOff(id string) monitor.Snapshot {
	return monitor.Snapshot{ID: id, Status: monitor.Offline, Reasons: []string{"离线"}, Err: "timeout"}
}

func TestAttnEveryRowHasTheTwoButtonsAndHandledHidesIt(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	wantTexts(t, tt, "5 件事需要处理", "la-backup 离线")
	// every button is in the text list twice (its label and its text)
	if n := attnCount(tt, "忽略"); n != 10 || attnCount(tt, "已处理") != 10 {
		t.Fatalf("buttons: 忽略 %d, 已处理 %d in %q", n, attnCount(tt, "已处理"), tt.Texts())
	}
	shot(t, tt, "attn-dismiss-open")
	if err := tt.Click("已处理"); err != nil { // the first row: the offline server
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return attnStored(a).Hidden("off-la-backup") })
	tt.Frame()
	noTexts(t, tt, "la-backup 离线", "5 件事需要处理")
	wantTexts(t, tt, "4 件事需要处理")

	// The problem is still there: it stays hidden.
	a.apply(map[string]monitor.Snapshot{"la-backup": attnOff("la-backup")})
	tt.Frame()
	noTexts(t, tt, "la-backup 离线")
	// It recovers: the record goes, and when it fails again it is shown again.
	a.apply(map[string]monitor.Snapshot{"la-backup": {ID: "la-backup", Status: monitor.OK}})
	tt.Frame()
	if attnStored(a).Hidden("off-la-backup") {
		t.Fatal("the handled record should be cleared once the server is back")
	}
	a.apply(map[string]monitor.Snapshot{"la-backup": attnOff("la-backup")})
	tt.Frame()
	wantTexts(t, tt, "la-backup 离线", "5 件事需要处理")
}

func TestAttnHandledSurvivesStartUpWithoutData(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	if err := tt.Click("已处理"); err != nil {
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return attnStored(a).Hidden("off-la-backup") })
	// A restarted window has no sample for the server yet: that is not a recovery.
	b := New(a.Core)
	b.attn.graceSet, b.attn.grace = true, 0
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	b.attention()
	if !attnStored(b).Hidden("off-la-backup") {
		t.Fatal("without data the handled record must stay")
	}
}

func TestAttnIgnoreSticksAndRestores(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	if err := tt.Click("忽略"); err != nil {
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return attnStored(a).Hidden("off-la-backup") })
	tt.Frame()
	noTexts(t, tt, "la-backup 离线")
	wantTexts(t, tt, "4 件事需要处理", "已忽略 1 项")
	// recovery and a new failure: still ignored
	a.apply(map[string]monitor.Snapshot{"la-backup": {ID: "la-backup", Status: monitor.OK}})
	tt.Frame()
	a.apply(map[string]monitor.Snapshot{"la-backup": attnOff("la-backup")})
	tt.Frame()
	noTexts(t, tt, "la-backup 离线")
	if !attnStored(a).Hidden("off-la-backup") {
		t.Fatal("an ignore must survive recovery")
	}
	// the folded part: open it, restore
	if err := tt.Click("已忽略 1 项"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	wantTexts(t, tt, "la-backup 离线", "恢复提示")
	shot(t, tt, "attn-dismiss-ignored")
	if err := tt.Click("恢复提示"); err != nil {
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return !attnStored(a).Hidden("off-la-backup") })
	tt.Frame()
	wantTexts(t, tt, "5 件事需要处理", "la-backup 离线")
	noTexts(t, tt, "已忽略 1 项")
}

func TestAttnRenewalWithANewDateIsANewEvent(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	var due attention.Event
	for _, it := range a.attention() {
		if it.kind == attention.KindDue && it.server == "tokyo-web-01" {
			due = it.event()
		}
	}
	if !strings.Contains(due.Key, "@20") {
		t.Fatalf("the due key should carry the date: %q", due.Key)
	}
	a.attnDecide(due, "ignore")
	attnWait(t, a, tt, func() bool { return attnStored(a).Hidden(due.Key) })
	tt.Frame()
	noTexts(t, tt, "tokyo-web-01 即将到期")
	r := a.billByID["tokyo-web-01"]
	r.Due, r.DaysLeft = r.Due.AddDate(0, 0, 2), r.DaysLeft+2 // renewed, the next period is also within the week
	a.billByID["tokyo-web-01"] = r
	tt.Frame()
	wantTexts(t, tt, "tokyo-web-01 即将到期")
	if len(attnStored(a).Ignored) != 0 {
		t.Fatalf("the ignore of the old date should be dropped: %+v", attnStored(a).Ignored)
	}
}

func TestAttnDecisionsPersistAcrossRestart(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	if err := tt.Click("忽略"); err != nil {
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return attnStored(a).Hidden("off-la-backup") })
	b := New(a.Core)
	if err := b.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ig := b.attnState().IgnoredList(); len(ig) != 1 || ig[0].Title != "la-backup 离线" {
		t.Fatalf("after a restart: %+v", ig)
	}
}

func TestAttnAllDoneThenBarGoesAway(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	for _, it := range a.attention() {
		a.attnDecide(it.event(), "handled")
	}
	attnWait(t, a, tt, func() bool { return len(attnStored(a).Dismissed) == 5 })
	tt.Frame()
	noTexts(t, tt, "件事需要处理", "需要处理")
}

// Once everything is ignored (or partly handled) the banner just goes - no 都处理好了 - and the ignored prompts are
// restored from 设置 › 监控与告警.
func TestAttnAllIgnoredBarGoesRestoreInSettings(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	for i, it := range a.attention() {
		mode := "ignore"
		if i == 0 {
			mode = "handled"
		}
		a.attnDecide(it.event(), mode)
	}
	attnWait(t, a, tt, func() bool { return len(attnStored(a).Ignored) == 4 })
	tt.Frame()
	noTexts(t, tt, "都处理好了", "需要处理", "已忽略 4 项")

	a.openSettings("监控与告警")
	tt.Frame()
	wantTexts(t, tt, "已忽略的提示", "已忽略 4 项")
	if err := tt.Click("已忽略"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if n := attnCount(tt, "恢复提示"); n != 2*4 { // label + text per button
		t.Fatalf("want 4 restore buttons, got %d: %q", n, tt.Texts())
	}
	shot(t, tt, "attn-ignored-in-settings")
	if err := tt.Click("恢复提示"); err != nil {
		t.Fatal(err)
	}
	attnWait(t, a, tt, func() bool { return len(attnStored(a).Ignored) == 3 })
	a.settings = nil
	tt.Advance(attnShowAfter + time.Second)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	wantTexts(t, tt, "1 件事需要处理", "已忽略 3 项")
}

// The assistant handling the last event takes the banner away at once too (no 40 s wait, no note).
func TestAttnDecidedElsewhereGoesAtOnce(t *testing.T) {
	a, tt := attnApp(t, 1100, 900)
	st := a.attnState()
	for _, it := range a.attention() {
		st.Handle(it.key, a.attnClock()) // as the action does, without the window's attnDecide
	}
	tt.Frame()
	tt.Frame()
	noTexts(t, tt, "都处理好了", "需要处理")
}

func TestAttnNarrowAndDarkKeepButtonsInside(t *testing.T) {
	for _, w := range []int{900, 560, 420} {
		a, tt := attnApp(t, w, 900)
		a.themeMode = ThemeDark
		tt.Frame()
		for _, s := range []string{"忽略", "已处理"} {
			r, ok := tt.Find(s)
			if !ok || r.X < 0 || r.X+r.W > float32(w) {
				t.Errorf("w=%d: %q at %+v is outside the window", w, s, r)
			}
		}
		shot(t, tt, "attn-dismiss-dark-"+strings.TrimSpace(string(rune('0'+w/100)))+"xx")
	}
}

func TestAttnManyEventsScrollInsideTheBar(t *testing.T) {
	a, tt := attnApp(t, 1100, 520)
	_ = a
	if r, ok := tt.Find("已处理"); !ok || r.Y > 520 {
		t.Fatalf("the first row should be on screen: %+v", r)
	}
}

// attnWait pumps until the condition holds and the window has no decision left on its way to the database.
func attnWait(t *testing.T, a *App, tt *ui.Tester, cond func() bool) {
	t.Helper()
	pump(t, a, tt, func() bool { return cond() && a.attn.pending == 0 })
}
