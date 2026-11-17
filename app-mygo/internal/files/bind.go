package files

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/vpsmaster/app-mygo/internal/i18n"
)

// Binding is what an approval is bound to: the content at the time the user said yes.
type Binding struct {
	SHA256  string
	ModTime time.Time
	Size    int64
}

// Bind reads the attachment now and records its SHA-256, modification time and size. For a directory the hash is the
// SHA-256 of its manifest: the files sorted by relative path, each as "rel\0size\0mtime_ns\n" (files excluded when
// it was attached stay excluded).
func Bind(a Attachment) (Binding, error) {
	if a.Generated {
		if a.Stale {
			return Binding{}, ErrStale
		}
		return Binding{SHA256: hashBytes(a.content), ModTime: a.ModTime, Size: int64(len(a.content))}, nil
	}
	fi, err := os.Stat(a.Path)
	if err != nil {
		return Binding{}, ErrStale
	}
	if a.Kind == KindDir {
		_, h, total, err := scanDir(a.Path, unlimited(a.lim))
		if err != nil {
			return Binding{}, err
		}
		return Binding{SHA256: h, ModTime: fi.ModTime(), Size: total}, nil
	}
	h, err := hashFile(a.Path)
	if err != nil {
		return Binding{}, err
	}
	// the file may have grown while it was read: take the metadata after the hash too
	fi2, err := os.Stat(a.Path)
	if err != nil || fi2.Size() != fi.Size() || !fi2.ModTime().Equal(fi.ModTime()) {
		return Binding{}, fmt.Errorf("%w: %s", ErrChanged, a.Name)
	}
	return Binding{SHA256: h, ModTime: fi.ModTime(), Size: fi.Size()}, nil
}

// Verify reads the attachment again before it is used and returns ErrChanged (with the file name) when its content
// is not the one that was approved.
func Verify(a Attachment, b Binding) error {
	now, err := Bind(a)
	if err != nil {
		return err
	}
	if now.SHA256 != b.SHA256 || now.Size != b.Size {
		return fmt.Errorf("%w: %s", ErrChanged, a.Name)
	}
	return nil
}

// Bind rechecks the attachment and binds it.
func (s *Set) Bind(id string) (Binding, error) {
	if err := s.Recheck(id); err != nil {
		return Binding{}, err
	}
	a, _ := s.Get(id)
	return Bind(a)
}

// Verify checks the attachment against what was approved.
func (s *Set) Verify(id string, b Binding) error {
	a, ok := s.Get(id)
	if !ok {
		return ErrNoSuchAttachment
	}
	return Verify(a, b)
}

// Message is the sentence to show the user for an error of this package, in the interface language.
func Message(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrChanged):
		return i18n.Tr("文件在批准之后被修改了，已中止；请重新确认")
	case errors.Is(err, ErrStale):
		return i18n.Tr("附件已失效：文件不存在或内容已变化")
	case errors.Is(err, ErrHardDeny):
		return i18n.Tr("这个文件属于密钥或凭据类，不会发给 AI")
	case errors.Is(err, ErrLevel):
		return i18n.Tr("这个附件没有开启所需的读取权限")
	}
	return err.Error()
}
