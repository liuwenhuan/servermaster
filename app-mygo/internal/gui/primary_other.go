//go:build !linux || !(amd64 || arm64)

package gui

// systemPrimary: Windows and macOS have no primary selection, and the middle button does not paste there.
type systemPrimary struct{}

func (systemPrimary) ReadPrimary() (string, bool) { return "", false }
func (systemPrimary) WritePrimary(string)         {}
