package plugin

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

// On a computer with Clash / mihomo / sing-box in TUN or fake-ip mode every name resolves into 198.18.0.0/15. The
// guard refused those addresses, so every request of every plugin failed ("resolves to a non-public address").
func TestPlengFakeIPOfADeclaredHostIsAllowed(t *testing.T) {
	var dialled []string
	g := newGuard(NetOptions{
		Resolver: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("198.18.0.7")}, nil },
		DialForTests: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialled = append(dialled, addr)
			c1, c2 := net.Pipe()
			c2.Close()
			return c1, nil
		},
	}, []string{"api.cloudflare.com"})
	c, err := g.dial(context.Background(), "tcp", "api.cloudflare.com:443")
	if err != nil {
		t.Fatalf("fake IP refused: %v", err)
	}
	c.Close()
	if len(dialled) != 1 || dialled[0] != "198.18.0.7:443" {
		t.Fatalf("dialled %v", dialled)
	}
	if err := g.checkResolved(context.Background(), "api.cloudflare.com"); err != nil {
		t.Fatalf("checkResolved (proxy) refused the fake IP: %v", err)
	}
	// private addresses stay refused, and an IP literal never gets the exception
	g.opt.Resolver = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.0.0.1")}, nil }
	if _, err := g.dial(context.Background(), "tcp", "api.cloudflare.com:443"); !errors.Is(err, ErrNetworkDenied) {
		t.Fatalf("private address: %v", err)
	}
	if _, err := g.dial(context.Background(), "tcp", "198.18.0.7:443"); !errors.Is(err, ErrNetworkDenied) {
		t.Fatalf("IP literal in the fake range: %v", err)
	}
	if err := g.checkResolved(context.Background(), "198.18.0.7"); !errors.Is(err, ErrNetworkDenied) {
		t.Fatalf("checkResolved of a literal: %v", err)
	}
}

func TestPlengInterleaveFamilies(t *testing.T) {
	in := []net.IP{net.ParseIP("2606::1"), net.ParseIP("2606::2"), net.ParseIP("2606::3"), net.ParseIP("1.1.1.1"), net.ParseIP("1.0.0.1")}
	var got []string
	for _, ip := range interleaveFamilies(in) {
		got = append(got, ip.String())
	}
	if s := strings.Join(got, ","); s != "2606::1,1.1.1.1,2606::2,1.0.0.1,2606::3" {
		t.Fatal(s)
	}
}

// Broken IPv6: each IPv6 address hangs. The IPv4 address must be reached long before the request times out.
func TestPlengBrokenIPv6FallsBackQuickly(t *testing.T) {
	old := dialAttemptTimeout
	dialAttemptTimeout = 50 * time.Millisecond
	defer func() { dialAttemptTimeout = old }()
	ips := []net.IP{net.ParseIP("2606:4700::1"), net.ParseIP("2606:4700::2"), net.ParseIP("2606:4700::3"), net.ParseIP("104.19.192.29")}
	g := newGuard(NetOptions{
		Resolver: func(context.Context, string) ([]net.IP, error) { return ips, nil },
		DialForTests: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if strings.HasPrefix(addr, "[") {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			c1, c2 := net.Pipe()
			c2.Close()
			return c1, nil
		},
	}, []string{"api.cloudflare.com"})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	c, err := g.dial(ctx, "tcp", "api.cloudflare.com:443")
	if err != nil {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	c.Close()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}
