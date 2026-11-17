package llm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbe(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		key     string
		wantOK  bool
		wantErr string
	}{
		{"ok", 200, `{"choices":[{"message":{"role":"assistant","content":"p"}}]}`, "k", true, ""},
		{"bad key", 401, `{"error":{"message":"Incorrect API key"}}`, "k", false, "Incorrect API key"},
		{"no model", 404, `model not found`, "", false, "404"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotAuth, gotPath string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			res := (&Client{BaseURL: srv.URL + "/v1", APIKey: tc.key, Model: "m"}).Probe(context.Background())
			if res.OK != tc.wantOK || !strings.Contains(res.Error, tc.wantErr) {
				t.Fatalf("%+v", res)
			}
			if gotPath != "/v1/chat/completions" || (tc.key != "") != (gotAuth != "") {
				t.Errorf("path %q auth %q", gotPath, gotAuth)
			}
			if res.Latency <= 0 {
				t.Error("no latency")
			}
		})
	}
	if res := (&Client{BaseURL: "http://127.0.0.1:1/v1", Model: "m"}).Probe(context.Background()); res.OK || res.Error == "" {
		t.Errorf("unreachable: %+v", res)
	}
}

func TestPresets(t *testing.T) {
	found := false
	for _, p := range Presets() {
		if p.BaseURL == "http://localhost:11434/v1" && p.Local {
			found = true
		}
	}
	if !found {
		t.Error("Ollama preset missing")
	}
}
