package core

import (
	"context"

	"github.com/vpsmaster/app-mygo/internal/nettest"
)

// TestMedia probes, from the server, which streaming, music, AI and other services the server's exit IP can use. ids
// is a subset of nettest.MediaIDs() (empty = all); ipv is 4 (default) or 6. Read-only GET requests; the result is
// stored in the test history (kind "media") unless nothing could be probed.
func (c *Core) TestMedia(ctx context.Context, serverID string, ids []string, ipv int) (nettest.MediaResult, error) {
	return c.TestMediaWith(ctx, serverID, nettest.MediaOptions{IDs: ids, IPVersion: ipv})
}

// TestMediaWith is TestMedia with options: opt.OnItem receives every service as soon as it is judged (item, done so
// far, total), while the probe is still running.
func (c *Core) TestMediaWith(ctx context.Context, serverID string, opt nettest.MediaOptions) (nettest.MediaResult, error) {
	return c.Tests.Media(ctx, serverID, c.Runner(serverID), c.Family(serverID), opt)
}
