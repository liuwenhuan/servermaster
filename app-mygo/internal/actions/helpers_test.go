package actions

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// fakeHost is a Host for tests.
type fakeHost struct {
	mu       sync.Mutex
	Reloads  int
	Settings int
	Secret   string // what AskSecret returns
	Asked    []string
	Events   []Event
}

func (h *fakeHost) Reload(context.Context) error { h.mu.Lock(); h.Reloads++; h.mu.Unlock(); return nil }
func (h *fakeHost) ReloadSettings(context.Context) error {
	h.mu.Lock()
	h.Settings++
	h.mu.Unlock()
	return nil
}
func (h *fakeHost) AskSecret(_ context.Context, prompt string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Asked = append(h.Asked, prompt)
	if h.Secret == "" {
		return "", errors.New("no secret")
	}
	return h.Secret, nil
}
func (h *fakeHost) Record(e Event) { h.mu.Lock(); h.Events = append(h.Events, e); h.mu.Unlock() }

// testEnv is an Env on a real Core with a temporary store and an in-memory keychain, with two servers in two groups.
func testEnv(t *testing.T) (*Env, *fakeHost, *core.MemSecrets) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for i, s := range []store.Server{
		{ID: "web-1", Alias: "web-1", Group: "生产", Host: "203.0.113.10", Port: 22, Username: "root", AuthType: "password"},
		{ID: "db-1", Alias: "db-1", Group: "备份", Host: "203.0.113.11", Port: 22, Username: "root", AuthType: "password"},
	} {
		s.Sort = i
		if err := st.SaveServer(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	sec := &core.MemSecrets{}
	c := core.New(core.Options{Store: st, Secrets: sec, Background: time.Hour})
	t.Cleanup(c.Close)
	if _, err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{}
	return &Env{Core: c, Host: h}, h, sec
}

// approveAll is a Caller that approves everything it is asked, and counts the questions.
func approveAll(asked *int) Caller {
	return Caller{Source: "test", Approve: func(context.Context, Request) error { *asked++; return nil }}
}
