package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ModelInfo is one model an endpoint offers.
type ModelInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`     // a display name, when the endpoint gives one
	OwnedBy string `json:"owned_by,omitempty"` // OpenAI-compatible endpoints
	Created int64  `json:"created,omitempty"`  // Unix seconds, when given
	// NonChat: by its name, not a chat model (embeddings, speech, images, moderation, rerank); a model menu hides it by
	// default.
	NonChat bool `json:"non_chat,omitempty"`
}

var nonChatRx = regexp.MustCompile(`(?i)embed|whisper|tts|dall-e|moderation|rerank|audio|image|transcribe`)

// IsNonChat says whether a model's name marks it as not a chat model.
func IsNonChat(id string) bool { return nonChatRx.MatchString(id) }

// ErrListUnsupported: the kind of provider has no way to list its models.
var ErrListUnsupported = errors.New("this kind of provider cannot list its models")

// ListTimeout bounds one listing (every page of it).
const ListTimeout = 8 * time.Second

// listLimit caps what is read of an answer: a list of models is small.
const listLimit = 4 << 20

// ListModels asks the endpoint which models it offers: GET {base}/models for an OpenAI-compatible endpoint (kind
// "openai" or ""), the Models API for "anthropic". The list is sorted by id. It sends the API key and nothing else.
func ListModels(ctx context.Context, hc *http.Client, kind, baseURL, apiKey string) ([]ModelInfo, error) {
	if hc == nil {
		hc = (&Client{}).http()
	}
	ctx, cancel := context.WithTimeout(ctx, ListTimeout)
	defer cancel()
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, errors.New("no base address")
	}
	var out []ModelInfo
	var err error
	switch kind {
	case "", "openai":
		out, err = listOpenAI(ctx, hc, base, apiKey)
	case "anthropic":
		out, err = listAnthropic(ctx, hc, base, apiKey)
	default:
		return nil, ErrListUnsupported
	}
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].NonChat = IsNonChat(out[i].ID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func getJSON(ctx context.Context, hc *http.Client, u string, hdr map[string]string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	for k, x := range hdr {
		req.Header.Set(k, x)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, listLimit))
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return fmt.Errorf("%w (%d)", ErrListUnsupported, resp.StatusCode)
	}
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
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return &APIError{Status: resp.StatusCode, Body: msg}
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("the model list is not JSON: %w", err)
	}
	return nil
}

func listOpenAI(ctx context.Context, hc *http.Client, base, key string) ([]ModelInfo, error) {
	hdr := map[string]string{"Accept": "application/json"}
	if key != "" {
		hdr["Authorization"] = "Bearer " + key
	}
	// OpenAI and most compatible servers answer {"data":[…]}; some (older Ollama proxies) a bare array or {"models":[…]}.
	var raw json.RawMessage
	if err := getJSON(ctx, hc, base+"/models", hdr, &raw); err != nil {
		return nil, err
	}
	type item struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Model   string `json:"model"`
		OwnedBy string `json:"owned_by"`
		Created int64  `json:"created"`
	}
	var wrap struct {
		Data   []item `json:"data"`
		Models []item `json:"models"`
	}
	var items []item
	if json.Unmarshal(raw, &wrap) == nil && (wrap.Data != nil || wrap.Models != nil) {
		items = append(wrap.Data, wrap.Models...)
	} else if err := json.Unmarshal(raw, &items); err != nil {
		return nil, errors.New("the model list has an unknown shape")
	}
	out := make([]ModelInfo, 0, len(items))
	seen := map[string]bool{}
	for _, it := range items {
		id := it.ID
		if id == "" {
			id = it.Model
		}
		if id == "" {
			id = it.Name
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		name := ""
		if it.Name != "" && it.Name != id {
			name = it.Name
		}
		out = append(out, ModelInfo{ID: id, Name: name, OwnedBy: it.OwnedBy, Created: it.Created})
	}
	return out, nil
}

func listAnthropic(ctx context.Context, hc *http.Client, base, key string) ([]ModelInfo, error) {
	hdr := map[string]string{"Accept": "application/json", "anthropic-version": "2023-06-01"}
	if key != "" {
		hdr["x-api-key"] = key
	}
	var out []ModelInfo
	after := ""
	for page := 0; page < 10; page++ {
		u := base + "/models?limit=1000"
		if after != "" {
			u += "&after_id=" + url.QueryEscape(after)
		}
		var r struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
				CreatedAt   string `json:"created_at"`
			} `json:"data"`
			HasMore bool   `json:"has_more"`
			LastID  string `json:"last_id"`
		}
		if err := getJSON(ctx, hc, u, hdr, &r); err != nil {
			return nil, err
		}
		for _, d := range r.Data {
			mi := ModelInfo{ID: d.ID, Name: d.DisplayName}
			if t, err := time.Parse(time.RFC3339, d.CreatedAt); err == nil {
				mi.Created = t.Unix()
			}
			out = append(out, mi)
		}
		if !r.HasMore || r.LastID == "" || r.LastID == after {
			break
		}
		after = r.LastID
	}
	return out, nil
}
