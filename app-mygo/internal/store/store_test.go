package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestServersRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := Server{ID: "a", Alias: "fra-db-01", Group: "生产", Tags: []string{"db"}, Host: "203.0.113.41", Username: "root", AuthType: "key", Provider: "Hetzner"}
	b := Server{ID: "b", Alias: "tokyo-web-01", Group: "建站", Host: "198.51.100.24", Username: "root", AuthType: "password", SecretRef: "vpsmaster/b"}
	c := Server{ID: "c", Alias: "sg-app-02", Group: "生产", Host: "198.51.100.18", Username: "root", AuthType: "agent", Sort: -1}
	for _, sv := range []Server{a, b, c} {
		if err := s.SaveServer(ctx, sv); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.Servers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, sv := range list {
		order = append(order, sv.Alias)
	}
	if got := len(order); got != 3 || order[0] != "sg-app-02" || order[1] != "fra-db-01" || order[2] != "tokyo-web-01" {
		t.Fatalf("order %v", order)
	}
	groups, _ := s.Groups(ctx)
	if len(groups) != 2 || groups[0] != "生产" {
		t.Fatalf("groups %v", groups)
	}
	got, err := s.Server(ctx, "a")
	if err != nil || got.Group != "生产" || got.Tags[0] != "db" || got.Port != 22 || got.OSFamily != "linux" || got.CreatedAt == 0 {
		t.Fatalf("server a %+v %v", got, err)
	}
	if err := s.SetHostKey(ctx, "a", "SHA256:x"); err != nil {
		t.Fatal(err)
	}
	a.Alias = "fra-db-02"
	a.HostKeyFP = "SHA256:x"
	if err := s.SaveServer(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Server(ctx, "a")
	if got.Alias != "fra-db-02" || got.HostKeyFP != "SHA256:x" {
		t.Fatalf("update %+v", got)
	}
	if err := s.SaveBilling(ctx, Billing{ServerID: "a", Price: 7.05, Currency: "EUR", CycleMonths: 1, NextDue: "2026-12-01", AutoRenew: true}); err != nil {
		t.Fatal(err)
	}
	cpu := 12.5
	if err := s.AddSample(ctx, "a", Sample{TS: 100, CPU: &cpu, MemUsed: 1, MemTotal: 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServer(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	bl, _ := s.AllBilling(ctx)
	sm, _ := s.Samples(ctx, "a", 0)
	if len(bl) != 0 || len(sm) != 0 {
		t.Fatalf("cascade failed: billing %v samples %v", bl, sm)
	}
	if _, err := s.Server(ctx, "a"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if v := s.Setting(ctx, "theme", "auto"); v != "auto" {
		t.Fatal(v)
	}
	s.SetSetting(ctx, "theme", "dark")
	if v := s.Setting(ctx, "theme", "auto"); v != "dark" {
		t.Fatal(v)
	}
}
