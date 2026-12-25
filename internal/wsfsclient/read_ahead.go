//go:build !ios && !android

package wsfsclient

import (
	"context"
	"sync"

	"kong/internal/kongproto"
)

// A file is read in pieces that travel together. One piece after another would
// carry one piece per round trip however fast the link is: 64 KiB at a time over
// 80 ms was 0.8 MB/s.

const (
	// pieceBytes is what one request reads: the most one wsfs.read carries.
	pieceBytes = kongproto.WSFSDefaultReadChunkBytes
	piecePages = pieceBytes / DefaultPageBytes
	// maxPieceFetches bounds the pieces under way for one workspace, a
	// quarter of the link's lane for file requests.
	maxPieceFetches = 8
	// readAheadBytes is how far past a request a file read from front to
	// back is fetched.
	readAheadBytes = maxPieceFetches * pieceBytes
)

type pieceKey struct {
	file  pathKey
	index int64
}

// pieceFetch is one piece under way. Everyone who needs it waits for done.
type pieceFetch struct {
	done chan struct{}
	// since is the cache's clock when the request left. What was invalidated
	// after that may be newer than the piece.
	since uint64
	out   kongproto.WSFSReadOutput
	err   error
}

type pieceFetches struct {
	// ctx ends with the client: a piece may serve several readers, so none
	// of them ends it.
	ctx   context.Context
	slots chan struct{}

	mu       sync.Mutex
	underWay map[pieceKey]*pieceFetch
}

func (f *pieceFetches) init() {
	f.ctx = context.Background()
	f.slots = make(chan struct{}, maxPieceFetches)
	f.underWay = make(map[pieceKey]*pieceFetch)
}

// fetchPiece asks the host for one piece, or joins the request for it that is
// under way. slots bounds the requests of its sort. With ahead set the piece is
// only wanted for later: it returns nil when all slots are taken.
func (c *Client) fetchPiece(mountRelPath string, index int64, slots chan struct{}, ahead bool) *pieceFetch {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	key := pieceKey{file: normCacheKey(rootAlias, relPath), index: index}
	since := c.cache.Clock()
	c.pieces.mu.Lock()
	defer c.pieces.mu.Unlock()
	if f := c.pieces.underWay[key]; f != nil && !c.cache.Outdated(key.file.rootAlias, key.file.path, f.since) {
		return f
	}
	holds := false
	if ahead {
		select {
		case slots <- struct{}{}:
			holds = true
		default:
			return nil
		}
	}
	f := &pieceFetch{done: make(chan struct{}), since: since}
	c.pieces.underWay[key] = f
	go func() {
		if !holds {
			slots <- struct{}{}
		}
		c.readPiece(key, f)
		<-slots
		c.arrived(mountRelPath, key, f)
	}()
	return f
}

func (c *Client) readPiece(key pieceKey, f *pieceFetch) {
	f.err = c.callRPC(c.pieces.ctx, "wsfs.read", &kongproto.WSFSReadInput{
		RootAlias: key.file.rootAlias,
		Path:      key.file.path,
		Offset:    key.index * pieceBytes,
		Length:    pieceBytes,
	}, &f.out)
}

// arrived caches a piece and gives it to everyone who waits for it.
func (c *Client) arrived(mountRelPath string, key pieceKey, f *pieceFetch) {
	changed := false
	if f.err == nil {
		c.observeGen(f.out.WorkspaceGen)
		changed = c.keepPages(key.file.rootAlias, key.file.path, key.index*piecePages, f.out.Data, f.out.Stat, answer{asked: f.since, gen: f.out.WorkspaceGen})
	}
	c.pieces.mu.Lock()
	if c.pieces.underWay[key] == f {
		delete(c.pieces.underWay, key)
	}
	c.pieces.mu.Unlock()
	close(f.done)
	c.reportChanged(changed, mountRelPath)
}

// fetchFiles fetches whole small files that a program is about to read, all in
// one request. A program that comes to one of them meanwhile waits for it.
func (c *Client) fetchFiles(files []string) {
	c.walk.mu.Lock()
	oneByOne := c.walk.oneByOne
	c.walk.mu.Unlock()
	if oneByOne || len(files) == 1 {
		for i, file := range files {
			if c.fetchPiece(file, 0, c.walk.slots, true) == nil {
				for _, left := range files[i:] {
					c.walk.release(mountKey(left))
				}
				return
			}
		}
		return
	}
	select {
	case c.walk.slots <- struct{}{}:
	default:
		for _, file := range files {
			c.walk.release(mountKey(file))
		}
		return
	}
	in := &kongproto.WSFSReadFilesInput{}
	fetches := make(map[string]*pieceFetch, len(files))
	since := c.cache.Clock()
	c.pieces.mu.Lock()
	for _, file := range files {
		k := mountKey(file)
		// An extra root is not part of the workspace such a request reads.
		if key := (pieceKey{file: k}); k.rootAlias == "" && c.pieces.underWay[key] == nil {
			f := &pieceFetch{done: make(chan struct{}), since: since}
			c.pieces.underWay[key] = f
			fetches[k.path] = f
			in.Paths = append(in.Paths, k.path)
		}
	}
	c.pieces.mu.Unlock()
	if len(in.Paths) == 0 {
		<-c.walk.slots
		return
	}
	go func() {
		var out kongproto.WSFSReadFilesOutput
		err := c.callRPC(c.pieces.ctx, "wsfs.read_files", in, &out)
		<-c.walk.slots
		if ClassifyError(err) == ErrorKindUnsupported {
			c.walk.mu.Lock()
			c.walk.oneByOne = true
			c.walk.mu.Unlock()
			err = nil
		}
		for _, file := range out.Files {
			if f := fetches[file.Path]; f != nil {
				delete(fetches, file.Path)
				f.out = kongproto.WSFSReadOutput{Data: file.Data, EOF: true, Stat: file.Stat, WorkspaceGen: out.WorkspaceGen}
				c.arrived(file.Path, pieceKey{file: pathKey{path: file.Path}}, f)
			}
		}
		// What the reply left out is asked for by itself: a program may be
		// waiting for it.
		for p, f := range fetches {
			key := pieceKey{file: pathKey{path: p}}
			if err != nil {
				f.err = err
				c.walk.release(key.file)
				c.arrived(p, key, f)
				continue
			}
			go func() {
				c.pieces.slots <- struct{}{}
				c.readPiece(key, f)
				<-c.pieces.slots
				c.arrived(p, key, f)
			}()
		}
	}()
}

// readPages reads a range, from the cache where it can, and otherwise in pieces
// that are asked for together. st is the file as far as it is known, and its
// zero value when it is not. It returns mixed when the parts came from
// different versions of the file, or from another one than st, whose size
// decided how much was asked for.
func (c *Client) readPages(ctx context.Context, mountRelPath string, offset int64, length int, st kongproto.WSFSStat) (result []byte, eof, mixed bool, err error) {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	size := st.Size
	end := offset + int64(length)
	if size > 0 {
		end = min(end, size)
	}
	firstPage, lastPage := offset/DefaultPageBytes, max(offset, end-1)/DefaultPageBytes

	// Read from front to back: the part before this one was just read.
	ahead := offset > 0 && c.cache.HasPage(rootAlias, relPath, (offset-1)/DefaultPageBytes)
	type cachedPage struct {
		data    []byte
		version fileVersion
	}
	pages := make(map[int64]cachedPage, lastPage-firstPage+1)
	fetches := make(map[int64]*pieceFetch)
	for page := firstPage; page <= lastPage; page++ {
		if data, version, ok := c.cache.GetPage(rootAlias, relPath, page); ok {
			pages[page] = cachedPage{data, version}
			continue
		}
		if piece := page / piecePages; fetches[piece] == nil {
			fetches[piece] = c.fetchPiece(mountRelPath, piece, c.pieces.slots, false)
		}
	}
	if ahead {
		stop := min(end+readAheadBytes, size)
		for piece := lastPage/piecePages + 1; piece*pieceBytes < stop; piece++ {
			if !c.cache.HasPage(rootAlias, relPath, piece*piecePages) && c.fetchPiece(mountRelPath, piece, c.pieces.slots, true) == nil {
				break
			}
		}
	}

	result = make([]byte, 0, max(0, end-offset))
	var first fileVersion
	for page := firstPage; page <= lastPage; page++ {
		got, ok := pages[page]
		if !ok {
			f := fetches[page/piecePages]
			select {
			case <-f.done:
			case <-ctx.Done():
				return nil, false, false, ctx.Err()
			}
			if f.err != nil {
				c.recheckMissing(ctx, f.err, mountRelPath)
				return nil, false, false, f.err
			}
			from := int(page%piecePages) * DefaultPageBytes
			data := f.out.Data[min(from, len(f.out.Data)):]
			got = cachedPage{data[:min(len(data), DefaultPageBytes)], versionOf(f.out.Stat)}
		}
		if page == firstPage {
			first = got.version
			mixed = size > 0 && first != versionOf(st)
		}
		mixed = mixed || got.version != first
		from := max(0, offset-page*DefaultPageBytes)
		to := min(int64(len(got.data)), offset+int64(length)-page*DefaultPageBytes)
		if from < to {
			result = append(result, got.data[from:to]...)
		}
		if len(got.data) < DefaultPageBytes {
			return result, true, mixed, nil
		}
	}
	return result, offset+int64(len(result)) >= size && size > 0, mixed, nil
}
