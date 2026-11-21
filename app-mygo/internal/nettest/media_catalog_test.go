package nettest

import (
	"strings"
	"testing"
)

func TestMediaCatalogOmitsBilibiliHMT(t *testing.T) {
	rules, err := selectRules(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.ID == "bilibili-hmt" {
			t.Fatal("the streaming test still includes Bilibili HK/MO/TW")
		}
	}
	if script := BuildMediaScript(rules, 4); strings.Contains(script, "api.bilibili.com") {
		t.Fatal("the test script still requests the Bilibili API")
	}
	// All other probes remain available.
	if len(rules) != 16 {
		t.Fatalf("got %d probes, want the 16 remaining probes", len(rules))
	}
}
