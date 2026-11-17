package core

import (
	"strings"
	"testing"
)

// A /run/vpsmaster left behind (tmpfs state of an earlier run) while /var/lib/vpsmaster is gone must not make the
// install's self-check fail: the first run after an install has to write a first sample.
func TestQagInstallWithStaleRunState(t *testing.T) {
	h := qagHosts[1]
	c, ctx := qagCore(t, h, "")
	qagCronUp(t, h)
	t.Cleanup(func() { c.AgentUninstall(ctx, []string{h.name}, true) })
	if r := qagInstall(t, c, ctx, h.name); !r.OK {
		t.Fatalf("first install: %s", r.Err)
	}
	qagSSH(t, h.port, "root", `rm -rf /var/lib/vpsmaster /usr/local/lib/vpsmaster /etc/vpsmaster /etc/cron.d/vpsmaster-agent`) // /run/vpsmaster stays
	r := qagInstall(t, c, ctx, h.name)
	if !r.OK {
		t.Fatalf("install over a stale /run state: %q\n%s", r.Err, strings.TrimSpace(r.Log))
	}
}
