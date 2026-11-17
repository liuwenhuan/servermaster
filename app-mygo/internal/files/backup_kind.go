package files

import (
	"bytes"
	"errors"
	"io"
	"os"
	"regexp"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// sealedMagic starts every password-protected ServerMaster backup (see portable.Seal).
const sealedMagic = "VPSMCFG1"

var (
	bkServersRx = regexp.MustCompile(`"servers"\s*:`)
	bkGroupsRx  = regexp.MustCompile(`"groups"\s*:`)
	bkVersionRx = regexp.MustCompile(`"version"\s*:\s*\d`)
)

// IsBackupContent says whether the first bytes of a file are a ServerMaster configuration backup: an encrypted one
// (magic VPSMCFG1) or a plain JSON one (an object with version, groups and servers). It does not look at the name.
func IsBackupContent(head []byte) bool {
	if bytes.HasPrefix(head, []byte(sealedMagic)) {
		return true
	}
	t := bytes.TrimPrefix(head, []byte("\xef\xbb\xbf"))
	t = bytes.TrimLeft(t, " \t\r\n")
	if len(t) == 0 || t[0] != '{' || bytes.IndexByte(t, 0) >= 0 {
		return false
	}
	return bkVersionRx.Match(t) && bkServersRx.Match(t) && bkGroupsRx.Match(t)
}

// ErrIsBackup is what a host-list, ssh-config or table import says when it is given a ServerMaster backup. It names
// the right way in, for people and for the assistant alike.
func ErrIsBackup() error {
	return errors.New(i18n.Tr("这是 ServerMaster 的配置备份，不是主机列表。请用「导入配置」（动作 data.import；加密备份需要导出时设的密码）"))
}

// CheckNotBackup reads the head of a file and returns ErrIsBackup when it is a configuration backup. Unreadable
// files are left to the caller's own error.
func CheckNotBackup(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, head)
	if IsBackupContent(head[:n]) {
		return ErrIsBackup()
	}
	return nil
}
