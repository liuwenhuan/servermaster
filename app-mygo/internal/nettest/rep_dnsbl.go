package nettest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

const repDNSBLTimeout = 3 * time.Second

// dnsblZone is one DNS blocklist. Zones were checked against live DNS in 2026-11 (see spec/design/ip-quality.md);
// SORBS (shut down) and CBL (merged into Spamhaus XBL) are deliberately not here.
type dnsblZone struct {
	Zone, Name string
	V6         bool
	Penalty    int
	// decode turns the last octet of a 127.x.y.z answer into what it means.
	decode func(a netip.Addr) dnsblVerdict
}

type dnsblVerdict struct {
	Listed  bool
	Refused bool // the list refuses to serve this resolver (Spamhaus 127.255.255.x)
	PBL     bool // "end-user address range" marker, not a listing
	Why     string
	Flags   []string
}

func listedAs(why string, flags ...string) dnsblVerdict {
	return dnsblVerdict{Listed: true, Why: why, Flags: flags}
}

var dnsblZones = []dnsblZone{
	{Zone: "zen.spamhaus.org", Name: "Spamhaus ZEN", V6: true, Penalty: 35, decode: func(a netip.Addr) dnsblVerdict {
		b := a.As4()
		if b[1] == 255 && b[2] == 255 {
			return dnsblVerdict{Refused: true}
		}
		switch n := b[3]; {
		case n == 2:
			return listedAs("SBL", RepFlagSpam)
		case n == 3:
			return listedAs("CSS", RepFlagSpam)
		case n >= 4 && n <= 7:
			return listedAs("XBL", RepFlagBot)
		case n == 9:
			return listedAs("DROP", RepFlagAbuse)
		case n == 10 || n == 11:
			return dnsblVerdict{PBL: true}
		}
		return listedAs("ZEN", RepFlagSpam)
	}},
	{Zone: "bl.spamcop.net", Name: "SpamCop", Penalty: 20, decode: plainListed(RepFlagSpam)},
	{Zone: "b.barracudacentral.org", Name: "Barracuda", Penalty: 20, decode: plainListed(RepFlagSpam)},
	{Zone: "psbl.surriel.com", Name: "PSBL", Penalty: 10, decode: plainListed(RepFlagSpam)},
	{Zone: "dnsbl-1.uceprotect.net", Name: "UCEPROTECT L1", Penalty: 10, decode: plainListed(RepFlagSpam)},
	{Zone: "dnsbl.dronebl.org", Name: "DroneBL", V6: true, Penalty: 25, decode: func(a netip.Addr) dnsblVerdict {
		switch n := a.As4()[3]; n {
		case 8, 9, 10, 14:
			return listedAs(i18n.Tr("开放代理"), RepFlagProxy)
		case 19:
			return listedAs(i18n.Tr("被滥用的 VPN"), RepFlagVPN)
		case 13:
			return listedAs(i18n.Tr("暴力破解"), RepFlagAttack)
		case 3, 5, 6, 7, 15, 17:
			return listedAs(i18n.Tr("僵尸网络"), RepFlagBot, RepFlagAttack)
		}
		return listedAs("DroneBL", RepFlagAbuse)
	}},
}

func plainListed(flags ...string) func(netip.Addr) dnsblVerdict {
	return func(netip.Addr) dnsblVerdict { return listedAs("", flags...) }
}

// dnsblName is the name to look up: the reversed address (nibbles for v6) in front of the zone.
func dnsblName(ip netip.Addr, zone string) string {
	if ip.Is4() {
		b := ip.As4()
		return fmt.Sprintf("%d.%d.%d.%d.%s", b[3], b[2], b[1], b[0], zone)
	}
	b := ip.As16()
	var sb strings.Builder
	for i := 15; i >= 0; i-- {
		fmt.Fprintf(&sb, "%x.%x.", b[i]&0xf, b[i]>>4)
	}
	return sb.String() + zone
}

type zoneState int

const (
	zoneInvalid zoneState = iota
	zoneClean
	zoneListed
	zonePBL
	zoneRefused
)

func queryZone(ctx context.Context, e *RepEnv, ip netip.Addr, z dnsblZone) (zoneState, dnsblVerdict) {
	ctx, cancel := context.WithTimeout(ctx, repDNSBLTimeout)
	defer cancel()
	addrs, err := e.lookup(ctx, dnsblName(ip, z.Zone))
	if err != nil {
		var de *net.DNSError
		if errors.As(err, &de) && de.IsNotFound {
			return zoneClean, dnsblVerdict{}
		}
		return zoneInvalid, dnsblVerdict{}
	}
	var best dnsblVerdict
	got := false
	for _, s := range addrs {
		a, err := netip.ParseAddr(s)
		if err != nil || !a.Is4() || a.As4()[0] != 127 {
			continue // an ISP resolver that answers every name with an ad server is not an answer
		}
		v := z.decode(a)
		if v.Refused {
			return zoneRefused, v
		}
		if !got || v.Listed {
			best, got = v, true
		}
	}
	switch {
	case !got:
		return zoneInvalid, dnsblVerdict{}
	case best.Listed:
		return zoneListed, best
	case best.PBL:
		return zonePBL, best
	}
	return zoneClean, best
}

func queryDNSBL(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "dnsbl", Name: "DNSBL", URL: "https://check.spamhaus.org/results?query=" + q.ip.String()}}
	var zones []dnsblZone
	for _, z := range dnsblZones {
		if q.ip.Is4() || z.V6 {
			zones = append(zones, z)
		}
	}
	states := make([]zoneState, len(zones))
	verdicts := make([]dnsblVerdict, len(zones))
	var wg sync.WaitGroup
	for i, z := range zones {
		wg.Add(1)
		go func() {
			defer wg.Done()
			states[i], verdicts[i] = queryZone(ctx, q.env, q.ip, z)
		}()
	}
	wg.Wait()

	score, valid, refused, pbl := 100, 0, false, false
	var hits []string
	flags := map[string]bool{}
	for i, z := range zones {
		switch states[i] {
		case zoneInvalid:
			continue
		case zoneRefused:
			refused = true
			continue
		case zonePBL:
			pbl = true
		case zoneListed:
			o.Listed++
			score -= z.Penalty
			name := z.Name
			if w := verdicts[i].Why; w != "" {
				name += "(" + w + ")"
			}
			hits = append(hits, name)
			for _, f := range verdicts[i].Flags {
				flags[f] = true
			}
		}
		valid++
	}
	o.Total = valid
	for _, f := range []string{RepFlagSpam, RepFlagAbuse, RepFlagAttack, RepFlagBot, RepFlagProxy, RepFlagVPN} {
		if flags[f] {
			o.Flags = append(o.Flags, f)
		}
	}
	if pbl {
		o.Votes = []repVote{{"resi", i18n.Tr("在 Spamhaus PBL 的终端用户地址段内"), 1}}
	}
	switch {
	case valid == 0 && refused:
		o.Status = RepLimited
		o.Detail = i18n.Tr("Spamhaus 拒绝了当前 DNS 解析器的查询（公共解析器会被拒绝），没有其他黑名单可用")
		return o
	case valid == 0:
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("所有黑名单都没有给出有效回答（DNS 被拦截或超时）")
		return o
	case valid*2 < len(zones):
		o.Status = RepLimited
	default:
		o.Status = RepOK
	}
	o.Score = sc(score)
	switch {
	case len(hits) > 0:
		o.Detail = fmt.Sprintf(i18n.Tr("已被 %s 列入（%d/%d）"), strings.Join(hits, "、"), o.Listed, o.Total)
	default:
		o.Detail = fmt.Sprintf(i18n.Tr("%d 个黑名单均未列入"), o.Total)
	}
	if pbl {
		o.Detail += i18n.Tr("；在 Spamhaus PBL 的终端用户地址段内")
	}
	if refused {
		o.Detail += i18n.Tr("；Spamhaus 拒绝了本次查询")
	}
	return o
}
