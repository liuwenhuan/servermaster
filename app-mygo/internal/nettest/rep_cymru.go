package nettest

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Team Cymru IP-to-ASN mapping over DNS (free, no key): TXT of <reversed ip>.origin.asn.cymru.com (origin6 for IPv6)
// is "ASN | prefix | CC | registry | date"; TXT of AS<n>.asn.cymru.com is "ASN | CC | registry | date | name".
// It is the reliable source of the BGP origin AS and prefix; it scores nothing.
func queryCymru(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "cymru", Name: "Team Cymru", URL: "https://www.team-cymru.com/ip-asn-mapping"}}
	zone := "origin.asn.cymru.com"
	if q.ip.Is6() {
		zone = "origin6.asn.cymru.com"
	}
	txt, err := q.env.lookupTXT(ctx, dnsblName(q.ip, zone))
	if err != nil || len(txt) == 0 {
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("没有查到该地址的 BGP 路由信息")
		if err != nil && isTimeout(err) {
			o.Detail = i18n.Tr("查询超时")
		}
		return o
	}
	f := cymruFields(txt[0])
	if len(f) < 3 {
		failOut(&o, errBadReply)
		return o
	}
	asn := parseASNum(f[0]) // "13335 15169" (multi-origin): the first
	if asn <= 0 {
		failOut(&o, errBadReply)
		return o
	}
	n := repNetInfo{ASNumber: asn, CC: f[2]}
	if p, err := netip.ParsePrefix(f[1]); err == nil {
		n.Prefix = p.String()
	}
	if len(f) > 3 {
		n.Registry = f[3]
	}
	if at, err := q.env.lookupTXT(ctx, "AS"+strconv.Itoa(asn)+".asn.cymru.com"); err == nil && len(at) > 0 {
		if g := cymruFields(at[0]); len(g) >= 5 {
			n.ASName = g[4]
		}
	}
	o.Status = RepOK
	o.ASN, o.Org, o.Country = "AS"+strconv.Itoa(asn), n.ASName, ""
	o.Net = n
	o.Detail = fmt.Sprintf("AS%d · %s", asn, firstNonEmpty(n.Prefix, "?"))
	if n.ASName != "" {
		o.Detail += " · " + n.ASName
	}
	return o
}

func cymruFields(s string) []string {
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}
