package sshconfig

import (
	"reflect"
	"testing"
)

func TestParseFixture(t *testing.T) {
	hosts, err := ParseFile("testdata/config")
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Host{}
	var order []string
	for _, h := range hosts {
		by[h.Alias] = h
		order = append(order, h.Alias)
	}
	wantOrder := []string{"fra-db-01", "fra-db-02", "bastion", "inner", "extra", "quoted-name"}
	if !reflect.DeepEqual(order, wantOrder) {
		t.Fatalf("aliases %v, want %v", order, wantOrder)
	}
	tests := []struct {
		alias string
		want  Host
	}{
		{"fra-db-02", Host{Alias: "fra-db-02", HostName: "203.0.113.41", User: "root", Port: 2222, IdentityFile: "~/.ssh/id_default"}},
		{"bastion", Host{Alias: "bastion", HostName: "198.51.100.7", User: "deploy", Port: 22, IdentityFile: "~/.ssh/bastion_ed25519"}},
		{"inner", Host{Alias: "inner", HostName: "10.0.0.5", User: "deploy", Port: 22, IdentityFile: "~/.ssh/id_default", ProxyJump: "root@bastion:2200", Jumps: []string{"bastion"}}},
		{"extra", Host{Alias: "extra", HostName: "extra.example.com", User: "deploy", Port: 22, IdentityFile: "~/.ssh/id_default"}},
	}
	for _, tc := range tests {
		if got := by[tc.alias]; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v want %+v", tc.alias, got, tc.want)
		}
	}
}

func TestSplitLine(t *testing.T) {
	tests := []struct{ in, k, v string }{
		{"  Port 22", "port", "22"},
		{"HostName=a.b", "hostname", "a.b"},
		{"HostName = a.b # c", "hostname", "a.b"},
		{"# x", "", ""},
		{"", "", ""},
	}
	for _, tc := range tests {
		if k, v := splitLine(tc.in); k != tc.k || v != tc.v {
			t.Errorf("%q: %q %q", tc.in, k, v)
		}
	}
}
