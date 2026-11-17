package geoip

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLookupable(t *testing.T) {
	for h, want := range map[string]bool{
		"8.8.8.8": true, "2001:4860:4860::8888": true, "example.com": true, "a.b-c.example.org": true,
		"": false, "127.0.0.1": false, "10.1.2.3": false, "192.168.0.9": false, "172.16.5.5": false, "100.64.1.1": false,
		"169.254.1.1": false, "::1": false, "localhost": false, "my server": false, "-bad.example.com": false, "203.0.113": false,
	} {
		if got := Lookupable(h); got != want {
			t.Errorf("Lookupable(%q) = %v, want %v", h, got, want)
		}
	}
}

func TestProviderNames(t *testing.T) {
	for in, want := range map[string]string{
		"The Constant Company, LLC": "Vultr", "Hetzner Online GmbH": "Hetzner", "Amazon.com, Inc.": "AWS", "Google LLC": "Google Cloud",
		"Hangzhou Alibaba Advertising Co.,Ltd.": "阿里云", "Some Small Hosting Ltd": "Some Small Hosting", "Acme Networks, Inc.": "Acme Networks", "": "",
	} {
		if got := Provider(in); got != want {
			t.Errorf("Provider(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLookupReadsTheDatabase(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		w.Write([]byte(`{"success":true,"country_code":"jp","city":"东京","connection":{"org":"The Constant Company, LLC","isp":"Vultr"}}`))
	}))
	defer srv.Close()
	old := Endpoint
	Endpoint = srv.URL + "/"
	defer func() { Endpoint = old }()
	got, err := Lookup(context.Background(), "45.32.1.2")
	if err != nil {
		t.Fatal(err)
	}
	if got != (Info{"Vultr", "JP", "东京"}) {
		t.Errorf("got %+v", got)
	}
	if !strings.HasSuffix(asked, "/45.32.1.2") {
		t.Errorf("asked %q: only the address may be sent", asked)
	}
	if _, err := Lookup(context.Background(), "10.0.0.1"); err == nil {
		t.Error("a private address was looked up")
	}
}
