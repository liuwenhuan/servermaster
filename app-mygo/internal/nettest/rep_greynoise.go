package nettest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// GreyNoise community API: IPv4 only; 404 means the address was not seen scanning the internet.
func queryGreyNoise(ctx context.Context, q repQuery) repOut {
	o := repOut{RepSource: RepSource{ID: "greynoise", Name: "GreyNoise", URL: "https://viz.greynoise.io/ip/" + q.ip.String()}}
	if !q.ip.Is4() {
		o.Status = RepUnavailable
		o.Detail = i18n.Tr("社区版接口不支持 IPv6")
		return o
	}
	code, body, err := q.env.get(ctx, "https://api.greynoise.io/v3/community/"+url.PathEscape(q.ip.String()), nil)
	if err != nil {
		failOut(&o, err)
		return o
	}
	if code != http.StatusOK && code != http.StatusNotFound {
		httpOut(&o, code)
		return o
	}
	var r struct {
		Noise          bool   `json:"noise"`
		Riot           bool   `json:"riot"`
		Classification string `json:"classification"`
		Name           string `json:"name"`
		Message        string `json:"message"`
	}
	if json.Unmarshal(body, &r) != nil {
		failOut(&o, errBadReply)
		return o
	}
	o.Status = RepOK
	switch {
	case code == http.StatusNotFound || (!r.Noise && !r.Riot):
		o.Score = sc(100)
		o.Detail = i18n.Tr("未发现在互联网上大规模扫描")
	case r.Riot && !r.Noise:
		o.Score = sc(100)
		o.Detail = i18n.Tr("属于常见的正常服务地址（RIOT）")
		if r.Name != "" {
			o.Detail += "：" + r.Name
		}
	case r.Classification == "malicious":
		o.Score = sc(20)
		o.Flags = []string{RepFlagAttack, RepFlagBot}
		o.Detail = i18n.Tr("被 GreyNoise 归类为恶意扫描源")
	case r.Classification == "benign":
		o.Score = sc(85)
		o.Detail = i18n.Tr("在扫描互联网，但被归类为良性（研究/搜索类）")
		if r.Name != "" {
			o.Detail += "：" + r.Name
		}
	default:
		o.Score = sc(60)
		o.Flags = []string{RepFlagBot}
		o.Detail = i18n.Tr("在互联网上扫描，尚未分类")
	}
	return o
}
