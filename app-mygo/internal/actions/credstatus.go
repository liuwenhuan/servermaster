package actions

import (
	"context"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

func init() { register(credStatusActions) }

func credStatusActions() []Action {
	return []Action{{
		Domain: "server", Op: "credential_status",
		Summary: "Say which servers cannot log in for lack of a credential: a password auth server with no password in the keychain, a key auth server with no private key (not set, not in the keychain, or the key file is missing). " +
			"state is ok, missing, unknown (the keychain is locked or does not answer: not a verdict) or n/a (ssh-agent). Never returns any credential. Servers that are missing a credential are not tried by monitoring until one is added (server.update with password or key_file).",
		Params: []Param{{Name: "alias", Type: String, Desc: "Only this server; default all."}},
		Risk:   risk.Low,
		Describe: func(a Args) string {
			if a.Has("alias") {
				return fmt.Sprintf(i18n.Tr("检查服务器「%s」是否缺少密码或私钥"), a.Str("alias"))
			}
			return i18n.Tr("检查哪些服务器缺少密码或私钥")
		},
		Covers: []string{"CredentialStatuses"},
		Run: func(ctx context.Context, e *Env, a Args) (Result, error) {
			var ids []string
			if a.Has("alias") {
				s, _, err := findServer(ctx, e, a.Str("alias"))
				if err != nil {
					return Result{}, err
				}
				ids = []string{s.ID}
			}
			sts, err := e.Core.CredentialStatuses(ctx, ids...)
			if err != nil {
				return Result{}, err
			}
			rows := make([]map[string]any, 0, len(sts))
			missing, unknown := 0, 0
			for _, s := range sts {
				m := map[string]any{"alias": s.Alias, "auth_type": s.Auth, "state": s.State}
				if s.Missing != "" {
					m["missing"] = s.Missing
				}
				if s.Reason != "" {
					m["reason"] = s.Reason
				}
				switch s.State {
				case core.CredMissing:
					missing++
				case core.CredUnknown:
					unknown++
				}
				rows = append(rows, m)
			}
			sum := fmt.Sprintf(i18n.Tr("%d 台服务器缺少密码或私钥"), missing)
			if unknown > 0 {
				sum += fmt.Sprintf(i18n.Tr("，%d 台无法确认（钥匙串被锁定或没有响应）"), unknown)
			}
			return Result{Summary: sum, Data: map[string]any{"servers": rows, "missing": missing, "unknown": unknown}}, nil
		},
	}}
}
