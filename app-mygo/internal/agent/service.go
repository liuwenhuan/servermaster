package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// ScriptVersion is the version of the scripts the app carries. A host that runs an older one is "outdated".
const ScriptVersion = 2

// Slack is how far before its cursor a read starts again. The host stamps some events with the time a problem began,
// which can be earlier than events it wrote before; the rows read twice are dropped by their keys.
const slack = 3600

// Service keeps the cache of the host monitoring service: it takes what a host answered (Read), stores it, keeps the
// cursors, the daily roll-ups and the state, and answers the queries. It makes no connections.
type Service struct {
	Store *store.Store
	Now   func() time.Time // replaceable in tests
}

// NewService returns a Service using the wall clock.
func NewService(st *store.Store) *Service { return &Service{Store: st, Now: time.Now} }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Cursors returns where the next read of a host starts.
func (s *Service) Cursors(ctx context.Context, serverID string) Cursors {
	row, ok, err := s.Store.AgentState(ctx, serverID)
	if err != nil || !ok {
		return Cursors{}
	}
	back := func(v int64) int64 { return max(v-slack, 0) }
	return Cursors{Traffic: row.CursorTraffic, Sys: back(row.CursorSys), Event: back(row.CursorEvent)}
}

// Outcome is what Apply did.
type Outcome struct {
	State State
	// Again is true when the answer was only part of what the host has (a kind reached the limit) or the cache was
	// rebuilt: read again with the new cursors (Cursors).
	Again bool
}

// StateFromRow converts a stored row (ConfPending and Outdated are filled in by the caller that knows the
// configuration; Outdated here follows ScriptVersion).
func StateFromRow(r store.AgentStateRow, known bool) State {
	st := State{Known: known, Installed: r.Installed, Version: r.Version, Fmt: r.Fmt, Scheduler: r.Scheduler, InstallID: r.InstallID, Err: r.Err}
	if r.InstalledAt > 0 {
		st.InstalledAt = time.Unix(r.InstalledAt, 0)
	}
	if r.LastSample > 0 {
		st.LastSample = time.Unix(r.LastSample, 0)
	}
	if r.LastSync > 0 {
		st.LastSync = time.Unix(r.LastSync, 0)
	}
	st.Outdated = r.Installed && r.Version > 0 && r.Version < ScriptVersion
	return st
}

// State returns the cached state of a host (Known is false when it was never read).
func (s *Service) State(ctx context.Context, serverID string) (State, store.AgentStateRow, error) {
	row, ok, err := s.Store.AgentState(ctx, serverID)
	if err != nil {
		return State{}, row, err
	}
	return StateFromRow(row, ok), row, nil
}

// Apply stores one answer of a host. The cache is rebuilt when the host's data format or its install changed (the
// answer is then dropped and Again is set: it was read from the old cursors).
func (s *Service) Apply(ctx context.Context, serverID string, r Read) (Outcome, error) {
	now := s.now().Unix()
	row, known, err := s.Store.AgentState(ctx, serverID)
	if err != nil {
		return Outcome{}, err
	}
	row.ServerID = serverID
	row.LastSync = now
	save := func(err error) (Outcome, error) {
		if serr := s.Store.SaveAgentState(ctx, row); serr != nil {
			return Outcome{}, serr
		}
		return Outcome{State: StateFromRow(row, true)}, err
	}
	if r.Err != "" {
		row.Err = r.Err
		return save(errors.New(r.Err))
	}
	if !r.Installed {
		row.Installed, row.Err, row.LastOK, row.ConfHash = false, "", now, ""
		return save(nil)
	}

	idChanged := known && row.InstallID != "" && r.InstallID != "" && row.InstallID != r.InstallID
	fmtChanged := known && row.Fmt != 0 && r.Fmt != 0 && row.Fmt != r.Fmt
	if idChanged || fmtChanged {
		if err := s.Store.ResetAgentCache(ctx, serverID); err != nil {
			return Outcome{}, err
		}
		row.CursorTraffic, row.CursorSys, row.CursorEvent, row.LastSample = 0, 0, 0, 0
		if idChanged { // a new install: what the app counted before it has to be taken over again
			row.BasePeriod, row.BaseRX, row.BaseTX, row.ConfHash = "", 0, 0, ""
		}
		row.Installed, row.Version, row.Fmt, row.Scheduler, row.InstallID, row.InstalledAt = true, r.Version, r.Fmt, r.Scheduler, r.InstallID, r.InstalledAt
		row.Err = ""
		out, err := save(nil)
		out.Again = true
		return out, err
	}

	traffic := append([]store.AgentTrafficRow{}, r.Traffic...)
	have := map[int64]bool{}
	for _, t := range r.Traffic {
		have[t.Hour] = true
	}
	for _, t := range r.TrafficCur {
		if !have[t.Hour] {
			traffic = append(traffic, t)
		}
	}
	if err := s.Store.PutAgentTraffic(ctx, serverID, traffic); err != nil {
		return Outcome{}, err
	}
	if err := s.Store.PutAgentSys(ctx, serverID, r.Sys); err != nil {
		return Outcome{}, err
	}
	fresh, err := s.Store.AddAgentEvents(ctx, serverID, r.Events)
	if err != nil {
		return Outcome{}, err
	}

	prevLast := row.LastSample
	again := false
	advance := func(cur *int64, ts int64) {
		if ts > *cur {
			*cur = ts
			again = again || r.Truncated
		}
	}
	for _, t := range r.Traffic {
		advance(&row.CursorTraffic, t.Hour)
	}
	for _, x := range r.Sys {
		advance(&row.CursorSys, x.TS)
	}
	for _, e := range r.Events {
		advance(&row.CursorEvent, e.TS)
	}
	row.Installed, row.Version, row.Fmt, row.Scheduler, row.InstallID, row.InstalledAt = true, r.Version, r.Fmt, r.Scheduler, r.InstallID, r.InstalledAt
	if r.LastSample > 0 {
		row.LastSample = r.LastSample
	}
	row.LastOK, row.Err = now, ""
	if err := s.rollup(ctx, serverID, fresh, prevLast, row.LastSample, row.InstalledAt); err != nil {
		return Outcome{}, err
	}
	if err := s.Store.PruneAgent(ctx, serverID, s.now()); err != nil {
		return Outcome{}, err
	}
	out, err := save(nil)
	out.Again = again
	return out, err
}

// NoteError records why a host could not be read (kept in its state until the next successful read). Hosts that were
// never read keep no state.
func (s *Service) NoteError(ctx context.Context, serverID, msg string) error {
	row, ok, err := s.Store.AgentState(ctx, serverID)
	if err != nil || !ok {
		return err
	}
	row.Err = msg
	return s.Store.SaveAgentState(ctx, row)
}

// SetConfHash remembers the hash of the configuration a host was given.
func (s *Service) SetConfHash(ctx context.Context, serverID, hash string) error {
	row, _, err := s.Store.AgentState(ctx, serverID)
	if err != nil {
		return err
	}
	row.ServerID, row.ConfHash = serverID, hash
	return s.Store.SaveAgentState(ctx, row)
}

// MarkRemoved records that the service was removed from a host (the cache stays: it is the archive).
func (s *Service) MarkRemoved(ctx context.Context, serverID string) error {
	row, _, err := s.Store.AgentState(ctx, serverID)
	if err != nil {
		return err
	}
	row.ServerID, row.Installed, row.ConfHash, row.Err = serverID, false, "", ""
	row.LastSync = s.now().Unix()
	return s.Store.SaveAgentState(ctx, row)
}

// ---- queries

// Events lists cached events, newest first, and how many match in all.
func (s *Service) Events(ctx context.Context, serverID string, q Query) ([]Event, int, error) {
	sq := store.AgentEventQuery{Kinds: q.Kinds, Limit: q.Limit, Offset: q.Offset, Words: strings.Fields(q.Text)}
	if !q.Since.IsZero() {
		sq.Since = q.Since.Unix()
	}
	if !q.Until.IsZero() {
		sq.Until = q.Until.Unix()
	}
	switch q.MinLevel {
	case LevelWarn:
		sq.Levels = []string{LevelWarn, LevelCritical}
	case LevelCritical:
		sq.Levels = []string{LevelCritical}
	}
	rows, total, err := s.Store.AgentEvents(ctx, serverID, sq)
	if err != nil {
		return nil, 0, err
	}
	out := make([]Event, len(rows))
	for i, r := range rows {
		out[i] = Event{ServerID: serverID, TS: time.Unix(r.TS, 0), Kind: r.Kind, Target: r.Target, Level: r.Level, Summary: r.Summary, Detail: json.RawMessage(r.Detail)}
	}
	return out, total, nil
}

// Overview sums the daily roll-ups of the days from the one containing since (zero: all). The first day counts whole.
func (s *Service) Overview(ctx context.Context, serverID string, since time.Time) (Overview, error) {
	from := ""
	if !since.IsZero() {
		from = since.UTC().Format(dayLayout)
	}
	rows, err := s.Store.AgentRollups(ctx, serverID, from)
	if err != nil {
		return Overview{}, err
	}
	o := Overview{Since: since, Availability: 1}
	var online int64
	for _, r := range rows {
		online += r.OnlineSec
		o.OutageSec += r.OutageSec
		o.Outages += int(r.OutageCount)
		o.RouteChanges += int(r.RouteChanges)
		o.Alerts += int(r.Alerts)
		o.Boots += int(r.Boots)
	}
	o.Recorded = time.Duration(online) * time.Second
	if online > 0 {
		o.Availability = max(0, min(1, 1-float64(o.OutageSec)/float64(online)))
	}
	return o, nil
}

// Samples lists the system samples since a time, oldest first: the 5-minute ones that are still kept, and before them
// the hourly figures (CPU is the hour's average).
func (s *Service) Samples(ctx context.Context, serverID string, since time.Time) ([]SysPoint, error) {
	raw, err := s.Store.AgentSys(ctx, serverID, since.Unix())
	if err != nil {
		return nil, err
	}
	var out []SysPoint
	upTo := s.now().Unix() + 3600
	if len(raw) > 0 {
		upTo = raw[0].TS / 3600 * 3600
	}
	hours, err := s.Store.AgentSysHours(ctx, serverID, since.Unix()/3600*3600, upTo)
	if err != nil {
		return nil, err
	}
	for _, h := range hours {
		out = append(out, SysPoint{TS: time.Unix(h.Hour, 0), CPU: h.CPUAvg, Load: h.LoadAvg, Mem: h.MemAvg, Disk: h.Disk})
	}
	for _, r := range raw {
		out = append(out, SysPoint{TS: time.Unix(r.TS, 0), CPU: r.CPU, Load: r.Load, Mem: r.Mem, Disk: r.Disk})
	}
	return out, nil
}
