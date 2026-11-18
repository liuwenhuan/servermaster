package nettest

import (
	"net/netip"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// The short name of the line a route to a carrier rides, as people who buy VPSs say it: CN2 GIA, CN2 GT, 163, 9929, 10099,
// 169, CMIN2, CMI. What decides it is the network that carries the ocean crossing, the first backbone hop after the big
// jump in reply time: CN2 over the ocean is GIA, 163 over the ocean and CN2 inside China is GT, and so on. (The verdict
// sentence of a route, Verdict, looks at the whole chain of networks instead.)

// A jump in reply time of this many milliseconds between two public hops is taken as the crossing of an ocean.
const crossingJumpMS = 60

// knownPrefixes are address ranges whose network the lookup tools leave blank, so the hop would show no AS at all.
// 59.43.0.0/16 is CN2's own address space: it is not announced, and so has no AS, and every hop in it is China Telecom's CN2.
var knownPrefixes = []struct {
	prefix netip.Prefix
	asn    int
}{
	{netip.MustParsePrefix("59.43.0.0/16"), 4809},
}

// hopASN is the AS number of a hop, from what the tool printed or, for a hop it left blank, from knownPrefixes (0: unknown).
func hopASN(h Hop) int {
	if n, err := strconv.Atoi(strings.TrimPrefix(h.ASN, "AS")); err == nil && n > 0 {
		return n
	}
	if ip, err := netip.ParseAddr(h.IP); err == nil {
		for _, k := range knownPrefixes {
			if k.prefix.Contains(ip) {
				return k.asn
			}
		}
	}
	return 0
}

// backboneHops are the hops that belong to a carrier's backbone (not its access network, not a transit provider), with the
// AS and the index of each.
func backboneHops(hops []Hop) (asns, idx []int) {
	for i, h := range hops {
		if h.Private() {
			continue
		}
		n := hopASN(h)
		if n == 0 {
			continue
		}
		if t, ok := LookupASN(n); ok && (t.Role == "premium" || t.Role == "standard") {
			asns, idx = append(asns, n), append(idx, i)
		}
	}
	return asns, idx
}

// crossingIndex is the index of the hop where the reply time jumps by crossingJumpMS or more over the one of the public hop
// before (the ocean is crossed there), -1 when there is no such jump or no reply times.
func crossingIndex(hops []Hop) int {
	prev := 0.0
	for i, h := range hops {
		if h.Private() || h.RTTms <= 0 {
			continue
		}
		if prev > 0 && h.RTTms-prev >= crossingJumpMS {
			return i
		}
		prev = h.RTTms
	}
	return -1
}

// RouteLabel is the short name of the line the route to a target of the carrier (ct, cu or cm) rides, "" when it is not one
// of the known lines. The hops before the crossing (the hand-over at the provider's edge) are left out; the first backbone
// after it names the line.
func RouteLabel(carrier string, hops []Hop) string {
	asns, idx := backboneHops(hops)
	cross := crossingIndex(hops)
	var after []int
	for k, at := range idx {
		if cross < 0 || at >= cross {
			after = append(after, asns[k])
		}
	}
	if len(after) == 0 {
		after = asns
	}
	if len(after) == 0 {
		return ""
	}
	c := after[0]
	// then reports whether network n comes after the first hop of network c
	then := func(n int) bool {
		seen := false
		for _, a := range after {
			if seen && a == n {
				return true
			}
			seen = seen || a == c
		}
		return false
	}
	switch carrier {
	case "ct":
		switch c {
		case 4809: // CN2 all the way is GIA; CN2 over the ocean and 163 inside China is GT
			if then(4134) {
				return "CN2 GT"
			}
			return "CN2 GIA"
		case 4134:
			if then(4809) {
				return "163→CN2" // not a line anyone sells
			}
			return "163"
		case 23764:
			return "CTGNet"
		}
	case "cu":
		switch c {
		case 9929:
			return "9929"
		case 10099:
			return "10099"
		case 4837:
			return "169"
		}
	case "cm":
		switch c {
		case 58807:
			return "CMIN2"
		case 58453:
			return "CMI"
		case 4809:
			return i18n.Tr("经 CN2")
		case 4134:
			return i18n.Tr("经 163")
		}
	}
	return ""
}
