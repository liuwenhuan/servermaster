package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// IP reputation and streaming-unlock tests. The two services talk to third parties, so they are never part of
// a test run unless the user ticks them; the gui reaches them through ipBackend (tests use a fake; the real
// one calls the actions nettest.reputation / nettest.media, the same ones the assistant and the CLI use).

const (
	kindRep   = nettest.KindReputation
	kindMedia = nettest.KindMedia

	keyRepSources = nettest.KeyRepSources
)

// repSourceInfo describes one reputation source for the settings page.
type repSourceInfo struct {
	ID, Name string
	Privacy  string // one sentence: what is sent to that service
	InfoOnly bool   // only gives network information (ASN, prefix, reverse DNS); not part of the score
	Site     string // the source's own page
}

type ipBackend interface {
	RepSources() []repSourceInfo
	RepEnabled(id string) bool
	SetRepEnabled(id string, on bool)
	// Reputation checks the public IP of server id (version 4 or 6). onSource (may be nil, and may never be called
	// by a backend that cannot stream) reports each source as soon as it has answered.
	Reputation(ctx context.Context, id string, version int, onSource func(nettest.RepSource)) (nettest.RepResult, error)
	// Media probes the services (only: just these ids). onItem (may be nil) reports each finished service with
	// the number done and the total.
	Media(ctx context.Context, id string, version int, only []string, onItem func(it nettest.MediaItem, done, total int)) (nettest.MediaResult, error)
	// MediaCatalog lists every service the probe knows (ID, Name, Group), also those not run yet.
	MediaCatalog() []nettest.MediaItem
}

// ipSvc is the backend of the two tests: the injected one, else the action registry.
func (a *App) ipSvc() ipBackend {
	if a.svc.ip != nil {
		return a.svc.ip
	}
	if a.Core == nil || a.Core.Store == nil {
		return nil
	}
	return actionIP{a}
}

// actionIP runs the tests through registry.Call, like every other entry point.
type actionIP struct{ a *App }

func (x actionIP) alias(id string) (string, error) {
	s, ok := x.a.Core.Server(id)
	if !ok {
		return "", fmt.Errorf(tr("服务器 %s 不存在"), id)
	}
	return s.Alias, nil
}

func decodeInto(m map[string]any, out any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// mediaWire is the data of the nettest.media action (snake_case).
type mediaWire struct {
	IP      string   `json:"ip"`
	Version int      `json:"ip_version"`
	Notes   []string `json:"notes"`
	Items   []struct {
		ID, Name, Group, Status, Region, Detail, Checked string
		Ms                                               int
	} `json:"items"`
}

// aliasData is what the actions return per server alias: {"<alias>": result | {"error": …}}.
func aliasData(m map[string]any, alias string) (any, error) {
	v, ok := m[alias]
	if !ok {
		return nil, errors.New(tr("没有得到结果"))
	}
	if e, ok := v.(map[string]any); ok {
		if msg, _ := e["error"].(string); msg != "" {
			return nil, errors.New(msg)
		}
	}
	return v, nil
}

func (x actionIP) Reputation(ctx context.Context, id string, version int, onSource func(nettest.RepSource)) (nettest.RepResult, error) {
	al, err := x.alias(id)
	if err != nil {
		return nettest.RepResult{}, err
	}
	start := time.Now().Add(-2 * time.Second)
	ctx = actions.WithStepProgress(ctx, func(p actions.StepProgress) {
		if onSource == nil {
			return
		}
		if s, ok := stepData[nettest.RepSource](p.Data); ok && s.ID != "" {
			onSource(s)
		}
	})
	m, err := x.a.formActionCtx(ctx, "nettest.reputation", map[string]any{"servers": []string{al}, "force": true})
	if err != nil {
		return nettest.RepResult{}, err
	}
	v, err := aliasData(m, al)
	if err != nil {
		return nettest.RepResult{}, err
	}
	// the stored row has the source links; the action's data is the fallback
	if b := x.a.svc.tests; b != nil {
		for _, rec := range b.History(id, kindRep, 8) {
			if rec.Rep != nil && rec.Rep.Version == version && rec.At.After(start) {
				return *rec.Rep, nil
			}
		}
	}
	var list []nettest.RepResult
	if b, err := json.Marshal(v); err == nil && json.Unmarshal(b, &list) == nil {
		for _, r := range list {
			if r.Version == version {
				r.At = time.Now()
				return r, nil
			}
		}
	}
	return nettest.RepResult{}, fmt.Errorf(tr("这台主机没有 IPv%d 地址"), version)
}

func (x actionIP) Media(ctx context.Context, id string, version int, only []string, onItem func(nettest.MediaItem, int, int)) (nettest.MediaResult, error) {
	var out nettest.MediaResult
	al, err := x.alias(id)
	if err != nil {
		return out, err
	}
	args := map[string]any{"server": al, "ipv": fmt.Sprint(version)}
	if len(only) > 0 {
		args["ids"] = only
	}
	ctx = actions.WithStepProgress(ctx, func(p actions.StepProgress) {
		if onItem == nil {
			return
		}
		// a finished service carries its item; an event without one only moves the n/m (an empty item)
		it, _ := stepData[nettest.MediaItem](p.Data)
		onItem(it, p.Done, p.Total)
	})
	m, err := x.a.formActionCtx(ctx, "nettest.media", args)
	if err != nil {
		return out, err
	}
	v, err := aliasData(m, al)
	if err != nil {
		return out, err
	}
	var raw mediaWire
	if b, err := json.Marshal(v); err != nil || json.Unmarshal(b, &raw) != nil {
		return out, errors.New(tr("没有得到结果"))
	}
	out = nettest.MediaResult{IP: raw.IP, Version: raw.Version, At: time.Now(), Notes: raw.Notes}
	for _, it := range raw.Items {
		out.Items = append(out.Items, nettest.MediaItem{ID: it.ID, Name: it.Name, Group: it.Group, Status: nettest.MediaStatus(it.Status),
			Region: it.Region, Detail: it.Detail, Ms: it.Ms, Checked: it.Checked})
	}
	out.Summary = mediaCount(out.Items)
	return out, nil
}

func (x actionIP) MediaCatalog() []nettest.MediaItem {
	var out []nettest.MediaItem
	for _, i := range nettest.MediaCatalog() {
		out = append(out, nettest.MediaItem{ID: i.ID, Name: i.Name, Group: i.Group, Checked: i.Checked})
	}
	return out
}

// sources reads the source list from the core, at most once a second (the settings page asks every frame).
func (x actionIP) sources() []nettest.RepSourceInfo {
	a := x.a
	if time.Since(a.repsrcAt) > time.Second || a.repsrc == nil {
		a.repsrc, a.repsrcAt = a.Core.RepSources(context.Background()), time.Now()
	}
	return a.repsrc
}

func (x actionIP) RepSources() []repSourceInfo {
	var out []repSourceInfo
	for _, s := range x.sources() {
		out = append(out, repSourceInfo{ID: s.ID, Name: s.Name, Privacy: s.Privacy, Site: s.Site, InfoOnly: s.InfoOnly})
	}
	return out
}

func (x actionIP) RepEnabled(id string) bool {
	for _, s := range x.sources() {
		if s.ID == id {
			return s.Enabled
		}
	}
	return false
}

func (x actionIP) SetRepEnabled(id string, on bool) {
	if err := x.a.Core.SetRepSourceEnabled(context.Background(), id, on); err != nil {
		log.Printf("reputation source %s: %v", id, err)
	}
	x.a.repsrcAt = time.Time{}
}

// ---- display helpers ----

// repVersion is the IP family the panel shows: segment 0 is IPv4, 1 is IPv6.
func (p *testPanel) repVersion() int { return 4 + 2*min(max(p.ipVer, 0), 1) }

// mergeMedia puts the re-tested items of fresh into old (a partial run keeps the others).
func mergeMedia(old, fresh *nettest.MediaResult, only []string) *nettest.MediaResult {
	if fresh == nil || old == nil || len(only) == 0 {
		return fresh
	}
	out := *fresh
	out.Items = nil
	pos := map[string]int{}
	for _, it := range old.Items {
		pos[it.ID] = len(out.Items)
		out.Items = append(out.Items, it)
	}
	for _, it := range fresh.Items {
		if i, ok := pos[it.ID]; ok {
			out.Items[i] = it
		} else {
			out.Items = append(out.Items, it)
		}
	}
	out.Summary = mediaCount(out.Items)
	return &out
}

func mediaCount(items []nettest.MediaItem) (s struct{ Unlocked, Partial, Blocked, Failed int }) {
	for _, it := range items {
		switch it.Status {
		case nettest.MediaUnlocked:
			s.Unlocked++
		case nettest.MediaPartial:
			s.Partial++
		case nettest.MediaBlocked:
			s.Blocked++
		case nettest.MediaFailed:
			s.Failed++
		}
	}
	return
}

// ruleAgeDays is how old the rule check date is; ok=false when there is none.
func ruleAgeDays(checked string, now time.Time) (int, bool) {
	t, err := time.ParseInLocation("2006-01-02", checked, time.Local)
	if err != nil {
		return 0, false
	}
	return int(now.Sub(t).Hours() / 24), true
}

const ruleStaleDays = 180

// ---- the one-line summary on the host detail ----

type ipSummary struct {
	at   time.Time
	rep  *nettest.RepResult
	med  *nettest.MediaResult
	have bool
}

// ipSummaryOf is the newest reputation and media result of a server, cached for a few seconds because the
// detail page asks every frame.
func (a *App) ipSummaryOf(id string) ipSummary {
	if a.ipsum == nil {
		a.ipsum = map[string]ipSummary{}
	}
	now := time.Now()
	if s, ok := a.ipsum[id]; ok && now.Sub(s.at) < 5*time.Second {
		return s
	}
	s := ipSummary{at: now}
	if b := a.svc.tests; b != nil {
		for _, rec := range b.History(id, kindRep, 4) {
			if rec.Rep != nil && (s.rep == nil || rec.At.After(s.rep.At)) {
				s.rep = rec.Rep
			}
		}
		for _, rec := range b.History(id, kindMedia, 4) {
			if rec.Media != nil && (s.med == nil || rec.At.After(s.med.At)) {
				s.med = rec.Media
			}
		}
	}
	s.have = s.rep != nil || s.med != nil
	a.ipsum[id] = s
	return s
}

// stepData reads the result an action attached to a progress event: the value itself, a pointer to it, or (when it
// went through JSON) a map that decodes into it.
func stepData[T any](d any) (T, bool) {
	var zero T
	switch v := d.(type) {
	case nil:
		return zero, false
	case T:
		return v, true
	case *T:
		if v != nil {
			return *v, true
		}
		return zero, false
	}
	b, err := json.Marshal(d)
	if err != nil {
		return zero, false
	}
	var out T
	if json.Unmarshal(b, &out) != nil {
		return zero, false
	}
	return out, true
}
