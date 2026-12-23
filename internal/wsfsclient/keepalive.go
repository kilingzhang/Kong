//go:build !ios && !android

package wsfsclient

import (
	"bufio"
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

// Two loops keep a mounted workspace usable while it stays mounted. One asks
// the host to extend the lease before it runs out, and keeps asking while the
// host is away. The other reads the changes the host reports, so a file
// another program wrote on the host does not stay stale here until its
// cached copy grows old.

// writeOrder tells which of the changes made here is the newest.
type writeOrder struct {
	// newest is the highest number the host gave a change.
	newest atomic.Uint64
	// mu keeps the newest reply's view of a path from being replaced by an
	// older one's.
	mu sync.Mutex
}

func (c *Client) recordWriteSeq(seq uint64) {
	for {
		cur := c.writes.newest.Load()
		if seq <= cur {
			return
		}
		if c.writes.newest.CompareAndSwap(cur, seq) {
			return
		}
	}
}

// changed takes in the reply to a change of one path. Several can be under way
// at once and their replies arrive in any order, so only the newest one says
// what the path looks like now. After an older one the path is looked up again.
func (c *Client) changed(rootAlias, relPath string, st kongproto.WSFSStat, writeSeq, gen uint64) {
	c.observeGen(gen)
	c.writes.mu.Lock()
	defer c.writes.mu.Unlock()
	newest := writeSeq >= c.writes.newest.Load()
	c.recordWriteSeq(writeSeq)
	c.cache.InvalidatePath(rootAlias, relPath)
	if newest {
		c.cache.PutStat(rootAlias, relPath, st, false)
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
	var lastAttempt, awaySince time.Time
	toldAway := false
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
		// this loop. The gap keeps that from becoming a tight loop. What woke
		// it waits for the end of the gap: it can be that a turn ended.
		if gap := renewMinGap - time.Since(lastAttempt); gap > 0 {
			timer.Reset(gap)
			continue
		}
		lastAttempt = time.Now()
		c.renewal.mu.Lock()
		err := c.renew(ctx)
		if isLeaseGone(err) && c.reattach != nil {
			// The host restarted. It gives the workspace again unless it no
			// longer has it for this session.
			err = c.attachAgain(ctx)
		}
		c.renewal.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if isLeaseGone(err) {
			// The session let go of the workspace, or the host has it no
			// more.
			c.revoke()
			return
		}
		switch {
		case err == nil:
			awaySince = time.Time{}
		case awaySince.IsZero():
			awaySince = lastAttempt
		case !toldAway && time.Since(awaySince) > c.awayAfter:
			toldAway = true
			if c.onAway != nil {
				go c.onAway()
			}
		}
		if err == nil {
			toldAway = false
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
		auth := c.auth()
		rc, err := c.transport.OpenChangesStream(ctx, auth.AttachmentID, auth.CapabilityToken)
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
		if c.reattach != nil {
			// The host stops, or took the workspace back. Asking for it again
			// tells which.
			c.kickRenew()
			return
		}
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
		if ev.OriginAttachmentID == c.lease.Load().AttachmentID && ev.OriginWriteSeq > 0 {
			return
		}
		if len(ev.ChangedPaths) > 0 {
			c.InvalidatePaths(ev.ChangedPaths)
		}
	}
}
