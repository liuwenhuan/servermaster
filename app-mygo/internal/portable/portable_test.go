package portable

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/app-mygo/internal/templates"
)

func openMem(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func seed(t *testing.T, st *store.Store) {
	t.Helper()
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SaveServer(ctx, store.Server{ID: "bast", Alias: "bastion", Group: "生产", Host: "198.51.100.7", Username: "root", AuthType: "password",
		SecretRef: "server:bast:password", HostKeyFP: "SHA256:abc", Tags: []string{"edge"}}))
	must(st.SaveServer(ctx, store.Server{ID: "db", Alias: "fra-db-01", Group: "生产", Host: "203.0.113.41", Port: 2222, Username: "deploy", AuthType: "key",
		KeyPath: "~/.ssh/id", JumpID: "bast", Note: "主库"}))
	must(st.SaveBilling(ctx, store.Billing{ServerID: "db", Price: 5, Currency: "EUR", CycleMonths: 1, NextDue: "2026-12-01"}))
	must(templates.Save(ctx, st, templates.Template{ID: "my-disk", Name: "磁盘", Risk: "low", Scripts: map[string]string{"linux": "df -h"}}))
	must(st.SaveProvider(ctx, store.Provider{ID: "p1", Kind: "openai", Name: "DeepSeek", BaseURL: "https://x/v1", Model: "m", SecretRef: "llm:p1"}))
	must(st.SetDefaultProvider(ctx, "p1"))
	must(st.SetSetting(ctx, "theme", "dark"))
}

func TestExportHasNoCredentials(t *testing.T) {
	st := openMem(t)
	seed(t, st)
	cfg, err := Export(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	data, err := Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, bad := range []string{"server:bast:password", "llm:p1", "SHA256:abc", "secret_ref", "hostkey", "password\":"} {
		if strings.Contains(s, bad) {
			t.Errorf("export leaks %q", bad)
		}
	}
	if len(cfg.Servers) != 2 || cfg.Servers[1].Jump != "bastion" && cfg.Servers[0].Jump != "bastion" {
		t.Errorf("servers %+v", cfg.Servers)
	}
	if _, ok := cfg.Settings["llm.default_provider"]; ok || cfg.Settings["theme"] != "dark" {
		t.Errorf("settings %v", cfg.Settings)
	}
	if len(cfg.Billing) != 1 || cfg.Billing[0].Alias != "fra-db-01" || len(cfg.Templates) != 1 || len(cfg.Providers) != 1 {
		t.Errorf("billing/templates/providers: %+v", cfg)
	}
}

func TestRoundTripIntoFreshStore(t *testing.T) {
	ctx := context.Background()
	src, dst := openMem(t), openMem(t)
	seed(t, src)
	cfg, _ := Export(ctx, src)
	data, _ := Marshal(cfg)
	rep, err := Import(ctx, dst, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ServersAdded) != 2 || len(rep.ServersUpdated) != 0 || len(rep.TemplatesSaved) != 1 || len(rep.ProvidersAdded) != 1 || len(rep.Warnings) != 0 {
		t.Fatalf("%+v", rep)
	}
	servers, _ := dst.Servers(ctx)
	by := map[string]store.Server{}
	for _, s := range servers {
		by[s.Alias] = s
	}
	db := by["fra-db-01"]
	if db.JumpID != by["bastion"].ID || db.JumpID == "" || db.Port != 2222 || db.KeyPath != "~/.ssh/id" || db.Note != "主库" {
		t.Errorf("db %+v", db)
	}
	if by["bastion"].SecretRef != "" || by["bastion"].HostKeyFP != "" || by["bastion"].Group != "生产" {
		t.Errorf("bastion %+v", by["bastion"])
	}
	if b, _ := dst.AllBilling(ctx); b[db.ID].Price != 5 {
		t.Errorf("billing %+v", b)
	}
	if dst.Setting(ctx, "theme", "") != "dark" {
		t.Error("setting lost")
	}
	if ps, _ := dst.Providers(ctx); len(ps) != 1 || ps[0].SecretRef != "" {
		t.Errorf("providers %+v", ps)
	}
}

func TestImportMergesByAlias(t *testing.T) {
	ctx := context.Background()
	st := openMem(t)
	seed(t, st)
	in := Config{Version: 1, Servers: []Server{
		{Alias: "bastion", Host: "198.51.100.7", Port: 22, Username: "admin", AuthType: "password", Group: "边缘"}, // same address: keep host key
		{Alias: "fra-db-01", Host: "203.0.113.99", Port: 2222, Username: "deploy", AuthType: "key", Jump: "ghost"},
		{Alias: "new-one", Host: "192.0.2.1", Username: "root", AuthType: "agent"},
		{Alias: "", Host: "x"},
	}}
	data, _ := Marshal(in)
	rep, err := Import(ctx, st, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.ServersUpdated) != 2 || len(rep.ServersAdded) != 1 || len(rep.Warnings) != 2 {
		t.Fatalf("%+v", rep)
	}
	b, _ := st.Server(ctx, "bast")
	if b.Username != "admin" || b.Group != "边缘" || b.SecretRef != "server:bast:password" || b.HostKeyFP != "SHA256:abc" {
		t.Errorf("bastion merged wrong: %+v", b)
	}
	d, _ := st.Server(ctx, "db")
	if d.Host != "203.0.113.99" || d.JumpID != "" {
		t.Errorf("db merged wrong: %+v", d)
	}
	all, _ := st.Servers(ctx)
	if len(all) != 3 {
		t.Errorf("servers %d", len(all))
	}
}

func TestImportRejectsBadInput(t *testing.T) {
	st := openMem(t)
	tests := []struct{ name, data string }{
		{"not json", "hello"},
		{"future version", `{"version": 99}`},
		{"no version", `{}`},
	}
	for _, tc := range tests {
		if _, err := Import(context.Background(), st, []byte(tc.data)); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestImportSkipsRiskyTemplate(t *testing.T) {
	st := openMem(t)
	data := `{"version":1,"templates":[{"id":"x","name":"x","risk":"low","scripts":{"linux":"reboot"}}]}`
	rep, err := Import(context.Background(), st, []byte(data))
	if err != nil || len(rep.TemplatesSaved) != 0 || len(rep.Warnings) != 1 {
		t.Fatalf("%+v %v", rep, err)
	}
}
