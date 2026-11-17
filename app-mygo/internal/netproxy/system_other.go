//go:build !linux && !darwin && !windows

package netproxy

// desktopProxy: no desktop setting is read on this system, only the environment.
func desktopProxy() SystemProxy { return SystemProxy{} }
