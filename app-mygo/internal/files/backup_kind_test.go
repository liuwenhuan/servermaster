package files

import "testing"

func TestDetectKindBackupByContent(t *testing.T) {
	sealed := append([]byte("VPSMCFG1"), make([]byte, 64)...)
	for i := 8; i < len(sealed); i++ {
		sealed[i] = byte(i * 7)
	}
	plain := []byte(`{"version":3,"exported_at":"x","groups":["a"],"servers":[{"alias":"h"}]}`)
	names := []string{"x.vpsm", "x", "x.bin", "x.txt", "x.json", "x.vpsm.txt", "servers.json", "hosts.csv", "主机.csv", "config", "x.log", "x.yaml"}
	for _, n := range names {
		if k := DetectKind(n, sealed); k != KindBackup {
			t.Errorf("sealed %q = %v", n, k)
		}
		if k := DetectKind(n, plain); k != KindBackup {
			t.Errorf("plain %q = %v", n, k)
		}
	}
	if k := DetectKind("a.json", []byte(`{"servers":[1]}`)); k == KindBackup {
		t.Error("an object without version/groups is not a backup")
	}
	if k := DetectKind("a.json", []byte(`[{"version":1,"servers":2,"groups":3}]`)); k == KindBackup {
		t.Error("an array is not a backup")
	}
}
