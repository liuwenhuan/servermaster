package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/llm"
)

// The models a provider offers, asked from its endpoint and kept on this computer for a day (the model menu of the
// assistant window opens at once, and works offline with what was last seen).

// KeyModelCache is the setting that holds the lists: JSON {provider id: modelCacheEntry}.
const KeyModelCache = "llm.models_cache"

// ModelCacheTTL is how long a list is used before it is asked again.
const ModelCacheTTL = 24 * time.Hour

// ModelList is the answer of ProviderModels.
type ModelList struct {
	Provider  string          `json:"provider"` // id
	Models    []llm.ModelInfo `json:"models"`
	FetchedAt time.Time       `json:"fetched_at"`        // when the list was asked from the endpoint (zero: never)
	Cached    bool            `json:"from_cache"`        // it comes from the cache
	Stale     bool            `json:"stale,omitempty"`   // asking again failed: this is the older list
	Error     string          `json:"error,omitempty"`   // why asking failed (with Stale)
	Current   string          `json:"current,omitempty"` // the model the provider is set to
	// Unsupported: the endpoint cannot list its models (the user types the name).
	Unsupported bool `json:"unsupported,omitempty"`
}

type modelCacheEntry struct {
	BaseURL   string          `json:"base_url"`
	Kind      string          `json:"kind"`
	FetchedAt time.Time       `json:"fetched_at"`
	Models    []llm.ModelInfo `json:"models"`
}

var modelCacheMu sync.Mutex

// ModelsHTTP is the HTTP client of the model lists (nil: the app's proxy setting); tests set it.
var ModelsHTTP *http.Client

// ProviderModels lists the models of a provider (id; "" for the default one): from the cache when it is younger than
// ModelCacheTTL and was made for the same address, else from the endpoint. refresh asks the endpoint in any case. When
// asking fails and an older list exists, that list comes back marked Stale with the error; without one the error is
// returned. Nothing of this touches a running conversation.
func (c *Core) ProviderModels(ctx context.Context, id string, refresh bool) (ModelList, error) {
	if id == "" {
		id = c.Store.DefaultProviderID(ctx)
	}
	if id == "" {
		return ModelList{}, errors.New("no model provider is configured")
	}
	p, err := c.Store.Provider(ctx, id)
	if err != nil {
		return ModelList{}, err
	}
	out := ModelList{Provider: p.ID, Current: p.Model}
	modelCacheMu.Lock()
	cache := c.loadModelCache(ctx)
	modelCacheMu.Unlock()
	old, have := cache[p.ID]
	if have && (old.BaseURL != p.BaseURL || old.Kind != p.Kind) {
		have = false // the provider points somewhere else now
	}
	if have && !refresh && time.Since(old.FetchedAt) < ModelCacheTTL && time.Since(old.FetchedAt) > -time.Hour {
		out.Models, out.FetchedAt, out.Cached = old.Models, old.FetchedAt, true
		return out, nil
	}
	list, err := llm.ListModels(ctx, ModelsHTTP, p.Kind, p.BaseURL, c.providerKey(p))
	if err != nil {
		if errors.Is(err, llm.ErrListUnsupported) {
			out.Unsupported = true
			return out, nil
		}
		if have {
			out.Models, out.FetchedAt, out.Cached, out.Stale, out.Error = old.Models, old.FetchedAt, true, true, err.Error()
			return out, nil
		}
		return out, err
	}
	now := time.Now()
	modelCacheMu.Lock()
	cache = c.loadModelCache(ctx)
	cache[p.ID] = modelCacheEntry{BaseURL: p.BaseURL, Kind: p.Kind, FetchedAt: now, Models: list}
	c.saveModelCache(ctx, cache)
	modelCacheMu.Unlock()
	out.Models, out.FetchedAt = list, now
	return out, nil
}

func (c *Core) loadModelCache(ctx context.Context) map[string]modelCacheEntry {
	m := map[string]modelCacheEntry{}
	_ = json.Unmarshal([]byte(c.Store.Setting(ctx, KeyModelCache, "{}")), &m)
	if m == nil {
		m = map[string]modelCacheEntry{}
	}
	return m
}

func (c *Core) saveModelCache(ctx context.Context, m map[string]modelCacheEntry) {
	// providers that are gone take their lists with them
	if list, err := c.Store.Providers(ctx); err == nil {
		live := map[string]bool{}
		for _, p := range list {
			live[p.ID] = true
		}
		for id := range m {
			if !live[id] {
				delete(m, id)
			}
		}
	}
	b, _ := json.Marshal(m)
	_ = c.Store.SetSetting(ctx, KeyModelCache, string(b))
}
