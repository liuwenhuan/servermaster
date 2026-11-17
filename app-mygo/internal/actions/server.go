package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
	"github.com/vpsmaster/app-mygo/internal/store"
)

func init() { register(serverActions) }

var authTypes = []string{"password", "key", "agent"}

// serverFieldParams are the fields a server is made of; add requires alias and host, update takes any of them.
func serverFieldParams(forAdd bool) []Param {
	return []Param{
		{Name: "host", Type: String, Desc: "Host name or IP address to connect to.", Required: forAdd},
		{Name: "port", Type: Int, Desc: "SSH port, 1-65535.", Default: 22},
		{Name: "username", Type: String, Desc: "Login user.", Default: "root"},
		{Name: "auth_type", Type: Enum, Enum: authTypes, Desc: "How to log in: password, key (private key file) or agent (ssh-agent). Default: key when key_path is given, else password."},
		{Name: "password", Type: Secret, Desc: "Login password; goes to the system keychain only. Omit to keep the stored one."},
		{Name: "key_path", Type: String, Desc: "Path of the private key file (auth_type key)."},
		{Name: "passphrase", Type: Secret, Desc: "Passphrase of the private key; goes to the keychain only. Omit to keep the stored one."},
		{Name: "group", Type: String, Desc: "Group name (created when new); empty string means no group."},
		{Name: "provider", Type: String, Desc: "Hosting provider name."},
		{Name: "country", Type: String, Desc: "Country of the server."},
		{Name: "city", Type: String, Desc: "City of the server."},
		{Name: "note", Type: String, Desc: "Free note."},
		{Name: "tags", Type: Strings, Desc: "Tags; replaces the existing tags."},
		{Name: "jump", Type: String, Desc: "Alias of another server used as SSH jump host; empty string means connect directly. Excludes proxy."},
		{Name: "proxy", Type: String, Desc: "Name of an SSH proxy (see proxy.list; only proxies marked for SSH) the connection goes through; empty string means no proxy. Excludes jump."},
	}
}

func serverActions() []Action {
	return []Action{
		{
			Domain: "server", Op: "list",
			Summary: "List the servers with alias, group, address, login user, auth type, provider, location, tags, note, OS and online status. Never returns credentials.",
			Params:  []Param{{Name: "group", Type: String, Desc: "Only the servers of this group (use the group name; empty string for ungrouped)."}},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return i18n.Tr("列出服务器")
			},
			Run: runServerList,
		},
		{
			Domain: "server", Op: "get",
			Summary: "Show one server by alias: the same fields as list plus whether a credential is stored. Never returns credentials.",
			Params:  []Param{{Name: "alias", Type: String, Desc: "Alias of the server.", Required: true}},
			Risk:    risk.Low,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("查看服务器「%s」"), a.Str("alias"))
			},
			Run: runServerGet,
		},
		{
			Domain: "server", Op: "add",
			Summary: "Add a server. alias and host are required; the password or key passphrase is stored in the system keychain and never shown again.",
			Params:  append(append([]Param{{Name: "alias", Type: String, Desc: "Unique display name of the server; later calls refer to it.", Required: true}}, serverFieldParams(true)...), impKeyFileParam()),
			Risk:    risk.Medium,
			Describe: func(a Args) string {
				s := fmt.Sprintf(i18n.Tr("添加服务器「%s」（%s）"), a.Str("alias"), a.Str("host"))
				if a.Has("password") || a.Has("passphrase") || a.Has("key_file") {
					s += i18n.Tr("，并把凭据存入钥匙串")
				}
				if p := a.Str("proxy"); p != "" {
					s += fmt.Sprintf(i18n.Tr("，连接经代理「%s」"), p)
				}
				return s
			},
			Prepare: impKeyPrepare,
			Covers:  []string{"SaveServer"},
			Run:     runServerAdd,
		},
		{
			Domain: "server", Op: "update",
			Summary: "Change a server found by alias. Only the given fields change; the stored password or passphrase stays unless a new one is given. new_alias renames it.",
			Params: append([]Param{
				{Name: "alias", Type: String, Desc: "Alias of the server to change.", Required: true},
				{Name: "new_alias", Type: String, Desc: "New alias."},
			}, append(serverFieldParams(false), impKeyFileParam())...),
			Risk:    risk.Medium,
			Prepare: impKeyPrepareUpdate,
			RiskOf: func(a Args) risk.Level {
				if a.Has("password") || a.Has("passphrase") || a.Has("key_file") {
					return risk.High // changing credentials
				}
				return risk.Medium
			},
			Describe: func(a Args) string {
				var parts []string
				for _, p := range serverFieldParams(false) {
					if a.Has(p.Name) && p.Type != Secret {
						parts = append(parts, p.Name)
					}
				}
				if a.Has("new_alias") {
					parts = append(parts, "new_alias")
				}
				if a.Has("password") || a.Has("passphrase") {
					parts = append(parts, i18n.Tr("凭据"))
				}
				if a.Has("key_file") {
					parts = append(parts, i18n.Tr("替换私钥（存入钥匙串）"))
				}
				return fmt.Sprintf(i18n.Tr("修改服务器「%s」：%s"), a.Str("alias"), strings.Join(parts, "、"))
			},
			Covers: []string{"SaveServer"},
			Run:    runServerUpdate,
		},
		{
			Domain: "server", Op: "delete",
			Summary: "Delete a server with its monitoring data, billing and stored credentials. Irreversible. confirm_alias must repeat the alias.",
			Params: []Param{
				{Name: "alias", Type: String, Desc: "Alias of the server to delete.", Required: true},
				{Name: "confirm_alias", Type: String, Desc: "The alias again, to confirm.", Required: true},
			},
			Risk: risk.High,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("删除服务器「%s」及其所有数据和凭据（不可恢复）"), a.Str("alias"))
			},
			Covers: []string{"DeleteServer"},
			Run:    runServerDelete,
		},
		{
			Domain: "server", Op: "move",
			Summary: "Change the display order of a server inside its group: position 1 is first.",
			Params: []Param{
				{Name: "alias", Type: String, Desc: "Alias of the server.", Required: true},
				{Name: "position", Type: Int, Desc: "New place in its group, counting from 1; a number past the end means last.", Required: true},
			},
			Risk: risk.Medium,
			Describe: func(a Args) string {
				return fmt.Sprintf(i18n.Tr("把服务器「%s」移到所在分组的第 %d 位"), a.Str("alias"), a.Int("position"))
			},
			Covers: []string{"ReorderServers"},
			Run:    runServerMove,
		},
		{
			Domain: "server", Op: "probe",
			Summary: "Test an SSH connection without saving anything: with alias it uses the stored settings and credentials (given fields override them); without alias host is required. Reports reachable, error, detected OS and host key state.",
			Params: append([]Param{{Name: "alias", Type: String, Desc: "Alias of a stored server to test; omit to test the given host."}},
				serverFieldParams(false)[:7]...),
			Risk: risk.Low,
			Describe: func(a Args) string {
				if a.Str("alias") != "" {
					return fmt.Sprintf(i18n.Tr("测试连接服务器「%s」"), a.Str("alias"))
				}
				return fmt.Sprintf(i18n.Tr("测试连接 %s"), a.Str("host"))
			},
			Covers: []string{"Probe"},
			Run:    runServerProbe,
		},
	}
}

// ---- helpers ----

func reloadHost(ctx context.Context, e *Env) {
	if e.Host != nil {
		_ = e.Host.Reload(ctx)
	}
}

// findServer resolves a server by alias (an id is accepted too, and a case-insensitive alias when unambiguous).
func findServer(ctx context.Context, e *Env, alias string) (store.Server, []store.Server, error) {
	list, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return store.Server{}, nil, err
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return store.Server{}, list, errors.New(i18n.Tr("请填写服务器别名"))
	}
	for _, s := range list {
		if s.Alias == alias {
			return s, list, nil
		}
	}
	for _, s := range list {
		if s.ID == alias {
			return s, list, nil
		}
	}
	var hit []store.Server
	for _, s := range list {
		if strings.EqualFold(s.Alias, alias) {
			hit = append(hit, s)
		}
	}
	if len(hit) == 1 {
		return hit[0], list, nil
	}
	return store.Server{}, list, fmt.Errorf(i18n.Tr("没有别名为「%s」的服务器"), alias)
}

func groupDisplay(g string) string {
	if g == "" {
		return core.Ungrouped
	}
	return g
}

// serverInfo is a server as the actions show it: no credentials.
func serverInfo(e *Env, s store.Server, all []store.Server) map[string]any {
	m := map[string]any{
		"alias": s.Alias, "id": s.ID, "group": s.Group, "host": s.Host, "port": s.Port, "username": s.Username,
		"auth_type": s.AuthType, "provider": s.Provider, "country": s.Country, "city": s.City,
		"tags": nonNil(s.Tags), "note": s.Note, "os": s.OSFamily, "status": "unknown",
	}
	if snap, ok := e.Core.Monitor.Snapshot(s.ID); ok {
		m["status"] = string(snap.Status)
		if snap.Sysinfo != nil && snap.Sysinfo.OS.Name != "" {
			m["os"] = snap.Sysinfo.OS.Name
		}
	}
	if name, missing := serverProxyName(e.Core.ProxyConfig(), s.ProxyID); name != "" {
		m["proxy"] = name
	} else if missing {
		m["proxy_missing"] = true // the proxy was deleted: the server connects directly
	}
	if s.JumpID != "" {
		for _, j := range all {
			if j.ID == s.JumpID {
				m["jump"] = j.Alias
			}
		}
	}
	return m
}

func nonNil(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

func cleanTags(in []string) []string {
	out := []string{}
	for _, t := range in {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// applyServerFields copies the given fields onto sv (partial update) and validates the result. all is the current
// server list, for the alias and jump checks.
func applyServerFields(sv *store.Server, a Args, all []store.Server) error {
	if a.Has("new_alias") {
		sv.Alias = strings.TrimSpace(a.Str("new_alias"))
	} else if a.Has("alias") && sv.ID == "" {
		sv.Alias = strings.TrimSpace(a.Str("alias"))
	}
	set := func(name string, dst *string) {
		if a.Has(name) {
			*dst = strings.TrimSpace(a.Str(name))
		}
	}
	set("host", &sv.Host)
	set("username", &sv.Username)
	set("key_path", &sv.KeyPath)
	set("provider", &sv.Provider)
	set("country", &sv.Country)
	set("city", &sv.City)
	if a.Has("note") {
		sv.Note = a.Str("note")
	}
	if a.Has("group") {
		g := strings.TrimSpace(a.Str("group"))
		if g == core.Ungrouped {
			g = ""
		}
		sv.Group = g
	}
	if a.Has("port") {
		sv.Port = a.Int("port")
	}
	if a.Has("tags") {
		sv.Tags = cleanTags(a.Strings("tags"))
	}
	if a.Has("auth_type") {
		sv.AuthType = a.Str("auth_type")
	}
	if a.Has("jump") {
		sv.JumpID = ""
		if j := strings.TrimSpace(a.Str("jump")); j != "" {
			var found bool
			for _, o := range all {
				if o.Alias == j || o.ID == j {
					if o.ID == sv.ID {
						return errors.New(i18n.Tr("服务器不能以自己作为跳板机"))
					}
					sv.JumpID, found = o.ID, true
					break
				}
			}
			if !found {
				return fmt.Errorf(i18n.Tr("没有别名为「%s」的服务器"), j)
			}
		}
	}
	// defaults and validation
	if sv.Username == "" {
		sv.Username = "root"
	}
	if sv.Port == 0 {
		sv.Port = 22
	}
	if sv.AuthType == "" {
		sv.AuthType = "password"
		if sv.KeyPath != "" {
			sv.AuthType = "key"
		}
	}
	switch {
	case sv.Alias == "" || sv.Host == "":
		return errors.New(i18n.Tr("名称和主机不能为空"))
	case sv.Port < 1 || sv.Port > 65535:
		return errors.New(i18n.Tr("端口须在 1-65535 之间"))
	case !slices.Contains(authTypes, sv.AuthType):
		return fmt.Errorf(i18n.Tr("认证方式须为 %s"), strings.Join(authTypes, "/"))
	case sv.AuthType == "key" && sv.KeyPath == "":
		return errors.New(i18n.Tr("密钥认证需要填写密钥文件路径"))
	}
	for _, o := range all {
		if o.ID != sv.ID && o.Alias == sv.Alias {
			return fmt.Errorf(i18n.Tr("已有别名为「%s」的服务器"), sv.Alias)
		}
	}
	return nil
}

func credsOf(a Args) core.Credentials {
	return core.Credentials{Password: a.Str("password"), Passphrase: a.Str("passphrase")}
}

// ---- actions ----

func runServerList(ctx context.Context, e *Env, a Args) (Result, error) {
	list, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return Result{}, err
	}
	out := []map[string]any{}
	for _, s := range list {
		if a.Has("group") {
			g := strings.TrimSpace(a.Str("group"))
			if g == core.Ungrouped {
				g = ""
			}
			if s.Group != g {
				continue
			}
		}
		out = append(out, serverInfo(e, s, list))
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("共 %d 台服务器"), len(out)), Data: out}, nil
}

func runServerGet(ctx context.Context, e *Env, a Args) (Result, error) {
	s, list, err := findServer(ctx, e, a.Str("alias"))
	if err != nil {
		return Result{}, err
	}
	m := serverInfo(e, s, list)
	m["key_path"] = s.KeyPath
	switch s.AuthType {
	case "password":
		t, _ := e.Core.Resolve(ctx, s.ID) // an error here is a jump host problem or a missing password
		m["password_stored"] = t.Password != ""
	case "key":
		t, _ := e.Core.Resolve(ctx, s.ID)
		m["key_readable"] = len(t.Key) > 0
		if s.KeyPath == core.KeyInKeychain {
			m["key_in_keychain"] = true // the key itself is never returned; its kind and fingerprint are public
			if len(t.Key) > 0 {
				if info, err := impParseKey(t.Key, ""); err == nil && info.Fingerprint != "" {
					m["key_type"], m["key_fingerprint"] = info.Type, info.Fingerprint
				}
			}
		}
	}
	return Result{Summary: fmt.Sprintf(i18n.Tr("服务器「%s」"), s.Alias), Data: m}, nil
}

func runServerAdd(ctx context.Context, e *Env, a Args) (Result, error) {
	list, err := e.Core.Store.Servers(ctx)
	if err != nil {
		return Result{}, err
	}
	var sv store.Server
	for _, s := range list {
		sv.Sort = max(sv.Sort, s.Sort+1)
	}
	a, key, err := impKeyLoad(ctx, e, a) // key_file: the key goes to the keychain, the server points at it
	if err != nil {
		return Result{}, err
	}
	if err := applyServerFields(&sv, a, list); err != nil {
		return Result{}, err
	}
	if err := applyServerProxy(e, &sv, a); err != nil {
		return Result{}, err
	}
	sv.ID = core.NewID(sv.Alias)
	cred := credsOf(a)
	cred.PrivateKey = key
	if _, err := e.Core.SaveServer(ctx, sv, cred); err != nil {
		return Result{}, errors.New(impScrub(err.Error(), cred))
	}
	reloadHost(ctx, e)
	got, all, err := findServer(ctx, e, sv.Alias)
	if err != nil {
		return Result{}, err
	}
	sum := fmt.Sprintf(i18n.Tr("已添加服务器「%s」"), sv.Alias)
	info := serverInfo(e, got, all)
	if key != "" {
		sum += i18n.Tr("，已保存私钥")
		info["private_key"] = "saved"
	}
	return Result{Summary: sum, Data: info}, nil
}

func runServerUpdate(ctx context.Context, e *Env, a Args) (Result, error) {
	sv, list, err := findServer(ctx, e, a.Str("alias"))
	if err != nil {
		return Result{}, err
	}
	a, key, err := impKeyLoad(ctx, e, a) // key_file: the key goes to the keychain, the server points at it
	if err != nil {
		return Result{}, err
	}
	if err := applyServerFields(&sv, a, list); err != nil {
		return Result{}, err
	}
	if err := applyServerProxy(e, &sv, a); err != nil {
		return Result{}, err
	}
	cred := credsOf(a)
	cred.PrivateKey = key
	if _, err := e.Core.SaveServer(ctx, sv, cred); err != nil {
		return Result{}, errors.New(impScrub(err.Error(), cred))
	}
	reloadHost(ctx, e)
	got, all, err := findServer(ctx, e, sv.Alias)
	if err != nil {
		return Result{}, err
	}
	sum := fmt.Sprintf(i18n.Tr("已修改服务器「%s」"), sv.Alias)
	info := serverInfo(e, got, all)
	if key != "" {
		sum += i18n.Tr("，已保存私钥")
		info["private_key"] = "saved"
	}
	return Result{Summary: sum, Data: info}, nil
}

func runServerDelete(ctx context.Context, e *Env, a Args) (Result, error) {
	sv, list, err := findServer(ctx, e, a.Str("alias"))
	if err != nil {
		return Result{}, err
	}
	if a.Str("confirm_alias") != sv.Alias {
		return Result{}, errors.New(i18n.Tr("confirm_alias 与要删除的服务器别名不一致，未删除"))
	}
	for _, o := range list {
		if o.JumpID == sv.ID {
			return Result{}, fmt.Errorf(i18n.Tr("服务器「%s」是「%s」的跳板机，请先改掉后再删除"), sv.Alias, o.Alias)
		}
	}
	if _, err := e.Core.DeleteServer(ctx, sv.ID); err != nil {
		return Result{}, err
	}
	reloadHost(ctx, e)
	return Result{Summary: fmt.Sprintf(i18n.Tr("已删除服务器「%s」"), sv.Alias), Data: map[string]any{"deleted": sv.Alias}}, nil
}

func runServerMove(ctx context.Context, e *Env, a Args) (Result, error) {
	sv, list, err := findServer(ctx, e, a.Str("alias"))
	if err != nil {
		return Result{}, err
	}
	var ids []string
	for _, s := range list {
		if s.Group == sv.Group && s.ID != sv.ID {
			ids = append(ids, s.ID)
		}
	}
	pos := max(1, min(a.Int("position"), len(ids)+1))
	ids = slices.Insert(ids, pos-1, sv.ID)
	if _, err := e.Core.ReorderServers(ctx, ids); err != nil {
		return Result{}, err
	}
	reloadHost(ctx, e)
	return Result{Summary: fmt.Sprintf(i18n.Tr("服务器「%s」现在是分组「%s」的第 %d 位"), sv.Alias, groupDisplay(sv.Group), pos),
		Data: map[string]any{"alias": sv.Alias, "group": sv.Group, "position": pos}}, nil
}

func runServerProbe(ctx context.Context, e *Env, a Args) (Result, error) {
	var sv store.Server
	var err error
	if a.Str("alias") != "" {
		if sv, _, err = findServer(ctx, e, a.Str("alias")); err != nil {
			return Result{}, err
		}
	} else if a.Str("host") == "" {
		return Result{}, errors.New(i18n.Tr("请给出服务器别名或主机地址"))
	}
	if err := applyProbeFields(&sv, a); err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	res, perr := e.Core.Probe(ctx, sv, credsOf(a))
	out := map[string]any{
		"reachable": perr == nil, "host": sv.Host, "port": sv.Port, "fingerprint": res.Fingerprint,
		"os": res.OS, "elapsed_ms": res.Elapsed.Milliseconds(),
	}
	switch {
	case res.Fingerprint == "":
		out["host_key"] = "unknown"
	case sv.HostKeyFP == "":
		out["host_key"] = "new" // first time seen: nothing is stored by a probe
	case sv.HostKeyFP == res.Fingerprint:
		out["host_key"] = "match"
	default:
		out["host_key"] = "changed"
	}
	sum := fmt.Sprintf(i18n.Tr("%s:%d 可以连接"), sv.Host, sv.Port)
	if perr != nil {
		out["error"] = perr.Error()
		sum = fmt.Sprintf(i18n.Tr("%s:%d 连接失败：%v"), sv.Host, sv.Port, perr)
	}
	return Result{Summary: sum, Data: out}, nil
}

// applyProbeFields overlays the connection fields of the call on sv, with the same defaults as a saved server.
func applyProbeFields(sv *store.Server, a Args) error {
	for _, f := range []struct {
		name string
		dst  *string
	}{{"host", &sv.Host}, {"username", &sv.Username}, {"key_path", &sv.KeyPath}, {"auth_type", &sv.AuthType}} {
		if a.Has(f.name) {
			*f.dst = strings.TrimSpace(a.Str(f.name))
		}
	}
	if a.Has("port") {
		sv.Port = a.Int("port")
	}
	if sv.Username == "" {
		sv.Username = "root"
	}
	if sv.Port == 0 {
		sv.Port = 22
	}
	if sv.AuthType == "" {
		sv.AuthType = "password"
		if sv.KeyPath != "" {
			sv.AuthType = "key"
		}
	}
	if sv.Port < 1 || sv.Port > 65535 {
		return errors.New(i18n.Tr("端口须在 1-65535 之间"))
	}
	return nil
}
