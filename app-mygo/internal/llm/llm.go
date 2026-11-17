// Package llm is a small OpenAI-compatible chat client (Ollama, vLLM, LM Studio, OpenAI, DeepSeek…):
// streaming over SSE and tool calls. Redaction happens in the caller before messages reach Client.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
	"github.com/vpsmaster/shared"
)

// Client talks to one endpoint.
type Client struct {
	BaseURL string // e.g. http://localhost:11434/v1
	APIKey  string // empty for local servers
	Model   string
	HTTP    *http.Client
}

// Message is one chat message.
type Message struct {
	Role       string     `json:"role"` // system, user, assistant, tool
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Images     []Image    `json:"-"` // pictures the user allowed; see iml_image.go
}

// ToolCall is a function call requested by the model.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool is a function the model may call, in OpenAI's shape.
type Tool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

// SharedTools converts shared/llm/tools.json (provider-neutral) to OpenAI tools.
// With terminal=true the terminal tools (type into / read the user's terminal) are included.
func SharedTools(terminal bool) ([]Tool, error) {
	var f struct {
		Tools         []neutralTool `json:"tools"`
		TerminalTools []neutralTool `json:"terminal_tools"`
	}
	if err := json.Unmarshal(shared.Read("llm/tools.json"), &f); err != nil {
		return nil, err
	}
	list := f.Tools
	if terminal {
		list = append(list, f.TerminalTools...)
	}
	out := make([]Tool, len(list))
	for i, t := range list {
		out[i].Type = "function"
		out[i].Function.Name, out[i].Function.Description, out[i].Function.Parameters = t.Name, t.Description, t.InputSchema
	}
	return out, nil
}

type neutralTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// Delta is a streamed piece of the answer.
type Delta struct {
	Content  string  // text to append
	ToolName string  // set when a tool call starts
	Images   []Image // pictures in the answer (out_image.go); never part of the message sent back
}

// APIError is a non-2xx response.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("model endpoint returned %d: %s", e.Status, e.Body)
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return netproxy.Default.HTTPClient(0) // follows the app proxy setting; streams may run long, the context bounds them
}

// Stream sends a chat request and calls onDelta for each streamed piece.
// It returns the complete assistant message, tool calls included.
func (c *Client) Stream(ctx context.Context, msgs []Message, tools []Tool, onDelta func(Delta)) (Message, error) {
	body := map[string]any{"model": c.Model, "messages": msgs, "stream": true}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return Message{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	resp, err := c.http().Do(req)
	if err != nil {
		return Message{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return Message{}, &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		// Some servers ignore stream=true and answer with one JSON body.
		return decodeWhole(resp.Body, onDelta)
	}
	return decodeStream(resp.Body, onDelta)
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content   flexContent       `json:"content"`
			Images    []json.RawMessage `json:"images"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Message *wholeMsg `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func decodeStream(r io.Reader, onDelta func(Delta)) (Message, error) {
	msg := Message{Role: "assistant"}
	var text strings.Builder
	calls := map[int]*ToolCall{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return msg, fmt.Errorf("bad stream chunk: %w", err)
		}
		if ch.Error != nil {
			return msg, errors.New(ch.Error.Message)
		}
		for _, choice := range ch.Choices {
			d := choice.Delta
			addImages(&d.Content, d.Images)
			if s := d.Content.Text + d.Content.markdown(); s != "" {
				text.WriteString(s)
				if onDelta != nil {
					onDelta(Delta{Content: s})
				}
			}
			if len(d.Content.Images) > 0 && onDelta != nil {
				onDelta(Delta{Images: d.Content.Images})
			}
			for _, tc := range d.ToolCalls {
				cur, ok := calls[tc.Index]
				if !ok {
					cur = &ToolCall{Type: "function"}
					calls[tc.Index] = cur
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Function.Name != "" {
					cur.Function.Name += tc.Function.Name
					if onDelta != nil {
						onDelta(Delta{ToolName: cur.Function.Name})
					}
				}
				cur.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := sc.Err(); err != nil {
		return msg, err
	}
	msg.Content = text.String()
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for n, i := range idx {
		tc := *calls[i]
		if tc.ID == "" {
			tc.ID = fmt.Sprintf("call_%d", n)
		}
		msg.ToolCalls = append(msg.ToolCalls, tc)
	}
	return msg, nil
}

func decodeWhole(r io.Reader, onDelta func(Delta)) (Message, error) {
	var ch chunk
	if err := json.NewDecoder(r).Decode(&ch); err != nil {
		return Message{}, err
	}
	if ch.Error != nil {
		return Message{}, errors.New(ch.Error.Message)
	}
	if len(ch.Choices) == 0 || ch.Choices[0].Message == nil {
		return Message{}, errors.New("empty response")
	}
	w := ch.Choices[0].Message
	addImages(&w.Content, w.Images)
	m := Message{Role: w.Role, Content: w.Content.Text + w.Content.markdown(), ToolCalls: w.ToolCalls, ToolCallID: w.ToolCallID}
	if onDelta != nil && m.Content != "" {
		onDelta(Delta{Content: m.Content})
	}
	if onDelta != nil && len(w.Content.Images) > 0 {
		onDelta(Delta{Images: w.Content.Images})
	}
	return m, nil
}

// wholeMsg is a message of an answer that was not streamed: its content may hold pictures (out_image.go).
type wholeMsg struct {
	Role       string            `json:"role"`
	Content    flexContent       `json:"content"`
	Images     []json.RawMessage `json:"images"`
	ToolCalls  []ToolCall        `json:"tool_calls"`
	ToolCallID string            `json:"tool_call_id"`
}

// addImages adds the entries of an "images" list beside the content.
func addImages(f *flexContent, list []json.RawMessage) {
	for _, raw := range list {
		var p outPart
		if json.Unmarshal(raw, &p) == nil {
			f.addPart(p)
		} else {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				f.addURL(s, "")
			}
		}
	}
}

// ToolFunc runs a tool call and returns its result text (JSON is fine).
type ToolFunc func(ctx context.Context, name string, args json.RawMessage) (string, error)

// Turn runs one user turn: stream, run requested tools, feed results back, until the model answers
// without tool calls or maxSteps is reached. It returns the messages appended to the history.
func (c *Client) Turn(ctx context.Context, history []Message, tools []Tool, run ToolFunc, onDelta func(Delta), maxSteps int) ([]Message, error) {
	if maxSteps <= 0 {
		maxSteps = 8
	}
	var added []Message
	msgs := append([]Message(nil), history...)
	for step := 0; step < maxSteps; step++ {
		m, err := c.Stream(ctx, msgs, tools, onDelta)
		if err != nil {
			return added, err
		}
		msgs, added = append(msgs, m), append(added, m)
		if len(m.ToolCalls) == 0 {
			return added, nil
		}
		for _, tc := range m.ToolCalls {
			out, err := run(ctx, tc.Function.Name, json.RawMessage(orEmpty(tc.Function.Arguments)))
			if err != nil {
				out = fmt.Sprintf(`{"error":%q}`, err.Error())
			}
			res := Message{Role: "tool", ToolCallID: tc.ID, Content: out}
			msgs, added = append(msgs, res), append(added, res)
		}
	}
	return added, fmt.Errorf("stopped after %d tool steps", maxSteps)
}

func orEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "{}"
	}
	return s
}
