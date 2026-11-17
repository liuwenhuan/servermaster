// Package tokens manages the access tokens of external callers (MCP clients, scripts): what each may call and on
// which servers. Only a SHA-256 hash of the secret is stored; the secret is shown once, when the token is made.
//
// The store reads the settings table on every call (no cache), so a token made or revoked by the command line while
// the app runs is seen by the app at once.
package tokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// SettingKey is the key in the settings table that holds the token list (JSON, hashes only).
const SettingKey = "access.tokens"

// Prefix starts every secret.
const Prefix = "vpsm_"

// KV is the part of the app store the tokens need (store.Store has it).
type KV interface {
	Setting(ctx context.Context, key, def string) string
	SetSetting(ctx context.Context, key, value string) error
}

// Token is what the app knows about one access token (never the secret).
type Token struct {
	Name    string    `json:"name"`
	Write   bool      `json:"write"`             // may call actions that are not read-only
	Actions []string  `json:"actions,omitempty"` // "domain.op" or "domain.*"; empty = every action
	Servers []string  `json:"servers,omitempty"` // server aliases it may touch; empty = all
	Created time.Time `json:"created"`
	Hash    string    `json:"hash"` // hex SHA-256 of the secret
}

// Options are the settings of a token.
type Options struct {
	Write   bool
	Actions []string
	Servers []string
}

var (
	ErrExists   = errors.New("a token with this name already exists")
	ErrNotFound = errors.New("no such token")
	ErrName     = errors.New("the token needs a name")
)

// Store is the token list in the app store.
type Store struct {
	kv KV
	mu sync.Mutex
}

// New makes a token store on kv.
func New(kv KV) *Store { return &Store{kv: kv} }

func (s *Store) load() []Token {
	var l []Token
	_ = json.Unmarshal([]byte(s.kv.Setting(context.Background(), SettingKey, "[]")), &l)
	return l
}

func (s *Store) save(l []Token) error {
	b, _ := json.Marshal(l)
	return s.kv.SetSetting(context.Background(), SettingKey, string(b))
}

func hash(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

func clean(l []string) []string {
	var out []string
	for _, x := range l {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// Create makes a token and returns its secret, which cannot be read again.
func (s *Store) Create(name string, o Options) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrName
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.load()
	for _, t := range l {
		if t.Name == name {
			return "", fmt.Errorf("%w: %s", ErrExists, name)
		}
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	secret := Prefix + base64.RawURLEncoding.EncodeToString(raw[:])
	l = append(l, Token{Name: name, Write: o.Write, Actions: clean(o.Actions), Servers: clean(o.Servers), Created: time.Now().UTC().Truncate(time.Second), Hash: hash(secret)})
	if err := s.save(l); err != nil {
		return "", err
	}
	return secret, nil
}

// Verify finds the token of a secret. Every stored hash is compared in constant time.
func (s *Store) Verify(secret string) (Token, bool) {
	if !strings.HasPrefix(secret, Prefix) {
		return Token{}, false
	}
	h := []byte(hash(secret))
	var found Token
	ok := false
	for _, t := range s.load() {
		if subtle.ConstantTimeCompare(h, []byte(t.Hash)) == 1 {
			found, ok = t, true
		}
	}
	return found, ok
}

// List returns the tokens by creation time.
func (s *Store) List() []Token {
	l := s.load()
	sort.SliceStable(l, func(i, j int) bool { return l[i].Created.Before(l[j].Created) })
	return l
}

// Revoke deletes a token.
func (s *Store) Revoke(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.load()
	i := slices.IndexFunc(l, func(t Token) bool { return t.Name == name })
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return s.save(slices.Delete(l, i, i+1))
}

// Update changes the scope of a token; the secret stays.
func (s *Store) Update(name string, o Options) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.load()
	i := slices.IndexFunc(l, func(t Token) bool { return t.Name == name })
	if i < 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	l[i].Write, l[i].Actions, l[i].Servers = o.Write, clean(o.Actions), clean(o.Servers)
	return s.save(l)
}

// serverParams are the parameters that name servers by alias.
var serverParams = []string{"servers", "server", "alias"}

// AllowsAction says whether the action name ("server.add") is within the token's action list.
func (t Token) AllowsAction(name string) bool {
	if len(t.Actions) == 0 {
		return true
	}
	dom, _, _ := strings.Cut(name, ".")
	for _, p := range t.Actions {
		if p == name || p == "*" || p == "*.*" || p == dom+".*" {
			return true
		}
	}
	return false
}

// Allow checks a request against the token: the write flag, the action list and the server aliases. It is the
// Allow function of the caller of an external request.
func (t Token) Allow(r actions.Request) error {
	name := r.Action.Name()
	if r.Level != risk.Low && !t.Write {
		return fmt.Errorf("token %q is read-only and %s changes something", t.Name, name)
	}
	if !t.AllowsAction(name) {
		return fmt.Errorf("token %q may not call %s", t.Name, name)
	}
	if len(t.Servers) == 0 {
		return nil
	}
	named := false
	for _, p := range serverParams {
		for _, alias := range argStrings(r.Args, p) {
			named = true
			if !slices.Contains(t.Servers, alias) {
				return fmt.Errorf("token %q may not touch server %q", t.Name, alias)
			}
		}
	}
	if !named && r.Level != risk.Low {
		// A server-scoped token must say which server a change is for: leaving it out would mean all of them.
		for _, p := range r.Action.Params {
			if slices.Contains(serverParams, p.Name) {
				return fmt.Errorf("token %q is limited to some servers: %s must name them", t.Name, name)
			}
		}
	}
	return nil
}

func argStrings(a actions.Args, key string) []string {
	if s := a.Str(key); s != "" {
		return []string{s}
	}
	return a.Strings(key)
}
