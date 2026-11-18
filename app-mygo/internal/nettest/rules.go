// Package nettest implements the network and performance tests (F6): latency from this machine, return route
// (parsed in the core, labelled with ASN tags and judged by rules), download speed and a small benchmark, plus
// history, comparison with the previous run and the data for the share report.
// The pure parts are pinned by shared/testdata/tests/*.jsonl.
package nettest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/vpsmaster/app-mygo/internal/store"
	"github.com/vpsmaster/shared"
)

// ASNTag is one entry of shared/rules/asn_tags.yaml.
type ASNTag struct {
	ASN     int    `yaml:"asn"`
	Tag     string `yaml:"tag"`
	Carrier string `yaml:"carrier"`
	Role    string `yaml:"role"` // premium | standard | access | transit
}

// verdictPattern is an exact-chain rule of route_verdict.yaml.
type verdictPattern struct {
	Chain []int  `yaml:"chain"`
	Text  string `yaml:"text"`
}

type verdictRules struct {
	NoASN      string           `yaml:"no_asn"`
	NoBackbone string           `yaml:"no_backbone"`
	Single     string           `yaml:"single"`
	Mixed      string           `yaml:"mixed"`
	Cross      string           `yaml:"cross"`
	Patterns   []verdictPattern `yaml:"patterns"`
}

var (
	rulesOnce sync.Once
	tagByASN  map[int]ASNTag
	verdicts  verdictRules
)

func loadRules() {
	rulesOnce.Do(func() {
		var tags struct {
			ASNs []ASNTag `yaml:"asns"`
		}
		if err := yaml.Unmarshal(shared.Read("rules/asn_tags.yaml"), &tags); err != nil {
			panic(fmt.Sprintf("rules/asn_tags.yaml: %v", err))
		}
		tagByASN = make(map[int]ASNTag, len(tags.ASNs))
		for _, t := range tags.ASNs {
			tagByASN[t.ASN] = t
		}
		if err := yaml.Unmarshal(shared.Read("rules/route_verdict.yaml"), &verdicts); err != nil {
			panic(fmt.Sprintf("rules/route_verdict.yaml: %v", err))
		}
	})
}

// LookupASN returns the tag entry of an AS number.
func LookupASN(asn int) (ASNTag, bool) {
	loadRules()
	t, ok := tagByASN[asn]
	return t, ok
}

// RouteTarget is one return-route destination.
type RouteTarget struct {
	ID      string `yaml:"id" json:"id"`
	Carrier string `yaml:"carrier" json:"carrier"` // ct | cu | cm
	Name    string `yaml:"name" json:"name"`       // 上海电信
	Host    string `yaml:"host" json:"host"`
}

// SpeedTarget is one default download test file.
type SpeedTarget struct {
	ID    string `yaml:"id" json:"id"`
	Name  string `yaml:"name" json:"name"`
	URL   string `yaml:"url" json:"url"`
	MaxMB int    `yaml:"max_mb" json:"max_mb"`
}

// Setting keys (table setting). The user-edited lists are JSON arrays of the same shape as the structs above.
const (
	KeyRouteTargets  = "test.route_targets"
	KeySpeedTargets  = "test.speed_targets"
	KeyLatencyCount  = "test.latency_count"
	DefaultLatencyN  = 20
	defaultSpeedSecs = 10
)

// DefaultRouteTargets are the built-in targets of shared/rules/route_targets.yaml (not verified one by one).
func DefaultRouteTargets() []RouteTarget {
	var f struct {
		Targets []RouteTarget `yaml:"targets"`
	}
	if err := yaml.Unmarshal(shared.Read("rules/route_targets.yaml"), &f); err != nil {
		panic(fmt.Sprintf("rules/route_targets.yaml: %v", err))
	}
	return f.Targets
}

// DefaultSpeedTargets are the built-in files of shared/rules/speed_targets.yaml and the default duration in seconds.
func DefaultSpeedTargets() (targets []SpeedTarget, seconds int) {
	var f struct {
		Defaults struct {
			Seconds int `yaml:"seconds"`
			MaxMB   int `yaml:"max_mb"`
		} `yaml:"defaults"`
		Targets []SpeedTarget `yaml:"targets"`
	}
	if err := yaml.Unmarshal(shared.Read("rules/speed_targets.yaml"), &f); err != nil {
		panic(fmt.Sprintf("rules/speed_targets.yaml: %v", err))
	}
	for i := range f.Targets {
		if f.Targets[i].MaxMB <= 0 {
			f.Targets[i].MaxMB = max(f.Defaults.MaxMB, 100)
		}
	}
	return f.Targets, max(f.Defaults.Seconds, defaultSpeedSecs)
}

// RouteTargets returns the user's list when one is saved, else the defaults.
func RouteTargets(ctx context.Context, st *store.Store) []RouteTarget {
	var t []RouteTarget
	if json.Unmarshal([]byte(st.Setting(ctx, KeyRouteTargets, "")), &t) == nil && len(t) > 0 {
		return t
	}
	return DefaultRouteTargets()
}

// SaveRouteTargets stores the user's list; an empty list restores the defaults.
func SaveRouteTargets(ctx context.Context, st *store.Store, t []RouteTarget) error {
	if len(t) == 0 {
		return st.SetSetting(ctx, KeyRouteTargets, "")
	}
	b, _ := json.Marshal(t)
	return st.SetSetting(ctx, KeyRouteTargets, string(b))
}

// SpeedTargets returns the user's list when one is saved, else the defaults.
func SpeedTargets(ctx context.Context, st *store.Store) []SpeedTarget {
	var t []SpeedTarget
	if json.Unmarshal([]byte(st.Setting(ctx, KeySpeedTargets, "")), &t) == nil && len(t) > 0 {
		return t
	}
	d, _ := DefaultSpeedTargets()
	return d
}

// SaveSpeedTargets stores the user's list; an empty list restores the defaults.
func SaveSpeedTargets(ctx context.Context, st *store.Store, t []SpeedTarget) error {
	if len(t) == 0 {
		return st.SetSetting(ctx, KeySpeedTargets, "")
	}
	b, _ := json.Marshal(t)
	return st.SetSetting(ctx, KeySpeedTargets, string(b))
}

// LatencyCount is the configured number of latency probes (default 20, limited to 1..200).
func LatencyCount(ctx context.Context, st *store.Store) int {
	var n int
	if _, err := fmt.Sscanf(st.Setting(ctx, KeyLatencyCount, ""), "%d", &n); err != nil || n < 1 {
		return DefaultLatencyN
	}
	return min(n, 200)
}
