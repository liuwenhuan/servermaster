package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestListModelsOpenAI(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"zeta","owned_by":"x","created":5},{"id":"alpha"},{"id":"alpha"},{"id":"text-embedding-3-small"}]}`))
	}))
	defer srv.Close()
	got, err := ListModels(context.Background(), srv.Client(), "openai", srv.URL+"/v1/", "sk-test")
	if err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer sk-test" {
		t.Errorf("auth %q", auth)
	}
	if len(got) != 3 || got[0].ID != "alpha" || got[2].ID != "zeta" || got[2].OwnedBy != "x" || got[2].Created != 5 || !got[1].NonChat || got[0].NonChat {
		t.Fatalf("%+v", got)
	}
}

func TestListModelsShapesAndErrors(t *testing.T) {
	cases := []struct {
		name, body string
		status     int
		want       int
		err        string
		unsup      bool
	}{
		{"ollama models", `{"models":[{"name":"qwen2.5:7b","model":"qwen2.5:7b"}]}`, 200, 1, "", false},
		{"bare array", `[{"id":"a"},{"id":"b"}]`, 200, 2, "", false},
		{"unauthorized", `{"error":{"message":"bad key"}}`, 401, 0, "bad key", false},
		{"no endpoint", `nope`, 404, 0, "", true},
		{"not json", `<html>`, 200, 0, "not JSON", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			got, err := ListModels(context.Background(), srv.Client(), "", srv.URL, "")
			switch {
			case c.unsup:
				if !errors.Is(err, ErrListUnsupported) {
					t.Fatalf("err %v, want unsupported", err)
				}
			case c.err != "":
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
			default:
				if err != nil || len(got) != c.want {
					t.Fatalf("got %+v %v", got, err)
				}
			}
		})
	}
}

func TestListModelsAnthropicPages(t *testing.T) {
	var key, ver string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ver = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		if r.URL.Query().Get("after_id") == "" {
			_, _ = w.Write([]byte(`{"data":[{"id":"m-2","display_name":"M 2","created_at":"2026-01-02T00:00:00Z"}],"has_more":true,"last_id":"m-2"}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m-1","display_name":"M 1"}],"has_more":false,"last_id":"m-1"}`))
	}))
	defer srv.Close()
	got, err := ListModels(context.Background(), srv.Client(), "anthropic", srv.URL+"/v1", "k")
	if err != nil {
		t.Fatal(err)
	}
	if key != "k" || ver == "" {
		t.Errorf("headers %q %q", key, ver)
	}
	if len(got) != 2 || got[0].ID != "m-1" || got[1].Name != "M 2" || got[1].Created == 0 {
		t.Fatalf("%+v", got)
	}
	if _, err := ListModels(context.Background(), srv.Client(), "gemini", srv.URL, ""); !errors.Is(err, ErrListUnsupported) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestListModelsTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := ListModels(ctx, srv.Client(), "openai", srv.URL, ""); err == nil {
		t.Fatal("no error from a server that never answers")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the listing did not stop at the deadline")
	}
}
