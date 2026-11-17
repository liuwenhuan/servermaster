package files

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

var (
	privKeyRx    = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY( BLOCK)?-----`)
	jsonPrivRx   = regexp.MustCompile(`"private_key"\s*:\s*"`)
	awsSecretRx  = regexp.MustCompile(`(?mi)^\s*aws_secret_access_key\s*=`)
	puttyKeyRx   = regexp.MustCompile(`(?m)^PuTTY-User-Key-File-\d+:`)
	sshHostRx    = regexp.MustCompile(`(?mi)^\s*Host\s+\S+`)
	sshOptionRx  = regexp.MustCompile(`(?mi)^\s*(HostName|User|IdentityFile|Port|ProxyJump|ProxyCommand|ForwardAgent)\s+\S+`)
	templateRx   = regexp.MustCompile(`(?m)^spec:\s*2\s*$`)
	logNameRx    = regexp.MustCompile(`\.log(\.\d+)?$`)
	keepassMagic = []byte{0x03, 0xD9, 0xA2, 0x9A}
)

// hardNames are base names (lower case) that are never given to the model.
var hardNames = map[string]string{
	".netrc": "netrc", "_netrc": "netrc", ".pgpass": "pgpass", ".npmrc": "npmrc", ".pypirc": "pypirc",
	".git-credentials": "git-credentials", ".htpasswd": "htpasswd", "shadow": "shadow", "gshadow": "shadow",
	"login data": "browser", "logins.json": "browser", "key3.db": "browser", "key4.db": "browser", "cookies": "browser",
	"cookies.sqlite": "browser", "web data": "browser", "local state": "browser",
	"credentials.json": "cloud", "master.key": "rails",
}

// hardDirs are folders (lower case) whose whole content is credentials.
var hardDirs = []string{"/.aws/", "/.azure/", "/.config/gcloud/", "/.gcloud/", "/.kube/", "/.gnupg/", "/.password-store/", "/.docker/"}

// CheckHardDeny says whether a file is never given to the model, from its path and its first bytes (up to 1 MB are
// looked at): private keys, .env files, key stores, cloud credential files, browser and keychain exports. Such a file
// cannot be raised above L1; the user can still use it through the import flows, where only this machine reads it.
func CheckHardDeny(path string, content []byte) (why string, denied bool) {
	// Windows paths of a remote server arrive here on any OS: a backslash separates too (filepath.ToSlash only knows
	// the local separator, so C:\Users\a\.ssh\id_rsa used to pass as one long name)
	slash := strings.ToLower(strings.ReplaceAll(filepath.ToSlash(path), `\`, "/"))
	base := slash[strings.LastIndexByte(slash, '/')+1:]
	switch {
	case base == ".env" || strings.HasPrefix(base, ".env.") || strings.HasSuffix(base, ".env"):
		return i18n.Tr("环境变量文件（.env）常含密码和密钥"), true
	case strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") || strings.HasPrefix(base, "id_ecdsa") || strings.HasPrefix(base, "id_dsa"):
		return i18n.Tr("SSH 私钥文件"), true
	case strings.HasSuffix(base, ".kdbx") || strings.HasSuffix(base, ".kdb"):
		return i18n.Tr("KeePass 密码库"), true
	case strings.HasSuffix(base, ".p12") || strings.HasSuffix(base, ".pfx") || strings.HasSuffix(base, ".jks") || strings.HasSuffix(base, ".keystore") || strings.HasSuffix(base, ".ppk"):
		return i18n.Tr("密钥库或私钥文件"), true
	case strings.HasSuffix(base, ".keychain") || strings.HasSuffix(base, ".keychain-db") || strings.HasSuffix(base, ".1pux") || strings.HasSuffix(base, ".1pif") || strings.HasSuffix(base, ".opvault"):
		return i18n.Tr("钥匙串或密码管理器导出"), true
	case strings.HasSuffix(base, ".tfstate") || strings.HasSuffix(base, ".tfstate.backup"):
		return i18n.Tr("Terraform 状态文件常含密钥"), true
	case strings.HasPrefix(base, "client_secret") && strings.HasSuffix(base, ".json"):
		return i18n.Tr("云服务凭据文件"), true
	}
	if _, ok := hardNames[base]; ok {
		return i18n.Tr("凭据或浏览器数据文件"), true
	}
	for _, d := range hardDirs {
		if strings.Contains(slash, d) {
			return i18n.Tr("云服务或工具的凭据目录里的文件"), true
		}
	}
	if strings.Contains(slash, "/.ssh/") {
		switch {
		case base == "config" || strings.HasPrefix(base, "known_hosts") || base == "authorized_keys" || strings.HasSuffix(base, ".pub"):
		default:
			return i18n.Tr(".ssh 目录里的密钥文件"), true
		}
	}
	if len(content) > 1<<20 {
		content = content[:1<<20]
	}
	switch {
	case bytes.HasPrefix(content, keepassMagic):
		return i18n.Tr("KeePass 密码库"), true
	case privKeyRx.Match(content):
		return i18n.Tr("内容含私钥"), true
	case puttyKeyRx.Match(content):
		return i18n.Tr("内容含私钥"), true
	case jsonPrivRx.Match(content):
		return i18n.Tr("内容含云服务账号私钥"), true
	case awsSecretRx.Match(content):
		return i18n.Tr("内容含云服务访问密钥"), true
	}
	return "", false
}

var extKinds = map[string]Kind{
	".log": KindLog, ".csv": KindCSV, ".tsv": KindCSV, ".json": KindJSON, ".yaml": KindYAML, ".yml": KindYAML,
	".zip": KindArchive, ".tar": KindArchive, ".tgz": KindArchive, ".tbz2": KindArchive, ".txz": KindArchive,
	".gz": KindArchive, ".bz2": KindArchive, ".xz": KindArchive, ".zst": KindArchive, ".7z": KindArchive, ".rar": KindArchive,
	".deb": KindPackage, ".rpm": KindPackage,
	".png": KindImage, ".jpg": KindImage, ".jpeg": KindImage, ".gif": KindImage, ".webp": KindImage, ".bmp": KindImage,
	".pdf": KindPDF, ".docx": KindOffice, ".xlsx": KindOffice,
	".sh": KindScript, ".bash": KindScript, ".zsh": KindScript, ".py": KindScript, ".pl": KindScript, ".ps1": KindScript, ".rb": KindScript,
	".conf": KindConfig, ".cnf": KindConfig, ".ini": KindConfig, ".cfg": KindConfig, ".service": KindConfig, ".timer": KindConfig,
	".toml": KindConfig, ".socket": KindConfig, ".mount": KindConfig, ".rules": KindConfig,
	".vpsm": KindBackup, ".key": KindKey,
	".txt": KindText, ".md": KindText, ".sql": KindText, ".xml": KindText, ".html": KindText, ".htm": KindText,
}

var configNames = map[string]bool{
	"sshd_config": true, "sudoers": true, "fstab": true, "hosts": true, "crontab": true, "named.conf": true,
	"nginx.conf": true, "httpd.conf": true, "my.cnf": true, "resolv.conf": true, "dockerfile": true, "makefile": true,
}

// DetectKind says what a file is from its name and its first bytes (up to 64 KB).
func DetectKind(name string, head []byte) Kind {
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	base := strings.ToLower(baseOf(name))
	// A ServerMaster backup is known by its content, never by its name: a renamed or re-extensioned file is still one.
	if IsBackupContent(head) {
		return KindBackup
	}
	switch {
	case bytes.HasPrefix(head, []byte("\x89PNG")), bytes.HasPrefix(head, []byte("\xff\xd8\xff")), bytes.HasPrefix(head, []byte("GIF8")),
		len(head) > 12 && bytes.HasPrefix(head, []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WEBP")):
		return KindImage
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return KindPDF
	}
	if privKeyRx.Match(head) || puttyKeyRx.Match(head) {
		return KindKey
	}
	// compound archive suffixes first, then the last extension
	for _, s := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst", ".tar.lz"} {
		if strings.HasSuffix(base, s) {
			return KindArchive
		}
	}
	if logNameRx.MatchString(base) {
		return KindLog
	}
	ext := filepath.Ext(base)
	binary := bytes.IndexByte(head, 0) >= 0
	if k, ok := extKinds[ext]; ok {
		if k == KindYAML && templateRx.Match(head) {
			return KindTemplate
		}
		if (k == KindText || k == KindConfig) && binary {
			return KindOther
		}
		return k
	}
	switch base {
	case "ssh_config":
		return KindSSHConfig
	case "config":
		if sshHostRx.Match(head) && sshOptionRx.Match(head) {
			return KindSSHConfig
		}
	}
	if configNames[base] {
		return KindConfig
	}
	if bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("\x1f\x8b")) || bytes.HasPrefix(head, []byte("7z\xbc\xaf")) {
		if ext == ".zip" || ext == "" || ext == ".jar" {
			return KindArchive
		}
		return KindOther
	}
	if bytes.HasPrefix(head, []byte("#!")) && !binary {
		return KindScript
	}
	if binary {
		return KindOther
	}
	if sshHostRx.Match(head) && sshOptionRx.Match(head) && strings.Contains(base, "ssh") {
		return KindSSHConfig
	}
	return KindText
}
