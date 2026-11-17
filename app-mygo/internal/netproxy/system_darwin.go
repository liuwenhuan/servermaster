package netproxy

// desktopProxy reads macOS's network proxy settings with `scutil --proxy`.
// NOTE: written without a Mac to test on; the parser (parseScutil) is unit-tested against sample output only.
func desktopProxy() SystemProxy {
	out, err := runCmd("scutil", "--proxy")
	if err != nil {
		return SystemProxy{}
	}
	return parseScutil(out)
}
