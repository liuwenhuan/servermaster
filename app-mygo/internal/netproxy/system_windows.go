package netproxy

import "golang.org/x/sys/windows/registry"

// desktopProxy reads the Internet Settings of the current user (what the Windows proxy page edits).
// NOTE: written without a Windows machine to test on; it only compiles (GOOS=windows go vet) and the string
// parser (parseWinProxy) is unit-tested.
func desktopProxy() SystemProxy {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return SystemProxy{}
	}
	defer k.Close()
	en, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ := k.GetStringValue("ProxyServer")
	override, _, _ := k.GetStringValue("ProxyOverride")
	pac, _, _ := k.GetStringValue("AutoConfigURL")
	return parseWinProxy(en == 1, server, override, pac)
}
