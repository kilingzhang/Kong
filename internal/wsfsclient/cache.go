//go:build !ios && !android

package wsfsclient

import (
	"container/list"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const (
	DefaultCacheMaxBytes = 256 << 20 // 256 MiB
	DefaultPageBytes     = 64 << 10  // 64 KiB
	DefaultMetaTTL       = 30 * time.Second
	DefaultNegTTL        = 1500 * time.Millisecond

	// File pages are bounded by bytes. Metadata is bounded by the number
	// of entries, so that a walk through a large tree does not keep every
	// path it met for as long as the client lives.
	maxStatEntries = 50000
	maxDirEntries  = 2000
	// Listings also share one cap on their total number of entries,
	// because a single directory can hold as many as maxCachedDirListing.
	maxCachedDirEntries = 256 << 10
	// A longer listing is returned to the caller but not kept.
	maxCachedDirListing = 50000
)

type pathKey struct {
	rootAlias string
	path      string
}

type statCacheEntry struct {
	stat      kongproto.WSFSStat
	expiresAt time.Time
	negative  bool
	// order places the entry among the others from least to most
	// recently used.
	order *list.Element
}

type dirCacheEntry struct {
	entries   []kongproto.WSFSDirEntry
	expiresAt time.Time
	gen       uint64
	order     *list.Element
}

// fileVersion tells one version of a file from another.
type fileVersion struct {
	kind          string
	size          int64
	modTimeUnixMs int64
}

func versionOf(st kongproto.WSFSStat) fileVersion {
	return fileVersion{kind: st.Kind, size: st.Size, modTimeUnixMs: st.ModTimeUnixMs}
}

type pageCacheEntry struct {
	path      pathKey
	pageIndex int64
	data      []byte
	// version is the version of the file the page was read from.
	version   fileVersion
	expiresAt time.Time
}

// Cache provides bounded in-memory caching for metadata, directory listings,
// negative lookups, and 64 KiB file pages (bypassed for >4 MiB files). The
// least recently used entry goes first when a part is full.
type Cache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	metaTTL  time.Duration
	negTTL   time.Duration
	pageTTL  time.Duration
	dirGen   uint64
	// clock counts the invalidations. A caller that fetches data from the
	// host notes it before the request; the store functions keep the data
	// out when it moved meanwhile, because what arrived is then older than
	// what a write or a host change put there while it was on its way.
	clock uint64
	// dirEntries counts the entries of all cached listings together.
	dirEntries int

	stats    map[pathKey]statCacheEntry
	statsLRU *list.List
	dirs     map[pathKey]dirCacheEntry
	dirsLRU  *list.List
	// pages keeps the pages of one file together, so that a change to one
	// file never walks the pages of the others.
	pages   map[pathKey]map[int64]*list.Element
	pageLRU *list.List
}

// NewCache builds a memory-only VFS cache. If maxBytes <= 0, DefaultCacheMaxBytes is used.
func NewCache(maxBytes int64) *Cache {
	if maxBytes <= 0 {
		maxBytes = DefaultCacheMaxBytes
	}
	return &Cache{
		maxBytes: maxBytes,
		metaTTL:  DefaultMetaTTL,
		negTTL:   DefaultNegTTL,
		dirGen:   1,
		// The clock starts at 1: a caller notes it before a request, and
		// 0 is what the store functions take as "do not check".
		clock:    1,
		stats:    make(map[pathKey]statCacheEntry),
		statsLRU: list.New(),
		dirs:     make(map[pathKey]dirCacheEntry),
		dirsLRU:  list.New(),
		pages:    make(map[pathKey]map[int64]*list.Element),
		pageLRU:  list.New(),
	}
}

func normCacheKey(rootAlias, p string) pathKey {
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	if clean == "" {
		clean = "."
	}
	return pathKey{rootAlias: strings.TrimSpace(rootAlias), path: clean}
}

// parentKey names the directory that holds k.
func parentKey(k pathKey) pathKey {
	if idx := strings.LastIndexByte(k.path, '/'); idx > 0 {
		return pathKey{rootAlias: k.rootAlias, path: k.path[:idx]}
	}
	return pathKey{rootAlias: k.rootAlias, path: "."}
}

// underPath tells whether another normalized path is below k. Nothing is
// below the root of a workspace, which keeps the path ".".
func underPath(k pathKey) func(string) bool {
	if k.path == "." {
		return func(string) bool { return false }
	}
	prefix := k.path + "/"
	return func(path string) bool { return strings.HasPrefix(path, prefix) }
}

// GetStat returns a cached stat entry or negative-lookup marker when valid.
func (c *Cache) GetStat(rootAlias, p string) (stat kongproto.WSFSStat, negative bool, ok bool) {
	k := normCacheKey(rootAlias, p)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.stats[k]
	if !found {
		return kongproto.WSFSStat{}, false, false
	}
	// An entry that ran out of time stays: the host's next answer is compared
	// with it, which finds a change that no report announced.
	if now.After(ent.expiresAt) {
		return kongproto.WSFSStat{}, false, false
	}
	c.statsLRU.MoveToFront(ent.order)
	return ent.stat, ent.negative, true
}

// ExpireStat ends the life of a cached stat, so that the host is asked next. The
// entry itself stays for the comparison with the answer. It returns false when
// the cache did not have the file.
func (c *Cache) ExpireStat(rootAlias, p string) bool {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.stats[k]
	if !found || ent.negative {
		return false
	}
	ent.expiresAt = time.Time{}
	c.stats[k] = ent
	return true
}

// removeStatLocked forgets one stat entry. The caller holds the lock.
func (c *Cache) removeStatLocked(k pathKey) {
	if ent, ok := c.stats[k]; ok {
		c.statsLRU.Remove(ent.order)
		delete(c.stats, k)
	}
}

// removeDirLocked forgets one directory listing. The caller holds the lock.
func (c *Cache) removeDirLocked(k pathKey) {
	if ent, ok := c.dirs[k]; ok {
		c.dirsLRU.Remove(ent.order)
		c.dirEntries -= len(ent.entries)
		delete(c.dirs, k)
	}
}

// trimStatsLocked drops the least recently used stat entries until the cap
// holds. The caller holds the lock.
func (c *Cache) trimStatsLocked() {
	for len(c.stats) > maxStatEntries {
		back := c.statsLRU.Back()
		if back == nil {
			return
		}
		c.removeStatLocked(back.Value.(pathKey))
	}
}

// trimDirsLocked drops the least recently used listings until both caps
// hold. The listing named keep stays, so that the one just stored is not
// the one dropped. The caller holds the lock.
func (c *Cache) trimDirsLocked(keep pathKey) {
	for len(c.dirs) > maxDirEntries || c.dirEntries > maxCachedDirEntries {
		back := c.dirsLRU.Back()
		if back == nil || back.Value.(pathKey) == keep {
			return
		}
		c.removeDirLocked(back.Value.(pathKey))
	}
}

// PutStat caches one stat response (and negative=true for ENOENT caching).
func (c *Cache) PutStat(rootAlias, p string, stat kongproto.WSFSStat, negative bool) {
	c.ObserveStat(rootAlias, p, stat, negative, 0)
}

// Clock returns how many invalidations the cache has seen so far.
func (c *Cache) Clock() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clock
}

// ObserveStat stores what the host answered about p, unless something was
// invalidated since the caller read Clock: the answer may then be older than
// that change. It returns whether the host changed p since the client last
// saw it, in which case the copies of the earlier version are gone.
func (c *Cache) ObserveStat(rootAlias, p string, stat kongproto.WSFSStat, negative bool, since uint64) (changed bool) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if since != 0 && c.clock != since {
		return false
	}
	ttl := c.metaTTL
	if negative {
		ttl = c.negTTL
	}
	changed = c.storeStatLocked(k, stat, negative, time.Now().Add(ttl))
	c.trimStatsLocked()
	return changed
}

// storeStatLocked adds or refreshes one stat entry and returns whether it
// replaces another version of the file. Every stat the host sends comes
// through here, so a change that no report announced is found whichever
// request brings the news. The caller holds the lock.
func (c *Cache) storeStatLocked(k pathKey, stat kongproto.WSFSStat, negative bool, expiresAt time.Time) (changed bool) {
	ent, found := c.stats[k]
	if found {
		changed = !ent.negative && (negative || versionOf(ent.stat) != versionOf(stat))
		c.statsLRU.MoveToFront(ent.order)
	} else {
		ent.order = c.statsLRU.PushFront(k)
	}
	if changed {
		c.clock++
		c.dropPagesLocked(k)
		c.removeDirLocked(k)
	}
	ent.stat = stat
	ent.negative = negative
	ent.expiresAt = expiresAt
	c.stats[k] = ent
	return changed
}

// GetDir returns cached readdir_plus entries when still fresh.
func (c *Cache) GetDir(rootAlias, p string) ([]kongproto.WSFSDirEntry, bool) {
	k := normCacheKey(rootAlias, p)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.dirs[k]
	if !found {
		return nil, false
	}
	if now.After(ent.expiresAt) {
		c.removeDirLocked(k)
		return nil, false
	}
	c.dirsLRU.MoveToFront(ent.order)
	out := make([]kongproto.WSFSDirEntry, len(ent.entries))
	copy(out, ent.entries)
	return out, true
}

// PutDir stores directory entries and seeds individual child stat entries.
// It stores nothing when something was invalidated since the caller read
// Clock: the listing was then already out of date when it arrived, and
// storing it would hide a file the program just created for as long as the
// entry lives. It returns the names of the entries the host changed or created
// since the client last asked for them.
func (c *Cache) PutDir(rootAlias, dirPath string, entries []kongproto.WSFSDirEntry, since uint64) (changed []string) {
	dk := normCacheKey(rootAlias, dirPath)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if since != 0 && c.clock != since {
		return nil
	}
	if len(entries) > maxCachedDirListing {
		return nil
	}
	cp := make([]kongproto.WSFSDirEntry, len(entries))
	copy(cp, entries)
	gen := c.dirGen
	c.dirGen++
	ent, found := c.dirs[dk]
	if found {
		c.dirsLRU.MoveToFront(ent.order)
		c.dirEntries -= len(ent.entries)
	} else {
		ent.order = c.dirsLRU.PushFront(dk)
	}
	ent.entries = cp
	ent.expiresAt = now.Add(c.metaTTL)
	ent.gen = gen
	c.dirEntries += len(cp)
	c.dirs[dk] = ent
	expiresAt := now.Add(c.metaTTL)
	for _, de := range entries {
		child := de.Name
		if dk.path != "." {
			child = dk.path + "/" + de.Name
		}
		key := pathKey{rootAlias: dk.rootAlias, path: child}
		// The system of the mount may still hold that this one is missing.
		appeared := c.stats[key].negative
		if c.storeStatLocked(key, de.Stat, false, expiresAt) || appeared {
			changed = append(changed, de.Name)
		}
		if len(c.stats) > maxStatEntries {
			c.trimStatsLocked()
		}
	}
	c.trimDirsLocked(dk)
	return changed
}

// Following returns up to limit entries of a cached listing that come after
// name and that want accepts, or false when no fresh listing is cached.
func (c *Cache) Following(rootAlias, p, name string, limit int, want func(kongproto.WSFSStat) bool) ([]kongproto.WSFSDirEntry, bool) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.dirs[k]
	if !found || time.Now().After(ent.expiresAt) {
		return nil, false
	}
	// Listings are kept in the order of their names.
	from, exact := slices.BinarySearchFunc(ent.entries, name, func(e kongproto.WSFSDirEntry, name string) int {
		return strings.Compare(e.Name, name)
	})
	if exact {
		from++
	}
	var out []kongproto.WSFSDirEntry
	for _, e := range ent.entries[from:] {
		if len(out) == limit {
			break
		}
		if want(e.Stat) {
			out = append(out, e)
		}
	}
	return out, true
}

// DirGen identifies the listing snapshot a cached directory read serves. It
// changes whenever the listing is fetched again, and is 0 while no listing is
// cached. A file system uses it as the directory version it reports to its
// kernel.
func (c *Cache) DirGen(rootAlias, p string) uint64 {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.dirs[k]
	if !found || time.Now().After(ent.expiresAt) {
		return 0
	}
	c.dirsLRU.MoveToFront(ent.order)
	return ent.gen
}

// GetPage retrieves a cached 64 KiB page slice and the version of the file it
// was read from.
func (c *Cache) GetPage(rootAlias, p string, pageIdx int64) ([]byte, fileVersion, bool) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.pages[k][pageIdx]
	if !ok {
		return nil, fileVersion{}, false
	}
	ent := elem.Value.(*pageCacheEntry)
	if c.pageTTL > 0 && time.Now().After(ent.expiresAt) {
		c.dropPageLocked(elem)
		return nil, fileVersion{}, false
	}
	c.pageLRU.MoveToFront(elem)
	out := make([]byte, len(ent.data))
	copy(out, ent.data)
	return out, ent.version, true
}

// dropPageLocked removes one page and gives its memory back. The caller
// holds the lock.
func (c *Cache) dropPageLocked(elem *list.Element) {
	ent := elem.Value.(*pageCacheEntry)
	c.pageLRU.Remove(elem)
	pages := c.pages[ent.path]
	delete(pages, ent.pageIndex)
	if len(pages) == 0 {
		delete(c.pages, ent.path)
	}
	c.curBytes -= int64(len(ent.data))
	if c.curBytes < 0 {
		c.curBytes = 0
	}
}

// dropPagesLocked removes the pages of one file. The caller holds the lock.
func (c *Cache) dropPagesLocked(path pathKey) {
	for _, elem := range c.pages[path] {
		c.dropPageLocked(elem)
	}
}

// SetTTLs changes how long cached metadata and file pages stay valid. A
// page TTL of zero keeps pages until they are invalidated or evicted.
func (c *Cache) SetTTLs(meta, page time.Duration) {
	c.mu.Lock()
	c.metaTTL = meta
	c.pageTTL = page
	c.mu.Unlock()
}

// PutPage stores what one request read from pageIdx on, which may be several
// 64 KiB pages, and the stat that came with it, evicting the oldest pages. Like
// ObserveStat it keeps all of it out when the cache changed since the caller
// read Clock, and returns whether the host changed the file. The pages of a
// file over the bypass size are not kept.
func (c *Cache) PutPage(rootAlias, p string, pageIdx int64, data []byte, stat kongproto.WSFSStat, since uint64) (changed bool) {
	pk := normCacheKey(rootAlias, p)

	c.mu.Lock()
	defer c.mu.Unlock()
	if since != 0 && c.clock != since {
		return false
	}
	changed = c.storeStatLocked(pk, stat, false, time.Now().Add(c.metaTTL))
	c.trimStatsLocked()
	if int64(len(data)) > c.maxBytes || stat.Size > kongproto.WSFSDefaultCacheBypassBytes {
		return changed
	}
	for {
		page := data[:min(len(data), DefaultPageBytes)]
		c.storePageLocked(pk, pageIdx, page, versionOf(stat))
		data = data[len(page):]
		pageIdx++
		if len(data) == 0 {
			break
		}
	}
	for c.curBytes > c.maxBytes && c.pageLRU.Len() > 0 {
		c.dropPageLocked(c.pageLRU.Back())
	}
	return changed
}

// storePageLocked keeps a copy of one page. The caller holds the lock.
func (c *Cache) storePageLocked(pk pathKey, pageIdx int64, data []byte, version fileVersion) {
	ent := &pageCacheEntry{path: pk, pageIndex: pageIdx, data: append([]byte(nil), data...), version: version}
	if c.pageTTL > 0 {
		ent.expiresAt = time.Now().Add(c.pageTTL)
	}
	if existing, ok := c.pages[pk][pageIdx]; ok {
		c.dropPageLocked(existing)
	}
	pages := c.pages[pk]
	if pages == nil {
		pages = make(map[int64]*list.Element)
		c.pages[pk] = pages
	}
	pages[pageIdx] = c.pageLRU.PushFront(ent)
	c.curBytes += int64(len(data))
}

// HasPage tells whether a page is cached and fresh, without using it.
func (c *Cache) HasPage(rootAlias, p string, pageIdx int64) bool {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.pages[k][pageIdx]
	return ok && (c.pageTTL <= 0 || !time.Now().After(elem.Value.(*pageCacheEntry).expiresAt))
}

// InvalidatePath drops the stat and the listing of p, the listing of the
// directory that holds it, and the pages of the files at or below it.
func (c *Cache) InvalidatePath(rootAlias, p string) {
	c.invalidate(rootAlias, p, false)
}

// InvalidateTree does what InvalidatePath does and also forgets the stat and
// the listing of everything below p, for an operation that moves, replaces
// or removes a whole subtree.
func (c *Cache) InvalidateTree(rootAlias, p string) {
	c.invalidate(rootAlias, p, true)
}

// InvalidatePaths forgets what the changed host paths touched, in one pass.
// A change report can name thousands of paths, and every other file
// operation waits while the cache is locked.
func (c *Cache) InvalidatePaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	keys := make([]pathKey, 0, len(paths))
	for _, p := range paths {
		keys = append(keys, normCacheKey("", p))
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock++
	changed := make(map[pathKey]struct{}, len(keys))
	for _, k := range keys {
		changed[k] = struct{}{}
		c.removeStatLocked(k)
		c.removeDirLocked(k)
		c.dropPagesLocked(k)
	}
	for _, k := range keys {
		c.removeDirLocked(parentKey(k))
	}
	// A reported path whose kind is not cached may be a directory that
	// moved, so the pages of the files below it go as well.
	for path := range c.pages {
		if _, own := changed[path]; own {
			continue
		}
		for i := len(path.path) - 1; i > 0; i-- {
			if path.path[i] != '/' {
				continue
			}
			if _, hit := changed[pathKey{rootAlias: path.rootAlias, path: path.path[:i]}]; hit {
				c.dropPagesLocked(path)
				break
			}
		}
	}
}

func (c *Cache) invalidate(rootAlias, p string, tree bool) {
	k := normCacheKey(rootAlias, p)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock++
	// The cached kind tells whether anything can be below the path. A
	// regular file or a link has nothing below it, so the maps are not
	// walked: a write asks this for every chunk it sends.
	ent, found := c.stats[k]
	isFile := found && !ent.negative && time.Now().Before(ent.expiresAt) && ent.stat.Kind != kongproto.WSFSKindDir
	if !isFile {
		under := underPath(k)
		if tree {
			for key := range c.stats {
				if key.rootAlias == k.rootAlias && under(key.path) {
					c.removeStatLocked(key)
				}
			}
			for key := range c.dirs {
				if key.rootAlias == k.rootAlias && under(key.path) {
					c.removeDirLocked(key)
				}
			}
		}
		for path := range c.pages {
			if path.rootAlias == k.rootAlias && under(path.path) {
				c.dropPagesLocked(path)
			}
		}
	}
	c.removeStatLocked(k)
	c.removeDirLocked(k)
	c.dropPagesLocked(k)
	// An entry created, removed, renamed or replaced changed the listing
	// of the directory that holds it.
	c.removeDirLocked(parentKey(k))
}

// Clear wipes all cached metadata and file bytes immediately (zero disk persistence).
func (c *Cache) Clear() {
	c.mu.Lock()
	c.clock++
	clear(c.stats)
	clear(c.dirs)
	clear(c.pages)
	c.statsLRU.Init()
	c.dirsLRU.Init()
	c.pageLRU.Init()
	c.curBytes = 0
	c.dirEntries = 0
	c.mu.Unlock()
}

// BytesUsed returns current resident byte count in page LRU.
func (c *Cache) BytesUsed() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes
}
