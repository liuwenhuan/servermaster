package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var tinyPNG = []byte("\x89PNG\r\n\x1a\n" + "fake-but-sniffable")

func outServer(t *testing.T, stream bool, chunks ...string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, chunks[0])
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/v1", Model: "m", HTTP: srv.Client()}
}

func collect(t *testing.T, c *Client) (Message, string, []Image) {
	t.Helper()
	var text strings.Builder
	var imgs []Image
	m, err := c.Stream(context.Background(), []Message{{Role: "user", Content: "画一张图"}}, nil, func(d Delta) {
		text.WriteString(d.Content)
		imgs = append(imgs, d.Images...)
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, text.String(), imgs
}

func TestOutImagesInContentParts(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(tinyPNG)
	c := outServer(t, true,
		`{"choices":[{"delta":{"content":"这是图："}}]}`,
		`{"choices":[{"delta":{"content":[{"type":"text","text":"结果"},{"type":"image_url","image_url":{"url":"data:image/png;base64,`+b64+`"}}]}}]}`,
		`{"choices":[{"delta":{"content":[{"type":"output_image","b64_json":"`+b64+`"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+b64+`"}}]}}]}`,
		`{"choices":[{"delta":{"content":[{"type":"image_url","image_url":"https://example.com/a.png"},{"type":"weird","foo":1}]}}]}`,
	)
	m, text, imgs := collect(t, c)
	if len(imgs) != 3 {
		t.Fatalf("images %d", len(imgs))
	}
	for _, im := range imgs {
		if im.MIME != "image/png" || !bytes.Equal(im.Data, tinyPNG) {
			t.Errorf("image %q %q", im.MIME, im.Data)
		}
	}
	if !strings.Contains(text, "这是图：结果") || !strings.Contains(text, "![image](https://example.com/a.png)") {
		t.Errorf("text %q", text)
	}
	if strings.Contains(m.Content, b64) || len(m.Images) != 0 {
		t.Errorf("the picture went into the history: %q", m.Content)
	}
}

func TestOutImagesField(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(tinyPNG)
	c := outServer(t, true, `{"choices":[{"delta":{"content":"好的","images":[{"type":"image_url","image_url":{"url":"data:image/png;base64,`+b64+`"}}]}}]}`)
	_, text, imgs := collect(t, c)
	if text != "好的" || len(imgs) != 1 {
		t.Fatalf("%q %d", text, len(imgs))
	}
}

func TestOutImagesWholeBody(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(tinyPNG)
	c := outServer(t, false, `{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":"整段"},{"type":"image_url","image_url":{"url":"data:image/png;base64,`+b64+`"}}],"images":[{"image_url":{"url":"data:;base64,`+b64+`"}}]}}]}`)
	m, text, imgs := collect(t, c)
	if m.Content != "整段" || text != "整段" || len(imgs) != 2 {
		t.Fatalf("%q %q %d", m.Content, text, len(imgs))
	}
}

func TestOutImagesBadDataIgnored(t *testing.T) {
	c := outServer(t, true,
		`{"choices":[{"delta":{"content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,@@@"}},{"type":"image_url","image_url":{"url":"data:text/plain;base64,aGk="}},{"type":"image","data":"bm90IGFuIGltYWdl"}]}}]}`,
		`{"choices":[{"delta":{"content":null}}]}`,
		`{"choices":[{"delta":{"content":"ok"}}]}`)
	_, text, imgs := collect(t, c)
	if text != "ok" || len(imgs) != 0 {
		t.Fatalf("%q %d", text, len(imgs))
	}
}

func TestParseDataURL(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(tinyPNG)
	if m, b, ok := ParseDataURL("data:image/png;base64," + b64); !ok || m != "image/png" || !bytes.Equal(b, tinyPNG) {
		t.Error("png")
	}
	if _, _, ok := ParseDataURL("data:image/svg+xml,<svg/>"); ok {
		t.Error("not base64 taken")
	}
	if _, _, ok := ParseDataURL("https://x/y.png"); ok {
		t.Error("url taken")
	}
}
