package redact

import (
	"strings"
	"testing"
)

func TestMaskSecrets(t *testing.T) {
	r, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, want string }{
		{"password=hunter2-Pr0d! 登录 203.0.113.41", "password=‹SECRET› 登录 203.0.113.41"},
		{"用 ‹SECRET_1› 登录", "用 ‹SECRET_1› 登录"},
		{"password: ‹SECRET_2›", "password: ‹SECRET_2›"},
		{"git clone https://bob:s3cr3t@example.com/x.git", ""},
		{"普通的问题", "普通的问题"},
	}
	for _, c := range cases {
		got, _ := r.MaskSecrets(c.in)
		if c.want == "" {
			if strings.Contains(got, "s3cr3t") {
				t.Errorf("%q -> %q", c.in, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%q -> %q, want %q", c.in, got, c.want)
		}
	}
}
