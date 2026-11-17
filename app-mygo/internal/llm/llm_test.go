package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// fakeServer streams a tool call on the first request and a text answer once the tool result is present.
func fakeServer(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, `{"error":{"message":"no key"}}`, 401)
			return
		}
		var req struct {
			Messages []Message `json:"messages"`
			Tools    []Tool    `json:"tools"`
			Stream   bool      `json:"stream"`
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &req); err != nil || !req.Stream {
			t.Errorf("bad request %s", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s); w.(http.Flusher).Flush() }
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" {
			if len(req.Tools) == 0 {
				t.Error("tools missing")
			}
			send(`{"choices":[{"delta":{"role":"assistant","content":"我查一下。"}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"get_status","arguments":""}}]}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"servers\":"}}]}}]}`)
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"[\"web1\"]}"}}]}}]}`)
			send(`[DONE]`)
			return
		}
		if last.Role != "tool" || last.ToolCallID != "c1" || !strings.Contains(last.Content, "cpu") {
			t.Errorf("expected tool result, got %+v", last)
		}
		for _, p := range []string{"web1 ", "CPU 12%", "，正常。"} {
			send(fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, p))
		}
		send(`[DONE]`)
	}))
}

func TestStreamAndToolRoundTrip(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	tools, err := SharedTools(false)
	if err != nil || len(tools) < 5 {
		t.Fatalf("tools: %v %d", err, len(tools))
	}
	c := &Client{BaseURL: srv.URL + "/v1", APIKey: "k", Model: "m"}
	var streamed strings.Builder
	var toolSeen []string
	added, err := c.Turn(context.Background(), []Message{{Role: "user", Content: "web1 怎么样"}}, tools,
		func(_ context.Context, name string, args json.RawMessage) (string, error) {
			var a struct{ Servers []string }
			if err := json.Unmarshal(args, &a); err != nil || name != "get_status" || a.Servers[0] != "web1" {
				t.Errorf("tool call %s %s", name, args)
			}
			return `{"web1":{"cpu":12}}`, nil
		},
		func(d Delta) {
			streamed.WriteString(d.Content)
			if d.ToolName != "" {
				toolSeen = append(toolSeen, d.ToolName)
			}
		}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 3 || added[2].Content != "web1 CPU 12%，正常。" {
		t.Fatalf("added %+v", added)
	}
	if streamed.String() != "我查一下。web1 CPU 12%，正常。" || len(toolSeen) != 1 {
		t.Fatalf("streamed %q tools %v", streamed.String(), toolSeen)
	}
}

func TestAPIError(t *testing.T) {
	srv := fakeServer(t)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/v1", Model: "m"}
	_, err := c.Stream(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	var ae *APIError
	if err == nil || !asAPIError(err, &ae) || ae.Status != 401 {
		t.Fatalf("want 401, got %v", err)
	}
}

func asAPIError(err error, out **APIError) bool {
	e, ok := err.(*APIError)
	*out = e
	return ok
}

// TestLive runs against a real endpoint when VPSM_LLM_URL is set (e.g. http://localhost:11434/v1).
func TestLive(t *testing.T) {
	url := os.Getenv("VPSM_LLM_URL")
	if url == "" {
		t.Skip("set VPSM_LLM_URL, VPSM_LLM_MODEL (and VPSM_LLM_KEY) to run against a real model")
	}
	c := &Client{BaseURL: url, APIKey: os.Getenv("VPSM_LLM_KEY"), Model: os.Getenv("VPSM_LLM_MODEL")}
	tools, _ := SharedTools(false)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	calls := 0
	added, err := c.Turn(ctx, []Message{
		{Role: "system", Content: "You manage servers. Use tools to answer."},
		{Role: "user", Content: "What is the CPU usage of server web1? Use get_status."},
	}, tools, func(_ context.Context, name string, args json.RawMessage) (string, error) {
		calls++
		t.Logf("tool %s %s", name, args)
		return `{"web1":{"cpu_percent":12.5,"mem_percent":40}}`, nil
	}, nil, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("tool calls: %d; answer: %s", calls, added[len(added)-1].Content)
	if calls == 0 {
		t.Error("model made no tool call")
	}
}
