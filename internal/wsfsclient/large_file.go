//go:build !ios && !android

package wsfsclient

import (
	"context"
	"sync"

	"kong/internal/kongproto"
)

// A file over the cache's limit is read straight from the host. One read from
// front to back is fetched ahead in large pieces, which are kept only until the
// program has read them.

const (
	largePieceBytes = 1 << 20
	// largeAhead is how many pieces past the first one in use are under way.
	// Together they leave one place in the link's lane for bulk requests.
	largeAhead = 2
	// maxLargePieces bounds the pieces held for all large files together.
	maxLargePieces = 16
	// maxLargeFiles bounds the files whose reading position is remembered.
	maxLargeFiles = 64
)

type largePiece struct {
	done chan struct{}
	out  kongproto.WSFSReadOutput
	err  error
}

type largeFiles struct {
	mu sync.Mutex
	// next is where the last read of a file ended.
	next   map[pathKey]int64
	pieces map[pieceKey]*largePiece
	// order holds the pieces from oldest to newest.
	order []pieceKey
}

func (l *largeFiles) init() {
	l.next = make(map[pathKey]int64)
	l.pieces = make(map[pieceKey]*largePiece)
}

// goesOn tells whether a read starts where the last one of the file ended.
func (l *largeFiles) goesOn(file pathKey, offset int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	next, ok := l.next[file]
	return ok && next == offset
}

// readUpTo notes how far a file was read and drops the pieces before that, or
// all of them at the end of the file.
func (l *largeFiles) readUpTo(file pathKey, offset int64, eof bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.next) >= maxLargeFiles {
		clear(l.next)
	}
	l.next[file] = offset
	l.dropLocked(func(k pieceKey) bool {
		return k.file == file && (eof || (k.index+1)*largePieceBytes <= offset)
	})
}

func (l *largeFiles) forget(file pathKey) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.next, file)
	l.dropLocked(func(k pieceKey) bool { return k.file == file })
}

func (l *largeFiles) dropLocked(gone func(pieceKey) bool) {
	kept := l.order[:0]
	for _, k := range l.order {
		if gone(k) {
			delete(l.pieces, k)
			continue
		}
		kept = append(kept, k)
	}
	l.order = kept
}

// readLarge reads a range of a file that is not cached.
func (c *Client) readLarge(ctx context.Context, mountRelPath string, offset int64, length int, st kongproto.WSFSStat) ([]byte, bool, error) {
	file := mountKey(mountRelPath)
	if !st.OnDemandOnly && c.large.goesOn(file, offset) && offset < st.Size {
		data, eof, ok := c.readLargePieces(ctx, mountRelPath, file, offset, length, st)
		if ok {
			c.large.readUpTo(file, offset+int64(len(data)), eof)
			return data, eof, nil
		}
		// The file changed or a piece failed: this read asks for itself.
		c.large.forget(file)
	}
	since := c.cache.Clock()
	var out kongproto.WSFSReadOutput
	if err := c.callRPC(ctx, "wsfs.read_bulk", &kongproto.WSFSReadInput{
		RootAlias: file.rootAlias,
		Path:      file.path,
		Offset:    offset,
		Length:    length,
	}, &out); err != nil {
		c.recheckMissing(ctx, err, mountRelPath)
		return nil, false, err
	}
	c.observeGen(out.WorkspaceGen)
	c.reportChanged(c.cache.ObserveStat(file.rootAlias, file.path, out.Stat, false, answer{asked: since, gen: out.WorkspaceGen}), mountRelPath)
	c.large.readUpTo(file, offset+int64(len(out.Data)), out.EOF)
	return out.Data, out.EOF, nil
}

// readLargePieces reads a range from pieces. It returns false when one of them
// failed or is of another version of the file than st.
func (c *Client) readLargePieces(ctx context.Context, mountRelPath string, file pathKey, offset int64, length int, st kongproto.WSFSStat) (data []byte, eof, ok bool) {
	end := min(offset+int64(length), st.Size)
	last := (end - 1) / largePieceBytes
	first := offset / largePieceBytes
	pieces := make([]*largePiece, 0, last-first+1)
	for i := first; i <= max(last, first+largeAhead) && i*largePieceBytes < st.Size; i++ {
		if p := c.fetchLargePiece(file, i); i <= last {
			pieces = append(pieces, p)
		}
	}
	data = make([]byte, 0, end-offset)
	for i, p := range pieces {
		select {
		case <-p.done:
		case <-ctx.Done():
			return nil, false, false
		}
		if p.err != nil || versionOf(p.out.Stat) != versionOf(st) {
			return nil, false, false
		}
		start := (first + int64(i)) * largePieceBytes
		from, to := max(0, offset-start), min(int64(len(p.out.Data)), end-start)
		if from > to {
			return nil, false, false
		}
		data = append(data, p.out.Data[from:to]...)
	}
	if int64(len(data)) != end-offset {
		return nil, false, false
	}
	return data, end >= st.Size, true
}

func (c *Client) fetchLargePiece(file pathKey, index int64) *largePiece {
	k := pieceKey{file: file, index: index}
	c.large.mu.Lock()
	defer c.large.mu.Unlock()
	if p := c.large.pieces[k]; p != nil {
		return p
	}
	for len(c.large.order) >= maxLargePieces {
		delete(c.large.pieces, c.large.order[0])
		c.large.order = c.large.order[1:]
	}
	p := &largePiece{done: make(chan struct{})}
	c.large.pieces[k] = p
	c.large.order = append(c.large.order, k)
	go func() {
		p.err = c.callRPC(c.pieces.ctx, "wsfs.read_bulk", &kongproto.WSFSReadInput{
			RootAlias: file.rootAlias,
			Path:      file.path,
			Offset:    index * largePieceBytes,
			Length:    largePieceBytes,
		}, &p.out)
		if p.err == nil {
			c.observeGen(p.out.WorkspaceGen)
		}
		close(p.done)
	}()
	return p
}
