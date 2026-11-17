package transfer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// delayPipe is one direction of a link with a fixed latency: writes return at once, the bytes arrive d later, in order.
func delayPipe(d time.Duration) (io.Reader, io.WriteCloser) {
	pr, pw := io.Pipe()
	type chunk struct {
		at time.Time
		b  []byte
	}
	ch := make(chan chunk, 4096)
	go func() {
		for c := range ch {
			time.Sleep(time.Until(c.at))
			if len(c.b) == 0 {
				pw.Close()
				return
			}
			pw.Write(c.b)
		}
	}()
	return pr, delayWriter{ch: func(b []byte, closing bool) {
		if closing {
			b = nil
		}
		ch <- chunk{time.Now().Add(d), append([]byte(nil), b...)}
	}}
}

type delayWriter struct{ ch func([]byte, bool) }

func (w delayWriter) Write(b []byte) (int, error) { w.ch(b, false); return len(b), nil }
func (w delayWriter) Close() error                { w.ch(nil, true); return nil }

type rwc struct {
	io.Reader
	io.WriteCloser
}

// Found on a real VPS 190 ms away: with pkg/sftp's defaults an upload sends one 32 KiB write per round trip (about
// 170 KB/s). The client has to be opened with concurrent writes.
func TestSFTPUploadIsPipelinedOnALongLink(t *testing.T) {
	c2sR, c2sW := delayPipe(25 * time.Millisecond)
	s2cR, s2cW := delayPipe(25 * time.Millisecond)
	srv, err := sftp.NewServer(rwc{c2sR, s2cW})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve()
	t.Cleanup(func() { srv.Close() })
	cl, err := sftp.NewClientPipe(s2cR, c2sW, sftpOptions...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s2cW.Close(); cl.Close() }()               // the server end of the link goes first, or Close waits for it
	data := bytes.Repeat([]byte("0123456789abcdef"), 256<<10) // 4 MiB
	dst := filepath.Join(t.TempDir(), "up.bin")
	st := time.Now()
	// an opaque reader, like the progress meter around the real one: pkg/sftp cannot tell its size
	if err := sftpUpload(context.Background(), sftpSession{cl, func() {}}, dst, struct{ io.Reader }{bytes.NewReader(data)}); err != nil {
		t.Fatal(err)
	}
	took := time.Since(st)
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, data) {
		t.Fatalf("content differs (%d of %d bytes)", len(got), len(data))
	}
	// one write per round trip would be 128 x 50 ms = 6.4 s
	if took > 3*time.Second {
		t.Errorf("4 MiB over a 50 ms round trip took %v: writes are not pipelined", took)
	}
	t.Logf("4 MiB at 50 ms RTT: %v", took)
}
