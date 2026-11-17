// Package geoip fills in where a server is — provider, country, city — from its IP address, for the add-server
// form. It asks a public IP database over HTTPS with the host's address and nothing else; the form lets the user
// turn that off, and the user can always edit what it finds.
package geoip

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/netproxy"
)

// Info is what is known about an address.
type Info struct {
	Provider string
	Country  string // ISO 3166 alpha-2, e.g. "JP"
	City     string // in Chinese where the database has it
}

// Empty reports whether nothing was found.
func (i Info) Empty() bool { return i.Provider == "" && i.Country == "" && i.City == "" }

// Endpoint is the lookup service; the address is appended. It can be replaced (tests).
var Endpoint = "https://ipwho.is/"

// Client does the request.
var Client = netproxy.Default.HTTPClient(8 * time.Second)

// Lookupable reports whether host is worth looking up: a public IP address, or a host name (resolved first).
func Lookupable(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return public(ip)
	}
	if !nameRx.MatchString(host) {
		return false
	}
	last := host[strings.LastIndex(host, ".")+1:]
	return strings.Trim(last, "0123456789") != "" // a name ends in a TLD, not in digits (a half-typed address)
}

var nameRx = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && !ip.IsLoopback() && !ip.IsPrivate() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsMulticast() && !ip.IsUnspecified() && !ip.IsInterfaceLocalMulticast() && !cgnat.Contains(ip)
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Lookup resolves host if it is a name, then asks the database about the address.
func Lookup(ctx context.Context, host string) (Info, error) {
	host = strings.TrimSpace(host)
	if !Lookupable(host) {
		return Info{}, errors.New("not a public address")
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		ips, rerr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if rerr != nil || len(ips) == 0 {
			return Info{}, fmt.Errorf("resolve %s: %v", host, rerr)
		}
		addr = ips[0]
		for _, ip := range ips { // prefer IPv4: the databases know it better
			if ip.Unmap().Is4() {
				addr = ip.Unmap()
				break
			}
		}
		if !public(addr) {
			return Info{}, errors.New("not a public address")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, Endpoint+addr.String()+"?lang=zh-CN&fields=success,message,country_code,city,connection", nil)
	if err != nil {
		return Info{}, err
	}
	resp, err := Client.Do(req)
	if err != nil {
		return Info{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Info{}, fmt.Errorf("ip database: %s", resp.Status)
	}
	var r struct {
		Success     bool   `json:"success"`
		Message     string `json:"message"`
		CountryCode string `json:"country_code"`
		City        string `json:"city"`
		Connection  struct {
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<16)).Decode(&r); err != nil {
		return Info{}, err
	}
	if !r.Success {
		return Info{}, fmt.Errorf("ip database: %s", r.Message)
	}
	return Info{Provider: Provider(firstNonEmpty(r.Connection.Org, r.Connection.ISP)), Country: strings.ToUpper(r.CountryCode), City: r.City}, nil
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// known maps a fragment of a registered organisation name to the name people use for the provider.
var known = []struct{ frag, name string }{
	{"constant company", "Vultr"}, {"choopa", "Vultr"}, {"vultr", "Vultr"},
	{"hetzner", "Hetzner"}, {"digitalocean", "DigitalOcean"}, {"linode", "Linode"}, {"akamai connected", "Linode"},
	{"amazon", "AWS"}, {"microsoft", "Azure"}, {"google", "Google Cloud"}, {"oracle", "Oracle Cloud"},
	{"alibaba", "阿里云"}, {"aliyun", "阿里云"}, {"tencent", "腾讯云"}, {"huawei", "华为云"}, {"baidu", "百度云"},
	{"ovh", "OVH"}, {"scaleway", "Scaleway"}, {"contabo", "Contabo"}, {"ionos", "IONOS"}, {"leaseweb", "Leaseweb"},
	{"racknerd", "RackNerd"}, {"dmit", "DMIT"}, {"bandwagon", "搬瓦工"}, {"gigsgigscloud", "GigsGigsCloud"},
	{"cloudflare", "Cloudflare"}, {"frantech", "BuyVM"}, {"buyvm", "BuyVM"}, {"colocrossing", "ColoCrossing"},
	{"cogent", "Cogent"}, {"m247", "M247"}, {"gcore", "Gcore"}, {"upcloud", "UpCloud"}, {"kamatera", "Kamatera"},
	{"ucloud", "UCloud"}, {"sakura", "さくら"}, {"conoha", "ConoHa"},
}

var suffixRx = regexp.MustCompile(`(?i)[,\s]+(llc|l\.l\.c\.|inc\.?|ltd\.?|limited|gmbh|s\.?a\.?s?\.?|co\.?,?\s*ltd\.?|corp\.?|corporation|b\.v\.|ab|oy|pte\.?|pty\.?|ag|sarl|srl)\.?$`)

// Provider turns a registered organisation name into the provider's usual name.
func Provider(org string) string {
	org = strings.TrimSpace(org)
	l := strings.ToLower(org)
	for _, k := range known {
		if strings.Contains(l, k.frag) {
			return k.name
		}
	}
	for i := 0; i < 3; i++ {
		t := suffixRx.ReplaceAllString(org, "")
		if t == org {
			break
		}
		org = t
	}
	return strings.TrimSpace(org)
}
