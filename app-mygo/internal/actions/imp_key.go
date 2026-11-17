package actions

import (
	"context"
	"errors"
	"fmt"

	gossh "golang.org/x/crypto/ssh"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/risk"
)

// server.add can take a private key file (key_file): the key is a file the model must never see, so the app reads it
// on this machine and puts it into the keychain; the server then refers to it as core.KeyInKeychain. Nothing of the key
// is in the result, the approval card (kind and fingerprint only) or the audit trail.

const impKeyMax = 256 << 10

func impKeyFileParam() Param {
	return Param{Name: "key_file", Type: FileRef, Keep: true, Desc: "A private key file attachment: the app reads it on this machine and stores it in the system keychain; its content is never shown to anyone. Use instead of key_path; sets auth_type key. Give the key's passphrase in passphrase when it has one."}
}

// impParseKey checks that data is an SSH private key (with the passphrase when it is encrypted) and describes it.
func impParseKey(data []byte, passphrase string) (*ImpKeyInfo, error) {
	if len(data) == 0 || len(data) > impKeyMax {
		return nil, errors.New(i18n.Tr("这不是 SSH 私钥文件"))
	}
	signer, err := gossh.ParsePrivateKey(data)
	if err == nil {
		pub := signer.PublicKey()
		return &ImpKeyInfo{Type: pub.Type(), Fingerprint: gossh.FingerprintSHA256(pub)}, nil
	}
	if errors.As(err, new(*gossh.PassphraseMissingError)) {
		if passphrase == "" {
			return &ImpKeyInfo{Encrypted: true}, nil
		}
		signer, err := gossh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
		if err != nil {
			return nil, errors.New(i18n.Tr("私钥口令不对"))
		}
		pub := signer.PublicKey()
		return &ImpKeyInfo{Type: pub.Type(), Encrypted: true, Fingerprint: gossh.FingerprintSHA256(pub)}, nil
	}
	return nil, errors.New(i18n.Tr("这不是可用的 SSH 私钥（支持 OpenSSH 和 PEM 格式；PuTTY 的 .ppk 请先转换）"))
}

// impKeyArgs checks the combination of parameters that key_file allows.
func impKeyArgs(a Args) error {
	if !a.Has("key_file") {
		return nil
	}
	if a.Has("key_path") {
		return fail("bad_args", ErrBadArgs, "give key_file or key_path, not both")
	}
	if a.Has("auth_type") && a.Str("auth_type") != "key" {
		return fail("bad_args", ErrBadArgs, "key_file needs auth_type key")
	}
	return nil
}

// impKeyPrepare is the Prepare of server.add: with key_file it reads the key and shows its kind and fingerprint.
func impKeyPrepare(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	return impKeyPrepareFor(ctx, e, a, false)
}

// impKeyPrepareUpdate is the Prepare of server.update: the key of an existing server is replaced (High: a credential).
func impKeyPrepareUpdate(ctx context.Context, e *Env, a Args) (*Prepared, error) {
	return impKeyPrepareFor(ctx, e, a, true)
}

func impKeyPrepareFor(ctx context.Context, e *Env, a Args, update bool) (*Prepared, error) {
	if !a.Has("key_file") {
		return nil, nil
	}
	if err := impKeyArgs(a); err != nil {
		return nil, err
	}
	if update {
		if _, _, err := findServer(ctx, e, a.Str("alias")); err != nil {
			return nil, err
		}
	}
	att, set, data, err := impSource(ctx, e, a.Str("key_file"))
	if err != nil {
		return nil, err
	}
	info, err := impParseKey(data, a.Str("passphrase"))
	if err != nil {
		return nil, fail("bad_args", ErrBadArgs, "%v", err)
	}
	pi := &PreviewImport{Key: info, Total: 1, New: 1}
	if update {
		pi.New, pi.Update = 0, 1
	}
	pi.Notes = append(pi.Notes, i18n.Tr("私钥只存入系统钥匙串，不会显示，也不会发给 AI 模型"))
	if info.Encrypted && info.Fingerprint == "" {
		pi.Notes = append(pi.Notes, i18n.Tr("私钥有口令：请同时提供口令，或之后在服务器设置里补上"))
	}
	desc := fmt.Sprintf(i18n.Tr("添加服务器「%s」（%s），并把私钥文件「%s」（%s）存入系统钥匙串"), a.Str("alias"), a.Str("host"), att.Name, att.Short())
	lvl := risk.Medium
	if update {
		desc = fmt.Sprintf(i18n.Tr("替换服务器「%s」的私钥：把私钥文件「%s」（%s）存入系统钥匙串，原来保存的私钥不再使用"), a.Str("alias"), att.Name, att.Short())
		lvl = risk.High
	}
	return &Prepared{Level: lvl, Verify: impVerify(set, att), Preview: &Preview{
		Kind: "import_key", Describe: desc, Files: []PreviewFile{impFileInfo(att)}, Import: pi, External: externalSource(callFrom(ctx).caller),
	}}, nil
}

// impKeyLoad reads the key of a call that has key_file, after the approval. The returned arguments say the key lives in
// the keychain.
func impKeyLoad(ctx context.Context, e *Env, a Args) (Args, string, error) {
	if !a.Has("key_file") {
		return a, "", nil
	}
	if err := impKeyArgs(a); err != nil {
		return nil, "", err
	}
	_, _, data, err := impSource(ctx, e, a.Str("key_file"))
	if err != nil {
		return nil, "", err
	}
	if _, err := impParseKey(data, a.Str("passphrase")); err != nil {
		return nil, "", fail("bad_args", ErrBadArgs, "%v", err)
	}
	out := Args{}
	for k, v := range a {
		out[k] = v
	}
	out["key_path"], out["auth_type"] = core.KeyInKeychain, "key"
	delete(out, "key_file")
	return out, string(data), nil
}
