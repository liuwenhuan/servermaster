package risk

import (
	"regexp"
	"strings"
)

// Reading a host's configuration changes nothing, so it should not ask for a confirmation. The shared rules
// (shared/rules/risk.yaml) rate many such readers medium for want of a pattern (nginx -T, sshd -T, sysctl,
// crontab -l, docker compose config, iptables -S, diff, tree, jq ...). ReadOnly recognises them.
//
// It is deliberately strict: every segment of the command must be one of these readers (after the same
// prefix stripping as Classify), nothing may be redirected to a file, and no command substitution is allowed.
// Anything else keeps the rating the shared rules give it.
// veto: words that turn a reader into a writer; a segment approved only by the lists above must not carry one.
var vetoRx = regexp.MustCompile(`(?i)(^|\s)(--?(vacuum-\w+|rotate|flush|sync|setup-keys|kill|K|set\S*|add\S*|del\S*|delete|remove|replace|terminate\S*|enable|disable|start|stop|restart|reload|reboot|create|apply|install|upgrade|exec|run|write|save|restore|load|drain|cordon|scale|patch|edit|label|annotate|rollout|expose|attach|push|pull|prune|rm|unset|eval|o\s*\S*\.(sql|txt|log)))(\s|=|$)|\b(set-\S+|add|del|delete|flush|replace|change|terminate-\S+|kill-\S+|reset|clear|drop|insert|update|alter|truncate|grant|revoke|restart|reload|stop|start)\b`)

var substRx = regexp.MustCompile("\\$\\(([^()`]*)\\)|`([^`$()]*)`")

var intoFileRx = regexp.MustCompile(`(?i)\binto\s+(outfile|dumpfile)\b`)

var readOnlyRx = func() []*regexp.Regexp {
	pats := []string{
		// text viewers and comparers the shared "low" list lacks
		`^(zcat|bzcat|xzcat|zless|diff|cmp|comm|strings|xxd|hexdump|od|nl|tac|rev|fold|fmt|expand|unexpand|paste|join|tree|jq|yq|bat|batcat|basename|dirname|sha1sum|sha512sum|cksum|b2sum|numfmt|seq|yes\s+--version)\b`,
		// config checkers that parse and report without applying
		`^(nginx\s+(-[tTqV]+|-c\s+\S+\s+-[tT])|apachectl\s+(-t|-S|-M|-V|configtest)|apache2ctl\s+(-t|-S|-M|-V|configtest)|httpd\s+(-t|-S|-M|-V)|sshd\s+-[tTV]+|haproxy\s+-c\b|named-checkconf|named-checkzone|visudo\s+-c|php-fpm\S*\s+-[tT]|php\s+(-i|--ini|-m|-v)|caddy\s+(validate|adapt|version)|postfix\s+check|postconf(\s+-[nhd]+)*(\s+\w+)*|exim4?\s+-bP|dovecot\s+-n|squid\s+-k\s+parse|unbound-checkconf|nft\s+-c\b)`,
		`^sysctl\s+(-a|-A|-N|-n|--all|--names)(\s+[\w.\-/]+)*\s*$`,
		`^sysctl\s+[\w.\-/]+\s*$`,
		`^crontab\s+(-u\s+\S+\s+)?-l\s*$`,
		`^docker(\s+-\S+(\s+\S+)?)*\s+compose(\s+(-f|--file|-p|--project-name|--env-file)\s+\S+)*\s+(config|ps|ls|version)\b`,
		`^docker\s+(info|version|context\s+ls|network\s+(ls|inspect)|volume\s+(ls|inspect)|image\s+(ls|inspect)|container\s+(ls|inspect))\b`,
		// firewall: listing only
		`^(iptables|ip6tables)\s+(-t\s+\w+\s+)?(-L|-S|--list|--list-rules)(\s+(-[nvx]+|--line-numbers|[A-Za-z_][\w-]*))*\s*$`,
		`^(iptables|ip6tables)-save\s*$`,
		`^nft\s+list\s+\w+(\s+\S+){0,3}\s*$`,
		`^ufw\s+(status(\s+(verbose|numbered))?|show\s+\w+)\s*$`,
		`^firewall-cmd\s+(--permanent\s+)?--(list-\S+|get-\S+|state|query-\S+|info-\S+)(\s+--zone=\S+)?\s*$`,
		// system configuration, report only
		`^(timedatectl\s+(status|show|list-timezones)|hostnamectl(\s+status)?|localectl\s+status|loginctl\s+(list-\w+|show-\w+|status)|resolvectl\s+(status|dns|domain)|networkctl\s+(list|status)|systemd-analyze\s+(verify|cat-config|blame|time|security)|nmcli\s+(-\S+\s+)*(general|connection|device|radio)\s+(status|show)|bridge\s+(link|fdb|vlan)\s+show|getconf|locale(\s+-a)?|ulimit\s+-\w+|sestatus|getenforce|aa-status|apparmor_status)\b`,
		`^(lsmod|modinfo|lsattr|getfacl|getcap|namei|pwdx|lsns|lslogins|lsipc|lsirq|ipcs|sensors|dmidecode|hdparm\s+-[iI]|smartctl\s+(-[aHixc]|--info|--health|--all)|nvidia-smi|ethtool\s+(-[iSgkc]\s+)?\w+|ip\s+(-\w+\s+)*(rule|maddr|netns)(\s+(show|list))?|bridge)\b`,
		`^(git\s+(config\s+(--list|-l|--get\S*|--show-origin)|status|log|diff|show|remote\s+-v|branch|tag\s+-l|ls-files)|openssl\s+(x509|verify|crl)\b[^|;&>]*)\b`,
		`^(crontab\s+-l|atq|at\s+-l)\b`,
		// processes, ports, service and runtime state
		`^(systemctl\s+(--\S+\s+)*(list-sockets|list-dependencies|list-jobs|list-machines|get-default|show-environment)|journalctl|loginctl|coredumpctl\s+(list|info)|busctl\s+(list|status|tree)|machinectl\s+(list|status|show))\b`,
		`^(ps|pgrep|pidof|pstree|top|htop|atop|iotop|iftop|nethogs|ss|netstat|lsof|nmap\s+-(sn|sL)|arp|route|iwconfig|iw\s+dev|brctl\s+show|bridge\s+\w+\s+show|tc\s+(-\w+\s+)*(qdisc|class|filter)\s+show|conntrack\s+-[LC]|ipset\s+(list|save)|wg(\s+show)?|resolvectl|vmstat|iostat|mpstat|pidstat|sar|free|uptime|w|who|whoami|last|lastb|lastlog|id|groups|users|finger|dmesg|lsb_release|arch|nproc|tty|stty\s+-a|df|du|ncdu|lsblk|findmnt|mount\\s*$|swapon\s+(--show|-s)|blkid|pvs|vgs|lvs|pvdisplay|vgdisplay|lvdisplay|mdadm\s+(--detail|-D|--examine|-E)|zpool\s+(status|list|get)|zfs\s+(list|get)|btrfs\s+(filesystem\s+(show|df|usage)|subvolume\s+list|device\s+stats)|cat|exportfs\s+-v|showmount|rpcinfo|nfsstat|ntpq|chronyc\s+(tracking|sources|sourcestats|activity)|timedatectl|hwclock\s+(-r|--show)|date|cal|env|printenv|set|alias|history|jobs)\b`,
		`^(pm2\s+(list|ls|status|jlist|prettylist|logs|describe|show|monit|info)|supervisorctl\s+(status|avail|version)|fail2ban-client\s+(status|get|ping|version)|rabbitmqctl\s+(status|list_\w+|cluster_status|environment)|mysqladmin\s+(-\S+\s+)*(status|processlist|variables|extended-status|ping|version)|pg_isready|pg_lsclusters|supervisord\s+--version|nginx\s+-v|ansible\s+--version|kubectl\s+(get|describe|logs|top|version|config\s+view|api-resources|cluster-info)|helm\s+(list|ls|status|get|history|version|show)|crictl\s+(ps|images|info|logs|inspect\w*|stats|version)|podman\s+(ps|images|logs|inspect|top|stats|info|version|port|network\s+(ls|inspect)|volume\s+(ls|inspect))|docker\s+(top|port|diff|history|events\s+--until\S*|system\s+(df|info)|stats|ps|images|logs|inspect|info|version|compose\s+(ps|logs|top|images)))\b`,
		`^\S+\s+(--version|-V|--help|-h|version)\s*$`,
		// SQL that only reads
		`(?i)^(mysql|mariadb|psql|sqlite3|clickhouse-client|mongosh?)\b[^;|&>]*\s(-e|-c|--execute|--command|--eval|--query)\s+(?:"\s*(show|select|explain|describe|desc|\\d|\\l|db\.\w+\.(find|count|stats)|\.tables|\.schema)\b[^"]*"|'\s*(show|select|explain|describe|desc|\\d|\\l|db\.\w+\.(find|count|stats)|\.tables|\.schema)\b[^']*')\s*$`,
		`^(mysql|mariadb)\s+(-\S+\s+)*(--version|-V)\b`,
		`^(redis-cli)\s+(-\S+\s+(\S+\s+)?)*(config\s+get|info|ping|dbsize|--version)\b`,
		`^(psql)\s+(--version|-V)\b`,
	}
	out := make([]*regexp.Regexp, len(pats))
	for i, p := range pats {
		out[i] = regexp.MustCompile(p)
	}
	return out
}()

// ReadOnly reports whether cmd only reads: each of its segments is a viewer from the shared "low" rules or
// one of the readers above, and it writes no file and substitutes no command. Segments are cut and stripped
// exactly as Classify does.
func (r *Rules) ReadOnly(cmd string) bool {
	if strings.TrimSpace(cmd) == "" {
		return false
	}
	// A command substitution runs as well: it must itself only read, and is then replaced by a placeholder word.
	// Process substitution and anything left over (nesting, odd quoting) is not judged here.
	for i := 0; i < 4; i++ {
		loc := substRx.FindStringSubmatchIndex(cmd)
		if loc == nil {
			break
		}
		var inner string
		if loc[2] >= 0 {
			inner = cmd[loc[2]:loc[3]]
		} else {
			inner = cmd[loc[4]:loc[5]]
		}
		if !r.ReadOnly(inner) {
			return false
		}
		cmd = cmd[:loc[0]] + "x" + cmd[loc[1]:]
	}
	if strings.Contains(cmd, "`") || strings.Contains(cmd, "$(") || strings.Contains(cmd, "<(") || strings.Contains(cmd, ">(") {
		return false
	}
	if intoFileRx.MatchString(cmd) {
		return false
	}
	if r.Classify(cmd) == Low {
		return true
	}
	segs := 0
	for _, seg := range splitRx.Split(cmd, -1) {
		seg = strings.TrimSpace(seg)
		for {
			loc := prefixRx.FindStringIndex(seg)
			if loc == nil {
				break
			}
			seg = strings.TrimLeft(seg[loc[1]:], " \t")
		}
		switch seg {
		case "":
			continue
		}
		segs++
		if r.segment(seg) == Low {
			continue
		}
		ok := false
		for _, rx := range readOnlyRx {
			if rx.MatchString(seg) {
				ok = true
				break
			}
		}
		if !ok || vetoRx.MatchString(seg) {
			return false
		}
		// redirects to a file write it (the shared rules only look at Low segments for this)
		for _, m := range redirectRx.FindAllStringSubmatch(seg, -1) {
			if t := m[1]; t != "/dev/null" && !strings.HasPrefix(t, "&") {
				return false
			}
		}
	}
	return segs > 0
}

// ClassifyReading is Classify, except that a command which only reads is Low. A command substitution that is
// not itself read-only is rated too (the shared rules look only at the outer command): the result is at least
// the rating of what it runs, and at least medium when it cannot be taken apart.
func (r *Rules) ClassifyReading(cmd string) Level {
	if r.ReadOnly(cmd) {
		return Low
	}
	lvl := r.Classify(cmd)
	rest := cmd
	for i := 0; i < 4; i++ {
		loc := substRx.FindStringSubmatchIndex(rest)
		if loc == nil {
			break
		}
		var inner string
		if loc[2] >= 0 {
			inner = rest[loc[2]:loc[3]]
		} else {
			inner = rest[loc[4]:loc[5]]
		}
		lvl = max(lvl, r.ClassifyReading(inner))
		rest = rest[:loc[0]] + "x" + rest[loc[1]:]
	}
	if strings.Contains(rest, "`") || strings.Contains(rest, "$(") || strings.Contains(rest, "<(") || strings.Contains(rest, ">(") {
		lvl = max(lvl, Medium)
	}
	return lvl
}
