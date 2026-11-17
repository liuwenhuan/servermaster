package gui

import "github.com/vpsmaster/app-mygo/internal/nettest"

// trimHops cuts the trailing hops that never answered (the "* * *" end of a trace to a host that drops probes);
// timeouts between answering hops stay. omitted is how many were cut.
func trimHops(hops []hopRes) (kept []hopRes, omitted int) {
	return nettest.TrimNoReplyTail(hops, func(h hopRes) bool { return h.IP == "" && h.RTT <= 0 })
}
