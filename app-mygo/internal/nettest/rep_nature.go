package nettest

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

func natureLabel(n string) string {
	switch n {
	case "idc":
		return i18n.Tr("机房 IP")
	case "idc-resi":
		return i18n.Tr("机房广播家宽 IP")
	case "resi":
		return i18n.Tr("纯家宽 IP")
	case "mobile":
		return i18n.Tr("移动网络")
	case "business":
		return i18n.Tr("商业专线")
	}
	return i18n.Tr("未知")
}

func natureKind(n string) string {
	switch n {
	case "idc", "idc-resi":
		return "idc"
	case "resi":
		return "residential"
	case "mobile", "business":
		return n
	}
	return "unknown"
}

func byID(outs []repOut) map[string]repOut {
	m := map[string]repOut{}
	for _, o := range outs {
		m[o.ID] = o
	}
	return m
}

func parseASNum(s string) int {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "AS")
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(f[0])
	return n
}

// majority returns the most common non-empty value (ties go to the earlier one: the sources are given in priority
// order) and whether the sources disagreed.
func majority(vals []string) (best string, distinct []string) {
	count := map[string]int{}
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if count[v] == 0 {
			distinct = append(distinct, v)
		}
		count[v]++
	}
	bc := 0
	for _, v := range distinct {
		if count[v] > bc {
			best, bc = v, count[v]
		}
	}
	return best, distinct
}

// buildNetwork collects the network facts. Team Cymru's DNS answer is the authority for the origin AS and the
// prefix; location comes from the majority of the geo sources.
func buildNetwork(ip netip.Addr, outs []repOut) (RepNetwork, []string) {
	m := byID(outs)
	n := RepNetwork{Version: 4}
	if ip.Is6() {
		n.Version = 6
	}
	var notes []string
	get := func(id string) (repOut, bool) { o, ok := m[id]; return o, ok && usable(o) }
	if c, ok := get("cymru"); ok {
		n.ASNumber, n.ASName, n.Prefix, n.Registry = c.Net.ASNumber, c.Net.ASName, c.Net.Prefix, c.Net.Registry
	}
	if n.ASNumber == 0 {
		for _, id := range []string{"ip-api", "ipwho", "proxycheck"} {
			if o, ok := get(id); ok {
				if v := parseASNum(o.ASN); v > 0 {
					n.ASNumber = v
					break
				}
			}
		}
	}
	if n.ASNumber > 0 {
		n.ASN = "AS" + strconv.Itoa(n.ASNumber)
	}
	if r, ok := get("rdns"); ok {
		n.RDNS = r.Net.RDNS
	}
	var orgs, countries, regions, cities, zones, ccs []string
	for _, id := range []string{"ip-api", "ipwho", "proxycheck"} {
		if o, ok := get(id); ok {
			orgs = append(orgs, o.Org)
			countries = append(countries, o.Country)
			cities = append(cities, o.City)
			regions = append(regions, o.Net.Region)
			zones = append(zones, o.Net.Timezone)
			ccs = append(ccs, o.Net.CC)
		}
	}
	if c, ok := get("cymru"); ok {
		ccs = append(ccs, c.Net.CC)
	}
	n.Org, _ = majorityOrFirst(orgs)
	if n.Org == "" {
		n.Org = n.ASName
	}
	var dis []string
	n.Country, dis = majority(countries)
	if len(dis) > 1 {
		notes = append(notes, fmt.Sprintf(i18n.Tr("来源对国家/地区的判断不一致（%s），取多数：%s"), strings.Join(dis, "、"), n.Country))
	}
	if n.Region, dis = majority(regions); len(dis) > 1 {
		notes = append(notes, fmt.Sprintf(i18n.Tr("来源对省/州的判断不一致（%s），取多数：%s"), strings.Join(dis, "、"), n.Region))
	}
	if n.City, dis = majority(cities); len(dis) > 1 {
		notes = append(notes, fmt.Sprintf(i18n.Tr("来源对城市的判断不一致（%s），取多数：%s"), strings.Join(dis, "、"), n.City))
	}
	n.Timezone, _ = majority(zones)
	if n.Country == "" {
		n.Country, _ = majority(ccs)
	}
	return n, notes
}

func majorityOrFirst(v []string) (string, []string) { return majority(v) }

// ---- nature

type namedVote struct {
	repVote
	Src string
}

func asnClassWhy(c string) string {
	switch c {
	case asnHosting:
		return i18n.Tr("属于托管/云服务商")
	case asnISP:
		return i18n.Tr("属于家庭宽带运营商")
	case asnMixed:
		return i18n.Tr("同时承载家宽和机房业务，不能只凭 ASN 判断")
	case asnMobile:
		return i18n.Tr("属于移动网络运营商")
	case asnBizNet:
		return i18n.Tr("属于商业/企业网络")
	case asnEdu:
		return i18n.Tr("属于教育机构网络")
	case asnGov:
		return i18n.Tr("属于政府机构网络")
	}
	return ""
}

// asnClassOf classifies the AS of the address from its number and the names the sources gave.
func asnClassOf(n *RepNetwork, outs []repOut) (class, why string) {
	names := []string{n.ASName}
	for _, id := range []string{"ip-api", "ipwho", "proxycheck"} {
		for _, o := range outs {
			if o.ID == id && usable(o) {
				names = append(names, o.Org)
			}
		}
	}
	for i, nm := range names {
		asn := 0
		if i == 0 {
			asn = n.ASNumber
		}
		if c, kw := ClassifyASN(asn, nm); c != "" {
			label := n.ASN
			if label == "" {
				label = "AS"
			}
			who := firstNonEmpty(nm, n.Org)
			_ = kw
			return c, fmt.Sprintf("ASN %s（%s）%s", label, who, asnClassWhy(c))
		}
	}
	return "", ""
}

// decideNature applies the rules of spec/design/ip-quality.md ("IP 性质"): evidence from the AS class and from the
// sources' votes; data-center evidence plus a residential claim is a "broadcast" data-center IP; native residential
// needs a residential AS and nobody saying data center or proxy; anything that does not fit is "unknown".
func decideNature(n *RepNetwork, outs []repOut) (nature string, why []string, netType string) {
	class, classWhy := asnClassOf(n, outs)
	if classWhy != "" {
		why = append(why, classWhy)
	}
	var votes []namedVote
	for _, o := range outs {
		if !usable(o) {
			continue
		}
		for _, v := range o.Votes {
			votes = append(votes, namedVote{v, o.ID})
			why = append(why, v.Why)
		}
	}
	sum := func(c string) (w float64) {
		for _, v := range votes {
			if v.Class == c {
				w += v.W
			}
		}
		return
	}
	idcW, resiW, proxyW, mobileW, bizW := sum("idc"), sum("resi"), sum("proxy"), sum("mobile"), sum("business")
	hostingEv := class == asnHosting || idcW >= 1
	switch class {
	case asnHosting:
		netType = "hosting"
	case asnISP, asnMixed, asnMobile:
		netType = "isp"
	case asnBizNet:
		netType = "business"
	case asnEdu, asnGov:
		netType = class
	}
	done := func(nat, rule string) (string, []string, string) {
		return nat, append(why, rule), netType
	}
	switch {
	case mobileW > 0 || class == asnMobile:
		if hostingEv {
			return done("unknown", i18n.Tr("判定：移动网络与机房的证据冲突，不下结论"))
		}
		return done("mobile", i18n.Tr("判定：有来源或 ASN 指向移动网络，且没有机房证据"))
	case hostingEv:
		if resiW > 0 {
			return done("idc-resi", i18n.Tr("判定：ASN/来源认定为机房，同时有来源认定为住宅，是机房广播家宽 IP"))
		}
		return done("idc", i18n.Tr("判定：ASN/来源认定为机房，没有来源认定为住宅"))
	case idcW > 0: // only weak hints (reverse DNS)
		return done("unknown", i18n.Tr("判定：只有反向解析的弱提示指向机房，证据不足，不下结论"))
	case class == asnISP:
		if proxyW > 0 {
			return done("unknown", i18n.Tr("判定：ASN 是家宽运营商，但有来源判定为代理，不下结论"))
		}
		return done("resi", i18n.Tr("判定：ASN 是家宽运营商，没有任何来源认为是机房或代理，是纯家宽 IP"))
	case class == asnMixed:
		if resiW >= 1 && proxyW == 0 {
			return done("resi", i18n.Tr("判定：混合型 ASN，但有来源认定为住宅且没有机房或代理证据，按纯家宽处理"))
		}
		return done("unknown", i18n.Tr("判定：混合型 ASN，没有足够的住宅证据，不下结论"))
	case class == asnEdu || class == asnGov || class == asnBizNet || (class == "" && bizW > 0 && resiW == 0):
		if resiW > 0 {
			return done("unknown", i18n.Tr("判定：商业/机构网络与住宅证据冲突，不下结论"))
		}
		return done("business", i18n.Tr("判定：属于商业或机构网络"))
	case class == "" && resiW >= 2 && proxyW == 0:
		return done("resi", i18n.Tr("判定：ASN 类型未知，但至少两个独立证据指向住宅，且没有机房或代理证据"))
	case resiW > 0:
		return done("unknown", i18n.Tr("判定：住宅证据不足（只有一个来源），不下结论"))
	}
	return done("unknown", i18n.Tr("判定：证据不足，不下结论"))
}

// proxySummary says how many of the sources consider the address a proxy or a data-center one.
func proxySummary(outs []repOut) string {
	total, hit := 0, 0
	for _, o := range outs {
		if !usable(o) || o.Score == nil && len(o.Votes) == 0 {
			continue
		}
		total++
		for _, v := range o.Votes {
			if v.Class == "proxy" || v.Class == "idc" && v.W >= 1 {
				hit++
				break
			}
		}
	}
	if total == 0 {
		return ""
	}
	return fmt.Sprintf(i18n.Tr("%d/%d 个来源将其判为代理或机房"), hit, total)
}
