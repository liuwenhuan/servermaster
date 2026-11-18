package gui

import (
	"context"
	"encoding/json"
	"log"
	"strconv"
	"time"

	"github.com/egoist/mygo"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/assistant"
	"github.com/vpsmaster/app-mygo/internal/groupby"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

// Setting keys in the `setting` table. Credentials never go here.
const (
	keyTheme       = "ui.theme"
	keyGlass       = "ui.glass"
	keyGlassLast   = "ui.glass_last" // the level the appearance button turns the glass back on at
	keyPoll        = "monitor.poll_sec"
	keyThCPU       = "monitor.th_cpu"
	keyThMem       = "monitor.th_mem"
	keyThDisk      = "monitor.th_disk"
	keyGroupOrder  = "ui.group_order"
	keyGroupsExtra = "ui.groups_extra"
	keyAISteps     = "assistant.max_steps"
	keyLang        = "ui.lang" // "auto" (follow the desktop), "zh" or "en"
)

const (
	defaultPollSec = 30
	focusPoll      = 5 * time.Second
)

// tuner is what the monitor offers for live changes of intervals and thresholds.
// The settings page uses it through a type assertion, so it works as soon as the core provides it.
type tuner interface {
	SetThresholds(monitor.Thresholds)
	SetIntervals(background, focus time.Duration)
}

func (m ThemeMode) String() string { return [...]string{"system", "light", "dark"}[m] }

func parseThemeMode(s string) ThemeMode {
	switch s {
	case "light":
		return ThemeLight
	case "dark":
		return ThemeDark
	}
	return ThemeSystem
}

func (a *App) setting(key, def string) string {
	if a.Core == nil || a.Core.Store == nil {
		return def
	}
	return a.Core.Store.Setting(context.Background(), key, def)
}

func (a *App) saveSetting(key, val string) {
	if a.Core == nil || a.Core.Store == nil {
		return
	}
	if err := a.Core.Store.SetSetting(context.Background(), key, val); err != nil {
		log.Printf("save setting %s: %v", key, err)
	}
}

func (a *App) settingFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(a.setting(key, ""), 64); err == nil && v > 0 {
		return v
	}
	return def
}

func (a *App) settingList(key string) []string {
	var l []string
	_ = json.Unmarshal([]byte(a.setting(key, "[]")), &l)
	return l
}

func (a *App) saveList(key string, l []string) {
	b, _ := json.Marshal(l)
	a.saveSetting(key, string(b))
}

// loadPrefs reads the persisted appearance, polling and threshold settings.
func (a *App) loadPrefs() {
	if a.Core != nil && a.Core.Store != nil {
		actions.MigrateAssistantApproval(context.Background(), a.Core.Store)
	}
	if a.Core != nil && a.Core.Proxy != nil {
		a.Core.Proxy.Reload(context.Background()) // the proxy setting may have changed under us (import, assistant)
	}
	a.applyLang()
	a.themeMode = parseThemeMode(a.setting(keyTheme, "system"))
	a.syncThemeSource()
	a.glass = parseGlass(a.setting(keyGlass, "off"))
	if a.loadFontPrefs() {
		a.refreshWindows()
	}
	a.loadGlassLast()
	a.th = monitor.Thresholds{
		CPU:  a.settingFloat(keyThCPU, thresholds.CPUWarn),
		Mem:  a.settingFloat(keyThMem, thresholds.MemWarn),
		Disk: a.settingFloat(keyThDisk, defaultDiskWarn),
	}
	a.pollSec = int(a.settingFloat(keyPoll, 0))
	a.groupOrder = a.settingList(keyGroupOrder)
	a.groupExtra = a.settingList(keyGroupsExtra)
	a.byOrder = nil // the remembered orders are read again when next needed
	a.cardNet = a.setting(keyCardNet, "false") == "true"
	a.loadMode()
	// the assistant may have changed it
	a.setGroupBy(groupby.Parse(a.setting(keyGroupBy, string(groupby.Group))), false)
	a.applyMonitor(a.pollSec > 0)
}

const defaultDiskWarn = 90

// applyMonitor pushes thresholds (and the interval, when the user chose one) to the monitor.
func (a *App) applyMonitor(withInterval bool) {
	if a.Core == nil {
		return
	}
	t, ok := any(a.Core.Monitor).(tuner)
	if !ok {
		return
	}
	t.SetThresholds(a.th)
	if withInterval {
		t.SetIntervals(time.Duration(a.pollSec)*time.Second, focusPoll)
	}
}

// setTheme changes and persists the appearance.
// langMode is the saved choice of interface language: "auto", or a language code.
func (a *App) langMode() string {
	v := a.setting(keyLang, "auto")
	if v != "auto" && !i18n.Valid(i18n.Lang(v)) {
		return "auto"
	}
	return v
}

// applyLang makes the saved language the one the interface uses.
func (a *App) applyLang() {
	if m := a.langMode(); m == "auto" {
		i18n.Set(i18n.FromSystem(i18n.SystemLanguages()))
	} else {
		i18n.Set(i18n.Lang(m))
	}
}

// setLang saves and applies a language choice ("auto" follows the desktop).
func (a *App) setLang(m string) {
	if m == a.langMode() {
		return
	}
	a.saveSetting(keyLang, m)
	a.applyLang()
}

func (a *App) setTheme(m ThemeMode) {
	if m == a.themeMode {
		return
	}
	was := a.dark()
	a.themeMode = m
	if a.dark() != was { // following the system → its explicit look changes nothing on screen: no fade
		a.themeAnimAt = time.Now()
	}
	a.saveSetting(keyTheme, m.String())
	a.syncThemeSource()
}

// syncThemeSource tells the toolkit too, so GTK-drawn window buttons follow the choice.
func (a *App) syncThemeSource() {
	if a.Win == nil {
		return
	}
	src := [...]mygo.ThemeSource{mygo.ThemeSystem, mygo.ThemeLight, mygo.ThemeDark}[a.themeMode]
	mygo.Theme.SetSource(src)
}

func (a *App) setPoll(sec int) {
	a.pollSec = sec
	a.saveSetting(keyPoll, strconv.Itoa(sec))
	a.applyMonitor(true)
}

func (a *App) setThresholds(th monitor.Thresholds) {
	if th == a.th {
		return
	}
	a.th = th
	a.saveSetting(keyThCPU, strconv.FormatFloat(th.CPU, 'f', -1, 64))
	a.saveSetting(keyThMem, strconv.FormatFloat(th.Mem, 'f', -1, 64))
	a.saveSetting(keyThDisk, strconv.FormatFloat(th.Disk, 'f', -1, 64))
	a.applyMonitor(false)
}

// aiSteps is how many tool rounds the assistant may take in one turn (settings › 模型 › 助手).
func (a *App) aiSteps() int {
	if v, err := strconv.Atoi(a.setting(keyAISteps, "")); err == nil && v >= 1 {
		return min(v, maxAISteps)
	}
	return assistant.DefaultMaxSteps
}

const maxAISteps = 200
