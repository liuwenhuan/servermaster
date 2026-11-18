package gui

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The card shows the operating system as a small picture; the full name is the tooltip. A distribution that is not
// known, and a Linux whose release file could not be read, gets the penguin. The marks are drawn here in simple shapes
// (no text, so they look the same on every machine); they stand for the distribution rather than copy its logo.

// OS kinds, the keys of osIcons.
const (
	osUbuntu  = "ubuntu"
	osDebian  = "debian"
	osDeepin  = "deepin"
	osFedora  = "fedora"
	osRedHat  = "rhel"
	osCentOS  = "centos"
	osRocky   = "rocky"
	osAlma    = "alma"
	osAlpine  = "alpine"
	osArch    = "arch"
	osWindows = "windows"
	osLinux   = "linux" // anything else: the penguin
)

// osKind names the picture for a host: from the release file's ID (and name as a fallback when it has none), or the family when the
// release file is missing. IDLike is not used: a derivative (Linux Mint, Rocky's cousins) is not its parent.
func osKind(family, id, name string) string {
	if family == "windows" {
		return osWindows
	}
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "ubuntu":
		return osUbuntu
	case "debian":
		return osDebian
	case "deepin":
		return osDeepin
	case "fedora":
		return osFedora
	case "rhel", "redhat":
		return osRedHat
	case "centos":
		return osCentOS
	case "rocky":
		return osRocky
	case "almalinux", "alma":
		return osAlma
	case "alpine":
		return osAlpine
	case "arch", "archarm":
		return osArch
	case "":
		n := strings.ToLower(name)
		for _, k := range []struct{ word, kind string }{
			{"ubuntu", osUbuntu}, {"debian", osDebian}, {"deepin", osDeepin}, {"fedora", osFedora}, {"red hat", osRedHat},
			{"centos", osCentOS}, {"rocky", osRocky}, {"almalinux", osAlma}, {"alpine", osAlpine}, {"arch linux", osArch},
		} {
			if strings.Contains(n, k.word) {
				return k.kind
			}
		}
	}
	return osLinux
}

// osOf is the kind of a host, from its sysinfo when the monitor has read it.
func osOf(sn monitor.Snapshot, s store.Server) string {
	if sn.Sysinfo != nil {
		return osKind(s.OSFamily, sn.Sysinfo.OS.ID, sn.Sysinfo.OS.Name)
	}
	return osKind(s.OSFamily, "", "")
}

func osSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24">` + body + `</svg>`))
}

// osIcons are the pictures, in their own colors.
var osIcons = map[string]*ui.SVG{
	osUbuntu: osSVG(`<circle cx="12" cy="12" r="11" fill="#E95420"/><circle cx="12" cy="12" r="5" fill="none" stroke="#fff" stroke-width="1.8"/>` +
		`<circle cx="12" cy="6.4" r="2" fill="#fff" stroke="#E95420" stroke-width="1"/><circle cx="7.1" cy="14.8" r="2" fill="#fff" stroke="#E95420" stroke-width="1"/>` +
		`<circle cx="16.9" cy="14.8" r="2" fill="#fff" stroke="#E95420" stroke-width="1"/>`),
	osDebian: osSVG(`<circle cx="12" cy="12" r="11" fill="#C70036"/>` +
		`<path d="M12.5 5.8c-3.4 0-5.7 2.5-5.7 5.7s2.4 5.7 5.5 5.7 5.2-2.3 5.2-4.8c0-2-1.5-3.4-3.4-3.4s-3 1.2-3 2.8" fill="none" stroke="#fff" stroke-width="1.7" stroke-linecap="round"/>`),
	osDeepin: osSVG(`<circle cx="12" cy="12" r="11" fill="#0081FF"/>` +
		`<circle cx="10.6" cy="13" r="3.6" fill="none" stroke="#fff" stroke-width="1.9"/><path d="M14.2 5.5V16.6" stroke="#fff" stroke-width="1.9" stroke-linecap="round"/>`),
	osFedora: osSVG(`<circle cx="12" cy="12" r="11" fill="#3C6EB4"/>` +
		`<path d="M14.8 7.4c-.6-.5-1.3-.7-2.1-.5-1.3.3-1.9 1.4-1.9 2.7V17" fill="none" stroke="#fff" stroke-width="1.9" stroke-linecap="round"/><path d="M8.2 11h6.4" stroke="#fff" stroke-width="1.9" stroke-linecap="round"/>`),
	osRedHat: osSVG(`<circle cx="12" cy="12" r="11" fill="#EE0000"/>` +
		`<path d="M5.5 14.6c0-1.3 1-2 2.3-2.3l1.3-3.4c.5-1.2 1.6-2 2.9-2s2.4.8 2.9 2l1.4 3.5c1.2.3 2.2 1 2.2 2.2 0 2-3.6 3.4-7.5 3.4s-7.5-1.4-7.5-3.4z" fill="#fff"/>` +
		`<path d="M9.2 11.8h5.6" stroke="#EE0000" stroke-width="1.3" stroke-linecap="round"/>`),
	osCentOS: osSVG(`<rect x="2" y="2" width="9.4" height="9.4" rx="1.6" fill="#9CCD2A"/><rect x="12.6" y="2" width="9.4" height="9.4" rx="1.6" fill="#932279"/>` +
		`<rect x="2" y="12.6" width="9.4" height="9.4" rx="1.6" fill="#EFA724"/><rect x="12.6" y="12.6" width="9.4" height="9.4" rx="1.6" fill="#262577"/>`),
	osRocky:  osSVG(`<circle cx="12" cy="12" r="11" fill="#10B981"/><path d="M4.5 16.5 9.3 9l2.7 4 2-2.6 5.5 6.1z" fill="#fff"/>`),
	osAlma:   osSVG(`<circle cx="12" cy="12" r="11" fill="#0F4266"/><path d="M7 17 12 6.5 17 17M9 13.6h6" fill="none" stroke="#fff" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/>`),
	osAlpine: osSVG(`<circle cx="12" cy="12" r="11" fill="#0D597F"/><path d="M3.5 16.5 9 7.5l3 5 2-3 6.5 7z" fill="#fff"/>`),
	osArch:   osSVG(`<circle cx="12" cy="12" r="11" fill="#1793D1"/><path d="M12 4.8 6.6 18.2c2-1.2 3.7-1.5 5.4-1.5s3.4.3 5.4 1.5z" fill="#fff"/>`),
	osWindows: osSVG(`<rect x="3" y="3" width="8.5" height="8.5" rx="1" fill="#2B8CEB"/><rect x="12.5" y="3" width="8.5" height="8.5" rx="1" fill="#2B8CEB"/>` +
		`<rect x="3" y="12.5" width="8.5" height="8.5" rx="1" fill="#2B8CEB"/><rect x="12.5" y="12.5" width="8.5" height="8.5" rx="1" fill="#2B8CEB"/>`),
	osLinux: osSVG(`<ellipse cx="8.2" cy="21.2" rx="3" ry="1.4" fill="#F5B50A"/><ellipse cx="15.8" cy="21.2" rx="3" ry="1.4" fill="#F5B50A"/>` +
		`<ellipse cx="12" cy="13.2" rx="6.6" ry="8.4" fill="#3A4152" stroke="#8D96A8" stroke-width=".8"/><ellipse cx="12" cy="15.4" rx="4" ry="5.6" fill="#fff"/>` +
		`<circle cx="10" cy="8.6" r="1.1" fill="#fff"/><circle cx="14" cy="8.6" r="1.1" fill="#fff"/><circle cx="10.2" cy="8.7" r=".5" fill="#111"/><circle cx="13.8" cy="8.7" r=".5" fill="#111"/>` +
		`<path d="M9.8 10.4h4.4L12 12.6z" fill="#F5B50A"/>`),
}

// osIcon is the picture of an OS kind; the penguin for one without its own.
func osIcon(kind string) *ui.SVG {
	if s, ok := osIcons[kind]; ok {
		return s
	}
	return osIcons[osLinux]
}
