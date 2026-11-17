package core

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/monitor"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Credential states of a server.
const (
	CredOK      = "ok"      // nothing is missing
	CredMissing = "missing" // the credential it needs does not exist
	CredUnknown = "unknown" // could not tell: the keychain is locked or does not answer
	CredNA      = "n/a"     // ssh-agent: nothing to check here
)

// CredStatus says whether a server has what it needs to log in. It never holds a credential.
type CredStatus struct {
	ServerID string
	Alias    string
	Auth     string // password | key | agent
	State    string // CredOK, CredMissing, CredUnknown, CredNA
	Missing  string // "password" or "key" when State is CredMissing
	Reason   string
}

// CredentialStatuses checks every server (or only ids, when given). Keychain calls are bounded: one that does not
// answer makes this and the remaining keychain checks "unknown" and not "missing", so a locked keyring never shows as
// a lost password. It is meant for a background goroutine; it takes a few seconds at worst.
func (c *Core) CredentialStatuses(ctx context.Context, ids ...string) ([]CredStatus, error) {
	list, err := c.Store.Servers(ctx)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var guard Secrets
	if c.secrets != nil {
		guard = GuardSecrets(c.secrets, 4*time.Second)
	}
	var out []CredStatus
	for _, s := range list {
		if len(want) > 0 && !want[s.ID] {
			continue
		}
		out = append(out, c.credStatus(s, guard))
	}
	return out, nil
}

func (c *Core) credStatus(s store.Server, kc Secrets) CredStatus {
	st := CredStatus{ServerID: s.ID, Alias: s.Alias, Auth: s.AuthType, State: CredOK}
	has := func(what string) (string, string) { // state, reason
		if kc == nil {
			return CredMissing, i18n.Tr("没有可用的系统钥匙串")
		}
		b, err := kc.Get(SecretKey(s.ID, what))
		switch {
		case err == nil && len(b) > 0:
			return CredOK, ""
		case err == nil || errors.Is(err, ErrNoSecret):
			return CredMissing, i18n.Tr("钥匙串里没有")
		default:
			return CredUnknown, secretReason(err)
		}
	}
	switch s.AuthType {
	case "password":
		st.State, st.Reason = has("password")
		if st.State == CredMissing {
			st.Missing = "password"
		}
	case "key":
		switch {
		case strings.TrimSpace(s.KeyPath) == "":
			st.State, st.Missing, st.Reason = CredMissing, "key", i18n.Tr("没有设置私钥")
		case s.KeyPath == KeyInKeychain:
			st.State, st.Reason = has("key")
			if st.State == CredMissing {
				st.Missing = "key"
			}
		default:
			if _, err := os.Stat(expand(s.KeyPath)); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					st.State, st.Missing, st.Reason = CredMissing, "key", i18n.Tr("私钥文件不存在：")+s.KeyPath
				} else {
					st.State, st.Missing, st.Reason = CredMissing, "key", i18n.Tr("私钥文件无法读取：")+s.KeyPath
				}
			}
		}
	default:
		st.State = CredNA
	}
	return st
}

func secretReason(err error) string {
	if errors.Is(err, ErrKeychainTimeout) {
		return KeychainTimeoutText()
	}
	return i18n.Tr("钥匙串读取失败：") + err.Error()
}

// CredentialsChanged tells the app that credentials were written behind its back (an import, a retry): the cached
// keychain answers are dropped and the monitor polls the servers again at once, so a server that was waiting for
// its password connects without delay. With no ids it means every server.
func (c *Core) CredentialsChanged(ids ...string) {
	all := len(ids) == 0
	if all {
		c.mu.RLock()
		for id := range c.servers {
			ids = append(ids, id)
		}
		c.mu.RUnlock()
	}
	c.mu.Lock()
	c.keychainBlockedUntil = time.Time{}
	c.mu.Unlock()
	for _, id := range ids {
		c.forgetSecrets(id)
		if c.Monitor == nil {
			continue
		}
		if sn, ok := c.Monitor.Snapshot(id); all && ok && (sn.Status == monitor.OK || sn.Status == monitor.Warn) {
			continue // already connected: no need to poll it again
		}
		c.Monitor.Refresh(id)
	}
}
