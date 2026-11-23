package i18n

import (
	"strings"
	"testing"
)

// Both gives the English text and, in another language, that language's text after it.
func TestBoth(t *testing.T) {
	defer Set(ZH)
	defer func() { mu.Lock(); delete(dicts[EN], "你好"); delete(dicts, Lang("xx")); mu.Unlock() }()
	Register(Lang("xx"), map[string]string{"你好": "xx-hello"})
	Register(EN, map[string]string{"你好": "Hello"})
	for _, c := range []struct {
		lang Lang
		want []string
	}{{EN, []string{"Hello"}}, {ZH, []string{"Hello", "你好"}}, {"xx", []string{"Hello", "xx-hello"}}} {
		Set(c.lang)
		if got := Both("你好"); strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %q, want %q", c.lang, got, c.want)
		}
	}
	Set(ZH)
	if got := Both("没有英文"); len(got) != 1 || got[0] != "没有英文" {
		t.Errorf("a text without English: %q", got)
	}
}
