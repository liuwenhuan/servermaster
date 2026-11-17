package portable

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"

	"github.com/vpsmaster/app-mygo/internal/core"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// An exported file that carries credentials is compressed and then encrypted with a key derived from the
// export password (argon2id, AES-256-GCM). Layout:
//
//	"VPSMCFG1" | time u32 | memory KiB u32 | threads u8 | salt 16 | nonce 12 | ciphertext+tag
//
// The header is authenticated as additional data, so changing any of it fails the same way a wrong password does.
const sealMagic = "VPSMCFG1"

// MinPasswordLen is the shortest export password accepted.
const MinPasswordLen = 8

// maxPlain caps what decompression may produce, so a crafted file cannot exhaust memory.
const maxPlain = 64 << 20

// ErrBadPassword is returned when the file cannot be opened with the password (wrong password, or a damaged file).
var ErrBadPassword error = trError("导出密码不正确，或文件已损坏")

// ErrPasswordRequired is returned when an encrypted file is imported without a password.
var ErrPasswordRequired error = trError("这个文件已加密，需要输入导出密码")

// trError is an error whose text is translated when it is read, so it follows the language in use.
type trError string

func (e trError) Error() string { return i18n.Tr(string(e)) }

// IsSealed reports whether data is an encrypted export.
func IsSealed(data []byte) bool { return bytes.HasPrefix(data, []byte(sealMagic)) }

type kdfParams struct {
	time, mem uint32
	threads   uint8
}

var defaultKDF = kdfParams{time: 3, mem: 64 << 10, threads: 2}

// Seal compresses and encrypts plain with password.
func Seal(plain []byte, password string) ([]byte, error) { return seal(plain, password, defaultKDF) }

func seal(plain []byte, password string, p kdfParams) ([]byte, error) {
	if len([]rune(password)) < MinPasswordLen {
		return nil, fmt.Errorf(i18n.Tr("导出密码至少 %d 位"), MinPasswordLen)
	}
	var zb bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&zb, gzip.BestCompression)
	if _, err := zw.Write(plain); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	hdr := make([]byte, 0, len(sealMagic)+4+4+1+16+12)
	hdr = append(hdr, sealMagic...)
	hdr = binary.BigEndian.AppendUint32(hdr, p.time)
	hdr = binary.BigEndian.AppendUint32(hdr, p.mem)
	hdr = append(hdr, p.threads)
	hdr = append(hdr, salt...)
	hdr = append(hdr, nonce...)
	gcm, err := newGCM(password, salt, p)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(hdr, nonce, zb.Bytes(), hdr), nil
}

func newGCM(password string, salt []byte, p kdfParams) (cipher.AEAD, error) {
	key := argon2.IDKey([]byte(password), salt, p.time, p.mem, p.threads, 32)
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// Open decrypts and decompresses a sealed export.
func Open(data []byte, password string) ([]byte, error) {
	const hdrLen = len(sealMagic) + 4 + 4 + 1 + 16 + 12
	if !IsSealed(data) || len(data) < hdrLen+16 {
		return nil, ErrBadPassword
	}
	if password == "" {
		return nil, ErrPasswordRequired
	}
	hdr, body := data[:hdrLen], data[hdrLen:]
	o := len(sealMagic)
	p := kdfParams{time: binary.BigEndian.Uint32(hdr[o:]), mem: binary.BigEndian.Uint32(hdr[o+4:]), threads: hdr[o+8]}
	// Refuse parameters that would make opening a file cost more than a normal export does.
	if p.time == 0 || p.time > 10 || p.mem < 8 || p.mem > 256<<10 || p.threads == 0 || p.threads > 16 {
		return nil, ErrBadPassword
	}
	salt, nonce := hdr[o+9:o+25], hdr[o+25:o+37]
	gcm, err := newGCM(password, salt, p)
	if err != nil {
		return nil, err
	}
	zb, err := gcm.Open(nil, nonce, body, hdr)
	if err != nil {
		return nil, ErrBadPassword
	}
	zr, err := gzip.NewReader(bytes.NewReader(zb))
	if err != nil {
		return nil, ErrBadPassword
	}
	defer zr.Close()
	plain, err := io.ReadAll(io.LimitReader(zr, maxPlain+1))
	if err != nil || len(plain) > maxPlain {
		return nil, ErrBadPassword
	}
	return plain, nil
}

// Secrets are the credentials that go into an encrypted export.
type Secrets struct {
	Servers   []ServerSecret   `json:"servers,omitempty"`
	Providers []ProviderSecret `json:"providers,omitempty"`
	Plugins   []PluginSecret   `json:"plugins,omitempty"`
	Proxies   []ProxySecret    `json:"proxies,omitempty"`
}

// ServerSecret is what logs in to one server: a password, a key's passphrase, and the private key file itself.
type ServerSecret struct {
	Alias      string `json:"alias"`
	Password   string `json:"password,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	KeyFile    string `json:"key_file,omitempty"` // the private key, as the file holds it
}

// ProviderSecret is a model's API key.
type ProviderSecret struct {
	Name   string `json:"name"`
	APIKey string `json:"api_key"`
}

// hasKey says whether the file brings the private key of the server with this alias.
func (s *Secrets) hasKey(alias string) bool {
	if s == nil {
		return false
	}
	for _, v := range s.Servers {
		if v.Alias == alias && v.KeyFile != "" {
			return true
		}
	}
	return false
}

// Count is how many credentials there are.
func (s *Secrets) Count() int {
	if s == nil {
		return 0
	}
	n := len(s.Providers) + len(s.Plugins) + len(s.Proxies)
	for _, v := range s.Servers {
		for _, x := range []string{v.Password, v.Passphrase, v.KeyFile} {
			if x != "" {
				n++
			}
		}
	}
	return n
}

func expand(p string) string { return core.ExpandPath(p) }

// ExportSecure builds an encrypted export: the configuration and every credential that can be read from the
// keychain and the key files. A credential that is missing is skipped, not an error.
func ExportSecure(ctx context.Context, st *store.Store, secrets core.Secrets, password string) ([]byte, Config, error) {
	return ExportSecureWith(ctx, st, secrets, password, ExportOptions{})
}

// ExportSecureWith is ExportSecure with the plugins of the app: their packages and profiles, and the secrets of
// every profile (inside the encrypted part only).
func ExportSecureWith(ctx context.Context, st *store.Store, secrets core.Secrets, password string, opt ExportOptions) ([]byte, Config, error) {
	cfg, err := ExportWith(ctx, st, opt)
	if err != nil {
		return nil, cfg, err
	}
	sec := &Secrets{}
	servers, err := st.Servers(ctx)
	if err != nil {
		return nil, cfg, err
	}
	for _, s := range servers {
		ss := ServerSecret{Alias: s.Alias}
		if secrets != nil {
			if b, err := secrets.Get(core.SecretKey(s.ID, "password")); err == nil {
				ss.Password = string(b)
			}
			if b, err := secrets.Get(core.SecretKey(s.ID, "passphrase")); err == nil {
				ss.Passphrase = string(b)
			}
		}
		if s.AuthType == "key" && s.KeyPath == core.KeyInKeychain && secrets != nil {
			// a key imported from an attachment lives in the keychain; an import puts it back there
			if b, err := secrets.Get(core.SecretKey(s.ID, "key")); err == nil && len(b) <= 1<<20 {
				ss.KeyFile = string(b)
			}
		} else if s.AuthType == "key" && s.KeyPath != "" {
			if b, err := os.ReadFile(expand(s.KeyPath)); err == nil && len(b) <= 1<<20 {
				ss.KeyFile = string(b)
			}
		}
		if ss.Password != "" || ss.Passphrase != "" || ss.KeyFile != "" {
			sec.Servers = append(sec.Servers, ss)
		}
	}
	if secrets != nil {
		ps, err := st.Providers(ctx)
		if err != nil {
			return nil, cfg, err
		}
		for _, p := range ps {
			if p.SecretRef == "" {
				continue
			}
			if b, err := secrets.Get(p.SecretRef); err == nil && len(b) > 0 {
				sec.Providers = append(sec.Providers, ProviderSecret{Name: p.Name, APIKey: string(b)})
			}
		}
	}
	sec.Proxies = proxySecrets(ctx, st, secrets)
	if opt.Plugins != nil {
		if sec.Plugins, err = opt.Plugins.PluginSecrets(ctx); err != nil {
			return nil, cfg, err
		}
	}
	cfg.Secrets = sec
	plain, err := Marshal(cfg)
	if err != nil {
		return nil, cfg, err
	}
	out, err := Seal(plain, password)
	return out, cfg, err
}

// ImportOptions say where an import may put what it brings.
type ImportOptions struct {
	Secrets core.Secrets // the keychain; credentials in the file are restored into it
	KeyDir  string       // where private key files that do not exist on this machine are written
	Plugins PluginSink   // where chosen plugins are installed (nil: plugins of the file are not restored)

	// Progress is told the stage of the import ("写入主机", "写入钥匙串" ...) and how far it is; it may be nil. It is
	// called from the importing goroutine.
	Progress func(stage string, done, total int)
	// KeychainTimeout bounds every keychain call (default 10 s); a keychain that does not answer is given up on.
	KeychainTimeout time.Duration
}

// ImportFile imports an export, encrypted or plain. An encrypted one needs its password; a plain one (older
// files) holds no credentials.
func ImportFile(ctx context.Context, st *store.Store, data []byte, password string, opt ImportOptions) (Report, error) {
	return ImportSelected(ctx, st, data, password, opt, nil)
}

// ImportSelected is ImportFile with a choice of plugins and custom commands (see Selection); nil is ImportFile.
func ImportSelected(ctx context.Context, st *store.Store, data []byte, password string, opt ImportOptions, sel *Selection) (Report, error) {
	if IsSealed(data) {
		plain, err := Open(data, password)
		if err != nil {
			return Report{}, err
		}
		data = plain
	}
	return importSelected(ctx, st, data, opt, sel)
}

// PendingSecret is a credential of an import that could not be put into the keychain. It lives only in memory (the
// closure holds the value) until the user retries or dismisses it; nothing is written to disk.
type PendingSecret struct {
	Label  string // e.g. "「web1」的密码"
	Reason string
	apply  func(s core.Secrets) error
}

// Retry writes the credential again into s (use a keychain that is back, e.g. unlocked by now).
func (p PendingSecret) Retry(s core.Secrets) error {
	if s == nil {
		return errors.New(i18n.Tr("系统钥匙串不可用"))
	}
	return p.apply(s)
}

// RetryPending tries every pending credential once against s with a time limit and returns the ones still pending.
func RetryPending(list []PendingSecret, s core.Secrets, timeout time.Duration) (restored int, left []PendingSecret) {
	g := core.GuardSecrets(s, timeout)
	for _, p := range list {
		if err := p.Retry(g); err != nil {
			p.Reason = secretErrText(err)
			left = append(left, p)
			continue
		}
		restored++
	}
	return restored, left
}

func secretErrText(err error) string {
	if errors.Is(err, core.ErrKeychainTimeout) {
		return core.KeychainTimeoutText()
	}
	return err.Error()
}

// progress tells the caller where an import is.
func (o ImportOptions) progress(stage string, done, total int) {
	if o.Progress != nil {
		o.Progress(stage, done, total)
	}
}

// putSecret writes one credential into the keychain; when that fails the credential is kept in rep.Pending.
func putSecret(opt ImportOptions, rep *Report, label, key string, val []byte, after func() error) bool {
	apply := func(s core.Secrets) error {
		if err := s.Set(key, val); err != nil {
			return err
		}
		if after != nil {
			return after()
		}
		return nil
	}
	var err error
	if opt.Secrets == nil {
		err = errors.New(i18n.Tr("系统钥匙串不可用"))
	} else {
		err = apply(opt.Secrets)
	}
	if err != nil {
		rep.Pending = append(rep.Pending, PendingSecret{Label: label, Reason: secretErrText(err), apply: apply})
		if !errors.Is(err, core.ErrKeychainTimeout) { // a hung keychain gets one summary line, not one per credential
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(i18n.Tr("%s未能存入钥匙串：%s"), label, secretErrText(err)))
		}
		return false
	}
	rep.SecretsRestored++
	return true
}

// restoreSecrets puts the credentials of an import where the app looks for them.
func restoreSecrets(ctx context.Context, st *store.Store, sec *Secrets, ids map[string]store.Server, provs map[string]store.Provider, opt ImportOptions, rep *Report) {
	if sec == nil {
		return
	}
	total := len(sec.Servers) + len(sec.Providers)
	done := 0
	warn := func(format string, a ...any) { rep.Warnings = append(rep.Warnings, fmt.Sprintf(format, a...)) }
	for _, s := range sec.Servers {
		done++
		opt.progress(i18n.Tr("写入钥匙串"), done, total)
		if ctx.Err() != nil {
			return
		}
		sv, ok := ids[s.Alias]
		if !ok {
			continue
		}
		for _, w := range []struct{ what, label, v string }{{"password", i18n.Tr("密码"), s.Password}, {"passphrase", i18n.Tr("私钥口令"), s.Passphrase}} {
			if w.v == "" {
				continue
			}
			putSecret(opt, rep, fmt.Sprintf(i18n.Tr("「%s」的%s"), s.Alias, w.label), core.SecretKey(sv.ID, w.what), []byte(w.v), nil)
		}
		if s.KeyFile != "" {
			if _, err := os.Stat(expand(sv.KeyPath)); sv.KeyPath != "" && sv.KeyPath != core.KeyInKeychain && err == nil {
				continue // this machine already has a key at that path: leave it alone
			}
			label := fmt.Sprintf(i18n.Tr("「%s」的私钥"), s.Alias)
			if opt.Secrets != nil {
				// the key goes back where it came from: the keychain, and the server points at it
				old := sv.KeyPath
				key := core.SecretKey(sv.ID, "key")
				if err := opt.Secrets.Set(key, []byte(s.KeyFile)); err == nil {
					sv.KeyPath = core.KeyInKeychain
					if err = st.SaveServer(ctx, sv); err == nil {
						ids[s.Alias] = sv
						rep.SecretsRestored++
						continue
					}
					sv.KeyPath = old
					_ = opt.Secrets.Delete(key)
				} else if !errors.Is(err, core.ErrKeychainTimeout) {
					warn(i18n.Tr("%s未能存入钥匙串：%s"), label, secretErrText(err))
				}
				// the keychain does not take it: keep the key as a file in the key directory instead (below)
			}
			if opt.KeyDir == "" {
				rep.Pending = append(rep.Pending, PendingSecret{Label: label, Reason: i18n.Tr("没有可写入的目录"), apply: func(core.Secrets) error { return errors.New(i18n.Tr("没有可写入的目录")) }})
				warn(i18n.Tr("%s未恢复（钥匙串不可用，也没有可写入的目录）"), label)
				continue
			}
			path := filepath.Join(opt.KeyDir, safeName(s.Alias))
			err := os.MkdirAll(opt.KeyDir, 0o700)
			if err == nil {
				err = os.WriteFile(path, []byte(s.KeyFile), 0o600)
			}
			if err == nil {
				sv.KeyPath = path
				err = st.SaveServer(ctx, sv)
			}
			if err != nil {
				warn(i18n.Tr("%s未能写入 %s"), label, path)
				continue
			}
			ids[s.Alias] = sv
			rep.SecretsRestored++
			if opt.Secrets != nil {
				warn(i18n.Tr("系统钥匙串不可用，%s已保存为文件 %s（权限 600）"), label, path)
			}
		}
	}
	for _, p := range sec.Providers {
		done++
		opt.progress(i18n.Tr("写入钥匙串"), done, total)
		if ctx.Err() != nil {
			return
		}
		sp, ok := provs[p.Name]
		if !ok || p.APIKey == "" {
			continue
		}
		putSecret(opt, rep, fmt.Sprintf(i18n.Tr("模型「%s」的 API Key"), p.Name), core.ProviderKey(sp.ID), []byte(p.APIKey), func() error {
			sp.SecretRef = core.ProviderKey(sp.ID)
			return st.SaveProvider(context.Background(), sp)
		})
	}
}

func countTimeouts(p []PendingSecret) int {
	n := 0
	for _, x := range p {
		if x.Reason == core.KeychainTimeoutText() {
			n++
		}
	}
	return n
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '/' || r == '\\' || r == 0 || r == ':' {
			r = '_'
		}
		b.WriteRune(r)
	}
	if b.Len() == 0 || strings.Trim(b.String(), ".") == "" {
		return "key"
	}
	return b.String()
}
