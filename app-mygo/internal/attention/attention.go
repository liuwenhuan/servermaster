// Package attention keeps what the user did with the overview's 需要处理 list: events marked 已处理 (hidden until the
// problem has gone and comes back) and events marked 忽略 (hidden until the user restores them). The list itself is
// computed by the app from the monitor, traffic and billing data; this package only holds the decisions, in the
// setting ui.attention.
package attention

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// SettingKey is the setting that holds the State as JSON.
const SettingKey = "ui.attention"

// Kinds of event.
const (
	KindOffline = "off"
	KindWarn    = "warn"
	KindTraffic = "tr"
	KindDue     = "due"
	KindCred    = "cred" // a server with no password or private key; the signature is which one
)

// Event is one thing that needs the user right now.
type Event struct {
	Key    string `json:"key"`    // stable: kind-serverID, plus "@signature" when a change makes it a new event (the due date)
	Kind   string `json:"kind"`   // KindOffline …
	Server string `json:"server"` // server id
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

// MakeKey builds the key of an event; sig may be empty.
func MakeKey(kind, server, sig string) string {
	k := kind + "-" + server
	if sig != "" {
		k += "@" + sig
	}
	return k
}

// slot is the key without the signature: the same kind of problem on the same server.
func slot(k string) string {
	for i := 0; i < len(k); i++ {
		if k[i] == '@' {
			return k[:i]
		}
	}
	return k
}

// Handled is an event the user marked 已处理.
type Handled struct {
	At time.Time `json:"at"`
}

// Ignored is an event the user marked 忽略, with what it said then (it may not be happening now).
type Ignored struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Server string    `json:"server"`
	Title  string    `json:"title"`
	Detail string    `json:"detail,omitempty"`
}

// State is everything stored.
type State struct {
	Dismissed map[string]Handled `json:"dismissed"`
	Ignored   map[string]Ignored `json:"ignored"`

	absent map[string]time.Time // when a handled key was first seen missing (memory only)
}

// New is an empty state.
func New() *State {
	return &State{Dismissed: map[string]Handled{}, Ignored: map[string]Ignored{}}
}

// Parse reads the stored JSON (anything unreadable is an empty state).
func Parse(raw string) *State {
	s := New()
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), s)
	}
	if s.Dismissed == nil {
		s.Dismissed = map[string]Handled{}
	}
	if s.Ignored == nil {
		s.Ignored = map[string]Ignored{}
	}
	return s
}

// Load reads the state from the store.
func Load(ctx context.Context, st *store.Store) *State {
	if st == nil {
		return New()
	}
	return Parse(st.Setting(ctx, SettingKey, ""))
}

// Save writes the state to the store.
func (s *State) Save(ctx context.Context, st *store.Store) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return st.SetSetting(ctx, SettingKey, string(b))
}

// Hidden says whether the event is not shown.
func (s *State) Hidden(key string) bool {
	_, h := s.Dismissed[key]
	_, i := s.Ignored[key]
	return h || i
}

// Handle marks an event 已处理.
func (s *State) Handle(key string, now time.Time) {
	s.Dismissed[key] = Handled{At: now}
}

// Ignore marks an event 忽略 and remembers what it said.
func (s *State) Ignore(ev Event, now time.Time) {
	s.Ignored[ev.Key] = Ignored{At: now, Kind: ev.Kind, Server: ev.Server, Title: ev.Title, Detail: ev.Detail}
	delete(s.Dismissed, ev.Key)
}

// Restore shows an ignored (or handled) event again; it says whether there was one.
func (s *State) Restore(key string) bool {
	_, i := s.Ignored[key]
	_, h := s.Dismissed[key]
	delete(s.Ignored, key)
	delete(s.Dismissed, key)
	return i || h
}

// Visible filters the events down to those that are not hidden.
func (s *State) Visible(all []Event) []Event {
	var out []Event
	for _, e := range all {
		if !s.Hidden(e.Key) {
			out = append(out, e)
		}
	}
	return out
}

// IgnoredList is the ignored events, newest decision first.
func (s *State) IgnoredList() []IgnoredItem {
	out := make([]IgnoredItem, 0, len(s.Ignored))
	for k, v := range s.Ignored {
		out = append(out, IgnoredItem{Key: k, Ignored: v})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.After(out[j].At)
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// IgnoredItem is one entry of IgnoredList.
type IgnoredItem struct {
	Key string `json:"key"`
	Ignored
}

// HandledList is the handled keys, sorted.
func (s *State) HandledList() []string {
	out := make([]string, 0, len(s.Dismissed))
	for k := range s.Dismissed {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Prune cleans up after an evaluation and says whether the state changed (so the caller saves it).
//
//   - present is every event happening now, hidden or not, and servers the ids that exist (nil: not known yet, nothing
//     about servers is pruned).
//   - ready(server) says whether the monitor has data for that server; a handled key is only dropped for a ready
//     server, and only after it has been missing for grace (so a flapping probe or a start-up gap does not bring a
//     handled problem back).
//   - Records of deleted servers go. An ignored event that comes back with another signature (the renewal date
//     moved) is a new event: the old ignore goes.
func (s *State) Prune(now time.Time, present []Event, servers map[string]bool, ready func(server string) bool, grace time.Duration) bool {
	if s.absent == nil {
		s.absent = map[string]time.Time{}
	}
	here := map[string]bool{}
	slots := map[string]string{} // slot -> key now
	for _, e := range present {
		here[e.Key] = true
		slots[slot(e.Key)] = e.Key
	}
	changed := false
	for k := range s.Dismissed {
		sv := serverFromKey(k)
		if servers != nil && !servers[sv] {
			delete(s.Dismissed, k)
			delete(s.absent, k)
			changed = true
			continue
		}
		if here[k] {
			delete(s.absent, k)
			continue
		}
		if ready != nil && !ready(sv) {
			delete(s.absent, k)
			continue
		}
		since, ok := s.absent[k]
		if !ok {
			s.absent[k] = now
			since = now
		}
		if now.Sub(since) >= grace {
			delete(s.Dismissed, k)
			delete(s.absent, k)
			changed = true
		}
	}
	for k, v := range s.Ignored {
		if servers != nil && !servers[v.Server] {
			delete(s.Ignored, k)
			changed = true
			continue
		}
		if cur, ok := slots[slot(k)]; ok && cur != k {
			delete(s.Ignored, k)
			changed = true
		}
	}
	return changed
}

// serverFromKey takes the server id out of a key made by MakeKey.
func serverFromKey(k string) string {
	k = slot(k)
	for i := 0; i < len(k); i++ {
		if k[i] == '-' {
			return k[i+1:]
		}
	}
	return k
}
