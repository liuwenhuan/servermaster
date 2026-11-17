package transfer

import (
	"context"
	"sync"
)

// DefaultParallel is how many servers are served at once when the caller does not say.
const DefaultParallel = 3

// Outcome is the result for one server of a fan-out.
type Outcome[T any] struct {
	ID    string
	Value T
	Err   error
}

// Each runs fn for every id, at most parallel at a time (<=0: DefaultParallel), and returns the outcomes in the order of
// ids. When ctx is cancelled, ids that have not started get ctx's error without running.
func Each[T any](ctx context.Context, ids []string, parallel int, fn func(ctx context.Context, id string) (T, error)) []Outcome[T] {
	if parallel <= 0 {
		parallel = DefaultParallel
	}
	out := make([]Outcome[T], len(ids))
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for i, id := range ids {
		out[i].ID = id
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			out[i].Err = ctx.Err()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := ctx.Err(); err != nil {
				out[i].Err = err
				return
			}
			out[i].Value, out[i].Err = fn(ctx, id)
		}()
	}
	wg.Wait()
	return out
}

// MultiProgress merges the progress of several transfers into one callback.
type MultiProgress struct {
	mu  sync.Mutex
	per map[string]Progress
	cb  func(sum Progress, per map[string]Progress)
}

// NewMultiProgress calls cb with the summed progress and a copy of each server's progress whenever one changes.
func NewMultiProgress(cb func(sum Progress, per map[string]Progress)) *MultiProgress {
	return &MultiProgress{per: map[string]Progress{}, cb: cb}
}

// For returns the progress callback to hand to one server's transfer.
func (m *MultiProgress) For(id string) func(Progress) {
	return func(p Progress) {
		m.mu.Lock()
		m.per[id] = p
		var sum Progress
		cp := make(map[string]Progress, len(m.per))
		for k, v := range m.per {
			cp[k] = v
			sum.Sent += v.Sent
			sum.Total += v.Total
			sum.BytesPerSec += v.BytesPerSec
		}
		m.mu.Unlock()
		if m.cb != nil {
			m.cb(sum, cp)
		}
	}
}
