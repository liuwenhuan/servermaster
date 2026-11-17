package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// Preset is a ready-made provider form.
type Preset struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	BaseURL string `json:"base_url"`
	Model   string `json:"model"`
	Local   bool   `json:"local"` // trusted: needs no key, skips redaction
}

// Presets lists the providers offered in settings.
func Presets() []Preset {
	return []Preset{
		{Name: "Ollama（本机）", Kind: "openai", BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:7b", Local: true},
		{Name: "LM Studio（本机）", Kind: "openai", BaseURL: "http://localhost:1234/v1", Model: "", Local: true},
		{Name: "OpenAI", Kind: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini"},
		{Name: "DeepSeek", Kind: "openai", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat"},
	}
}

// ProbeResult is the outcome of a connection test.
type ProbeResult struct {
	OK      bool          `json:"ok"`
	Latency time.Duration `json:"latency"`
	Error   string        `json:"error"` // user-readable, empty when OK
}

// Probe sends one minimal, non-streaming request (a single token) and reports latency or the error.
// It never sends anything about the user's servers.
func (c *Client) Probe(ctx context.Context) ProbeResult {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]any{
		"model": c.Model, "max_tokens": 1, "stream": false,
		"messages": []Message{{Role: "user", Content: "ping"}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ProbeResult{Error: "接口地址无效：" + err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	start := time.Now()
	resp, err := c.http().Do(req)
	if err != nil {
		return ProbeResult{Error: "无法连接：" + err.Error()}
	}
	defer resp.Body.Close()
	lat := time.Since(start)
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(raw))
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		return ProbeResult{Latency: lat, Error: (&APIError{Status: resp.StatusCode, Body: msg}).Error()}
	}
	return ProbeResult{OK: true, Latency: lat}
}
