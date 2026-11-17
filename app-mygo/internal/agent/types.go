// Package agent is the app's side of the host monitoring service (design: spec/design/host-agent.md, wire contract:
// spec/design/host-agent-contract.md): the configuration pushed to hosts, the shape of what is read back and cached,
// and the parsing of the read protocol. The scripts that run on the hosts live in shared/scripts/{linux,windows}.
package agent

import (
	"encoding/json"
	"time"
)

// FormatVersion is the version of the data files and the read protocol. A change makes every cache rebuild.
const FormatVersion = 2

// Event kinds (events.tsv column 2).
const (
	EvNetDown        = "net_down"
	EvNetUp          = "net_up"
	EvTargetDown     = "target_down"
	EvTargetUp       = "target_up"
	EvRouteBaseline  = "route_baseline"
	EvRouteChange    = "route_change"
	EvThresholdStart = "threshold_start"
	EvThresholdEnd   = "threshold_end"
	EvBoot           = "boot"
	EvAgentStart     = "agent_start"
	EvNetToolMissing = "net_tool_missing"
)

// Event levels (events.tsv column 4).
const (
	LevelInfo     = "info"
	LevelWarn     = "warn"
	LevelCritical = "critical"
)

// Config is what the host is told to do. Zero values are replaced by Default.
type Config struct {
	InternetTargets  []string `json:"internet_targets"`   // all failing twice in a row = the internet is down
	CustomTargets    []string `json:"custom_targets"`     // each judged on its own
	RouteTargets     []string `json:"route_targets"`      // at most 5
	NetIntervalS     int      `json:"net_interval_s"`     // connectivity check: 60, 120 or 300
	SysIntervalS     int      `json:"sys_interval_s"`     // system samples: 60..3600
	RouteIntervalMin int      `json:"route_interval_min"` // route check: 10..10080
	ThCPU            float64  `json:"th_cpu"`             // percent
	ThMem            float64  `json:"th_mem"`             // percent used
	ThDisk           float64  `json:"th_disk"`            // percent used (fullest mount)
	ThLoad           float64  `json:"th_load"`            // load average per core
	ThMinutes        int      `json:"th_minutes"`         // how long above a threshold before it is recorded
}

// State is what the app knows about the service on one host (from its cache; Sync refreshes it).
type State struct {
	Known       bool      `json:"known"` // the host has been asked at least once
	Installed   bool      `json:"installed"`
	Version     int       `json:"version"`   // script version on the host
	Fmt         int       `json:"fmt"`       // data format version on the host
	Scheduler   string    `json:"scheduler"` // systemd | cron | task
	InstallID   string    `json:"install_id"`
	InstalledAt time.Time `json:"installed_at"`
	LastSample  time.Time `json:"last_sample"`  // the newest sample on the host
	LastSync    time.Time `json:"last_sync"`    // when the app last read the host
	ConfPending bool      `json:"conf_pending"` // the configuration differs from what the host has
	Outdated    bool      `json:"outdated"`     // the host runs an older script than the one the app carries
	Err         string    `json:"err,omitempty"`
}

// Event is one line of the host's event log, parsed. Detail is the JSON of the last column (see the contract).
type Event struct {
	ServerID string          `json:"server_id"`
	TS       time.Time       `json:"ts"`
	Kind     string          `json:"kind"`
	Target   string          `json:"target"`
	Level    string          `json:"level"`
	Summary  string          `json:"summary"` // short English text written by the script
	Detail   json.RawMessage `json:"detail"`
}

// Query selects events from the local cache.
type Query struct {
	Since, Until  time.Time
	Kinds         []string // empty: all
	MinLevel      string   // "" all; LevelWarn: warn and critical
	Text          string   // words that all occur in target, summary or detail
	Limit, Offset int
}

// Overview sums up a period from the daily roll-ups.
type Overview struct {
	Since        time.Time
	Recorded     time.Duration // how long the service has been recording in the period
	Availability float64       // 0..1: the share of recorded time with the internet reachable (1 when nothing is recorded)
	Outages      int
	OutageSec    int64
	RouteChanges int
	Alerts       int // threshold alerts started
	Boots        int
}

// SysPoint is one 5-minute (or hourly) system sample.
type SysPoint struct {
	TS   time.Time
	CPU  float64
	Load float64
	Mem  float64
	Disk float64
}

// OpResult is the outcome of installing, configuring or removing the service on one host.
type OpResult struct {
	ServerID string
	Alias    string
	OK       bool
	Err      string          // why it failed (already readable)
	Result   json.RawMessage // the command's result window as JSON (cmdspec.Result), when it produced one
	Log      string          // the script's output, for the error window
}
