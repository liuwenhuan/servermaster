package core

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

type rtFn func(*http.Request) (*http.Response, error)

func (f rtFn) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRepSourceSwitchesKeepOnlyDifferences(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	on := func(id string) bool {
		for _, s := range c.RepSources(ctx) {
			if s.ID == id {
				return s.Enabled
			}
		}
		t.Fatalf("no source %s", id)
		return false
	}
	if !on("ip-api") {
		t.Fatal("free sources are on by default")
	}
	if err := c.SetRepSourceEnabled(ctx, "ip-api", false); err != nil {
		t.Fatal(err)
	}
	if on("ip-api") || !on("proxycheck") {
		t.Error("switch did not apply or touched another source")
	}
	if err := c.SetRepSourceEnabled(ctx, "ip-api", true); err != nil {
		t.Fatal(err)
	}
	if raw := c.Store.Setting(ctx, nettest.KeyRepSources, "x"); raw != "{}" {
		t.Errorf("setting after returning to default: %q", raw)
	}
	if err := c.SetRepSourceEnabled(ctx, "nope", true); err == nil {
		t.Error("unknown source accepted")
	}
}

func TestCheckIPReputationThroughCore(t *testing.T) {
	ctx := context.Background()
	c, _ := newTestCore(t)
	nettest.ResetRepCaches()
	t.Cleanup(nettest.ResetRepCaches)
	var mu sync.Mutex
	var asked []string
	c.RepEnvHook = func(e *nettest.RepEnv) {
		e.HTTP = &http.Client{Transport: rtFn(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			asked = append(asked, r.URL.Host)
			mu.Unlock()
			return nil, errors.New("offline")
		})}
		e.LookupHost = func(context.Context, string) ([]string, error) { return nil, &net.DNSError{IsNotFound: true} }
	}
	if _, err := c.CheckIPReputation(ctx, "192.168.0.9"); err == nil || !strings.Contains(err.Error(), "内网") {
		t.Errorf("private address: %v", err)
	}
	if len(asked) != 0 {
		t.Fatalf("a refused address must not reach any source: %v", asked)
	}
	if err := c.SetRepSourceEnabled(ctx, "ip-api", false); err != nil {
		t.Fatal(err)
	}
	r, err := c.CheckIPReputation(ctx, "8.8.4.4", nettest.RepOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range asked {
		if h == "ip-api.com" {
			t.Error("disabled source was asked")
		}
	}
	st := map[string]nettest.RepSourceStatus{}
	for _, s := range r.Sources {
		st[s.ID] = s.Status
	}
	if st["ip-api"] != nettest.RepDisabled || st["dnsbl"] != nettest.RepOK || st["proxycheck"] != nettest.RepUnavailable {
		t.Errorf("%v", st)
	}
	// the DNS lists alone answered: still a combined result
	if _, err := c.TestReputation(ctx, "no-such-server"); err == nil {
		t.Error("unknown server accepted")
	}
}
