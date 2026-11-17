package gui

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/tokens"
)

// A token made or revoked outside the window (the command line writes the database from another process) shows on
// the open 「AI 与自动化」 page without reopening it.
func TestExternalPageSeesTokensMadeElsewhere(t *testing.T) {
	a := extFixture(t)
	a.openSettings("AI 与自动化")
	tt := ui.NewTester(a.View, 1100, 1800)
	settle(tt)
	if !tt.HasText("还没有令牌") {
		t.Fatalf("the page should start with no token: %q", tt.Texts())
	}
	cli := tokens.New(a.Core.Store) // as `servermaster tokens create` does: its own store on the same database
	if _, err := cli.Create("from-cli", tokens.Options{}); err != nil {
		t.Fatal(err)
	}
	tt.Advance(extTokensEvery + 100*time.Millisecond)
	tt.Frame()
	if !tt.HasText("from-cli") || tt.HasText("还没有令牌") {
		t.Fatalf("the token made elsewhere is not listed: %q", tt.Texts())
	}
	shot(t, tt, "ext-token-from-cli")

	if err := cli.Revoke("from-cli"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(extTokensEvery + 100*time.Millisecond)
	tt.Frame()
	if tt.HasText("from-cli") || !tt.HasText("还没有令牌") {
		t.Fatalf("the revoked token is still listed: %q", tt.Texts())
	}
}

// The list is not read from the database every frame.
func TestExternalPageDoesNotReadTokensEveryFrame(t *testing.T) {
	a := extFixture(t)
	a.openSettings("AI 与自动化")
	tt := ui.NewTester(a.View, 1100, 1800)
	settle(tt)
	p := a.extPageState()
	at := p.toksAt
	for range 20 {
		tt.Frame()
	}
	if !p.toksAt.Equal(at) {
		t.Fatalf("the token list was read again within %v: %v -> %v", extTokensEvery, at, p.toksAt)
	}
}
