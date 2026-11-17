package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/redact"
)

// growingExec is an executor whose list of servers grows while the session runs (the assistant can add servers).
type growingExec struct {
	*fakeExec
	extra []ServerInfo
}

func (g *growingExec) Servers(ctx context.Context) ([]ServerInfo, error) {
	list, err := g.fakeExec.Servers(ctx)
	return append(list, g.extra...), err
}

// A server added during a conversation about all servers is inside its scope at once, and what identifies it is hidden
// from the model like the others.
func TestServerAddedDuringTheSessionIsInScope(t *testing.T) {
	fx := loadFixture(t)
	ex := &growingExec{fakeExec: newFakeExec(fx, &scenario{})}
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeAll}, Model: &fakeModel{t: t}, Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.resolve(context.Background(), []string{"repo"}, false); err == nil {
		t.Fatal("a server that does not exist yet was resolved")
	}
	ex.extra = append(ex.extra, ServerInfo{ID: "srv-new", Alias: "repo", Redact: redact.Server{IP: "198.51.100.77", Hostname: "repo.internal.example", Password: "hunter2hunter2"}})
	got, err := s.resolve(context.Background(), []string{"repo"}, false)
	if err != nil || len(got) != 1 || got[0].ID != "srv-new" {
		t.Fatalf("resolve = %v, %v", got, err)
	}
	out, n := s.red.Redact("login repo.internal.example with hunter2hunter2 at 198.51.100.77")
	if n < 3 || strings.Contains(out, "hunter2") || strings.Contains(out, "repo.internal.example") || strings.Contains(out, "198.51.100.77") {
		t.Errorf("the new server's details reach the model: %q", out)
	}
}

// A single-server session never grows.
func TestSingleServerScopeDoesNotGrow(t *testing.T) {
	fx := loadFixture(t)
	ex := &growingExec{fakeExec: newFakeExec(fx, &scenario{})}
	id := fx.Servers[0].ID
	s, err := New(context.Background(), Config{Scope: Scope{Kind: ScopeServer, IDs: []string{id}}, Model: &fakeModel{t: t}, Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	ex.extra = append(ex.extra, ServerInfo{ID: "srv-new", Alias: "repo"})
	if _, err := s.resolve(context.Background(), []string{"repo"}, false); err == nil {
		t.Fatal("a single-server session reached another server")
	}
}
