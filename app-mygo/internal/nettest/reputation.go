package nettest

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"sync"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// repWeights are the weights of the scored sources in the combined score (spec/design/ip-quality.md).
var repWeights = map[string]float64{
	"dnsbl": 3, "proxycheck": 2, "ip-api": 1.5, "greynoise": 1.5,
}

func repProviders() []repProvider {
	return []repProvider{
		{Info: RepSourceInfo{ID: "dnsbl", Name: "DNSBL", DefaultOn: true, V6: true, Site: "https://www.spamhaus.org/",
			Quota:   i18n.Tr("免费，无限额（Spamhaus 对大量查询的公共解析器会拒绝服务）"),
			Privacy: i18n.Tr("通过系统 DNS 解析器向 Spamhaus、SpamCop、Barracuda、PSBL、UCEPROTECT、DroneBL 查询该 IP")}, Query: queryDNSBL},
		{Info: RepSourceInfo{ID: "ip-api", Name: "ip-api.com", DefaultOn: true, V6: true, Site: "https://ip-api.com/",
			Quota:   i18n.Tr("免费版 45 次/分钟，仅限非商业使用"),
			Privacy: i18n.Tr("会把该 IP 以明文 http 发给 ip-api.com（免费版不支持 https）")}, Query: queryIPAPI},
		{Info: RepSourceInfo{ID: "proxycheck", Name: "proxycheck.io", DefaultOn: true, V6: true, Site: "https://proxycheck.io/",
			Quota:   i18n.Tr("免费约 100 次/天"),
			Privacy: i18n.Tr("会把该 IP 发给 proxycheck.io")}, Query: queryProxycheck},
		{Info: RepSourceInfo{ID: "ipwho", Name: "ipwho.is", DefaultOn: true, V6: true, Site: "https://ipwho.is/",
			Quota:   i18n.Tr("免费，有月度额度"),
			Privacy: i18n.Tr("会把该 IP 发给 ipwho.is（只用来取 ASN 和位置，不参与评分）")}, Query: queryIPWho},
		{Info: RepSourceInfo{ID: "greynoise", Name: "GreyNoise", DefaultOn: true, Site: "https://www.greynoise.io/",
			Quota:   i18n.Tr("社区版免费，仅 IPv4，有每日限额"),
			Privacy: i18n.Tr("会把该 IP 发给 GreyNoise")}, Query: queryGreyNoise},
		{Info: RepSourceInfo{ID: "cymru", Name: "Team Cymru", DefaultOn: true, InfoOnly: true, V6: true, Site: "https://www.team-cymru.com/ip-asn-mapping",
			Quota:   i18n.Tr("免费，DNS 查询，无限额"),
			Privacy: i18n.Tr("通过系统 DNS 解析器向 Team Cymru 查询该 IP 的 ASN 与网段（不参与评分）")}, Query: queryCymru},
		{Info: RepSourceInfo{ID: "rdns", Name: i18n.Tr("反向解析"), DefaultOn: true, InfoOnly: true, V6: true,
			Quota:   i18n.Tr("免费，DNS 查询，无限额"),
			Privacy: i18n.Tr("通过系统 DNS 解析器查询该 IP 的 PTR 记录（不参与评分）")}, Query: queryRDNS},
	}
}

// RepSourceList returns the static description of every source (Enabled is filled in by the caller).
func RepSourceList() []RepSourceInfo {
	ps := repProviders()
	out := make([]RepSourceInfo, len(ps))
	for i, p := range ps {
		out[i] = p.Info
		out[i].Enabled = p.Info.DefaultOn
	}
	return out
}

// Check asks every enabled source about ip in parallel (each limited to 8 seconds) and combines the answers.
// ip must have passed ParsePublicIP.
func (e *RepEnv) Check(ctx context.Context, ip netip.Addr) RepResult {
	ps := repProviders()
	outs := make([]repOut, len(ps))
	var wg sync.WaitGroup
	for i, p := range ps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e.OnStart != nil {
				e.OnStart(RepSource{ID: p.Info.ID, Name: p.Info.Name})
			}
			outs[i] = e.runSource(ctx, p, ip)
			outs[i].InfoOnly = p.Info.InfoOnly
			if e.OnSource != nil {
				e.OnSource(outs[i].RepSource)
			}
		}()
	}
	wg.Wait()
	r := combineRep(ip, outs)
	r.At = e.now()
	return r
}

func (e *RepEnv) runSource(ctx context.Context, p repProvider, ip netip.Addr) repOut {
	id := p.Info.ID
	o := repOut{RepSource: RepSource{ID: id, Name: p.Info.Name}}
	if e.Enabled != nil && !e.Enabled(id) {
		o.Status = RepDisabled
		o.Detail = i18n.Tr("已在设置中关闭")
		return o
	}
	if ip.Is6() && !p.Info.V6 {
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("该来源不支持 IPv6")
		return o
	}
	if c, ok := e.cached(id, ip); ok {
		return c
	}
	sctx, cancel := context.WithTimeout(ctx, repSourceTimeout)
	defer cancel()
	out := p.Query(sctx, repQuery{env: e, ip: ip})
	if out.ID == "" {
		out.ID, out.Name = id, p.Info.Name
	}
	e.remember(id, ip, out)
	return out
}

func repLevel(score int) string {
	switch {
	case score < 0:
		return "unknown"
	case score >= 80:
		return "clean"
	case score >= 60:
		return "fair"
	case score >= 30:
		return "risky"
	}
	return "bad"
}

var repFlagOrder = []string{RepFlagVPN, RepFlagProxy, RepFlagAttack, RepFlagAbuse, RepFlagSpam, RepFlagBot,
	RepFlagHosting, RepFlagMobile, RepFlagResidential}

func usable(o repOut) bool { return o.Status == RepOK || o.Status == RepLimited }

// combineRep turns the sources' answers into the combined result (pure: the tests drive it directly).
func combineRep(ip netip.Addr, outs []repOut) RepResult {
	r := RepResult{IP: ip.String(), Version: 4, Score: -1, Kind: "unknown", Nature: "unknown"}
	if ip.Is6() {
		r.Version = 6
	}
	for _, o := range outs {
		r.Sources = append(r.Sources, o.RepSource)
	}

	// score
	var sumW, sumWS float64
	strongMin, strongID := 101, ""
	skipped := 0
	for _, o := range outs {
		w, scored := repWeights[o.ID]
		switch {
		case usable(o) && scored && o.Score != nil:
			ew := w
			if o.Status == RepLimited {
				ew /= 2
			}
			sumW += ew
			sumWS += ew * float64(*o.Score)
			if w >= 2 && *o.Score < strongMin {
				strongMin, strongID = *o.Score, o.Name
			}
		case o.Status == RepUnavailable || o.Status == RepLimited:
			skipped++
		}
	}
	if skipped > 0 {
		r.Notes = append(r.Notes, fmt.Sprintf(i18n.Tr("%d 个来源未能给出完整结果，已不参与或降权计入综合评分"), skipped))
	}

	flagSet := map[string]bool{}
	proxySources := 0
	for _, o := range outs {
		if !usable(o) {
			continue
		}
		isProxy := false
		for _, f := range o.Flags {
			flagSet[f] = true
			if f == RepFlagProxy || f == RepFlagVPN {
				isProxy = true
			}
		}
		if isProxy {
			proxySources++
		}
	}

	if sumW == 0 {
		r.Notes = append(r.Notes, i18n.Tr("没有任何来源给出有效评分，无法计算综合信誉值"))
	} else {
		score := int(sumWS/sumW + 0.5)
		if strongMin <= 100 && score > strongMin+30 {
			score = strongMin + 30
			r.Notes = append(r.Notes, fmt.Sprintf(i18n.Tr("%s 给出的评分较低（%d），综合分以它为上限"), strongID, strongMin))
		}
		switch {
		case proxySources >= 2:
			score -= 15
			r.Notes = append(r.Notes, fmt.Sprintf(i18n.Tr("%d 个来源判定为代理/VPN，综合分扣 15"), proxySources))
		case proxySources == 1:
			score -= 8
			r.Notes = append(r.Notes, i18n.Tr("1 个来源判定为代理/VPN，综合分扣 8"))
		}
		if sumW < 2 {
			r.Notes = append(r.Notes, i18n.Tr("可用来源太少，结果仅供参考（综合分最高按 79 计）"))
			score = min(score, 79)
		}
		r.Score = max(0, min(100, score))
	}
	r.Level = repLevel(r.Score)

	// network and nature
	net, netNotes := buildNetwork(ip, outs)
	r.Network = net
	r.Notes = append(r.Notes, netNotes...)
	r.ASN, r.Org, r.Country, r.City = net.ASN, net.Org, net.Country, net.City
	r.Nature, r.NatureWhy, r.Network.Type = decideNature(&r.Network, outs)
	r.NatureLabel = natureLabel(r.Nature)
	r.Kind = natureKind(r.Nature)
	r.Network.Summary = proxySummary(outs)

	delete(flagSet, RepFlagResidential)
	delete(flagSet, RepFlagMobile)
	delete(flagSet, RepFlagHosting)
	switch r.Nature {
	case "idc":
		flagSet[RepFlagHosting] = true
	case "idc-resi":
		flagSet[RepFlagHosting] = true
		flagSet[RepFlagResidential] = true
	case "resi":
		flagSet[RepFlagResidential] = true
	case "mobile":
		flagSet[RepFlagMobile] = true
	}
	for _, f := range repFlagOrder {
		if flagSet[f] {
			r.Flags = append(r.Flags, f)
			delete(flagSet, f)
		}
	}
	var rest []string
	for f := range flagSet {
		rest = append(rest, f)
	}
	sort.Strings(rest)
	r.Flags = append(r.Flags, rest...)
	return r
}
