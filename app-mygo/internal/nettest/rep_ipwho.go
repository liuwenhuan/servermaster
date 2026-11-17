package nettest

import (
	"context"
	"fmt"
	"net/url"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// ipwho.is: free, no key; the free answer has the ASN, organisation and location only (no security flags), so this
// source never scores - it is the identity of the address.
func queryIPWho(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "ipwho", Name: "ipwho.is", URL: "https://ipwho.is/" + q.ip.String()}}
	var r struct {
		Success  bool   `json:"success"`
		Message  string `json:"message"`
		Country  string `json:"country"`
		City     string `json:"city"`
		Region   string `json:"region"`
		CC       string `json:"country_code"`
		Timezone struct {
			ID string `json:"id"`
		} `json:"timezone"`
		Connection struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	code, err := q.env.getJSON(ctx, "https://ipwho.is/"+url.PathEscape(q.ip.String()), nil, &r)
	if err != nil {
		failOut(&o, err)
		return o
	}
	if httpOut(&o, code) {
		return o
	}
	if !r.Success {
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("来源无法判断该地址：") + r.Message
		if r.Message == "You've hit the monthly limit" || r.Message == "Rate limit exceeded" {
			o.Status = RepLimited
		}
		return o
	}
	o.Status = RepOK
	if r.Connection.ASN > 0 {
		o.ASN = fmt.Sprintf("AS%d", r.Connection.ASN)
	}
	o.Org = firstNonEmpty(r.Connection.ISP, r.Connection.Org)
	o.Country, o.City = r.Country, r.City
	o.Net = repNetInfo{CC: r.CC, Region: r.Region, Timezone: r.Timezone.ID}
	o.Detail = fmt.Sprintf(i18n.Tr("%s %s · %s"), o.ASN, o.Org, o.Country)
	return o
}
