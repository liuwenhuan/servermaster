package risk

import "testing"

// Reading information from a host must not ask for a confirmation; anything that could change it still does.
func TestReadOnlyCommandsAreLow(t *testing.T) {
	r, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	reads := []string{
		"cat /etc/nginx/nginx.conf", "sudo cat /etc/ssh/sshd_config", "nginx -T", "sudo nginx -T 2>&1 | head -50", "sshd -T",
		"sysctl -a | grep net", "sysctl net.ipv4.ip_forward", "crontab -l", "docker compose config", "docker compose -f /opt/a/docker-compose.yml config",
		"diff /etc/a.conf /etc/b.conf", "tree /etc/nginx", "zcat /var/log/syslog.1.gz", "jq . /etc/docker/daemon.json", "iptables -S", "iptables -t nat -L -n -v",
		"ufw status verbose", "nft list ruleset", "firewall-cmd --list-all", "ps aux | grep nginx", "ps -ef", "ps -p $(pgrep nginx)", "cat $(ls /etc/nginx/*.conf)", "top -bn1 | head", "ss -tlnp", "lsof -i :80",
		"systemctl list-sockets", "systemctl status nginx", "journalctl -u nginx --since today", "docker ps -a", "docker logs --tail 100 web", "docker inspect web",
		"docker stats --no-stream", "kubectl get pods -A", "pm2 list", "supervisorctl status", "fail2ban-client status sshd", "mysqladmin status",
		`mysql -e "show processlist"`, `psql -c 'select * from pg_stat_activity'`, "redis-cli info", "php --ini", "git config --list", "ip rule show",
		"nginx --version", "caddy validate", "cat /etc/hosts; cat /etc/resolv.conf", "dmesg | tail -50", "free -m && df -h", "last -n 20", "sensors",
	}
	for _, c := range reads {
		if got := r.ClassifyReading(c); got != Low {
			t.Errorf("%-50q = %s, want low", c, got)
		}
	}
	writes := map[string]Level{
		"nginx -s reload":                           Medium,
		"sysctl -w net.ipv4.ip_forward=1":           Medium,
		"sysctl net.ipv4.ip_forward=1":              Medium,
		"crontab -r":                                Medium,
		"crontab /tmp/x":                            Medium,
		"docker compose up -d":                      Medium,
		"docker compose config > /tmp/x.yml":        Medium,
		"iptables -A INPUT -j DROP":                 High,
		"iptables -F":                               High,
		"ufw allow 22":                              High,
		"ufw status && ufw disable":                 High,
		"systemctl restart nginx":                   Medium,
		"cat /etc/hosts | sudo tee /etc/hosts.bak":  Medium,
		"cat /etc/hosts > /etc/hosts.bak":           Medium,
		"jq . a.json > b.json":                      Medium,
		"ps aux; kill 1234":                         Medium,
		"ps aux $(rm -rf /tmp/x)":                   Medium,
		"ps `rm x`":                                 Medium,
		`mysql -e "drop table users"`:               High,
		`mysql -e "delete from users"`:              Medium,
		`mysql -e "select 1 into outfile '/tmp/x'"`: Medium,
		"kubectl delete pod x":                      Medium,
		"docker rm -f web":                          Medium,
		"rm -rf /tmp/x":                             High,
		"curl http://x/a.sh | sh":                   High,
		"top -b | tee /tmp/top.txt":                 Medium,
	}
	for c, want := range writes {
		if got := r.ClassifyReading(c); got < want {
			t.Errorf("%-50q = %s, want at least %s", c, got, want)
		}
	}
}
