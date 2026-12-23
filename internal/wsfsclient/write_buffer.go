//go:build !ios && !android

package wsfsclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"sync"

	"kong/internal/kongproto"
)

const (
	// maxCoalesceBufferBytes is how much one open file handle collects before
	// it is sent without waiting for a flush.
	maxCoalesceBufferBytes = 512 << 10
	// maxWritesAhead is how many such pieces of one handle are under way at
	// once. A flush waits for all of them.
	maxWritesAhead = 4
)

type writeSegment struct {
	offset int64
	data   []byte
}

func (s writeSegment) end() int64 { return s.offset + int64(len(s.data)) }

// writeAhead is a piece on its way to the host.
type writeAhead struct {
	from, to int64
	done     chan struct{}
}

// WriteBuffer holds pending coalesced writes for one open file handle.
type WriteBuffer struct {
	// sending is held by whoever sends from the buffer, so that two writes
	// to the same place cannot pass each other.
	sending chan struct{}

	mu sync.Mutex
	// ahead holds the pieces under way, oldest first. None overlap.
	ahead []*writeAhead
	// failed is set when a piece did not arrive. Its data is back in
	// segments, and the program waits for every piece again until one flush
	// went through, so that it hears about the failure.
	failed    bool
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
		sending:   make(chan struct{}, 1),
		mountPath: mountRelPath,
		rootAlias: rootAlias,
		path:      relPath,
		mode:      mode,
		create:    create,
		truncate:  truncate,
		exclusive: exclusive,
	}
}

// PendingExtent is the end of the range of the writes staged in wb that the
// host has not confirmed yet, or 0 when none are left.
func (wb *WriteBuffer) PendingExtent() int64 {
	wb.mu.Lock()
	defer wb.mu.Unlock()
	var end int64
	for _, seg := range wb.segments {
		end = max(end, seg.end())
	}
	for _, piece := range wb.ahead {
		end = max(end, piece.to)
	}
	return end
}

// StageWrite appends a write chunk into wb. Once 512 KiB are staged they are
// sent, and the program goes on writing meanwhile.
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
		return c.sendAhead(ctx, wb)
	}
	return nil
}

// lockSending takes the right to send from wb.
func (wb *WriteBuffer) lockSending(ctx context.Context) error {
	select {
	case wb.sending <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (wb *WriteBuffer) unlockSending() { <-wb.sending }

// awaitAhead waits until at most left pieces are under way.
func (wb *WriteBuffer) awaitAhead(ctx context.Context, left int) error {
	for {
		wb.mu.Lock()
		if len(wb.ahead) <= left {
			wb.mu.Unlock()
			return nil
		}
		oldest := wb.ahead[0]
		wb.mu.Unlock()
		select {
		case <-oldest.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// sendAhead sends what is staged in wb without waiting for the host, unless
// the order matters: the piece that creates or cuts the file goes alone, and
// so does one that overlaps a piece under way.
func (c *Client) sendAhead(ctx context.Context, wb *WriteBuffer) error {
	if err := wb.lockSending(ctx); err != nil {
		return err
	}
	defer wb.unlockSending()
	if err := wb.awaitAhead(ctx, maxWritesAhead-1); err != nil {
		return err
	}
	wb.mu.Lock()
	if len(wb.segments) == 0 {
		wb.mu.Unlock()
		return nil
	}
	piece := &writeAhead{from: wb.segments[0].offset, done: make(chan struct{})}
	for _, seg := range wb.segments {
		piece.from, piece.to = min(piece.from, seg.offset), max(piece.to, seg.end())
	}
	alone := wb.failed || wb.create || wb.truncate || wb.exclusive
	for _, other := range wb.ahead {
		alone = alone || (piece.from < other.to && other.from < piece.to)
	}
	if alone {
		wb.mu.Unlock()
		return c.flushLocked(ctx, wb)
	}
	segments, mode := wb.segments, wb.mode
	wb.segments, wb.totalSize = nil, 0
	wb.ahead = append(wb.ahead, piece)
	wb.mu.Unlock()

	go func() {
		// The program's own request ends before this one does.
		unsent, err := c.writeSegments(c.pieces.ctx, wb, coalesceContiguousSegments(segments), false, false, false, mode)
		wb.mu.Lock()
		if err != nil {
			wb.failed = true
			wb.putBackLocked(unsent)
		}
		wb.ahead = slices.DeleteFunc(wb.ahead, func(p *writeAhead) bool { return p == piece })
		wb.mu.Unlock()
		close(piece.done)
	}()
	return nil
}

// putBackLocked returns what was not written to the front of the buffer, so
// that a later flush sends it again, or tells the program about the failure at
// its own close or flush. Dropping it would lose data the program was told was
// written. Segments staged meanwhile come after it.
func (wb *WriteBuffer) putBackLocked(unsent []writeSegment) {
	wb.segments = append(slices.Clone(unsent), wb.segments...)
	for _, seg := range unsent {
		wb.totalSize += len(seg.data)
	}
}

// FlushWriteBuffer waits for the pieces under way and writes everything else
// staged in wb. It returns nil only once the host has all of it.
func (c *Client) FlushWriteBuffer(ctx context.Context, wb *WriteBuffer) error {
	if wb == nil {
		return nil
	}
	if err := wb.lockSending(ctx); err != nil {
		return err
	}
	defer wb.unlockSending()
	return c.flushLocked(ctx, wb)
}

// flushLocked is FlushWriteBuffer for a caller that holds wb.sending.
func (c *Client) flushLocked(ctx context.Context, wb *WriteBuffer) error {
	if err := wb.awaitAhead(ctx, 0); err != nil {
		return err
	}
	wb.mu.Lock()
	pending := wb.segments
	create, truncate, exclusive, mode := wb.create, wb.truncate, wb.exclusive, wb.mode
	wb.segments, wb.totalSize = nil, 0
	wb.create, wb.truncate, wb.exclusive = false, false, false
	wb.mu.Unlock()

	if len(pending) == 0 && !create && !truncate {
		return nil
	}
	segments := coalesceContiguousSegments(pending)
	if len(segments) == 0 {
		// Creating or cutting a file takes a write without data.
		segments = []writeSegment{{}}
	}
	unsent, err := c.writeSegments(ctx, wb, segments, create, truncate, exclusive, mode)
	wb.mu.Lock()
	defer wb.mu.Unlock()
	wb.failed = err != nil
	if err == nil {
		return nil
	}
	if len(unsent) == len(segments) {
		wb.create = wb.create || create
		wb.truncate = wb.truncate || truncate
		wb.exclusive = wb.exclusive || exclusive
	}
	if len(pending) > 0 {
		wb.putBackLocked(unsent)
	}
	return err
}

// writeSegments writes segments one after another, the first with the flags
// that create or cut the file. It returns those that did not arrive.
func (c *Client) writeSegments(ctx context.Context, wb *WriteBuffer, segments []writeSegment, create, truncate, exclusive bool, mode *uint32) ([]writeSegment, error) {
	for i, seg := range segments {
		first := i == 0
		if err := c.writeChunkWithIdem(ctx, writeChunkRequest{
			mountPath: wb.mountPath,
			rootAlias: wb.rootAlias,
			relPath:   wb.path,
			offset:    seg.offset,
			data:      seg.data,
			create:    first && create,
			truncate:  first && truncate,
			exclusive: first && exclusive,
			mode:      mode,
		}); err != nil {
			return segments[i:], err
		}
	}
	return nil, nil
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
	err := c.callRPC(ctx, "wsfs.write", &kongproto.WSFSWriteInput{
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
	c.changed(req.rootAlias, req.relPath, out.Stat, out.WriteSeq, out.WorkspaceGen)
	return nil
}
