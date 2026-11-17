package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// ReadLimit is how many rows of each kind one read asks for (LIMIT of the protocol).
const ReadLimit = 5000

// ReadScript is the name of the read scripts in shared/scripts/{linux,windows}.
const ReadScript = "agent-read"

// Cursors say from where a read continues (UTC seconds; the host returns rows at or after them).
type Cursors struct {
	Traffic, Sys, Event int64
}

// Read is one answer of the read script (contract, section 5), parsed.
type Read struct {
	Installed   bool
	Fmt         int
	Version     int
	InstallID   string
	InstalledAt int64
	Scheduler   string
	Now         int64 // the host's clock
	LastSample  int64

	Traffic    []store.AgentTrafficRow // finished hours
	TrafficCur []store.AgentTrafficRow // the hour in progress
	Sys        []store.AgentSysRow
	Events     []store.AgentEventRow

	Truncated bool   // a kind reached the limit: read again from the new cursors
	Err       string // the script reported an error
	Skipped   int    // rows that could not be read and were left out
}

type wireRead struct {
	V           int               `json:"v"`
	Kind        string            `json:"kind"`
	Installed   bool              `json:"installed"`
	Fmt         int               `json:"fmt"`
	Version     int               `json:"version"`
	InstallID   string            `json:"install_id"`
	InstalledAt int64             `json:"installed_at"`
	Scheduler   string            `json:"scheduler"`
	Now         int64             `json:"now"`
	LastSample  int64             `json:"last_sample"`
	Traffic     []json.RawMessage `json:"traffic"`
	TrafficCur  []json.RawMessage `json:"traffic_cur"`
	Sys         []json.RawMessage `json:"sys"`
	Events      []json.RawMessage `json:"events"`
	Truncated   bool              `json:"truncated"`
	Error       string            `json:"error"`
}

// ParseRead parses the output of agent-read.sh / agent-read.ps1 (the last __VPSM__ line). Rows that are not what the
// contract says are skipped and counted, they do not fail the read.
func ParseRead(out []byte) (Read, error) {
	raw, err := remote.Result(out)
	if err != nil {
		return Read{}, err
	}
	var w wireRead
	if err := json.Unmarshal(raw, &w); err != nil {
		return Read{}, fmt.Errorf("agent read result: %w", err)
	}
	if w.Kind != "agent" {
		return Read{}, fmt.Errorf("unexpected result kind %q", w.Kind)
	}
	r := Read{Installed: w.Installed, Fmt: w.Fmt, Version: w.Version, InstallID: w.InstallID, InstalledAt: w.InstalledAt,
		Scheduler: w.Scheduler, Now: w.Now, LastSample: w.LastSample, Truncated: w.Truncated, Err: w.Error}
	if !w.Installed || w.Error != "" {
		return r, nil
	}
	for _, row := range w.Traffic {
		if t, ok := trafficRow(row); ok {
			r.Traffic = append(r.Traffic, t)
		} else {
			r.Skipped++
		}
	}
	for _, row := range w.TrafficCur {
		if t, ok := trafficRow(row); ok {
			r.TrafficCur = append(r.TrafficCur, t)
		} else {
			r.Skipped++
		}
	}
	for _, row := range w.Sys {
		if s, ok := sysRow(row); ok {
			r.Sys = append(r.Sys, s)
		} else {
			r.Skipped++
		}
	}
	for _, row := range w.Events {
		if e, ok := eventRow(row); ok {
			r.Events = append(r.Events, e)
		} else {
			r.Skipped++
		}
	}
	return r, nil
}

func cells(row json.RawMessage, n int) ([]json.RawMessage, bool) {
	var c []json.RawMessage
	if json.Unmarshal(row, &c) != nil || len(c) < n {
		return nil, false
	}
	return c, true
}

func asInt(b json.RawMessage) (int64, bool) {
	var f float64
	if json.Unmarshal(b, &f) != nil {
		return 0, false
	}
	return int64(f), true
}

func asFloat(b json.RawMessage) (float64, bool) {
	var f float64
	if json.Unmarshal(b, &f) != nil {
		return 0, false
	}
	return f, true
}

func asString(b json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(b, &s) != nil {
		return "", false
	}
	return s, true
}

func trafficRow(row json.RawMessage) (store.AgentTrafficRow, bool) {
	c, ok := cells(row, 4)
	if !ok {
		return store.AgentTrafficRow{}, false
	}
	h, ok1 := asInt(c[0])
	iface, ok2 := asString(c[1])
	rx, ok3 := asInt(c[2])
	tx, ok4 := asInt(c[3])
	if !(ok1 && ok2 && ok3 && ok4) || h <= 0 || iface == "" || rx < 0 || tx < 0 {
		return store.AgentTrafficRow{}, false
	}
	return store.AgentTrafficRow{Hour: h / 3600 * 3600, Iface: iface, RX: rx, TX: tx}, true
}

func sysRow(row json.RawMessage) (store.AgentSysRow, bool) {
	c, ok := cells(row, 5)
	if !ok {
		return store.AgentSysRow{}, false
	}
	ts, ok0 := asInt(c[0])
	cpu, ok1 := asFloat(c[1])
	load, ok2 := asFloat(c[2])
	mem, ok3 := asFloat(c[3])
	disk, ok4 := asFloat(c[4])
	if !(ok0 && ok1 && ok2 && ok3 && ok4) || ts <= 0 {
		return store.AgentSysRow{}, false
	}
	return store.AgentSysRow{TS: ts, CPU: cpu, Load: load, Mem: mem, Disk: disk}, true
}

func eventRow(row json.RawMessage) (store.AgentEventRow, bool) {
	c, ok := cells(row, 5)
	if !ok {
		return store.AgentEventRow{}, false
	}
	ts, ok0 := asInt(c[0])
	kind, ok1 := asString(c[1])
	target, ok2 := asString(c[2])
	level, ok3 := asString(c[3])
	summary, ok4 := asString(c[4])
	if !(ok0 && ok1 && ok2 && ok3 && ok4) || ts <= 0 || kind == "" {
		return store.AgentEventRow{}, false
	}
	switch level {
	case LevelInfo, LevelWarn, LevelCritical:
	default:
		level = LevelInfo
	}
	detail := "{}"
	if len(c) > 5 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(c[5], &obj) == nil && obj != nil {
			b, _ := json.Marshal(obj)
			detail = string(b)
		} else if s, ok := asString(c[5]); ok && s != "" { // a script that sent the JSON as a string
			if json.Unmarshal([]byte(s), &obj) == nil && obj != nil {
				b, _ := json.Marshal(obj)
				detail = string(b)
			} else {
				b, _ := json.Marshal(map[string]string{"raw": s})
				detail = string(b)
			}
		}
	}
	return store.AgentEventRow{TS: ts, Kind: kind, Target: target, Level: level, Summary: summary, Detail: detail}, true
}

// BuildRead makes the read script; tests replace it (the scripts are written by another team and embedded at build time).
var BuildRead = func(fam remote.Family, args ...remote.Arg) (remote.Script, error) {
	return remote.SharedArgs(ReadScript, fam, args...)
}

// ReadHost runs the read script on a host, from the cursors on.
func ReadHost(ctx context.Context, run remote.Runner, fam remote.Family, c Cursors) (Read, error) {
	sc, err := BuildRead(fam,
		remote.Arg{Var: "SINCE_TRAFFIC", Val: strconv.FormatInt(max(c.Traffic, 0), 10)},
		remote.Arg{Var: "SINCE_SYS", Val: strconv.FormatInt(max(c.Sys, 0), 10)},
		remote.Arg{Var: "SINCE_EVENT", Val: strconv.FormatInt(max(c.Event, 0), 10)},
		remote.Arg{Var: "LIMIT", Val: strconv.Itoa(ReadLimit)})
	if err != nil {
		return Read{}, err
	}
	out, _, err := run(ctx, sc, nil)
	if err != nil {
		return Read{}, err
	}
	r, err := ParseRead(out)
	if err != nil {
		if errors.Is(err, remote.ErrNoResult) {
			return Read{}, fmt.Errorf("the host did not answer the read script: %w", err)
		}
		return Read{}, err
	}
	return r, nil
}
