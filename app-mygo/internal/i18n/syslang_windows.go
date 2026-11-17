//go:build windows

package i18n

import (
	"syscall"
	"unsafe"
)

var procGetUserPreferredUILanguages = syscall.NewLazyDLL("kernel32.dll").NewProc("GetUserPreferredUILanguages")

// SystemLanguages are the display languages of the Windows user, most preferred first ("zh-CN", "en-US"). Windows
// sets no LANG, so without them a Chinese Windows got the English interface.
func SystemLanguages() []string {
	const muiLanguageName = 0x8
	if procGetUserPreferredUILanguages.Find() != nil {
		return nil
	}
	var num, size uint32
	r, _, _ := procGetUserPreferredUILanguages.Call(muiLanguageName, uintptr(unsafe.Pointer(&num)), 0, uintptr(unsafe.Pointer(&size)))
	if r == 0 || size == 0 || size > 1<<16 {
		return nil
	}
	buf := make([]uint16, size)
	r, _, _ = procGetUserPreferredUILanguages.Call(muiLanguageName, uintptr(unsafe.Pointer(&num)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return nil
	}
	return splitMultiSZ(buf)
}
