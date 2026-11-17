package nettest

// The tail of a trace to a host that drops probes is a run of "* * *" lines that says nothing but costs a screen
// (and the assistant tokens). TrimNoReplyTail cuts that run; timeouts between answering hops stay, because they
// show where the path goes dark.

// NoReply reports whether the hop never answered: no address and no reply time.
func (h Hop) NoReply() bool { return h.IP == "" && h.RTTms <= 0 }

// TrimNoReplyTail drops the trailing hops for which noReply is true and returns the rest with how many were
// dropped. The slice is not copied: kept shares the backing array of hops.
func TrimNoReplyTail[H any](hops []H, noReply func(H) bool) (kept []H, omitted int) {
	n := len(hops)
	for n > 0 && noReply(hops[n-1]) {
		n--
	}
	return hops[:n], len(hops) - n
}

// TrimHops is TrimNoReplyTail for the parsed hops of a RouteResult.
func TrimHops(hops []Hop) ([]Hop, int) { return TrimNoReplyTail(hops, Hop.NoReply) }

// Trimmed returns a copy of r without the trailing hops that never answered; HopsOmitted says how many there were.
// The raw tool output (when present) is left whole.
func (r RouteResult) Trimmed() RouteResult {
	r.Hops, r.HopsOmitted = TrimHops(r.Hops)
	return r
}
