package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A provider that records the request body and answers with one streamed chunk.
func imlProvider(t *testing.T, got *[]byte) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*got, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Model: "m"}
}

func TestRequestCarriesImagePartsOnlyWhenThereAreImages(t *testing.T) {
	var body []byte
	c := imlProvider(t, &body)
	png := []byte("\x89PNG-bytes")
	msgs := []Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hello"},
		{Role: "user", Content: "[picture follows]", Images: []Image{{ID: "f1", Name: "shot.png", MIME: "image/png", Data: png}}},
	}
	if _, err := c.Stream(context.Background(), msgs, nil, nil); err != nil {
		t.Fatal(err)
	}
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	// plain messages keep a string content
	var s string
	if err := json.Unmarshal(req.Messages[1].Content, &s); err != nil || s != "hello" {
		t.Fatalf("plain message content: %s", req.Messages[1].Content)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(req.Messages[2].Content, &parts); err != nil {
		t.Fatalf("the picture message must have a list of parts: %s", req.Messages[2].Content)
	}
	if len(parts) != 2 || parts[0].Type != "text" || parts[0].Text != "[picture follows]" || parts[1].Type != "image_url" {
		t.Fatalf("%+v", parts)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	if parts[1].ImageURL.URL != want {
		t.Errorf("url %q", parts[1].ImageURL.URL)
	}
	if strings.Contains(string(body), "shot.png") || strings.Contains(string(body), `"f1"`) {
		t.Error("the name and the id of the attachment must not travel in the request body parts")
	}
}

func TestRequestWithoutImagesIsUnchanged(t *testing.T) {
	var body []byte
	c := imlProvider(t, &body)
	msgs := []Message{{Role: "user", Content: "hi"}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "c1", Type: "function"}}}, {Role: "tool", ToolCallID: "c1", Content: "{}"}}
	if _, err := c.Stream(context.Background(), msgs, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "image_url") || !strings.Contains(string(body), `"content":"hi"`) || !strings.Contains(string(body), `"tool_call_id":"c1"`) {
		t.Errorf("%s", body)
	}
}

func TestModelVision(t *testing.T) {
	cases := []struct {
		model, override string
		want            Vision
	}{
		{"gpt-4o-mini", "", VisionYes},
		{"gpt-4.1", "", VisionYes},
		{"claude-sonnet-5-5", "", VisionYes},
		{"gemini-2.0-flash", "", VisionYes},
		{"llava:13b", "", VisionYes},
		{"qwen2.5vl:7b", "", VisionYes},
		{"Qwen/Qwen2-VL-7B-Instruct", "", VisionYes},
		{"llama3.2-vision", "", VisionYes},
		{"deepseek-chat", "", VisionNo},
		{"deepseek-reasoner", "", VisionNo},
		{"deepseek-vl2", "", VisionYes},
		{"qwen2.5:7b", "", VisionUnknown},
		{"qwen2.5-coder", "", VisionNo},
		{"gpt-3.5-turbo", "", VisionNo},
		{"o3-mini", "", VisionNo},
		{"my-finetune", "", VisionUnknown},
		{"", "", VisionUnknown},
		{"deepseek-chat", "yes", VisionYes},
		{"gpt-4o", "no", VisionNo},
		{"my-finetune", "auto", VisionUnknown},
	}
	for _, c := range cases {
		if got := ModelVision(c.model, c.override); got != c.want {
			t.Errorf("ModelVision(%q, %q) = %s, want %s", c.model, c.override, got, c.want)
		}
	}
}
