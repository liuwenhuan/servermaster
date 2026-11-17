package ipc

import (
	"context"
	"errors"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// A plugin action is listed, described and callable on a channel only when the registry's gate lets that channel
// through; the channel comes from the client (the command line says "cli", the MCP server "mcp").
func TestPlmgChannelsSeeTheGate(t *testing.T) {
	b := newBackend()
	b.reg.Register(actions.Action{Domain: "plmgx", Op: "ping", Summary: "ping", Risk: risk.Low, Plugin: "plmgx", PluginVersion: "1.0.0",
		Run: func(context.Context, *actions.Env, actions.Args) (actions.Result, error) {
			return actions.Result{Summary: "pong"}, nil
		}})
	open := map[string]bool{}
	b.reg.SetExternalGate(func(source string, a actions.Action) error {
		if !open[source] {
			return errors.New("closed for " + source)
		}
		return nil
	})
	_, p := start(t, b)
	ctx := context.Background()
	mcp, cli := NewClient(p, "good"), NewClient(p, "good")
	mcp.Channel, cli.Channel = "mcp", "cli"
	has := func(c *Client) bool {
		l, err := c.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range l {
			if i.Name == "plmgx.ping" {
				return true
			}
		}
		return false
	}
	if has(mcp) || has(cli) {
		t.Fatal("a closed plugin is listed")
	}
	if _, err := cli.Call(ctx, "plmgx.ping", nil); CodeOf(err) != "not_allowed" {
		t.Fatalf("closed call: %v", err)
	}
	if _, err := cli.Describe(ctx, "plmgx.ping"); CodeOf(err) != "unknown_action" {
		t.Fatalf("closed describe: %v", err)
	}
	open["cli"] = true
	if has(mcp) || !has(cli) {
		t.Fatal("the channels must be separate")
	}
	if res, err := cli.Call(ctx, "plmgx.ping", nil); err != nil || res.Summary != "pong" {
		t.Fatalf("open call: %+v %v", res, err)
	}
	if _, err := mcp.Call(ctx, "plmgx.ping", nil); CodeOf(err) != "not_allowed" {
		t.Fatalf("mcp stays closed: %v", err)
	}
	// a client that names no channel is the MCP server; a made-up channel cannot pick a more open one
	plain := NewClient(p, "good")
	if has(plain) {
		t.Fatal("no channel must mean mcp")
	}
	plain.Channel = "gui"
	if has(plain) {
		t.Fatal("an unknown channel was trusted")
	}
}
