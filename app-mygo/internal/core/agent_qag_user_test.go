package core

import (
	"strings"
	"testing"
	"time"

	"github.com/vpsmaster/app-mygo/internal/agent"
)

// qagUser creates a login user on a container (key login with the dev key); sudo true gives it passwordless sudo.
func qagUser(t *testing.T, h qagHost, name string, sudo bool) {
	t.Helper()
	add := `id ` + name + ` >/dev/null 2>&1 || useradd -m -s /bin/sh ` + name
	if h.name == "alpine" {
		add = `id ` + name + ` >/dev/null 2>&1 || { adduser -D -s /bin/sh ` + name + ` && echo '` + name + `:Qag-pw-1' | chpasswd; }`
	}
	cmd := add + `; H=$(getent passwd ` + name + ` | cut -d: -f6); mkdir -p $H/.ssh && cp /root/.ssh/authorized_keys $H/.ssh/ && chown -R ` + name + ` $H/.ssh && chmod 700 $H/.ssh && chmod 600 $H/.ssh/authorized_keys`
	if sudo {
		cmd += `; mkdir -p /etc/sudoers.d; echo '` + name + ` ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/` + name + `; chmod 440 /etc/sudoers.d/` + name
	} else {
		cmd += `; rm -f /etc/sudoers.d/` + name
	}
	if out, code := qagSSH(t, h.port, "root", cmd); code != 0 {
		t.Fatalf("create user %s: %s", name, out)
	}
	t.Cleanup(func() {
		qagSSH(t, h.port, "root", `rm -f /etc/sudoers.d/`+name+`; userdel -r `+name+` 2>/dev/null || deluser --remove-home `+name+` 2>/dev/null; true`)
	})
}

// TestQagNonRoot: install, read, configure and uninstall as a login user that has (or has not) passwordless sudo.
func TestQagNonRoot(t *testing.T) {
	for _, h := range []qagHost{qagHosts[0], qagHosts[3]} { // debian (dash), alpine (busybox + doas-less sudo)
		h := h
		t.Run(h.name+"/sudo", func(t *testing.T) {
			t.Parallel()
			root, rctx := qagCore(t, h, "")
			qagCronUp(t, h)
			root.AgentUninstall(rctx, []string{h.name}, true)
			qagUser(t, h, "qagu", true)
			c, ctx := qagCore(t, h, "qagu")
			r := qagInstall(t, c, ctx, h.name)
			if !r.OK {
				t.Fatalf("install as a sudo user: %q\n%s", r.Err, r.Log)
			}
			t.Cleanup(func() { root.AgentUninstall(rctx, []string{h.name}, true) })
			st, err := c.AgentSync(ctx, h.name) // the read needs no root
			if err != nil || !st.Installed || st.Scheduler != "cron" {
				t.Fatalf("sync as the user: %+v %v", st, err)
			}
			if out, _ := qagSSH(t, h.port, "qagu", `/usr/local/lib/vpsmaster/agent-read.sh 2>&1 | head -c 200; ls -l /var/lib/vpsmaster/meta`); !strings.Contains(out, "meta") {
				t.Logf("direct read as user: %s", out)
			}
			qagPush(t, c, ctx, h.name, func(cfg *agent.Config) { cfg.SysIntervalS = 120 })
			if conf, _ := qagSSH(t, h.port, "qagu", `grep sys_interval_s /etc/vpsmaster/agent.conf`); !strings.Contains(conf, "=120") {
				t.Errorf("configuration not written by the user's push: %q", conf)
			}
			// the collector ran as root (self-check) and wrote files the user can read
			if own, _ := qagSSH(t, h.port, "qagu", `ls -ld /var/lib/vpsmaster/sys.tsv | tr -s ' ' | cut -d' ' -f1,3`); !strings.HasPrefix(own, "-rw-r--r--") {
				t.Errorf("data file permissions: %q", own)
			}
			if res, err := c.AgentUninstall(ctx, []string{h.name}, true); err != nil || !res[0].OK {
				t.Errorf("uninstall as the user: %v %+v", err, res)
			}
		})
	}
	t.Run("ubuntu/no-sudo", func(t *testing.T) {
		h := qagHosts[1]
		qagCore(t, h, "") // skip when the fleet is not there
		qagUser(t, h, "qagn", false)
		c, ctx := qagCore(t, h, "qagn")
		start := time.Now()
		r := qagInstall(t, c, ctx, h.name)
		t.Logf("install without sudo rights: ok=%v err=%q (%v)\n%s", r.OK, r.Err, time.Since(start), r.Log)
		if r.OK || r.Err == "" {
			t.Fatalf("an install without root must fail with a reason: %+v", r)
		}
		if time.Since(start) > 30*time.Second {
			t.Errorf("failing took %v", time.Since(start))
		}
		if st, _ := c.AgentSync(ctx, h.name); st.Installed {
			t.Errorf("state: %+v", st)
		}
	})
}
