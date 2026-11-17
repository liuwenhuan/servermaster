package gui

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/attention"
	"github.com/vpsmaster/app-mygo/internal/monitor"
)

// What the user decided about the events of 需要处理 (已处理 / 忽略), kept in the setting ui.attention through the
// actions attention.dismiss and attention.restore; the window only caches it.

const attnGrace = 30 * time.Second // a handled problem must be gone this long before it counts as gone

type attnUI struct {
	st      *attention.State
	ignOpen bool // the 已忽略 list is expanded
	pending int  // decisions the window made that the actions have not stored yet (main thread)

	banner    attnBanner // whether the banner shows (attention_banner.go)
	listHover bool       // the pointer was over the server list last frame
	fullH     float32    // the banner's full height last frame, for its slide
	// what the banner last showed, drawn while it slides away
	lastItems   []attnItem
	lastIgnored []attention.IgnoredItem

	mu   sync.Mutex
	last []attention.Event // every event of the last evaluation, hidden or not (actions read it from other goroutines)

	now      func() time.Time // tests
	grace    time.Duration
	graceSet bool
}

func (a *App) attnClock() time.Time {
	if a.attn.now != nil {
		return a.attn.now()
	}
	return time.Now()
}

func (a *App) attnGrace() time.Duration {
	if a.attn.graceSet {
		return a.attn.grace
	}
	return attnGrace
}

// attnState is the cached decisions, read from the database on first use.
func (a *App) attnState() *attention.State {
	if a.attn.st == nil {
		a.attnReload()
	}
	return a.attn.st
}

// attnReload re-reads the decisions (after an action changed them).
func (a *App) attnReload() {
	if a.attn.pending > 0 && a.attn.st != nil {
		return // the window is ahead of the database; it re-reads when the last action is done
	}
	if a.Core == nil || a.Core.Store == nil {
		a.attn.st = attention.New()
		return
	}
	a.attn.st = attention.Load(context.Background(), a.Core.Store)
}

// AttentionEvents implements actions.AttentionSource: the events of the last evaluation.
func (a *App) AttentionEvents() []attention.Event {
	a.attn.mu.Lock()
	defer a.attn.mu.Unlock()
	return append([]attention.Event(nil), a.attn.last...)
}

// attnPrune forgets decisions that no longer mean anything (see attention.State.Prune) and saves when it did.
func (a *App) attnPrune(all []attention.Event) {
	if a.attn.pending > 0 {
		return // a decision is on its way to the database: do not write over it
	}
	st := a.attnState()
	var servers map[string]bool
	if len(a.servers) > 0 {
		servers = map[string]bool{}
		for _, s := range a.servers {
			servers[s.ID] = true
		}
	}
	ready := func(id string) bool { return a.snap(id).Status != monitor.Unknown }
	if st.Prune(a.attnClock(), all, servers, ready, a.attnGrace()) && a.Core != nil && a.Core.Store != nil {
		if err := st.Save(context.Background(), a.Core.Store); err != nil {
			log.Printf("save attention: %v", err)
		}
	}
}

// attnRun runs an attention action as the window and, when none is pending any more, re-reads what is stored.
func (a *App) attnRun(name string, args map[string]any) {
	a.attn.pending++
	go func() {
		_, err := a.formAction(name, args)
		if err != nil {
			log.Printf("%s %v: %v", name, args["key"], err)
		}
		a.update(func() {
			a.attn.pending--
			a.attnReload()
		})
	}()
}

// attnDecide marks an event, through the same action the assistant uses. The list changes at once; the action then
// stores it.
func (a *App) attnDecide(ev attention.Event, mode string) {
	st := a.attnState()
	if mode == "ignore" {
		st.Ignore(ev, a.attnClock())
	} else {
		st.Handle(ev.Key, a.attnClock())
	}
	a.attn.banner.urgent = true
	a.attnRun("attention.dismiss", map[string]any{"key": ev.Key, "mode": mode})
}

// attnRestore shows an ignored event again.
func (a *App) attnRestore(key string) {
	a.attnState().Restore(key)
	a.attn.banner.urgent = true
	a.attnRun("attention.restore", map[string]any{"key": key})
}
