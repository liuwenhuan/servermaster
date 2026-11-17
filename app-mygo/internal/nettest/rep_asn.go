package nettest

import (
	"regexp"
	"strings"
)

// ASN classes: what kind of network an AS is, from its number or its name. The tables below are curated by hand and
// deliberately conservative: a name that matches nothing is "" (unknown), never a guess. To extend them add a
// keyword or number and a case to TestClassifyASN (spec/design/ip-quality.md, "更新方式").
const (
	asnHosting = "hosting" // cloud, VPS, colocation, CDN
	asnISP     = "isp"     // consumer broadband ISP
	asnMixed   = "mixed"   // one big AS carries both home users and data-center customers (e.g. China Telecom)
	asnMobile  = "mobile"  // cellular carrier
	asnBizNet  = "business"
	asnEdu     = "education"
	asnGov     = "government"
)

var hostingASNs = map[int]bool{
	16509: true, 14618: true, 8987: true, // Amazon
	15169: true, 396982: true, 19527: true, // Google
	8075: true, 8068: true, // Microsoft
	13335: true, 209242: true, // Cloudflare
	14061: true, 200130: true, // DigitalOcean
	63949: true,               // Linode / Akamai Connected Cloud
	20473: true,               // Vultr
	16276: true,               // OVH
	24940: true,               // Hetzner
	12876: true,               // Scaleway
	51167: true,               // Contabo
	45090: true, 132203: true, // Tencent Cloud
	37963: true, 45102: true, // Alibaba Cloud
	55990: true, 136907: true, // Huawei Cloud
	31898:  true, // Oracle Cloud
	8560:   true, // IONOS
	54825:  true, // Equinix Metal
	36351:  true, // IBM SoftLayer
	19994:  true, // Rackspace
	53667:  true, // FranTech / BuyVM
	25820:  true, // IT7 Networks
	46606:  true, // Unified Layer
	26496:  true, // GoDaddy
	399629: true,
	40065:  true,               // CNServers
	62240:  true,               // Clouvider
	9009:   true,               // M247
	60068:  true, 212238: true, // Datacamp / CDN77
	54113:  true, // Fastly
	20940:  true, // Akamai
	35916:  true, // MULTACOM
	395954: true,
	398101: true, // GoDaddy
	21859:  true, // Zenlayer
	138915: true, // Kaopu Cloud
	6134:   true, // XNNET LLC (Hostker / Nearoute, Hong Kong VPS; seen on a real HK VPS 2026-11-14)
}

// asnKeywords are matched, in this order, against the lower-cased organisation / AS name. Phrases are specific on
// purpose ("orange s.a." not "orange").
var asnKeywords = []struct {
	Class string
	Words []string
}{
	{asnMobile, []string{"t-mobile", "china mobile", "cellular", "wireless", "docomo", "telcel", "bharti airtel", "reliance jio", "mobile communications", "mobile network", "mobile oy", "mobiltel", "lte "}},
	{asnMixed, []string{"china telecom", "chinanet", "china unicom", "china169", "cncgroup", "china netcom", "china railcom", "cstnet"}},
	{asnISP, []string{"comcast", "xfinity", "verizon fios", "at&t internet", "att-internet", "charter communications", "spectrum", "cox communications", "centurylink", "frontier communications",
		"altice", "optimum online", "rcn ", "windstream", "mediacom", "earthlink", "british telecommunications", "bt public internet", "virgin media", "sky broadband", "talktalk",
		"deutsche telekom", "telefonica de espana", "telefonica germany", "movistar", "free sas", "bouygues", "orange s.a.", "swisscom", "telia", "telenor", "kpn b.v", "ziggo", "proximus",
		"rogers cable", "rogers communications", "bell canada", "shaw communications", "telus", "videotron", "ntt communications", "plala", "kddi", "softbank", "j:com", "jcom", "korea telecom",
		"sk broadband", "lg uplus", "lg dacom", "chunghwa", "hinet", "hkbn", "hong kong broadband", "pccw", "singtel", "starhub", "telstra", "optus", "tpg telecom", "iinet", "vodafone gmbh",
		"vodafone italia", "wind tre", "fastweb", "ukrtelecom", "rostelecom", "er-telecom", "mts pjsc", "beeline", "google fiber", "cablevision", "wideopenwest", "suddenlink", "cable one", "sparklight",
		"tds telecom", "brightspeed", "ttnet", "turk telekom", "telkom", "airtel", "bsnl", "tata communications"}},
	{asnHosting, []string{"amazon", "aws", "google cloud", "google llc", "microsoft", "azure", "digitalocean", "linode", "akamai", "vultr", "choopa", "ovh", "hetzner", "scaleway", "contabo",
		"alibaba", "aliyun", "tencent", "huawei cloud", "oracle", "ionos", "equinix", "softlayer", "rackspace", "buyvm", "frantech", "colocrossing", "quadranet", "psychz", "leaseweb", "m247",
		"datacamp", "cdn77", "clouvider", "cloudflare", "fastly", "hosting", "datacenter", "data center", "data centre", "vps", "cloud", "colo", "dedicated", "cdn", "idc", "gigenet", "racknerd",
		"dmit", "bandwagon", "virmach", "hostus", "zenlayer", "servers", "server ", "ucloud", "kingsoft", "baidu", "net-lease", "ddos-guard", "choicecloud", "tzulo", "path network", "hosthatch", "xnnet", "hostker", "nearoute"}},
	{asnEdu, []string{"university", "college", "education", "academic", "research network", "school"}},
	{asnGov, []string{"government", "ministry", "department of"}},
	{asnBizNet, []string{"bank", "financial", "insurance", "enterprises", "corporation", "holdings"}},
}

var asnNorm = strings.NewReplacer("-", " ", "_", " ", ",", " ", "(", " ", ")", " ", "/", " ")

// ClassifyASN returns the class of an AS by number and name ("" = unknown) and the reason in short form.
func ClassifyASN(asn int, name string) (class, why string) {
	if hostingASNs[asn] {
		return asnHosting, "AS" + itoa(asn)
	}
	low := " " + asnNorm.Replace(strings.ToLower(name)) + " "
	for _, g := range asnKeywords {
		for _, w := range g.Words {
			w = strings.TrimSpace(asnNorm.Replace(w))
			needle := w
			if len(w) <= 4 { // short words must be whole words ("idc", "aws", "ovh", "bank")
				needle = " " + w + " "
			}
			if strings.Contains(low, needle) {
				return g.Class, w
			}
		}
	}
	return "", ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

var (
	rdnsHostingRe = regexp.MustCompile(`(^|[.\-_])(compute|amazonaws|googleusercontent|vps|server|servers|srv|host|hosting|cloud|dedicated|colo|static\.hetzner|your-server|linode|vultr|digitalocean|ovh|cdn|node)([.\-_0-9]|$)`)
	rdnsResiRe    = regexp.MustCompile(`(^|[.\-_])(dynamic|dyn|dhcp|pool|cust|customer|dsl|adsl|vdsl|ppp|pppoe|broadband|cable|home|residential|dialup|fios|pc|client)([.\-_0-9]|$)`)
)

// rdnsStyle reports whether a PTR name looks like a hosting provider's ("idc") or a home-broadband ISP's ("resi").
// Hosting wins when both patterns match (a VPS named "dynamic-pool" is still a VPS).
func rdnsStyle(ptr string) string {
	p := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(ptr), "."))
	switch {
	case p == "":
		return ""
	case rdnsHostingRe.MatchString(p):
		return "idc"
	case rdnsResiRe.MatchString(p):
		return "resi"
	}
	return ""
}
