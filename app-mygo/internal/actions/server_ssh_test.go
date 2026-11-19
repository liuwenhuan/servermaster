package actions

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSSHURL(t *testing.T) {
	for _, c := range []struct {
		user, host string
		port       int
		want       string
	}{
		{"root", "203.0.113.10", 22, "ssh://root@203.0.113.10:22"},
		{"deploy", "example.com", 2222, "ssh://deploy@example.com:2222"},
		{"root", "2001:db8::1", 22, "ssh://root@[2001:db8::1]:22"},
		{"a b@c", "h", 0, "ssh://a%20b%40c@h:22"},
		{"", "h", 22, "ssh://h:22"},
	} {
		if got := SSHURL(c.user, c.host, c.port); got != c.want {
			t.Errorf("SSHURL(%q,%q,%d) = %q, want %q", c.user, c.host, c.port, got, c.want)
		}
	}
}

func TestOpenExternalSSH(t *testing.T) {
	env, _, _ := testEnv(t)
	var opened string
	env.OpenExternal = func(u string) error { opened = u; return nil }
	reg := Default(env)
	res, err := reg.Call(context.Background(), approveAll(new(int)), "server.open_external_ssh", []byte(`{"alias":"web-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if opened != "ssh://root@203.0.113.10:22" {
		t.Fatalf("opened %q", opened)
	}
	if strings.Contains(opened, "password") || res.Data.(map[string]any)["opened"] != true {
		t.Fatalf("result %+v", res)
	}
	// no app takes the link: the error says what to install
	env.OpenExternal = func(string) error { return errors.New("no activity") }
	_, err = reg.Call(context.Background(), approveAll(new(int)), "server.open_external_ssh", []byte(`{"alias":"web-1"}`))
	if err == nil || !strings.Contains(err.Error(), "Termux") {
		t.Fatalf("error %v", err)
	}
}
