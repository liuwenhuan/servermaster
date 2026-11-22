package gui

import (
	"fmt"
	"testing"
	"unicode/utf8"
)

// Settings pages carry only the explanations a user cannot work out from the title: no page keeps a long running
// sentence. A text is measured in runes; Chinese and English differ by about 2.5x in length, so each gets its own
// limit. The exceptions are texts that are help or data rather than row explanations (see scAllowed).
const (
	settingsCopyMaxZH = 40
	settingsCopyMaxEN = 100
)

// scAllowed lists texts that may exceed the limit: warnings that must stay whole (data loss, security, privacy),
// and the format examples; keyed by the Chinese source text prefix.
var scAllowed = []string{
	"检查 IP 信誉会把主机的公网 IP 发给下列第三方服务",                        // privacy: names every third party
	"通过系统 DNS 解析器向",                                       // what a reputation source sends (data of the source)
	"会把该 IP 以明文 http 发给",                                  // same: plain-text warning
	"/",                                                   // a path, not prose
	"模型需支持 OpenAI 兼容接口",                                   // privacy: how redaction works, asked for in the AI page's description
	"Models must support the OpenAI-compatible interface", // the same in English
}

func TestSettingsPagesHaveNoLongExplanations(t *testing.T) {
	const w, h = 1100, 2400
	for _, lang := range flcLangs() {
		t.Run(lang, func(t *testing.T) {
			a, tt := flcSetup(t, w, h, 1, lang)
			rich := flcRich(t)
			a.svc, a.agent, a.plug, a.px = rich.svc, rich.agent, rich.plug, rich.px
			a.pg.sync = true
			a.refreshAgentStates()
			a.openSettings("")
			settle(tt)
			limit := settingsCopyMaxZH
			if lang != "zh" {
				limit = settingsCopyMaxEN
			}
			for i, st := range settingsTabs() {
				a.settings.tab = i
				settle(tt)
				for _, s := range tt.Texts() {
					if n := utf8.RuneCountInString(s); n > limit && !scAllowedText(s) {
						t.Errorf("%s: %d runes: %s", st.label, n, fmt.Sprint(s))
					}
				}
			}
		})
	}
}

func scAllowedText(s string) bool {
	for _, p := range scAllowed {
		if len(s) >= len(p) && s[:len(p)] == p {
			return true
		}
	}
	return false
}
