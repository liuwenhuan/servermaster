package sshx

import (
	"log"
	"net"
	"runtime"
	"sync"
	"time"
)

// A connection is made on the network that was the default when it was dialed. When the default changes (a phone
// moves from mobile data to Wi-Fi, a laptop to another access point) the old network may linger and still answer
// the probes for a while, then vanish without a word: the terminal hangs until the probes miss. So every
// RouteCheckEvery the source address the system would now use towards each server is compared with the one the
// connection has (a UDP "connect", which sends nothing). A connection whose address is gone is closed; on a phone,
// one whose network is no longer the default is closed too, so its terminal reconnects over the new one at once.
var (
	RouteCheckEvery = 3 * time.Second
	// FollowDefaultRoute: close connections left on a network that is no longer the default (phones, where the
	// old network is torn down soon after). On a computer with two networks up both keep working.
	FollowDefaultRoute = runtime.GOOS == "android" || runtime.GOOS == "ios"
)

// addrConn is what the route check needs of a connection (an *ssh.Client).
type addrConn interface {
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
}

var routeWatch sync.Once

// watchRoutes starts the route check (once per process, with the first connection).
func watchRoutes() {
	routeWatch.Do(func() {
		go func() {
			for {
				time.Sleep(RouteCheckEvery)
				CheckRoutes()
			}
		}()
	})
}

// CheckRoutes closes the connections that are on a network the system no longer uses to reach their servers (see
// RouteCheckEvery). The terminals on them reconnect; the others dial again when next used.
func CheckRoutes() {
	var local map[string]bool // read once, when needed
	addrs := func() map[string]bool {
		if local == nil {
			local = localAddrs()
		}
		return local
	}
	keepers.Range(func(k, _ any) bool {
		c, ok := k.(addrConn)
		if !ok {
			return true
		}
		if moved, why := routeMoved(c, sourceFor, addrs, FollowDefaultRoute); moved {
			log.Printf("ssh %s: %s; closing it to reconnect", c.RemoteAddr(), why)
			if p, ok := k.(pinger); ok {
				p.Close()
			}
		}
		return true
	})
}

// sourceFor is the local address the system would use now to reach ra.
func sourceFor(ra *net.TCPAddr) (net.IP, error) {
	u, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: ra.IP, Port: ra.Port, Zone: ra.Zone})
	if err != nil {
		return nil, err
	}
	defer u.Close()
	return u.LocalAddr().(*net.UDPAddr).IP, nil
}

// localAddrs is the set of addresses on this machine's interfaces, nil when they cannot be read.
func localAddrs() map[string]bool {
	as, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	m := make(map[string]bool, len(as))
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok {
			m[n.IP.String()] = true
		}
	}
	return m
}

// routeMoved decides about one connection. Connections it cannot judge (through a jump host, to this machine, no
// route at all) are left to the keepalive probes.
func routeMoved(c addrConn, source func(*net.TCPAddr) (net.IP, error), local func() map[string]bool, follow bool) (bool, string) {
	la, ok1 := c.LocalAddr().(*net.TCPAddr)
	ra, ok2 := c.RemoteAddr().(*net.TCPAddr)
	if !ok1 || !ok2 || la.IP == nil || la.IP.IsUnspecified() || la.IP.IsLoopback() || ra.IP.IsLoopback() {
		return false, ""
	}
	src, err := source(ra)
	if err != nil || src.Equal(la.IP) {
		return false, ""
	}
	if follow {
		return true, "the network changed (now " + src.String() + ", the connection is on " + la.IP.String() + ")"
	}
	if m := local(); m != nil && !m[la.IP.String()] {
		return true, "its local address " + la.IP.String() + " is gone"
	}
	return false, ""
}
