//go:build !ios && !android

package wsfsclient

import (
	"context"
	"path"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// A search or a build reads hundreds of small files one after another. Each
// costs two round trips, one to look it up and one to read it, and nearly all
// of that is waiting: 40 files took 7 s over 80 ms. Once a program is seen to
// go through files or folders, what comes next is asked for ahead of it. All of
// it lands in the ordinary cache, under the same rules as what a program asked
// for itself, so nothing gets older here than it could before.

const (
	// walkWindow is how soon after an answer the next request of the same sort
	// must come to count as a program going through files.
	walkWindow = 2 * time.Second
	// smallFileBytes is the largest file fetched ahead: one page.
	smallFileBytes = DefaultPageBytes
	// The first files fetched past the one a program reads are firstAhead,
	// and twice as many each time after, up to aheadFiles and aheadBytes.
	firstAhead = 16
	aheadFiles = 192
	aheadBytes = 512 << 10
	// aheadFolders bounds the listings fetched below a folder, and next to it.
	aheadFolders = 16
	// maxAheadRequests bounds the requests under way for all of this, half
	// of the link's lane for file requests.
	maxAheadRequests = 16
	// longFolderPause is how long a folder whose listing takes several
	// requests is left alone.
	longFolderPause = 30 * time.Second
	// maxAsked bounds what is remembered of earlier requests.
	maxAsked = 4096
)

// pace notices that requests of one sort follow each other closely.
type pace struct {
	last  time.Time
	of    pathKey
	until time.Time
	// going tells whether the last request found a program under way.
	going bool
}

// step notes a request for k and tells whether a program is under way. A
// repeated request for the same path is not a step.
func (p *pace) step(k pathKey, now time.Time) bool {
	if p.of != k && now.Sub(p.last) < walkWindow {
		p.until = now.Add(walkWindow)
	}
	p.last, p.of = now, k
	p.going = now.Before(p.until)
	return p.going
}

// answered notes that a program got its answer. It could not ask for the next
// file before that, however long the road is.
func (w *walkAhead) answered(p *pace) {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	p.last = now
	if p.going {
		p.until = now.Add(walkWindow)
	}
}

type walkAhead struct {
	slots chan struct{}

	mu sync.Mutex
	// reads is the pace of small files that had to be fetched, and lists of
	// the folders a program listed.
	reads, lists pace
	// ahead is how many files are fetched past the one a program reads.
	// readIn is the folder it read in last, and crossing tells that it goes
	// from one folder to the next.
	ahead    int
	readIn   pathKey
	crossing bool
	// lookups is the pace of files looked up one by one, by folder.
	lookupIn pathKey
	lookups  pace
	// listing holds the listings under way.
	listing map[pathKey]chan struct{}
	// asked holds what was fetched ahead and when, so that nothing is
	// fetched twice while its copy could still be good.
	asked map[pathKey]time.Time
	// oneByOne is set when the host cannot send several files in one reply.
	oneByOne bool
	// long holds the folders that take several requests to list.
	long map[pathKey]time.Time
}

func (w *walkAhead) init() {
	w.slots = make(chan struct{}, maxAheadRequests)
	w.listing = make(map[pathKey]chan struct{})
	w.asked = make(map[pathKey]time.Time)
	w.long = make(map[pathKey]time.Time)
}

// claim tells whether k is to be fetched now, and notes that it is.
func (w *walkAhead) claim(k pathKey) bool {
	now := time.Now()
	w.mu.Lock()
	defer w.mu.Unlock()
	if at, ok := w.asked[k]; ok && now.Sub(at) < osMountCacheTTL {
		return false
	}
	if len(w.asked) >= maxAsked {
		for key, at := range w.asked {
			if now.Sub(at) >= osMountCacheTTL {
				delete(w.asked, key)
			}
		}
		if len(w.asked) >= maxAsked {
			return false
		}
	}
	w.asked[k] = now
	return true
}

func (w *walkAhead) release(k pathKey) {
	w.mu.Lock()
	delete(w.asked, k)
	w.mu.Unlock()
}

// smallRead notes that a program reads a small file from its start, and
// fetches the files after it once the program goes through several.
func (c *Client) smallRead(mountRelPath string, cached bool) {
	k := mountKey(mountRelPath)
	now := time.Now()
	c.walk.mu.Lock()
	before := now.Before(c.walk.reads.until)
	walking := before
	if !cached {
		walking = c.walk.reads.step(k, now)
	} else if walking {
		c.walk.reads.until = now.Add(walkWindow)
	}
	if !before {
		c.walk.ahead, c.walk.crossing = firstAhead, false
	} else if c.walk.readIn != parentKey(k) {
		c.walk.crossing = true
	}
	c.walk.readIn = parentKey(k)
	c.walk.mu.Unlock()
	if walking {
		c.filesAhead(path.Dir(mountRelPath), path.Base(mountRelPath))
	}
}

// filesAhead fetches the small files that follow name in a folder, and first
// the listing of the folder when there is none. It waits until half of those it
// fetched before are used up, so that they travel many at a time.
func (c *Client) filesAhead(dir, name string) {
	c.walk.mu.Lock()
	limit := max(c.walk.ahead, firstAhead)
	crossing := c.walk.crossing
	c.walk.mu.Unlock()
	next, listed := c.smallFilesAfter(dir, name, limit)
	if !listed {
		c.listAhead(dir, func() { c.filesAhead(dir, name) })
		return
	}
	if crossing && len(next) < limit {
		parent := path.Dir(path.Clean(dir))
		rootAlias, relPath, _ := ParseVirtualPath(parent)
		folders, _ := c.cache.Following(rootAlias, relPath, path.Base(dir), aheadFolders, isFolder)
		for _, folder := range folders {
			if len(next) >= limit {
				break
			}
			more, _ := c.smallFilesAfter(path.Join(parent, folder.Name), "", limit-len(next))
			next = append(next, more...)
		}
	}
	missing := make([]string, 0, len(next))
	left := int64(aheadBytes)
	for i, file := range next {
		k := mountKey(file.path)
		if c.cache.HasPage(k.rootAlias, k.path, 0) || !c.walk.claim(k) {
			continue
		}
		if len(missing) == 0 && i >= limit/2 {
			c.walk.release(k)
			return
		}
		if left -= file.size; left < 0 {
			c.walk.release(k)
			break
		}
		missing = append(missing, file.path)
	}
	if len(missing) == 0 {
		return
	}
	c.walk.mu.Lock()
	c.walk.ahead = min(2*limit, aheadFiles)
	c.walk.mu.Unlock()
	c.fetchFiles(missing)
}

type smallFile struct {
	path string
	size int64
}

func isFolder(st kongproto.WSFSStat) bool {
	return st.Kind == kongproto.WSFSKindDir && !st.OnDemandOnly
}

// smallFilesAfter lists the small files of a folder after name, or returns false
// when its listing is not cached.
func (c *Client) smallFilesAfter(dir, name string, limit int) (files []smallFile, listed bool) {
	rootAlias, relPath, _ := ParseVirtualPath(dir)
	entries, listed := c.cache.Following(rootAlias, relPath, name, limit, func(st kongproto.WSFSStat) bool {
		return st.Kind == kongproto.WSFSKindFile && st.Size > 0 && st.Size <= smallFileBytes && !st.OnDemandOnly
	})
	for _, entry := range entries {
		file := path.Join(dir, entry.Name)
		if _, _, special := ParseVirtualPath(file); special == "" {
			files = append(files, smallFile{file, entry.Stat.Size})
		}
	}
	return files, listed
}

// lookedUp notes that a file had to be looked up by itself. The second one in
// a folder brings the listing, which answers for all the others.
func (c *Client) lookedUp(mountRelPath string) {
	k := mountKey(mountRelPath)
	if k.path == "." {
		return
	}
	dir := parentKey(k)
	now := time.Now()
	c.walk.mu.Lock()
	if c.walk.lookupIn != dir {
		c.walk.lookupIn, c.walk.lookups = dir, pace{}
	}
	walking := c.walk.lookups.step(k, now)
	c.walk.mu.Unlock()
	if walking {
		c.listAhead(path.Dir(mountRelPath), nil)
	}
}

// folderListed notes that a program listed a folder. One that goes through a
// tree gets the folders below this one and next to it ahead, and one that also
// reads on its way gets the first files of this one.
func (c *Client) folderListed(mountRelPath string) {
	now := time.Now()
	c.walk.mu.Lock()
	walking := c.walk.lists.step(mountKey(mountRelPath), now)
	reading := now.Before(c.walk.reads.until)
	c.walk.mu.Unlock()
	if reading {
		c.filesAhead(mountRelPath, "")
	}
	if !walking {
		return
	}
	c.foldersAhead(mountRelPath, "")
	if clean := path.Clean(mountRelPath); clean != "." && clean != "/" {
		c.foldersAhead(path.Dir(clean), path.Base(clean))
	}
}

func (c *Client) foldersAhead(dir, name string) {
	rootAlias, relPath, _ := ParseVirtualPath(dir)
	next, _ := c.cache.Following(rootAlias, relPath, name, aheadFolders, isFolder)
	for _, entry := range next {
		folder := path.Join(dir, entry.Name)
		if _, _, special := ParseVirtualPath(folder); special != "" {
			continue
		}
		if !c.listAhead(folder, nil) {
			return
		}
	}
}

// listAhead fetches the listing of a folder unless it is cached or under way,
// and runs then once it is there. It returns false when too much is under way.
func (c *Client) listAhead(dir string, then func()) bool {
	k := mountKey(dir)
	if c.cache.DirGen(k.rootAlias, k.path) != 0 {
		return true
	}
	now := time.Now()
	c.walk.mu.Lock()
	defer c.walk.mu.Unlock()
	if c.walk.listing[k] != nil {
		return true
	}
	if at, ok := c.walk.long[k]; ok {
		if now.Sub(at) < longFolderPause {
			return true
		}
		delete(c.walk.long, k)
	}
	select {
	case c.walk.slots <- struct{}{}:
	default:
		return false
	}
	done := make(chan struct{})
	c.walk.listing[k] = done
	go func() {
		_, whole, err := c.fetchListing(c.pieces.ctx, dir, 1)
		<-c.walk.slots
		c.walk.mu.Lock()
		delete(c.walk.listing, k)
		if err == nil && !whole {
			if len(c.walk.long) >= maxAsked {
				clear(c.walk.long)
			}
			c.walk.long[k] = time.Now()
		}
		c.walk.mu.Unlock()
		close(done)
		// Without a cached listing there is nothing to go through: the
		// folder is long, or it changed while the listing was on its way.
		if then != nil && c.cache.DirGen(k.rootAlias, k.path) != 0 {
			then()
		}
	}()
	return true
}

// awaitListing waits for the listing of a folder that is under way.
func (c *Client) awaitListing(ctx context.Context, k pathKey) bool {
	c.walk.mu.Lock()
	done := c.walk.listing[k]
	c.walk.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func mountKey(mountRelPath string) pathKey {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	return normCacheKey(rootAlias, relPath)
}
