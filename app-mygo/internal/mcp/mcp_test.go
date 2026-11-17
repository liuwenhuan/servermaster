package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/ipc"
)

type fakeUp struct{ down bool }

func (f fakeUp) List(context.Context) ([]ipc.ActionInfo, error) {
	if f.down {
		return nil, ipc.ErrNotRunning
	}
	return []ipc.ActionInfo{
		{Name: "server.list", Tool: "server_list", Description: "list servers", Schema: json.RawMessage(`{"type":"object"}`)},
		{Name: "server.delete", Tool: "server_delete", Description: "delete", Schema: json.RawMessage(`{"type":"object"}`)},
	}, nil
}
func (f fakeUp) Call(ctx context.Context, a string, args json.RawMessage) (ipc.Result, error) {
	switch a {
	case "server.list":
		return ipc.Result{Summary: "2 servers", Data: json.RawMessage(`[{"alias":"a"}]`)}, nil
	case "server.delete":
		return ipc.Result{}, &ipc.Error{Code: "denied", Message: "the user did not approve this"}
	}
	return ipc.Result{}, errors.New("boom")
}

// session starts the server on pipes and returns a function that sends a line and reads one answer.
func session(t *testing.T, up Upstream) (send func(string) map[string]any, raw func(string), closeIn func()) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() { (&Server{Up: up}).Run(context.Background(), inR, outW); outW.Close(); close(done) }()
	rd := bufio.NewReader(outR)
	t.Cleanup(func() { inW.Close(); <-done })
	read := func() map[string]any {
		ch := make(chan map[string]any, 1)
		go func() {
			l, _ := rd.ReadBytes('\n')
			var m map[string]any
			json.Unmarshal(l, &m)
			ch <- m
		}()
		select {
		case m := <-ch:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("no answer")
			return nil
		}
	}
	return func(s string) map[string]any { io.WriteString(inW, s+"\n"); return read() },
		func(s string) { io.WriteString(inW, s+"\n") }, func() { inW.Close() }
}

func TestInitializeListCall(t *testing.T) {
	send, raw, _ := session(t, fakeUp{})
	m := send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`)
	res := m["result"].(map[string]any)
	if res["protocolVersion"] != "2024-11-05" || res["serverInfo"].(map[string]any)["name"] != "servermaster" {
		t.Fatalf("initialize: %v", m)
	}
	raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`) // no answer
	if m = send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`); m["id"].(float64) != 2 {
		t.Fatalf("ping: %v", m)
	}
	m = send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	tools := m["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 2 || tools[0].(map[string]any)["name"] != "server_list" || tools[0].(map[string]any)["inputSchema"] == nil {
		t.Fatalf("tools: %v", m)
	}
	m = send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"server_list","arguments":{}}}`)
	r := m["result"].(map[string]any)
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	if r["isError"] != nil || !strings.Contains(text, `"summary":"2 servers"`) || !strings.Contains(text, `"alias":"a"`) {
		t.Fatalf("call: %v", m)
	}
}

func TestToolErrorsAreResults(t *testing.T) {
	send, _, _ := session(t, fakeUp{})
	for _, c := range []struct{ name, code string }{{"server_delete", "denied"}, {"nope", "unknown_action"}} {
		m := send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"` + c.name + `"}}`)
		r := m["result"].(map[string]any)
		text := r["content"].([]any)[0].(map[string]any)["text"].(string)
		if r["isError"] != true || !strings.Contains(text, `"code":"`+c.code+`"`) {
			t.Errorf("%s: %v", c.name, m)
		}
	}
}

func TestNotRunningAndProtocolErrors(t *testing.T) {
	send, _, _ := session(t, fakeUp{down: true})
	m := send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if e, ok := m["error"].(map[string]any); !ok || !strings.Contains(e["message"].(string), "not running") {
		t.Fatalf("list while down: %v", m)
	}
	m = send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"server_list"}}`)
	r := m["result"].(map[string]any)
	if r["isError"] != true || !strings.Contains(r["content"].([]any)[0].(map[string]any)["text"].(string), "not_running") {
		t.Fatalf("call while down: %v", m)
	}
	if m = send(`{"jsonrpc":"2.0","id":3,"method":"nothing/here"}`); m["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", m)
	}
	if m = send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{}}`); m["error"].(map[string]any)["code"].(float64) != -32602 {
		t.Fatalf("bad params: %v", m)
	}
	if m = send(`garbage`); m["error"].(map[string]any)["code"].(float64) != -32700 {
		t.Fatalf("parse: %v", m)
	}
}
