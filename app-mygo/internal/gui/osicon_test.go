package gui

import (
	"testing"

	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func TestOSKind(t *testing.T) {
	cases := []struct {
		family, id, name, want string
	}{
		{"linux", "ubuntu", "Ubuntu 24.04", osUbuntu},
		{"linux", "Debian", "", osDebian},
		{"linux", "deepin", "Deepin 23", osDeepin},
		{"linux", "fedora", "", osFedora},
		{"linux", "rhel", "Red Hat Enterprise Linux 9", osRedHat},
		{"linux", "centos", "", osCentOS},
		{"linux", "rocky", "", osRocky},
		{"linux", "almalinux", "", osAlma},
		{"linux", "alpine", "", osAlpine},
		{"linux", "arch", "", osArch},
		{"windows", "", "", osWindows},
		{"windows", "ubuntu", "", osWindows},
		// the name is only a fallback when the release file has no ID
		{"linux", "", "Deepin 20", osDeepin},
		{"linux", "", "Debian GNU/Linux 12", osDebian},
		{"linux", "", "Ubuntu 22.04.4 LTS", osUbuntu},
		{"linux", "", "Red Hat Enterprise Linux", osRedHat},
		// unknown, derivatives and missing info get the penguin
		{"linux", "linuxmint", "Linux Mint", osLinux},
		{"linux", "ol", "Oracle Linux", osLinux},
		{"linux", "", "", osLinux},
		{"", "", "", osLinux},
	}
	for _, c := range cases {
		if got := osKind(c.family, c.id, c.name); got != c.want {
			t.Errorf("osKind(%q,%q,%q) = %q, want %q", c.family, c.id, c.name, got, c.want)
		}
	}
}

func TestOSOfUsesSysinfo(t *testing.T) {
	var si remote.Sysinfo
	si.OS.ID = "deepin"
	if got := osOf(monitor.Snapshot{Sysinfo: &si}, store.Server{OSFamily: "linux"}); got != osDeepin {
		t.Errorf("with sysinfo: %q", got)
	}
	if got := osOf(monitor.Snapshot{}, store.Server{OSFamily: "linux"}); got != osLinux {
		t.Errorf("without sysinfo a Linux is the penguin: %q", got)
	}
	if got := osOf(monitor.Snapshot{}, store.Server{OSFamily: "windows"}); got != osWindows {
		t.Errorf("without sysinfo a Windows host: %q", got)
	}
}

// Every kind has a picture of its own, and an unknown kind falls back to the penguin.
func TestOSIconEveryKind(t *testing.T) {
	for _, k := range []string{osUbuntu, osDebian, osDeepin, osFedora, osRedHat, osCentOS, osRocky, osAlma, osAlpine, osArch, osWindows, osLinux} {
		if osIcons[k] == nil {
			t.Errorf("no picture for %s", k)
		}
	}
	if osIcon("nonsense") != osIcons[osLinux] {
		t.Error("an unknown kind should show the penguin")
	}
}
