package transfer

// Windows stdin streaming with flow control.
//
// Windows OpenSSH (sshd) loses data or stalls randomly when a lot of stdin arrives before or while the child
// PowerShell reads it: on a real machine uploads of 400-700 KB hung for ever in some runs and finished in under a
// second in others (the 300 KB case also lost the end-of-input). So nothing is sent blindly: the receiving script
// prints "R" when it is ready, then one "+" for every wfiBlockLines lines it has processed, and the sender keeps at most
// wfiWindowBlocks blocks (~117 KB of base64) in flight. The stream ends with a marker line (wfiEndMarker) because the
// end of stdin is not reliable either.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

var (
	wfiBlockLines   = 512
	wfiWindowBlocks = 3
)

var (
	wfiReadyTimeout = 90 * time.Second
	wfiAckTimeout   = 60 * time.Second
	wfiDoneTimeout  = 45 * time.Second // from the last byte sent to the script saying it has read it all
)

// wfiFailTail is appended to a script that follows the protocol: any error is reported to the sender (F) before it is
// rethrown, so the sender stops waiting for a ready signal that will never come. The script must set $w first:
//
//	$w=[Console]::OpenStandardOutput()
const wfiScriptHead = "$w=[Console]::OpenStandardOutput()\n"

// wfiReadLoop is the PowerShell that reads the base64 lines from stdin into $o (a stream), shared by the upload and
// the tar extraction scripts. It prints R, then + per block, and throws if the end marker never arrives.
func wfiReadLoop() string {
	return `$w.WriteByte(82);$w.Flush()
$end=$false;$n=0
foreach($l in $input){
  if($l -eq '#END'){ $end=$true; break }
  if($l.Length -gt 0){ $b=[Convert]::FromBase64String($l.Trim()); $o.Write($b,0,$b.Length) }
  $n++; if(($n % ` + strconv.Itoa(wfiBlockLines) + `) -eq 0){ $o.Flush(); $w.WriteByte(43);$w.Flush() }
}
if(-not $end){ throw 'upload stream ended before the end marker' }
$w.WriteByte(68);$w.Flush()`
}

// wfiTrace, when set (tests), is told about the protocol events.
var wfiTrace func(string)

func trace(s string) {
	if wfiTrace != nil {
		wfiTrace(s)
	}
}

// wfiFlow is the stdout side of the protocol and the credit counter of the sending side.
type wfiFlow struct {
	ready chan struct{}
	fail  chan struct{} // closed when the script reported an error (F)
	fOnce sync.Once
	acks  chan struct{}
	once  sync.Once
	done  chan struct{} // closed when the script has read the whole stream (D)
	dOnce sync.Once
}

func newWfiFlow() *wfiFlow {
	return &wfiFlow{ready: make(chan struct{}), fail: make(chan struct{}), acks: make(chan struct{}, 1<<20), done: make(chan struct{})}
}

// Write receives the script's stdout: R = ready, + = one block processed.
func (f *wfiFlow) Write(p []byte) (int, error) {
	for _, c := range p {
		switch c {
		case 'R':
			trace("ready")
			f.once.Do(func() { close(f.ready) })
		case 'F':
			trace("fail")
			f.fOnce.Do(func() { close(f.fail) })
		case 'D':
			trace("done")
			f.dOnce.Do(func() { close(f.done) })
		case '+':
			trace("ack")
			select {
			case f.acks <- struct{}{}:
			default:
			}
		}
	}
	return len(p), nil
}

// wfiGate is the stdin reader handed to the SSH session. It releases one block of lines at a time, only while fewer
// than wfiWindowBlocks blocks are unacknowledged.
type wfiGate struct {
	ctx      context.Context
	src      *bufio.Reader
	flow     *wfiFlow
	started  bool
	inflight int
	buf      []byte
	done     bool
	cancel   context.CancelFunc
	stalled  atomic.Bool
	finish   *time.Timer
}

func newWfiGate(ctx context.Context, src io.Reader, flow *wfiFlow) *wfiGate {
	return &wfiGate{ctx: ctx, src: bufio.NewReaderSize(src, 64<<10), flow: flow}
}

var errWfiRemote = errors.New("the script on the Windows server failed before reading the data")

var errWfiStall = errors.New("the Windows server stopped accepting data (no acknowledgement); its OpenSSH stdin may be stuck")

func (g *wfiGate) wait(ch <-chan struct{}, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ch:
		return nil
	case <-g.flow.fail:
		return errWfiRemote
	case <-g.ctx.Done():
		return g.ctx.Err()
	case <-t.C:
		g.stall()
		return errWfiStall
	}
}

// stall gives up on the session: the remote side stopped answering.
func (g *wfiGate) stall() {
	g.stalled.Store(true)
	if g.cancel != nil {
		g.cancel()
	}
}

func (g *wfiGate) Read(p []byte) (int, error) {
	for len(g.buf) == 0 {
		if g.done {
			if g.finish == nil {
				// everything is sent: the script must say it has read it all, or the session is stuck
				g.finish = time.AfterFunc(wfiDoneTimeout, g.stall)
				go func() {
					select {
					case <-g.flow.done:
						g.finish.Stop()
					case <-g.ctx.Done():
						g.finish.Stop()
					}
				}()
			}
			return 0, io.EOF
		}
		if !g.started {
			if err := g.wait(g.flow.ready, wfiReadyTimeout); err != nil {
				return 0, err
			}
			g.started = true
		}
		if g.inflight >= wfiWindowBlocks {
			if err := g.wait(g.flow.acks, wfiAckTimeout); err != nil {
				return 0, err
			}
			g.inflight--
		}
		var blk bytes.Buffer
		lines := 0
		for lines < wfiBlockLines {
			l, err := g.src.ReadBytes('\n')
			blk.Write(l)
			if err != nil {
				g.done = true
				if err != io.EOF {
					return 0, err
				}
				break
			}
			lines++
		}
		if lines == wfiBlockLines {
			g.inflight++
		}
		g.buf = blk.Bytes()
		trace("block sent " + strconv.Itoa(lines) + " lines, inflight " + strconv.Itoa(g.inflight))
	}
	n := copy(p, g.buf)
	g.buf = g.buf[n:]
	return n, nil
}

// wfiStdinCommand runs a PowerShell command line whose script follows the protocol above, feeding it data (raw bytes,
// base64-encoded here) and returning when it exits. Remote output other than the protocol bytes is not expected.
func wfiStdinCommand(ctx context.Context, rem Remote, cmd string, data io.Reader) (ExecResult, error) {
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	flow := newWfiFlow()
	gate := newWfiGate(cctx, newBase64Lines(data), flow)
	gate.cancel = cancel
	res, err := rem.ExecIO(cctx, cmd, gate, flow, false)
	if gate.stalled.Load() && ctx.Err() == nil {
		return res, errWfiStall
	}
	return res, err
}
