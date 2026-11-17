package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/sshconfig"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func newTestCore(t *testing.T) (*Core, *MemSecrets) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	sec := &MemSecrets{}
	c := New(Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(func() { c.Close(); st.Close() })
	return c, sec
}

func TestProviderKeysStayInKeychain(t *testing.T) {
	ctx := context.Background()
	c, sec := newTestCore(t)
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	p, err := c.SaveProvider(ctx, store.Provider{Name: "DeepSeek", BaseURL: srv.URL + "/v1", Model: "m"}, "sk-topsecret")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := sec.Get(ProviderKey(p.ID)); err != nil || string(v) != "sk-topsecret" {
		t.Fatalf("keychain: %q %v", v, err)
	}
	row, _ := c.Store.Provider(ctx, p.ID)
	if strings.Contains(row.SecretRef, "topsecret") || row.SecretRef != ProviderKey(p.ID) {
		t.Errorf("secret_ref %q", row.SecretRef)
	}
	list, _ := c.Providers(ctx)
	if len(list) != 1 || !list[0].HasKey || !list[0].Default {
		t.Fatalf("%+v", list)
	}

	// Re-saving without a key keeps the stored one; probe falls back to it.
	p.Model = "m2"
	if _, err := c.SaveProvider(ctx, p, ""); err != nil {
		t.Fatal(err)
	}
	if res := c.ProbeProvider(ctx, p, ""); !res.OK || gotAuth != "Bearer sk-topsecret" {
		t.Fatalf("probe %+v auth %q", res, gotAuth)
	}
	cl, got, err := c.LLMClient(ctx, "")
	if err != nil || cl.APIKey != "sk-topsecret" || cl.Model != "m2" || got.ID != p.ID {
		t.Fatalf("client %+v %v", cl, err)
	}

	// A second provider is not the default; switching and deleting work.
	q, _ := c.SaveProvider(ctx, store.Provider{Name: "Ollama", BaseURL: "http://localhost:11434/v1", Model: "q", Trusted: true}, "")
	if l, _ := c.Providers(ctx); l[1].Default || l[1].HasKey || !l[1].Trusted {
		t.Errorf("second %+v", l[1])
	}
	if err := c.SetDefaultProvider(ctx, q.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := sec.Get(ProviderKey(p.ID)); err == nil {
		t.Error("key survived delete")
	}
}

func TestSaveProviderValidation(t *testing.T) {
	c, _ := newTestCore(t)
	tests := []struct {
		name string
		p    store.Provider
	}{
		{"no name", store.Provider{BaseURL: "http://x"}},
		{"no url", store.Provider{Name: "x"}},
		{"bad kind", store.Provider{Name: "x", BaseURL: "http://x", Kind: "palm"}},
	}
	for _, tc := range tests {
		if _, err := c.SaveProvider(context.Background(), tc.p, ""); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
	if _, _, err := c.LLMClient(context.Background(), ""); err == nil {
		t.Error("no providers should fail")
	}
}

func TestImportSSHHosts(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	if err := c.Store.SaveServer(ctx, store.Server{ID: "old", Alias: "bastion", Host: "1.1.1.1", Username: "u", AuthType: "agent"}); err != nil {
		t.Fatal(err)
	}
	hosts := []sshconfig.Host{
		{Alias: "bastion", HostName: "9.9.9.9", Port: 22},
		{Alias: "inner", HostName: "10.0.0.5", Port: 22, User: "deploy", Jumps: []string{"bastion"}, IdentityFile: "~/.ssh/k"},
		{Alias: "plain", HostName: "plain.example.com", Port: 2200},
	}
	rep, err := c.ImportSSHHosts(ctx, hosts, "导入")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Added) != 2 || len(rep.Skipped) != 1 || rep.Skipped[0] != "bastion" {
		t.Fatalf("%+v", rep)
	}
	all, _ := c.Store.Servers(ctx)
	by := map[string]store.Server{}
	for _, s := range all {
		by[s.Alias] = s
	}
	if by["bastion"].Host != "1.1.1.1" {
		t.Error("existing server was overwritten")
	}
	in := by["inner"]
	if in.JumpID != "old" || in.AuthType != "key" || in.KeyPath != "~/.ssh/k" || in.Group != "导入" || in.Username != "deploy" {
		t.Errorf("inner %+v", in)
	}
	if pl := by["plain"]; pl.AuthType != "agent" || pl.Port != 2200 || pl.Username != "root" {
		t.Errorf("plain %+v", pl)
	}
	if _, ok := c.Server(in.ID); !ok {
		t.Error("core not reloaded")
	}
}
