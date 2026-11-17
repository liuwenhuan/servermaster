// Package mcp is a stdio MCP server (JSON-RPC 2.0, protocol 2024-11-05) written by hand. It has no actions of its
// own: the tools are the actions of the running app, fetched over the control socket, and every call goes there
// (where the approval dialog is).
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/ipc"
)

// ProtocolVersion is the version this server speaks; a client asking for another gets this one.
const ProtocolVersion = "2024-11-05"

// Upstream is the app: the ipc client satisfies it.
type Upstream interface {
	List(ctx context.Context) ([]ipc.ActionInfo, error)
	Call(ctx context.Context, action string, args json.RawMessage) (ipc.Result, error)
}

// Server is the MCP server.
type Server struct {
	Up      Upstream
	Name    string
	Version string
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Run serves requests read from in (one JSON message per line) and writes answers to out until in ends or ctx is
// done. Requests run concurrently (a call may wait minutes for the user's approval); answers are written whole.
func (s *Server) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wmu sync.Mutex
	write := func(m message) {
		m.JSONRPC = "2.0"
		b, _ := json.Marshal(m)
		wmu.Lock()
		defer wmu.Unlock()
		out.Write(append(b, '\n'))
	}
	var mu sync.Mutex
	running := map[string]context.CancelFunc{}
	var wg sync.WaitGroup
	rd := bufio.NewReaderSize(in, 1<<16)
	for {
		line, err := rd.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var m message
			if json.Unmarshal(line, &m) != nil {
				write(message{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
			} else if m.Method == "notifications/cancelled" {
				var p struct {
					RequestID json.RawMessage `json:"requestId"`
				}
				_ = json.Unmarshal(m.Params, &p)
				mu.Lock()
				if c := running[string(p.RequestID)]; c != nil {
					c()
				}
				mu.Unlock()
			} else if m.Method != "" {
				key := string(m.ID)
				rctx, rcancel := context.WithCancel(ctx)
				if len(m.ID) > 0 {
					mu.Lock()
					running[key] = rcancel
					mu.Unlock()
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer rcancel()
					defer func() {
						mu.Lock()
						delete(running, key)
						mu.Unlock()
					}()
					res, rerr := s.handle(rctx, m)
					if len(m.ID) == 0 { // a notification: no answer
						return
					}
					if rerr != nil {
						write(message{ID: m.ID, Error: rerr})
						return
					}
					write(message{ID: m.ID, Result: res})
				}()
			}
		}
		if err != nil {
			break
		}
	}
	cancel()
	wg.Wait()
	return nil
}

func (s *Server) handle(ctx context.Context, m message) (any, *rpcError) {
	switch m.Method {
	case "initialize":
		name, ver := s.Name, s.Version
		if name == "" {
			name = "servermaster"
		}
		if ver == "" {
			ver = "1"
		}
		return map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": name, "version": ver},
			"instructions":    "Tools of the ServerMaster desktop app. Changes ask the user for approval in the app.",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		infos, err := s.Up.List(ctx)
		if err != nil {
			return nil, &rpcError{-32000, err.Error()}
		}
		tools := make([]map[string]any, 0, len(infos))
		for _, i := range infos {
			schema := i.Schema
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			tools = append(tools, map[string]any{"name": i.Tool, "description": i.Description, "inputSchema": schema})
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil || p.Name == "" {
			return nil, &rpcError{-32602, "invalid params"}
		}
		return s.callTool(ctx, p.Name, p.Arguments), nil
	}
	if strings.HasPrefix(m.Method, "notifications/") {
		return nil, nil
	}
	return nil, &rpcError{-32601, "method not found: " + m.Method}
}

func textResult(v any, isErr bool) map[string]any {
	b, _ := json.Marshal(v)
	r := map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}}
	if isErr {
		r["isError"] = true
	}
	return r
}

func (s *Server) callTool(ctx context.Context, tool string, args json.RawMessage) map[string]any {
	infos, err := s.Up.List(ctx)
	if err != nil {
		return textResult(map[string]string{"code": codeOf(err), "error": err.Error()}, true)
	}
	action := ""
	for _, i := range infos {
		if i.Tool == tool {
			action = i.Name
		}
	}
	if action == "" {
		return textResult(map[string]string{"code": "unknown_action", "error": fmt.Sprintf("unknown tool %q", tool)}, true)
	}
	res, err := s.Up.Call(ctx, action, args)
	if err != nil {
		return textResult(map[string]string{"code": codeOf(err), "error": err.Error()}, true)
	}
	out := map[string]any{"summary": res.Summary}
	if len(res.Data) > 0 {
		out["data"] = res.Data
	}
	return textResult(out, false)
}

func codeOf(err error) string {
	if c := ipc.CodeOf(err); c != "" {
		return c
	}
	if err == ipc.ErrNotRunning {
		return "not_running"
	}
	return "exec_failed"
}
