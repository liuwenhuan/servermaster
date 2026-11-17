package transfer

import (
	"context"
	"io"
	"os"
	"strings"
	"sync/atomic"

	"github.com/pkg/sftp"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/sshx"
)

type sshRemote struct {
	pool   *sshx.Pool
	t      sshx.Target
	noSFTP atomic.Bool
}

// NewSSH is the production Remote: commands and streams go through the pooled connection, root through remote.Elevate.
func NewSSH(pool *sshx.Pool, t sshx.Target) Remote { return &sshRemote{pool: pool, t: t} }

func (s *sshRemote) Windows() bool { return s.t.Windows }

func (s *sshRemote) Exec(ctx context.Context, cmd string, stdin []byte, root bool) (ExecResult, error) {
	if root && !s.t.Windows {
		cmd, stdin = remote.Elevate(cmd, stdin, s.t.Password)
	}
	r, err := s.pool.Exec(ctx, s.t, cmd, stdin, nil)
	return ExecResult{Stdout: r.Stdout, Stderr: r.Stderr, ExitCode: r.ExitCode}, err
}

func (s *sshRemote) ExecIO(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer, root bool) (ExecResult, error) {
	if root && !s.t.Windows {
		if s.t.Password == "" {
			cmd = remote.AsRoot(cmd)
		} else {
			cmd = remote.AsRootWithPassword(cmd)
			pw := strings.NewReader(s.t.Password + "\n")
			if stdin == nil {
				stdin = pw
			} else {
				stdin = io.MultiReader(pw, stdin)
			}
		}
	}
	r, err := s.pool.ExecIO(ctx, s.t, cmd, stdin, stdout)
	return ExecResult{Stderr: r.Stderr, ExitCode: r.ExitCode}, err
}

// sftpOptions are the options of every SFTP client. Concurrent writes matter a lot: by default pkg/sftp sends one
// 32 KiB write and waits for its answer before the next, which on a 190 ms round trip is about 170 KB/s whatever the
// bandwidth is (found uploading to a real VPS; with them it is limited by the link).
var sftpOptions = []sftp.ClientOption{sftp.UseConcurrentWrites(true)}

func (s *sshRemote) OpenSFTP(ctx context.Context) (SFTP, error) {
	if s.noSFTP.Load() {
		return nil, ErrNoSFTP
	}
	c, err := s.pool.Client(ctx, s.t)
	if err != nil {
		return nil, err
	}
	release := s.pool.Hold(s.t.ID) // the connection stays open for as long as the session is
	cl, err := sftp.NewClient(c, sftpOptions...)
	if err != nil {
		release()
		s.noSFTP.Store(true)
		return nil, ErrNoSFTP
	}
	return sftpSession{cl, release}, nil
}

type sftpSession struct {
	c       *sftp.Client
	release func()
}

func (s sftpSession) Create(path string) (io.WriteCloser, error) {
	return s.c.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
}
func (s sftpSession) Close() error {
	defer s.release()
	return s.c.Close()
}

// Uploader is the transport primitive: write r to a remote file (created or truncated, mode 0600).
type Uploader interface {
	Method() string // "sftp" or "stream"
	Upload(ctx context.Context, dst string, r io.Reader, size int64) error
}

// NewUploader picks SFTP when it can be used and falls back to a streaming stdin command otherwise. SFTP runs as the
// login user, so root targets and Windows-without-sftp use the stream path (sudo cat / PowerShell).
func NewUploader(rem Remote, root bool) Uploader { return &autoUploader{rem: rem, root: root} }

type autoUploader struct {
	rem    Remote
	root   bool
	method string
}

func (u *autoUploader) Method() string {
	if u.method == "" {
		return "sftp"
	}
	return u.method
}

func (u *autoUploader) Upload(ctx context.Context, dst string, r io.Reader, size int64) error {
	if !u.root {
		if fs, err := u.rem.OpenSFTP(ctx); err == nil {
			defer fs.Close()
			if u.rem.Windows() {
				// Windows OpenSSH enables sftp by default; when the file cannot be opened over it, use the stdin stream
				if created, err := wfiSFTPUpload(ctx, fs, dst, r); created || ctx.Err() != nil {
					u.method = "sftp"
					return err
				}
			} else {
				u.method = "sftp"
				return sftpUpload(ctx, fs, dst, r)
			}
		} else if err != ErrNoSFTP && ctx.Err() != nil {
			return ctx.Err()
		}
	}
	u.method = "stream"
	return streamUpload(ctx, u.rem, dst, r, u.root)
}

func sftpUpload(ctx context.Context, fs SFTP, dst string, r io.Reader) error {
	f, err := fs.Create(dst)
	if err != nil {
		return err
	}
	// closing the file aborts a Write that is blocked on the network
	stop := context.AfterFunc(ctx, func() { f.Close() })
	// pkg/sftp only pipelines the writes when it knows the reader's size (Len/Size/Stat), which the progress meter
	// around r hides: ask for the concurrent copy explicitly, with its default number of requests in flight.
	if cw, ok := f.(interface {
		ReadFromWithConcurrency(io.Reader, int) (int64, error)
	}); ok {
		_, err = cw.ReadFromWithConcurrency(r, 0)
	} else {
		_, err = io.Copy(f, r)
	}
	cerr := f.Close()
	stop()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return cerr
}

func streamUpload(ctx context.Context, rem Remote, dst string, r io.Reader, root bool) error {
	var res ExecResult
	var err error
	if rem.Windows() {
		res, err = wfiStdinCommand(ctx, rem, psStreamCommand(dst), r)
	} else {
		cmd := "sh -c " + remote.Quote("umask 077; cat > "+remote.Quote(dst))
		res, err = rem.ExecIO(ctx, cmd, r, io.Discard, root)
	}
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return execError("upload", res)
	}
	return nil
}
