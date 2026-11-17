package transfer

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

// RelayBuffer is how many bytes one pipe of a relay (copy between two servers through this machine) holds at most.
// A slow receiving side makes the writer wait instead of letting memory grow.
const RelayBuffer = 4 << 20

// bpipe is a pipe with a fixed-size ring buffer between a writer and a reader goroutine: Write blocks while the buffer
// is full, Read while it is empty. Closing either side (or the context) wakes the other one up.
type bpipe struct {
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	r, n   int // read position and number of bytes held
	werr   error
	wdone  bool
	rerr   error
	rdone  bool
	peak   *atomic.Int64 // highest n seen (tests), may be nil
	unhook func() bool
}

var errPipeClosed = errors.New("relay pipe closed")

func newBPipe(ctx context.Context, size int, peak *atomic.Int64) *bpipe {
	if size <= 0 {
		size = RelayBuffer
	}
	p := &bpipe{buf: make([]byte, size), peak: peak}
	p.cond = sync.NewCond(&p.mu)
	p.unhook = context.AfterFunc(ctx, func() {
		p.CloseWrite(ctx.Err())
		p.CloseRead(ctx.Err())
	})
	return p
}

func (p *bpipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	done := 0
	for done < len(b) {
		for p.n == len(p.buf) && !p.rdone && !p.wdone {
			p.cond.Wait()
		}
		if p.rdone {
			if p.rerr != nil {
				return done, p.rerr
			}
			return done, errPipeClosed
		}
		if p.wdone {
			return done, errPipeClosed
		}
		w := (p.r + p.n) % len(p.buf)
		end := len(p.buf)
		if w < p.r {
			end = p.r
		}
		k := copy(p.buf[w:end], b[done:])
		p.n += k
		done += k
		if p.peak != nil {
			for {
				old := p.peak.Load()
				if int64(p.n) <= old || p.peak.CompareAndSwap(old, int64(p.n)) {
					break
				}
			}
		}
		p.cond.Broadcast()
	}
	return done, nil
}

func (p *bpipe) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.n == 0 && !p.wdone && !p.rdone {
		p.cond.Wait()
	}
	if p.rdone {
		if p.rerr != nil {
			return 0, p.rerr
		}
		return 0, errPipeClosed
	}
	if p.n == 0 {
		if p.werr != nil {
			return 0, p.werr
		}
		return 0, io.EOF
	}
	end := min(p.r+p.n, len(p.buf))
	k := copy(b, p.buf[p.r:end])
	p.r = (p.r + k) % len(p.buf)
	p.n -= k
	if p.n == 0 {
		p.r = 0
	}
	p.cond.Broadcast()
	return k, nil
}

// CloseWrite ends the stream: the reader gets what is buffered, then err (io.EOF when nil).
func (p *bpipe) CloseWrite(err error) {
	p.mu.Lock()
	if !p.wdone {
		p.wdone, p.werr = true, err
	}
	p.cond.Broadcast()
	p.mu.Unlock()
}

// CloseRead stops the reader side: a blocked or later Write fails with err.
func (p *bpipe) CloseRead(err error) {
	p.mu.Lock()
	if !p.rdone {
		p.rdone, p.rerr = true, err
	}
	p.cond.Broadcast()
	p.mu.Unlock()
}

// release forgets the context hook (call when the pipe is no longer used).
func (p *bpipe) release() {
	if p.unhook != nil {
		p.unhook()
	}
}
