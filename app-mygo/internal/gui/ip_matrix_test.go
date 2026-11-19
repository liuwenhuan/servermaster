package gui

import (
	"fmt"
	"testing"
)

// 网络测试面板里的 IP 纯净度 / 流媒体卡片，和设置里的信誉来源：各缩放、窗口宽、语言下不溢出、不重叠。

func TestIPCardsLayoutMatrix(t *testing.T) {
	const h = 3400
	for _, lang := range flcLangs() {
		for _, s := range flcScales() {
			for _, w := range flcWidths(s) {
				t.Run(flcName(lang, w, s), func(t *testing.T) {
					a, tt := flcSetup(t, w, h, s, lang)
					ft := newFakeTests()
					fi := newFakeIP(ft)
					a.svc = guiServices{tests: ft, ip: fi}
					r := repNatureFixture("idc-resi", false, true)
					r.Level, r.Score = "risky", 41
					m := mediaFixture(4)
					ft.put("hk-cn2-gia", testRecord{Kind: kindRep, At: r.At, Rep: &r})
					ft.put("hk-cn2-gia", testRecord{Kind: kindMedia, At: m.At, Media: &m})
					a.openTests([]string{"hk-cn2-gia"})
					settle(tt)
					a.test.repNotes, a.test.natureWhy = true, true
					a.test.mediaSel = map[string]bool{"disney": true}
					settle(tt)
					what := flcName(lang, w, s) + " tests"
					flcAudit(t, tt, w, h, s, what)
					if !raceOn && s == maxTextScale && (w == minWindowFor(s) || w == 900) {
						shot(t, tt, fmt.Sprintf("ip-cards-%s-%d", lang, w))
					}
					// the IPv6 view of the same cards (no stored result: the empty states)
					a.test.ipVer = 1
					settle(tt)
					flcAudit(t, tt, w, h, s, what+" v6")
				})
			}
		}
	}
}

func TestIPSettingsLayoutMatrix(t *testing.T) {
	const h = 3400
	for _, lang := range flcLangs() {
		for _, s := range flcScales() {
			for _, w := range flcWidths(s) {
				t.Run(flcName(lang, w, s), func(t *testing.T) {
					a, tt := flcSetup(t, w, h, s, lang)
					ft := newFakeTests()
					a.svc = guiServices{tests: ft, ip: newFakeIP(ft)}
					a.openSettings("网络测试参数")
					settle(tt)
					flcAudit(t, tt, w, h, s, flcName(lang, w, s)+" settings/ip")
					if !raceOn && s == maxTextScale && w == minWindowFor(s) {
						shot(t, tt, fmt.Sprintf("ip-settings-%s-%d", lang, w))
					}
				})
			}
		}
	}
}
