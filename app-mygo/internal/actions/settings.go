package actions

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// The keys of the settings table the GUI and the core write (see internal/gui/prefs.go, testpanel.go, ...). The
// literals are repeated here on purpose: TestEverySettingKeyIsClassified compares them with the source.

func bsNum(f float64) *float64 { return &f }

// highRiskSettings are settings whose change deserves a High approval although the AI may write them.
var highRiskSettings = map[string]bool{
	"tests.speed_url": true, // the servers download from this address
}

func init() {
	register(settingsActions)

	RegisterSetting(Setting{Key: "ui.theme", Label: i18n.Tr("外观"), Desc: "Colour theme of the app: follow the system, light or dark.",
		Type: Enum, Enum: []string{"system", "light", "dark"}, Default: "system", AIWritable: true})
	RegisterSetting(Setting{Key: "ui.glass", Label: i18n.Tr("液态玻璃"), Desc: "Liquid Glass look: off, regular (frosted panes) or clear (barely frosted).",
		Type: Enum, Enum: []string{"off", "regular", "clear"}, Default: "off", AIWritable: true})
	RegisterNotOpen("ui.glass_last", "only remembers the glass level (regular or clear) the title bar's appearance button turns the glass back on at; it follows ui.glass, which is the setting to change")
	RegisterSetting(Setting{Key: "ui.text_scale", Label: i18n.Tr("字体大小"), Desc: "Size of all text and the interface with it, as a multiplier: 1 is the default, 0.9 small, 1.1 medium, 1.2 large, 1.3 extra large (the maximum; the minimum is 0.85).",
		Type: Number, Min: bsNum(0.85), Max: bsNum(1.3), Default: "1", AIWritable: true})
	RegisterSetting(Setting{Key: "ui.font", Label: i18n.Tr("界面字体"), Desc: "Font family of the interface; empty is the system default. Must be an installed family (CJK text falls back to the default fonts).",
		Type: String, Default: "", AIWritable: true, Validate: func(v string) error { return checkFontFamily(v, false) }})
	RegisterSetting(Setting{Key: "ui.font_mono", Label: i18n.Tr("等宽字体"), Desc: "Monospaced font family of the terminal and code; empty is the default. Must be an installed monospaced family.",
		Type: String, Default: "", AIWritable: true, Validate: func(v string) error { return checkFontFamily(v, true) }})
	RegisterSetting(Setting{Key: "ui.lang", Label: i18n.Tr("界面语言"), Desc: "Interface language: auto follows the desktop, otherwise zh or en.",
		Type: Enum, Enum: []string{"auto", "zh", "en"}, Default: "auto", AIWritable: true})
	RegisterSetting(Setting{Key: "monitor.poll_sec", Label: i18n.Tr("采集频率"), Desc: "Seconds between two samples of each server's CPU, memory and disk (the server open in the detail view is always sampled every 5 s).",
		Type: Int, Min: bsNum(5), Max: bsNum(3600), Default: "30", AIWritable: true})
	RegisterSetting(Setting{Key: "monitor.th_cpu", Label: i18n.Tr("CPU 告警阈值"), Desc: "CPU usage in percent above which a server is flagged.",
		Type: Number, Min: bsNum(1), Max: bsNum(100), Default: "70", AIWritable: true})
	RegisterSetting(Setting{Key: "monitor.th_mem", Label: i18n.Tr("内存告警阈值"), Desc: "Memory usage in percent above which a server is flagged.",
		Type: Number, Min: bsNum(1), Max: bsNum(100), Default: "80", AIWritable: true})
	RegisterSetting(Setting{Key: "monitor.th_disk", Label: i18n.Tr("磁盘告警阈值"), Desc: "Disk usage in percent above which a server is flagged.",
		Type: Number, Min: bsNum(1), Max: bsNum(100), Default: "90", AIWritable: true})
	RegisterSetting(Setting{Key: "assistant.max_steps", Label: i18n.Tr("每条消息最多调用工具的轮数"), Desc: "How many tool rounds the assistant may take for one message. It is the assistant's own budget, so it cannot change it.",
		Type: Int, Min: bsNum(1), Max: bsNum(200), Default: "30", AIWritable: false})
	RegisterSetting(Setting{Key: nettest.KeyLatencyCount, Label: i18n.Tr("延迟测试次数"), Desc: "Number of probes of a latency test.",
		Type: Int, Min: bsNum(1), Max: bsNum(200), Default: strconv.Itoa(nettest.DefaultLatencyN), AIWritable: true})
	RegisterSetting(Setting{Key: "tests.speed_url", Label: i18n.Tr("测速下载地址"), Desc: "Download URL used by the speed test on the servers; empty uses the built-in list. Changing it makes servers download from that address.",
		Type: String, Default: "", AIWritable: true})
	RegisterSetting(Setting{Key: "tests.speed_seconds", Label: i18n.Tr("测速时长"), Desc: "Seconds a speed test downloads.",
		Type: Int, Min: bsNum(1), Max: bsNum(300), Default: "10", AIWritable: true})
	RegisterSetting(Setting{Key: "tests.speed_max_mb", Label: i18n.Tr("测速流量上限"), Desc: "Megabytes after which a speed test stops downloading.",
		Type: Int, Min: bsNum(1), Max: bsNum(10000), Default: "100", AIWritable: true})

	RegisterNotOpen("ui.group_order", "display order of the groups; managed by the group actions")
	RegisterNotOpen("ui.groups_extra", "groups without servers; managed by the group actions")
	RegisterNotOpen(nettest.KeyRouteTargets, "list of route-test targets (JSON); managed by the test actions")
	RegisterNotOpen(nettest.KeySpeedTargets, "list of speed-test files (JSON); managed by the test actions")
	RegisterNotOpen("templates.hidden", "ids of hidden built-in templates; managed by the template actions")
	RegisterNotOpen("llm.default_provider", "id of the default model provider; set it with model.set_default")
}

func bsLabel(s Setting) string { return i18n.Tr(s.Label) }

// bsCheckValue checks and normalises a value for a setting.
func bsCheckValue(s Setting, v string) (string, error) {
	v = strings.TrimSpace(v)
	switch s.Type {
	case Enum:
		if !slices.Contains(s.Enum, v) {
			return "", fmt.Errorf("%s must be one of %s", s.Key, strings.Join(s.Enum, ", "))
		}
	case Bool:
		switch strings.ToLower(v) {
		case "true", "1", "yes", "on":
			return "true", nil
		case "false", "0", "no", "off":
			return "false", nil
		}
		return "", fmt.Errorf("%s must be true or false", s.Key)
	case Int, Number:
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "", fmt.Errorf("%s must be a number", s.Key)
		}
		if s.Type == Int {
			if f != math.Trunc(f) {
				return "", fmt.Errorf("%s must be a whole number", s.Key)
			}
		}
		if s.Min != nil && f < *s.Min {
			return "", fmt.Errorf("%s must be at least %g", s.Key, *s.Min)
		}
		if s.Max != nil && f > *s.Max {
			return "", fmt.Errorf("%s must be at most %g", s.Key, *s.Max)
		}
		v = strconv.FormatFloat(f, 'f', -1, 64)
	}
	if s.Validate != nil {
		if err := s.Validate(v); err != nil {
			return "", err
		}
	}
	return v, nil
}

func bsSettingView(ctx context.Context, e *Env, s Setting) map[string]any {
	m := map[string]any{
		"key": s.Key, "label": bsLabel(s), "description": s.Desc, "type": string(s.Type),
		"value": e.Core.Store.Setting(ctx, s.Key, s.Default), "default": s.Default, "ai_writable": s.AIWritable,
	}
	if len(s.Enum) > 0 {
		m["options"] = s.Enum
	}
	if s.Min != nil {
		m["min"] = *s.Min
	}
	if s.Max != nil {
		m["max"] = *s.Max
	}
	return m
}

func settingsActions() []Action {
	return []Action{
		{
			Domain: "settings", Op: "list", Risk: risk.Low,
			Summary:  "List the app's user settings with their current value, type, range and whether the assistant may change them. Secrets and access tokens are never listed.",
			Describe: func(Args) string { return i18n.Tr("查看所有设置") },
			Covers:   []string{"settings:list"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				var out []map[string]any
				for _, s := range Settings() {
					if s.Sensitive {
						continue
					}
					out = append(out, bsSettingView(ctx, e, s))
				}
				return Result{Summary: fmt.Sprintf("%d settings", len(out)), Data: map[string]any{"settings": out}}, nil
			},
		},
		{
			Domain: "settings", Op: "get", Risk: risk.Low,
			Summary:  "Show one setting by key (see settings.list).",
			Params:   []Param{{Name: "key", Type: String, Desc: "Setting key, e.g. ui.theme.", Required: true}},
			Describe: func(a Args) string { return fmt.Sprintf(i18n.Tr("查看设置 %s"), a.Str("key")) },
			Covers:   []string{"settings:get"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				s, err := bsFindSetting(a.Str("key"))
				if err != nil {
					return Result{}, err
				}
				if s.Sensitive {
					return Result{}, fmt.Errorf("%s is secret and is never shown", s.Key)
				}
				v := bsSettingView(ctx, e, s)
				return Result{Summary: fmt.Sprintf("%s = %v", s.Key, v["value"]), Data: v}, nil
			},
		},
		{
			Domain: "settings", Op: "set", Risk: risk.Medium,
			RiskOf: func(a Args) risk.Level {
				if s, ok := SettingByKey(a.Str("key")); ok && (s.Sensitive || highRiskSettings[s.Key]) {
					return risk.High
				}
				return risk.Medium
			},
			Summary: "Change one setting. The value is checked against the setting's type, options and range. Settings that guard security (approval policy, access tokens, MCP switches, credentials) and the assistant's own limits cannot be changed here: the user does that in the app.",
			Params: []Param{
				{Name: "key", Type: String, Desc: "Setting key, e.g. ui.theme.", Required: true},
				{Name: "value", Type: String, Desc: "The new value as a string, e.g. \"dark\", \"30\", \"true\".", Required: true},
			},
			Describe: func(a Args) string {
				v := a.Str("value")
				if s, ok := SettingByKey(a.Str("key")); ok && s.Sensitive {
					v = "***"
				}
				return fmt.Sprintf(i18n.Tr("把设置 %s 改为 %s"), a.Str("key"), v)
			},
			Covers: []string{"settings:set"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				s, err := bsFindSetting(a.Str("key"))
				if err != nil {
					return Result{}, err
				}
				if !s.AIWritable {
					return Result{}, fmt.Errorf("%s cannot be changed through actions: the user changes it in the app's settings", s.Key)
				}
				v, err := bsCheckValue(s, a.Str("value"))
				if err != nil {
					return Result{}, err
				}
				if err := e.Core.Store.SetSetting(ctx, s.Key, v); err != nil {
					return Result{}, err
				}
				if e.Host != nil {
					if err := e.Host.ReloadSettings(ctx); err != nil {
						return Result{}, fmt.Errorf("saved, but the app could not apply it: %w", err)
					}
				}
				return Result{Summary: fmt.Sprintf("%s = %s", s.Key, v), Data: bsSettingView(ctx, e, s)}, nil
			},
		},
	}
}

func bsFindSetting(key string) (Setting, error) {
	key = strings.TrimSpace(key)
	if pluginSettingKey(key) {
		return Setting{}, fmt.Errorf("%s belongs to a plugin: the user manages plugins and their settings on the plugins page, not through actions", key)
	}
	if s, ok := SettingByKey(key); ok {
		return s, nil
	}
	if why, ok := NotOpen[key]; ok {
		return Setting{}, fmt.Errorf("%s is not a setting of the actions: %s", key, why)
	}
	return Setting{}, fmt.Errorf("unknown setting %q (see settings.list)", key)
}
