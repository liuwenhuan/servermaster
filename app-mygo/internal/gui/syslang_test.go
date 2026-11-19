package gui

import (
	"testing"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// With the language setting on "auto" the interface follows the languages the system reports: Chinese on a phone set to
// Chinese (Android has no LANG), English on one set to English, and a language with no file falls back to English.
func TestAutoLanguageFollowsTheSystem(t *testing.T) {
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		t.Setenv(k, "")
	}
	old := systemTags
	t.Cleanup(func() { systemTags = old; i18n.Set(i18n.ZH) })
	a := fixture(t)
	for _, c := range []struct {
		tags []string
		want i18n.Lang
	}{
		{[]string{"zh-Hans-CN", "en-US"}, i18n.ZH},
		{[]string{"zh-CN"}, i18n.ZH},
		{[]string{"en-US", "zh-CN"}, i18n.EN},
		{[]string{"xx-YY"}, i18n.EN},
		{nil, i18n.EN},
	} {
		systemTags = func() []string { return c.tags }
		a.applyLang()
		if got := i18n.Get(); got != c.want {
			t.Errorf("system languages %v: the interface is %q, want %q", c.tags, got, c.want)
		}
	}
	// a language chosen in the settings is not overridden by the system's
	a.saveSetting(keyLang, "en")
	systemTags = func() []string { return []string{"zh-CN"} }
	a.applyLang()
	if got := i18n.Get(); got != i18n.EN {
		t.Errorf("a chosen language must win over the system's: %q", got)
	}
}
