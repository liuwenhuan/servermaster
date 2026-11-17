package actions

// The IP reputation test (spec/design/ip-quality.md, section 信誉): asks several third-party sources about the
// public address a server connects out from (or about an IP given directly) and combines the answers. It only reads;
// the queries go from this machine to the sources, which see the IP. Every source works without an API key.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/nettest"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// repRunner is the seam to the outside world: tests replace it so that nothing goes over SSH or to the sources.
var repRunner = struct {
	Server func(ctx context.Context, e *Env, id string, opt nettest.RepOptions) ([]nettest.RepResult, error)
	IP     func(ctx context.Context, e *Env, ip string, opt nettest.RepOptions) (nettest.RepResult, error)
}{
	Server: func(ctx context.Context, e *Env, id string, opt nettest.RepOptions) ([]nettest.RepResult, error) {
		return e.Core.TestReputation(ctx, id, opt)
	},
	IP: func(ctx context.Context, e *Env, ip string, opt nettest.RepOptions) (nettest.RepResult, error) {
		return e.Core.CheckIPReputation(ctx, ip, opt)
	},
}

func init() {
	register(repActions)
	RegisterSetting(Setting{Key: nettest.KeyRepSources, Label: i18n.Tr("IP 信誉来源开关"),
		Desc: "JSON object {\"source-id\": true|false} switching reputation sources on or off; switching one on makes the app send tested IPs to that service, so only the user changes it.",
		Type: String, Default: "", AIWritable: false, Validate: validateRepSources})
}

func validateRepSources(v string) error {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	m := map[string]bool{}
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		return fmt.Errorf("must be a JSON object of source id to true/false: %v", err)
	}
	known := map[string]bool{}
	for _, s := range nettest.RepSourceList() {
		known[s.ID] = true
	}
	for id := range m {
		if !known[id] {
			return fmt.Errorf("unknown reputation source %q", id)
		}
	}
	return nil
}

// repSourceJSON / repJSON are what the actions return: snake_case, no source URLs.
type repSourceJSON struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Score  *int     `json:"score,omitempty"`
	Listed int      `json:"listed,omitempty"`
	Total  int      `json:"total,omitempty"`
	Detail string   `json:"detail,omitempty"`
	Flags  []string `json:"flags,omitempty"`
}

type repJSON struct {
	IP          string          `json:"ip"`
	Version     int             `json:"version"`
	Score       int             `json:"score"`
	Level       string          `json:"level"`
	Kind        string          `json:"kind"`
	Nature      string          `json:"nature"`
	NatureLabel string          `json:"nature_label"`
	NatureWhy   []string        `json:"nature_why,omitempty"`
	Network     repNetJSON      `json:"network"`
	Flags       []string        `json:"flags,omitempty"`
	ASN         string          `json:"asn,omitempty"`
	Org         string          `json:"org,omitempty"`
	Country     string          `json:"country,omitempty"`
	City        string          `json:"city,omitempty"`
	Notes       []string        `json:"notes,omitempty"`
	Sources     []repSourceJSON `json:"sources"`
}

type repNetJSON struct {
	Version  int    `json:"version"`
	ASN      string `json:"asn,omitempty"`
	ASNumber int    `json:"asn_number,omitempty"`
	ASName   string `json:"as_name,omitempty"`
	Org      string `json:"org,omitempty"`
	Prefix   string `json:"prefix,omitempty"`
	Registry string `json:"registry,omitempty"`
	Type     string `json:"type,omitempty"`
	Country  string `json:"country,omitempty"`
	Region   string `json:"region,omitempty"`
	City     string `json:"city,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	RDNS     string `json:"rdns,omitempty"`
	Summary  string `json:"summary,omitempty"`
}

func repToJSON(r nettest.RepResult) repJSON {
	out := repJSON{IP: r.IP, Version: r.Version, Score: r.Score, Level: r.Level, Kind: r.Kind, Nature: r.Nature, NatureLabel: r.NatureLabel, NatureWhy: r.NatureWhy,
		Network: repNetJSON{r.Network.Version, r.Network.ASN, r.Network.ASNumber, r.Network.ASName, r.Network.Org, r.Network.Prefix, r.Network.Registry, r.Network.Type, r.Network.Country, r.Network.Region, r.Network.City, r.Network.Timezone, r.Network.RDNS, r.Network.Summary}, Flags: r.Flags,
		ASN: r.ASN, Org: r.Org, Country: r.Country, City: r.City, Notes: r.Notes, Sources: []repSourceJSON{}}
	for _, s := range r.Sources {
		out.Sources = append(out.Sources, repSourceJSON{s.ID, s.Name, string(s.Status), s.Score, s.Listed, s.Total, s.Detail, s.Flags})
	}
	return out
}

func repActions() []Action {
	return []Action{
		{
			Domain: "nettest", Op: "reputation",
			Summary: "Test the reputation (purity) of IP addresses from several free sources: DNS blocklists (Spamhaus, SpamCop, Barracuda, ...), proxy/VPN/hosting detectors, Tor exit list, GreyNoise, Team Cymru (AS and prefix), reverse DNS. Give `servers` (aliases: the public address each server connects out from is found over SSH and tested, IPv4 and IPv6) or `ip` (any public address). Returns per address a combined score 0-100 (100 cleanest), level (clean/fair/risky/bad/unknown), the nature of the IP (nature: idc = data center, idc-resi = data-center ASN announced as home broadband, resi = native home broadband, mobile, business, unknown; with nature_label and the evidence in nature_why), network (ASN, prefix, organisation, location, rDNS), flags, the notes that explain the score, and each source's status. The tested IP is sent to the enabled third-party sources. Results of servers are stored in the test history.",
			Params: []Param{
				{Name: "servers", Type: Strings, Desc: "Server aliases whose outgoing public IP is tested."},
				{Name: "ip", Type: String, Desc: "A public IPv4/IPv6 address to test instead of servers (private addresses are refused). Not stored in any history."},
				{Name: "force", Type: Bool, Default: false, Desc: "Ignore results of the last 10 minutes and ask the sources again."},
			},
			Risk: risk.Low,
			Describe: func(a Args) string {
				if ip := strings.TrimSpace(a.Str("ip")); ip != "" {
					return fmt.Sprintf(i18n.Tr("检测 IP %s 的纯净度与信誉（该 IP 会发送给已启用的第三方查询来源）"), ip)
				}
				return fmt.Sprintf(i18n.Tr("检测 %s 出口 IP 的纯净度与信誉（出口 IP 会发送给已启用的第三方查询来源）"), serverText(a.Strings("servers")))
			},
			Covers: []string{"TestReputation", "CheckIPReputation"},
			Run:    repRun,
		},
		{
			Domain: "nettest", Op: "reputation_sources",
			Summary: "List the sources of the IP reputation test: whether each is enabled, its free quota, privacy note and home page. All sources work without an API key.",
			Risk:    risk.Low,
			Describe: func(Args) string {
				return i18n.Tr("读取 IP 信誉检测的来源与配置状态")
			},
			Covers: []string{"RepSources"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				type row struct {
					ID        string `json:"id"`
					Name      string `json:"name"`
					Enabled   bool   `json:"enabled"`
					DefaultOn bool   `json:"default_on"`
					IPv6      bool   `json:"ipv6"`
					Quota     string `json:"quota"`
					Privacy   string `json:"privacy"`
					Site      string `json:"site,omitempty"`
				}
				var rows []row
				on := 0
				for _, s := range e.Core.RepSources(ctx) {
					rows = append(rows, row{s.ID, s.Name, s.Enabled, s.DefaultOn, s.V6, s.Quota, s.Privacy, s.Site})
					if s.Enabled {
						on++
					}
				}
				return Result{Summary: fmt.Sprintf(i18n.Tr("%d 个来源，%d 个可用"), len(rows), on), Data: map[string]any{"sources": rows}}, nil
			},
		},
		{
			Domain: "nettest", Op: "reputation_source_enable",
			Summary: "Switch one source of the IP reputation test on or off. Switching a source on makes the app send tested IPs to that service.",
			Params: []Param{
				{Name: "source", Type: String, Required: true, Desc: "Source id from nettest.reputation_sources."},
				{Name: "enabled", Type: Bool, Required: true, Desc: "true to enable, false to disable."},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				if a.Bool("enabled") {
					return fmt.Sprintf(i18n.Tr("启用 IP 信誉来源 %s（之后检测的 IP 会发送给它）"), a.Str("source"))
				}
				return fmt.Sprintf(i18n.Tr("停用 IP 信誉来源 %s"), a.Str("source"))
			},
			Covers: []string{"SetRepSourceEnabled"},
			Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
				id := a.Str("source")
				found := false
				var ids []string
				for _, s := range e.Core.RepSources(ctx) {
					ids = append(ids, s.ID)
					found = found || s.ID == id
				}
				if !found {
					return Result{}, fail("bad_args", ErrBadArgs, "unknown source %q (valid: %s)", id, strings.Join(ids, ", "))
				}
				if err := e.Core.SetRepSourceEnabled(ctx, id, a.Bool("enabled")); err != nil {
					return Result{}, err
				}
				return Result{Summary: fmt.Sprintf("%s: %v", id, a.Bool("enabled")), Data: map[string]any{"source": id, "enabled": a.Bool("enabled")}}, nil
			},
		},
	}
}

// repTracker turns the per-source callbacks of the Core into StepProgress events on ctx: Done counts finished sources
// over all addresses of the run (Total = sources x targets; a server with an IPv6 address adds a second round, in which
// Done stays at Total). The event of a finished source carries its nettest.RepSource in Data.
type repTracker struct {
	mu          sync.Mutex
	done, total int
	report      func(StepProgress)
}

func newRepTracker(ctx context.Context, targets int) *repTracker {
	return &repTracker{total: len(nettest.RepSourceList()) * max(targets, 1), report: StepProgressFrom(ctx)}
}

// options returns the Core options for one target; label is the server alias ("" for a single IP).
func (t *repTracker) options(label string, force bool) nettest.RepOptions {
	name := func(n string) string {
		if label == "" {
			return n
		}
		return label + " · " + n
	}
	return nettest.RepOptions{
		Force: force,
		OnStart: func(s nettest.RepSource) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.report(StepProgress{Done: t.done, Total: t.total, Item: name(s.Name), Detail: i18n.Tr("查询中")})
		},
		OnSource: func(s nettest.RepSource) {
			t.mu.Lock()
			defer t.mu.Unlock() // the count and its event go out together, so Done never goes back
			t.done = min(t.done+1, t.total)
			p := StepProgress{Done: t.done, Total: t.total, Item: name(s.Name), Detail: s.Detail, Data: s}
			if s.Status == nettest.RepUnavailable {
				p.Err = s.Detail
			}
			t.report(p)
		},
	}
}

func repRun(ctx context.Context, e *Env, a Args) (Result, error) {
	ip := strings.TrimSpace(a.Str("ip"))
	aliases := a.Strings("servers")
	force := a.Bool("force")
	switch {
	case ip != "" && len(aliases) > 0:
		return Result{}, fail("bad_args", ErrBadArgs, "give either servers or ip, not both")
	case ip == "" && len(aliases) == 0:
		return Result{}, fail("bad_args", ErrBadArgs, "give servers (aliases) or ip")
	case ip != "":
		r, err := repRunner.IP(ctx, e, ip, newRepTracker(ctx, 1).options("", force))
		if err != nil {
			if _, perr := nettest.ParsePublicIP(ip); perr != nil {
				return Result{}, fail("bad_args", ErrBadArgs, "%v", perr)
			}
			return Result{}, err
		}
		return Result{Summary: nettest.RepLine(r), Data: repToJSON(r)}, nil
	}
	targets, err := opsServers(ctx, e, aliases, false)
	if err != nil {
		return Result{}, err
	}
	tracker := newRepTracker(ctx, len(targets))
	out := make([][]nettest.RepResult, len(targets))
	errs := make([]error, len(targets))
	done := make(chan int, len(targets))
	sem := make(chan struct{}, 3)
	for i, t := range targets {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem; done <- i }()
			out[i], errs[i] = repRunner.Server(ctx, e, t.ID, tracker.options(t.Alias, force))
		}()
	}
	for range targets {
		<-done
	}
	data := map[string]any{}
	var lines []string
	fails := 0
	for i, t := range targets {
		if errs[i] != nil {
			data[t.Alias] = map[string]any{"error": errs[i].Error()}
			fails++
			continue
		}
		js := make([]repJSON, len(out[i]))
		for k, r := range out[i] {
			js[k] = repToJSON(r)
			lines = append(lines, t.Alias+"："+nettest.RepLine(r))
		}
		data[t.Alias] = js
	}
	sum := strings.Join(lines, "；")
	if fails > 0 {
		if sum != "" {
			sum += "；"
		}
		sum += fmt.Sprintf(i18n.Tr("%d 台失败"), fails)
	}
	return Result{Summary: sum, Data: data}, nil
}
