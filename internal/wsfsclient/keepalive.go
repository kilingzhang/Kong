//go:build !ios && !android

package wsfsclient

import (
	"bufio"
	"context"
	"encoding/json"
	"time"

	"kong/internal/kongproto"
)

// Two loops keep a mounted workspace usable while it stays mounted. One asks
// the host to extend the lease before it runs out, and keeps asking while the
// host is away. The other reads the changes the host reports, so a file
// another program wrote on the host does not stay stale here until its
// cached copy grows old.

func (c *Client) recordWriteSeq(seq uint64) {
	for {
		cur := c.maxWriteSeq.Load()
		if seq <= cur {
			return
		}
		if c.maxWriteSeq.CompareAndSwap(cur, seq) {
			return
		}
	}
}

func (c *Client) observeGen(gen uint64) {
	for {
		cur := c.workspaceGen.Load()
		if gen <= cur {
			return
		}
		if c.workspaceGen.CompareAndSwap(cur, gen) {
			return
		}
	}
}

func (c *Client) runRenewLoop(ctx context.Context) {
	var lastAttempt time.Time
	timer := time.NewTimer(defaultLeaseRenewInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.renewKick:
		case <-timer.C:
		}
		if ctx.Err() != nil || c.closed.Load() || c.revoked.Load() {
			return
		}
		// Requests keep failing while the host is away, and each one wakes
		// this loop. The gap keeps that from becoming a tight loop; the
		// timer still asks again on its own.
		if time.Since(lastAttempt) < renewMinGap {
			continue
		}
		lastAttempt = time.Now()
		c.renewal.mu.Lock()
		err := c.renew(ctx)
		c.renewal.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if isLeaseGone(err) {
			// The host no longer has this lease: it restarted, or the
			// session let go of the workspace.
			c.revoke()
			return
		}
		wait := defaultLeaseRenewInterval
		if err != nil {
			// The host may be asleep, off the network or starting. Asking
			// again soon is what brings the workspace back by itself.
			wait = renewRetryInterval
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
	}
}

func (c *Client) runChangesLoop(ctx context.Context) {
	for {
		if c.ended(ctx) {
			return
		}
		rc, err := c.transport.OpenChangesStream(ctx, c.att.AttachmentID, c.att.CapabilityToken)
		if err != nil {
			// The host may be away, or it may have let the lease run out.
			// Either way a renewal is what reopens the stream.
			c.kickRenew()
			select {
			case <-ctx.Done():
				return
			case <-time.After(750 * time.Millisecond):
				if c.ended(ctx) {
					return
				}
				continue
			}
		}
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, 16<<10), 1<<20)
		for sc.Scan() {
			var ev kongproto.WSFSChangeEvent
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			c.handleChangeEvent(ev)
		}
		_ = rc.Close()
		if c.ended(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ended tells that this client is closed or its lease was ended by the
// host. A host that is only away does not count.
func (c *Client) ended(ctx context.Context) bool {
	return ctx.Err() != nil || c.closed.Load() || c.revoked.Load()
}

func (c *Client) handleChangeEvent(ev kongproto.WSFSChangeEvent) {
	c.observeGen(ev.WorkspaceGen)
	switch ev.Type {
	case "ping":
		// Every stream opens with the host's current generation. One this
		// beyond what the stream delivered so far means the stream was down
		// while the workspace changed, and the changes in that gap were
		// not delivered: nothing cached can be trusted. The generation a
		// read or a renewal reported does not count: it says the host
		// moved on, not that this client saw each change.
		if ev.WorkspaceGen > c.streamGen.Load() {
			c.cache.Clear()
			c.reportInvalidated(nil)
		}
		c.streamGen.Store(ev.WorkspaceGen)
	case "revoked":
		c.revoke()
	case "changes":
		c.streamGen.Store(ev.WorkspaceGen)
		if ev.Reset {
			c.cache.Clear()
			c.reportInvalidated(nil)
			return
		}
		// This client's own change, which the mount made itself. The reply
		// to the request updates the cache, and on a slow link the report
		// arrives before that reply. Taking it for a change of the host
		// would correct the mount to the size the file had in the middle of
		// a program's writes.
		if ev.OriginAttachmentID == c.att.AttachmentID && ev.OriginWriteSeq > 0 {
			return
		}
		if len(ev.ChangedPaths) > 0 {
			c.InvalidatePaths(ev.ChangedPaths)
		}
	}
}
