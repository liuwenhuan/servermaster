package templates

import "testing"

func TestWhen(t *testing.T) {
	vals := map[string]any{"协议": "VLESS+Reality", "保留": true, "n": 3, "空": ""}
	for expr, want := range map[string]bool{
		"协议 == VLESS+Reality":                true,
		"协议 == Shadowsocks":                  false,
		"协议 != Shadowsocks":                  true,
		"协议 in [Shadowsocks, VLESS+Reality]": true,
		"协议 in [\"a b\", c]":                 false,
		"保留":                                 true,
		"!保留":                                false,
		"空":                                  false,
		"n":                                  true,
		"未知":                                 false,
		"协议 == Shadowsocks || 保留 && n == 3":   true,
		"(协议 == Shadowsocks || 保留) && !保留":    false,
		"协议 == 'VLESS+Reality' && 保留 == true": true,
	} {
		w, err := ParseWhen(expr)
		if err != nil {
			t.Errorf("%q: %v", expr, err)
			continue
		}
		if got := w.Eval(vals); got != want {
			t.Errorf("%q = %v, want %v", expr, got, want)
		}
	}
	for _, bad := range []string{"", "a ==", "a = b", "a &", "(a", "a in b", "a in []", "== a", "a b", "'x"} {
		if _, err := ParseWhen(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	w, _ := ParseWhen("a == 1 && (b || !c)")
	if got := w.Refs(); len(got) != 3 || got[0] != "a" || got[2] != "c" {
		t.Errorf("refs %v", got)
	}
}
