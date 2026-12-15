//go:build !ios && !android

package wsfsclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	"kong/internal/kongproto"
)

// maxCoalesceBufferBytes is how much one open file handle collects before it is
// sent without waiting for a flush.
const maxCoalesceBufferBytes = 512 << 10

type writeSegment struct {
	offset int64
	data   []byte
}

// WriteBuffer holds pending coalesced writes for one open file handle.
type WriteBuffer struct {
	mu        sync.Mutex
	mountPath string
	rootAlias string
	path      string
	mode      *uint32
	truncate  bool
	create    bool
	exclusive bool
	segments  []writeSegment
	totalSize int
}

// NewWriteBuffer starts a coalesced write buffer for one open file handle.
func (c *Client) NewWriteBuffer(mountRelPath string, create, truncate, exclusive bool, mode *uint32) *WriteBuffer {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	return &WriteBuffer{
		mountPath: mountRelPath,
		rootAlias: rootAlias,
		path:      relPath,
		mode:      mode,
		create:    create,
		truncate:  truncate,
		exclusive: exclusive,
	}
}

// PendingExtent is the end of the range of the writes staged in wb that were
// not sent yet, or 0 when none are left.
func (wb *WriteBuffer) PendingExtent() int64 {
	wb.mu.Lock()
	defer wb.mu.Unlock()
	var end int64
	for _, seg := range wb.segments {
		end = max(end, seg.offset+int64(len(seg.data)))
	}
	return end
}

// StageWrite appends a write chunk into wb and flushes immediately if exceeding 512 KiB.
func (c *Client) StageWrite(ctx context.Context, wb *WriteBuffer, offset int64, data []byte) error {
	if wb == nil {
		return nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)

	wb.mu.Lock()
	wb.segments = append(wb.segments, writeSegment{offset: offset, data: cp})
	wb.totalSize += len(cp)
	needFlush := wb.totalSize >= maxCoalesceBufferBytes
	wb.mu.Unlock()

	if needFlush {
		return c.FlushWriteBuffer(ctx, wb)
	}
	return nil
}

// FlushWriteBuffer writes all coalesced segments synchronously to Host A,
// updating maxWriteSeq and invalidating local cache for the written path.
func (c *Client) FlushWriteBuffer(ctx context.Context, wb *WriteBuffer) error {
	if wb == nil {
		return nil
	}
	wb.mu.Lock()
	pending := wb.segments
	create := wb.create
	truncate := wb.truncate
	exclusive := wb.exclusive
	mode := wb.mode
	wb.segments = nil
	wb.totalSize = 0
	wb.create = false
	wb.truncate = false
	wb.exclusive = false
	wb.mu.Unlock()

	if len(pending) == 0 && !create && !truncate {
		return nil
	}
	// keep puts back what was not written, so that a later flush sends it
	// again, or tells the program about the failure at its own close or
	// flush. Dropping it would lose data the program was told was written.
	keep := func(remaining []writeSegment, first bool) {
		wb.mu.Lock()
		// Segments staged while this flush was running come after the ones
		// it could not send.
		wb.segments = append(remaining, wb.segments...)
		for _, seg := range remaining {
			wb.totalSize += len(seg.data)
		}
		if first {
			wb.create = wb.create || create
			wb.truncate = wb.truncate || truncate
			wb.exclusive = wb.exclusive || exclusive
			if wb.mode == nil {
				wb.mode = mode
			}
		}
		wb.mu.Unlock()
	}
	if len(pending) == 0 {
		if err := c.writeChunkWithIdem(ctx, writeChunkRequest{
			mountPath: wb.mountPath,
			rootAlias: wb.rootAlias,
			relPath:   wb.path,
			create:    create,
			truncate:  truncate,
			exclusive: exclusive,
			mode:      mode,
		}); err != nil {
			keep(nil, true)
			return err
		}
		return nil
	}
	coalesced := coalesceContiguousSegments(pending)
	for i, seg := range coalesced {
		isFirst := i == 0
		if err := c.writeChunkWithIdem(ctx, writeChunkRequest{
			mountPath: wb.mountPath,
			rootAlias: wb.rootAlias,
			relPath:   wb.path,
			offset:    seg.offset,
			data:      seg.data,
			create:    isFirst && create,
			truncate:  isFirst && truncate,
			exclusive: isFirst && exclusive,
			mode:      mode,
		}); err != nil {
			keep(coalesced[i:], isFirst)
			return err
		}
	}
	return nil
}

func coalesceContiguousSegments(segs []writeSegment) []writeSegment {
	if len(segs) <= 1 {
		return segs
	}
	var out []writeSegment
	cur := writeSegment{
		offset: segs[0].offset,
		data:   append([]byte(nil), segs[0].data...),
	}
	for _, next := range segs[1:] {
		if cur.offset+int64(len(cur.data)) == next.offset {
			cur.data = append(cur.data, next.data...)
		} else {
			out = append(out, cur)
			cur = writeSegment{
				offset: next.offset,
				data:   append([]byte(nil), next.data...),
			}
		}
	}
	out = append(out, cur)
	return out
}

type writeChunkRequest struct {
	mountPath string
	rootAlias string
	relPath   string
	offset    int64
	data      []byte
	create    bool
	truncate  bool
	exclusive bool
	mode      *uint32
}

func (c *Client) writeChunkWithIdem(ctx context.Context, req writeChunkRequest) error {
	var rawID [8]byte
	_, _ = rand.Read(rawID[:])
	idemKey := hex.EncodeToString(rawID[:])

	var out kongproto.WSFSWriteOutput
	err := c.callRPC(ctx, "wsfs.write", kongproto.WSFSWriteInput{
		WSFSAuth:       c.auth(),
		RootAlias:      req.rootAlias,
		Path:           req.relPath,
		Offset:         req.offset,
		Data:           req.data,
		Create:         req.create,
		Truncate:       req.truncate,
		Exclusive:      req.exclusive,
		Mode:           req.mode,
		IdempotencyKey: idemKey,
		DeferSync:      c.osMount.Load(),
	}, &out)
	if err != nil {
		c.recheckMissing(ctx, err, req.mountPath)
		return err
	}
	c.recordWriteSeq(out.WriteSeq)
	c.observeGen(out.WorkspaceGen)
	c.cache.InvalidatePath(req.rootAlias, req.relPath)
	c.cache.PutStat(req.rootAlias, req.relPath, out.Stat, false)
	return nil
}
