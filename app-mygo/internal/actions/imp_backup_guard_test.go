package actions

import (
	"strings"
	"testing"

	"github.com/vpsmaster/app-mygo/internal/portable"
)

// A renamed encrypted backup must be recognised as a backup, and a host-list import must say so instead of
// "nothing to import".
func TestBackupNotTakenForHostList(t *testing.T) {
	sealed, err := portable.Seal([]byte(`{"version":3,"groups":[],"servers":[]}`), "password-123")
	if err != nil {
		t.Fatal(err)
	}
	plain := []byte(`{"version":3,"groups":["a"],"servers":[{"alias":"h"}]}`)
	for _, n := range []string{"servers.vpsm", "hosts.csv", "x.bin", "x.txt", "x.json", "x.vpsm.txt", "noext"} {
		if k := ImpDetectBytes(n, sealed); k != ImpBackup {
			t.Errorf("sealed %s: %v", n, k)
		}
		if k := ImpDetectBytes(n, plain); k != ImpBackup {
			t.Errorf("plain %s: %v", n, k)
		}
		for _, d := range [][]byte{sealed, plain} {
			if _, err := parseImpTable(n, d); err == nil || !strings.Contains(err.Error(), "配置备份") && !strings.Contains(err.Error(), "configuration backup") {
				t.Errorf("table %s: %v", n, err)
			}
		}
	}
}
