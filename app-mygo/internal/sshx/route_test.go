package sshx

import (
	"errors"
	"net"
	"testing"
)

type addrs struct{ l, r net.Addr }

func (a addrs) LocalAddr() net.Addr  { return a.l }
func (a addrs) RemoteAddr() net.Addr { return a.r }

func tcp(ip string, port int) *net.TCPAddr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: port} }

func TestRouteMoved(t *testing.T) {
	server := tcp("203.0.113.7", 22)
	wifi := func(*net.TCPAddr) (net.IP, error) { return net.ParseIP("192.168.1.20"), nil }
	noRoute := func(*net.TCPAddr) (net.IP, error) { return nil, errors.New("network is unreachable") }
	both := func() map[string]bool { return map[string]bool{"192.168.1.20": true, "10.64.3.9": true} }
	onlyWifi := func() map[string]bool { return map[string]bool{"192.168.1.20": true} }

	cases := []struct {
		name   string
		c      addrConn
		source func(*net.TCPAddr) (net.IP, error)
		local  func() map[string]bool
		follow bool
		want   bool
	}{
		{"same network", addrs{tcp("192.168.1.20", 50000), server}, wifi, both, true, false},
		{"phone: data → Wi-Fi, data still up", addrs{tcp("10.64.3.9", 50000), server}, wifi, both, true, true},
		{"computer: two networks up, old one kept", addrs{tcp("10.64.3.9", 50000), server}, wifi, both, false, false},
		{"computer: old address gone", addrs{tcp("10.64.3.9", 50000), server}, wifi, onlyWifi, false, true},
		{"no route at all: left to the probes", addrs{tcp("10.64.3.9", 50000), server}, noRoute, onlyWifi, true, false},
		{"through a jump host (no real local address)", addrs{tcp("0.0.0.0", 0), server}, wifi, onlyWifi, true, false},
		{"to this machine", addrs{tcp("127.0.0.1", 50000), tcp("127.0.0.1", 22)}, wifi, onlyWifi, true, false},
		{"not TCP", addrs{&net.UnixAddr{Name: "x"}, server}, wifi, onlyWifi, true, false},
	}
	for _, c := range cases {
		if got, why := routeMoved(c.c, c.source, c.local, c.follow); got != c.want {
			t.Errorf("%s: moved=%v (%s), want %v", c.name, got, why, c.want)
		}
	}
}

// The real source lookup agrees with a socket actually connected: a connection on the current network never counts
// as moved.
func TestSourceForMatchesARealConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ra := ln.Addr().(*net.TCPAddr)
	src, err := sourceFor(ra)
	if err != nil {
		t.Fatal(err)
	}
	if !src.IsLoopback() {
		t.Fatalf("source for a loopback server: %v", src)
	}
	ips := localAddrs()
	if ips == nil || !ips["127.0.0.1"] {
		t.Fatalf("local addresses: %v", ips)
	}
}
