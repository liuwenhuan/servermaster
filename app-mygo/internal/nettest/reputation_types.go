package nettest

import "time"

// RepSourceStatus is the state of one reputation source in a result.
type RepSourceStatus string // "ok" | "unavailable" | "disabled" | "limited"

const (
	RepOK          RepSourceStatus = "ok"
	RepUnavailable RepSourceStatus = "unavailable"
	RepDisabled    RepSourceStatus = "disabled"
	RepLimited     RepSourceStatus = "limited"
)

// RepSource is one source's answer about the IP.
type RepSource struct {
	ID, Name string // stable id (e.g. "dnsbl","ip-api","abuseipdb") and display name
	Status   RepSourceStatus
	Score    *int // this source's 0-100 (100 cleanest); nil for sources without a score
	Listed   int  // DNSBL kinds only: lists that hit
	Total    int  // DNSBL kinds only: lists queried
	Detail   string
	Flags    []string // tags from the RepFlag* constants
	URL      string   // original page of the source (may be empty)
	InfoOnly bool     // only provides network information, not scored (the row is kept in Sources)
}

const (
	RepFlagProxy       = "proxy"
	RepFlagVPN         = "vpn"
	RepFlagHosting     = "hosting"
	RepFlagResidential = "residential"
	RepFlagMobile      = "mobile"
	RepFlagAbuse       = "abuse"
	RepFlagSpam        = "spam"
	RepFlagAttack      = "attack"
	RepFlagBot         = "bot"
)

// RepResult is the result of an IP reputation test (test_result kind "reputation").
type RepResult struct {
	IP      string
	Version int // 4 or 6
	At      time.Time
	Score   int    // combined 0-100, 100 cleanest; -1 when no source gave a valid answer
	Level   string // "clean"(>=80) | "fair"(60-79) | "risky"(30-59) | "bad"(<30) | "unknown"
	Flags   []string
	ASN     string
	Org     string
	Country string
	City    string
	Kind    string // "idc" | "residential" | "mobile" | "business" | "unknown" (derived from Nature)
	Sources []RepSource
	Notes   []string

	// Nature is the three-way nature of the address: "idc" (data center IP), "idc-resi" (data-center ASN announced
	// as home broadband: a "broadcast" IP), "resi" (native home broadband), plus "mobile", "business", "unknown".
	Nature      string
	NatureLabel string   // Chinese label
	NatureWhy   []string // the evidence and the rule that decided
	Network     RepNetwork
}

// RepNetwork is what is known about the network of the address.
type RepNetwork struct {
	Version  int
	ASN      string // "AS7922"
	ASNumber int
	ASName   string // the AS name (Team Cymru)
	Org      string // organisation / ISP
	Prefix   string // BGP prefix (CIDR)
	Registry string // RIR, e.g. "arin"
	Type     string // "isp" | "hosting" | "business" | "education" | "government" | ""
	Country  string
	Region   string
	City     string
	Timezone string
	RDNS     string
	Summary  string // e.g. "2/4 个来源将其判为代理或机房"
}
