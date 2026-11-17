package nettest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// proxycheck.io: free without a key for about 100 queries a day; a key raises that.
func queryProxycheck(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "proxycheck", Name: "proxycheck.io", URL: "https://proxycheck.io/threats/" + q.ip.String()}}
	u := "https://proxycheck.io/v2/" + url.PathEscape(q.ip.String()) + "?vpn=1&asn=1&risk=1"
	code, body, err := q.env.get(ctx, u, nil)
	if err != nil {
		failOut(&o, err)
		return o
	}
	if httpOut(&o, code) {
		return o
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		failOut(&o, errBadReply)
		return o
	}
	var status, msg string
	_ = json.Unmarshal(raw["status"], &status)
	_ = json.Unmarshal(raw["message"], &msg)
	if status != "ok" && status != "warning" {
		o.Status = RepUnavailable
		if status == "denied" || strings.Contains(strings.ToLower(msg), "exceed") || strings.Contains(strings.ToLower(msg), "limit") {
			o.Status = RepLimited
		}
		o.Detail = i18n.Tr("来源拒绝了查询：") + strings.TrimSpace(msg)
		return o
	}
	ent, ok := raw[q.ip.String()]
	if !ok {
		failOut(&o, errBadReply)
		return o
	}
	var r struct {
		ASN      string          `json:"asn"`
		Provider string          `json:"provider"`
		Org      string          `json:"organisation"`
		Country  string          `json:"country"`
		City     string          `json:"city"`
		Region   string          `json:"region"`
		ISO      string          `json:"isocode"`
		Timezone string          `json:"timezone"`
		Proxy    string          `json:"proxy"`
		Type     string          `json:"type"`
		Risk     json.RawMessage `json:"risk"`
	}
	if json.Unmarshal(ent, &r) != nil {
		failOut(&o, errBadReply)
		return o
	}
	o.Status = RepOK
	o.ASN, o.Org, o.Country, o.City = r.ASN, firstNonEmpty(r.Provider, r.Org), r.Country, r.City
	o.Net = repNetInfo{CC: r.ISO, Region: r.Region, Timezone: r.Timezone}
	isProxy := strings.EqualFold(r.Proxy, "yes")
	typ := strings.ToLower(strings.TrimSpace(r.Type))
	switch {
	case strings.Contains(typ, "vpn"):
		o.Flags = append(o.Flags, RepFlagVPN)
	case isProxy:
		o.Flags = append(o.Flags, RepFlagProxy)
	}
	if isProxy {
		o.Votes = append(o.Votes, repVote{"proxy", i18n.Tr("proxycheck 判定为代理/VPN"), 1})
	}
	switch {
	case strings.Contains(typ, "wireless") || strings.Contains(typ, "mobile"):
		o.Votes = append(o.Votes, repVote{"mobile", i18n.Tr("proxycheck 类型为 Wireless"), 1})
		o.Flags = append(o.Flags, RepFlagMobile)
	case strings.Contains(typ, "residential"):
		o.Votes = append(o.Votes, repVote{"resi", i18n.Tr("proxycheck 类型为 Residential"), 1})
	case strings.Contains(typ, "hosting") || strings.Contains(typ, "data"):
		o.Votes = append(o.Votes, repVote{"idc", i18n.Tr("proxycheck 类型为 Hosting"), 1})
		o.Flags = append(o.Flags, RepFlagHosting)
	case strings.Contains(typ, "business") || strings.Contains(typ, "education") || strings.Contains(typ, "government"):
		o.Votes = append(o.Votes, repVote{"business", i18n.Tr("proxycheck 类型为 Business"), 1})
	}
	var risk float64
	hasRisk := json.Unmarshal(r.Risk, &risk) == nil && len(r.Risk) > 0
	switch {
	case hasRisk:
		o.Score = sc(100 - int(risk))
	case isProxy:
		o.Score = sc(30)
	default:
		o.Score = sc(100)
	}
	d := i18n.Tr("未判定为代理")
	if isProxy {
		d = i18n.Tr("判定为代理/VPN")
		if r.Type != "" {
			d += "（" + r.Type + "）"
		}
	} else if r.Type != "" {
		d += "，" + fmt.Sprintf(i18n.Tr("类型 %s"), r.Type)
	}
	if hasRisk {
		d += "，" + fmt.Sprintf(i18n.Tr("风险分 %d"), int(risk))
	}
	o.Detail = d
	return o
}
