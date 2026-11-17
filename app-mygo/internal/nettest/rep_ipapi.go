package nettest

import (
	"context"
	"net/url"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// splitASN splits "AS15169 Google LLC" into ("AS15169", "Google LLC"); a bare number gets the AS prefix.
func splitASN(s string) (asn, org string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ""
	}
	f, rest, _ := strings.Cut(s, " ")
	if strings.HasPrefix(strings.ToUpper(f), "AS") {
		return strings.ToUpper(f), strings.TrimSpace(rest)
	}
	return "", s
}

// ip-api.com: free for non-commercial use over plain http only, 45 requests a minute per client.
func queryIPAPI(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "ip-api", Name: "ip-api.com", URL: "https://ip-api.com/#" + q.ip.String()}}
	var r struct {
		Status      string `json:"status"`
		Message     string `json:"message"`
		Country     string `json:"country"`
		City        string `json:"city"`
		ISP         string `json:"isp"`
		Org         string `json:"org"`
		AS          string `json:"as"`
		Mobile      bool   `json:"mobile"`
		Proxy       bool   `json:"proxy"`
		Hosting     bool   `json:"hosting"`
		Query       string `json:"query"`
		CountryCode string `json:"countryCode"`
		RegionName  string `json:"regionName"`
		Timezone    string `json:"timezone"`
	}
	u := "http://ip-api.com/json/" + url.PathEscape(q.ip.String()) +
		"?fields=status,message,country,countryCode,regionName,timezone,city,isp,org,as,mobile,proxy,hosting,query"
	code, err := q.env.getJSON(ctx, u, nil, &r)
	if err != nil {
		failOut(&o, err)
		return o
	}
	if httpOut(&o, code) {
		return o
	}
	if r.Status != "success" {
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("来源无法判断该地址：") + r.Message
		return o
	}
	o.Status = RepOK
	o.ASN, o.Org = splitASN(r.AS)
	if o.Org == "" {
		o.Org = firstNonEmpty(r.Org, r.ISP)
	}
	o.Country, o.City = r.Country, r.City
	o.Net = repNetInfo{CC: r.CountryCode, Region: r.RegionName, Timezone: r.Timezone}
	var tags []string
	if r.Proxy {
		o.Flags = append(o.Flags, RepFlagProxy)
		o.Votes = append(o.Votes, repVote{"proxy", i18n.Tr("ip-api 标记为代理/VPN"), 1})
		tags = append(tags, i18n.Tr("代理/VPN"))
	}
	if r.Hosting {
		o.Flags = append(o.Flags, RepFlagHosting)
		o.Votes = append(o.Votes, repVote{"idc", i18n.Tr("ip-api 标记为 hosting（数据中心/托管）"), 1})
		tags = append(tags, i18n.Tr("数据中心/托管"))
	}
	if r.Mobile {
		o.Flags = append(o.Flags, RepFlagMobile)
		o.Votes = append(o.Votes, repVote{"mobile", i18n.Tr("ip-api 标记为移动网络"), 1})
		tags = append(tags, i18n.Tr("移动网络"))
	}
	if r.Proxy {
		o.Score = sc(35)
	} else {
		o.Score = sc(100)
	}
	if len(tags) == 0 {
		o.Detail = i18n.Tr("未发现代理、托管或移动网络标志")
	} else {
		o.Detail = i18n.Tr("标记为：") + strings.Join(tags, "、")
	}
	return o
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
