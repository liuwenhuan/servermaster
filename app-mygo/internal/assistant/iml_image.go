package assistant

// Pictures in the conversation (level L4). file.view hands a picture to the session (takeImage); after the tools of a
// step have run, the pictures go to the model as one user message with image parts. A picture the user takes back
// (turns L4 off, removes the attachment, the file changes) is taken out of the history before the next request, so
// nothing is sent after the permission is gone. Pixels cannot be redacted; the audit trail and the "sent" view keep
// only the name, size and hash.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/vpsmaster/app-mygo/internal/actions"
	"github.com/vpsmaster/app-mygo/internal/files"
	"github.com/vpsmaster/app-mygo/internal/i18n"
	"github.com/vpsmaster/app-mygo/internal/llm"
)

const (
	maxPicturesPerStep = 4 // pictures one file.view round may add
	maxPicturesKept    = 6 // pictures that stay in the history; older ones are dropped
)

// takeImage is Caller.Image: it queues a picture for the next request, or refuses when the model takes none.
func (s *Session) takeImage(p files.PreparedImage) error {
	if s.cfg.Vision == llm.VisionNo {
		return errors.New(i18n.Tr("当前模型不支持图片，没有发送。可以换一个支持图片的模型，或在设置里把「模型是否支持图片」改成「是」"))
	}
	s.mu.Lock()
	for _, q := range s.pendingImgs {
		if q.ID == p.ID {
			s.mu.Unlock()
			return nil
		}
	}
	if len(s.pendingImgs) >= maxPicturesPerStep {
		s.mu.Unlock()
		return errors.New(i18n.Tr("一次最多看 4 张图片，其余的下一轮再看"))
	}
	for _, m := range s.msgs { // already in the conversation: it is above
		for _, im := range m.Images {
			if im.ID == p.ID && s.pictureAllowedLocked(im.ID) {
				s.mu.Unlock()
				return nil
			}
		}
	}
	s.pendingImgs = append(s.pendingImgs, p)
	warned := s.visionWarned
	s.visionWarned = true
	s.mu.Unlock()
	if s.cfg.Vision == llm.VisionUnknown && !warned && s.cfg.Progress != nil {
		s.cfg.Progress(actions.Progress{Note: i18n.Tr("不确定当前模型是否支持图片，已照常发送；如果它说看不到图片，请在设置里把「模型是否支持图片」改成「否」")})
	}
	return nil
}

// pictureAllowedLocked says whether the user still lets the assistant see this attachment (s.mu is held; the file set
// has its own lock).
func (s *Session) pictureAllowedLocked(id string) bool {
	if s.cfg.Files == nil {
		return false
	}
	a, ok := s.cfg.Files.Get(id)
	return ok && a.Level >= files.L4 && !a.Stale && !a.HardDeny && a.Kind == files.KindImage
}

// flushImages sends the queued pictures as one user message (after the tool results, which must stay together).
func (s *Session) flushImages() {
	s.mu.Lock()
	pend := s.pendingImgs
	s.pendingImgs = nil
	s.mu.Unlock()
	var imgs []llm.Image
	var names []string
	for _, p := range pend {
		s.mu.Lock()
		ok := s.pictureAllowedLocked(p.ID)
		s.mu.Unlock()
		if !ok { // taken back between the call and now
			continue
		}
		imgs = append(imgs, llm.Image{ID: p.ID, Name: p.Name, MIME: p.MIME, Data: p.Data})
		names = append(names, fmt.Sprintf("%s (%s, sha %s, %dx%d)", p.Name, humanSize(int64(len(p.Data))), p.SHA12, p.Width, p.Height))
	}
	if len(imgs) == 0 {
		return
	}
	// file names can carry what the rules hide (a host name, an address, a folder): they are redacted like any text
	listed, n := s.redactText(strings.Join(names, "; "))
	text := "[The user allowed you to see " + listed + ". The picture follows. Pictures cannot be redacted: do not repeat passwords, keys or addresses you read in it.]"
	m := llm.Message{Role: "user", Content: text, Images: imgs}
	s.appendMsg(m, n)
	s.audit("user", text, "") // names, sizes and hashes only: never the pixels
}

// livePictures takes out of the history the pictures the user no longer allows and the oldest beyond the keep limit.
// It returns a copy of the messages to send.
func (s *Session) livePictures() []llm.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := 0
	for i := len(s.msgs) - 1; i >= 0; i-- {
		m := &s.msgs[i]
		if len(m.Images) == 0 {
			continue
		}
		var keep []llm.Image
		dropped := 0
		for _, im := range m.Images {
			if s.pictureAllowedLocked(im.ID) && kept < maxPicturesKept {
				keep = append(keep, im)
				kept++
			} else {
				dropped++
			}
		}
		if dropped > 0 {
			m.Images = keep
			m.Content += fmt.Sprintf(" [%d picture(s) are no longer in the conversation: the user took back the permission, or they are older than the last %d.]", dropped, maxPicturesKept)
		}
	}
	return append([]llm.Message(nil), s.msgs...)
}

// hasPictures says whether the history holds a picture.
func (s *Session) hasPictures() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}
