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
	maxDirEntries  = 8192
	// Listings also share one cap on their total number of entries,
	// because a single directory can hold as many as maxCachedDirListing.
	maxCachedDirEntries = 256 << 10
	// A longer listing is returned to the caller but not kept.
	maxCachedDirListing = 50000
	// reportSilence is how long the host's reports may be silent before what
	// it promised to report on is no longer trusted. It says that it is there
	// every 5 seconds.
	reportSilence = 20 * time.Second
	// maxTouched bounds the changes remembered for replies still on their way.
	maxTouched = 4096
)

// answer says what a reply of the host is worth.
type answer struct {
	// asked is the cache's clock when the request left. What changed after
	// that may be newer than the reply. 0 does not check.
	asked uint64
	// gen is the generation of the workspace the reply was made at.
	gen uint64
	// reported tells that the host reports every change of it, so that it
	// stays true until then.
	reported bool
}

// touch is one change: whatever was asked about the path before is out of date.
type touch struct {
	clock uint64
	path  pathKey
	scope touchScope
	// gen is the generation of the workspace the change made, or 0.
	gen uint64
}

// touchScope says what a change concerns besides the path itself.
type touchScope int

const (
	touchEntry touchScope = iota
	// touchBelow concerns everything below the path as well.
	touchBelow
	// touchDate concerns only the date of a folder.
	touchDate
)

type pathKey struct {
	rootAlias string
	path      string
}

type statCacheEntry struct {
	stat      kongproto.WSFSStat
	expiresAt time.Time
	negative  bool
	reported  bool
	// gen is the generation of the workspace the stat was learned at.
	gen uint64
	// order places the entry among the others from least to most
	// recently used.
	order *list.Element
}

type dirCacheEntry struct {
	entries   []kongproto.WSFSDirEntry
	expiresAt time.Time
	reported  bool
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
	// pagesUsedAt is when a page was last stored or read.
	pagesUsedAt time.Time
	metaTTL     time.Duration
	negTTL      time.Duration
	pageTTL     time.Duration
	dirGen      uint64
	// clock counts the changes, and touched says which paths the latest ones
	// were. A caller that fetches data from the host notes the clock before
	// the request; the store functions keep the data out when its path
	// changed meanwhile, because what arrived is then older than what a write
	// or a host change put there while it was on its way.
	clock   uint64
	touched []touch
	// touchedGen is the highest generation among them.
	touchedGen uint64
	// heardAt is when the host last sent something on its stream of changes.
	heardAt time.Time
	// exactNames tells that the host's file system knows a file by one
	// spelling only.
	exactNames bool
	// dirEntries counts the entries of all cached listings together.
	dirEntries int

	stats    map[pathKey]statCacheEntry
	statsLRU *list.List
	dirs     map[pathKey]dirCacheEntry
	dirsLRU  *list.List
	// below counts the stats and listings cached below each folder, however
	// deep, so that a change of a file never walks all of them.
	below map[pathKey]int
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
		below:    make(map[pathKey]int),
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

// countLocked notes that something at k was added to what is cached, or removed
// from it. The caller holds the lock.
func (c *Cache) countLocked(k pathKey, by int) {
	for k.path != "." {
		k = parentKey(k)
		if c.below[k] += by; c.below[k] == 0 {
			delete(c.below, k)
		}
	}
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

// entryIndex finds a name in a listing, which is kept in the order of names.
func entryIndex(entries []kongproto.WSFSDirEntry, name string) (int, bool) {
	return slices.BinarySearchFunc(entries, name, func(e kongproto.WSFSDirEntry, name string) int {
		return strings.Compare(e.Name, name)
	})
}

// GetStat returns a cached stat entry or negative-lookup marker when valid.
func (c *Cache) GetStat(rootAlias, p string) (stat kongproto.WSFSStat, negative bool, ok bool) {
	k := normCacheKey(rootAlias, p)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, found := c.stats[k]
	// An entry that ran out of time stays: the host's next answer is compared
	// with it, which finds a change that no report announced.
	if !found || !c.statGoodLocked(k, ent, now) {
		stat, exists, known := c.inListingLocked(k, now)
		return stat, known && !exists, known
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
	listed := c.reportedLocked(k)
	if found && ent.negative || !found && !listed {
		return false
	}
	if found {
		ent.expiresAt, ent.reported = time.Time{}, false
		c.stats[k] = ent
	}
	if listed {
		c.removeDirLocked(parentKey(k))
	}
	return true
}

// removeStatLocked forgets one stat entry. The caller holds the lock.
func (c *Cache) removeStatLocked(k pathKey) {
	if ent, ok := c.stats[k]; ok {
		c.statsLRU.Remove(ent.order)
		delete(c.stats, k)
		c.countLocked(k, -1)
	}
}

// removeDirLocked forgets one directory listing. The caller holds the lock.
func (c *Cache) removeDirLocked(k pathKey) {
	if ent, ok := c.dirs[k]; ok {
		c.dirsLRU.Remove(ent.order)
		c.dirEntries -= len(ent.entries)
		delete(c.dirs, k)
		c.countLocked(k, -1)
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
	c.ObserveStat(rootAlias, p, stat, negative, answer{})
}

// Clock returns how many invalidations the cache has seen so far.
func (c *Cache) Clock() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clock
}

// ObserveStat stores what the host answered about p, unless p changed since the
// caller read Clock: the answer may then be older than that change. It returns
// whether the host changed p since the client last saw it, in which case the
// copies of the earlier version are gone.
func (c *Cache) ObserveStat(rootAlias, p string, stat kongproto.WSFSStat, negative bool, from answer) (changed bool) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outdatedLocked(k, from.asked, false) {
		return false
	}
	ttl := c.metaTTL
	if negative {
		ttl = c.negTTL
	}
	changed = c.storeStatLocked(k, stat, negative, time.Now().Add(ttl), from)
	c.trimStatsLocked()
	return changed
}

// storeStatLocked adds or refreshes one stat entry and returns whether it
// replaces another version of the file. Every stat the host sends comes
// through here, so a change that no report announced is found whichever
// request brings the news. The caller holds the lock.
func (c *Cache) storeStatLocked(k pathKey, stat kongproto.WSFSStat, negative bool, expiresAt time.Time, from answer) (changed bool) {
	ent, found := c.stats[k]
	if found {
		changed = !ent.negative && (negative || versionOf(ent.stat) != versionOf(stat))
		c.statsLRU.MoveToFront(ent.order)
	} else {
		ent.order = c.statsLRU.PushFront(k)
		c.countLocked(k, 1)
	}
	if changed {
		c.touchLocked(k, touchEntry, 0)
		c.dropPagesLocked(k)
		if ent.stat.Kind != kongproto.WSFSKindDir || negative || stat.Kind != kongproto.WSFSKindDir || !c.dirs[k].reported {
			c.removeDirLocked(k)
		}
		c.relistLocked(k, stat, !negative)
	}
	ent.stat = stat
	ent.negative = negative
	ent.expiresAt = expiresAt
	ent.gen = from.gen
	ent.reported = !negative && c.reportedLocked(k)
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
	if !c.goodLocked(ent.expiresAt, ent.reported, now) {
		if !ent.reported {
			c.removeDirLocked(k)
		}
		return nil, false
	}
	c.dirsLRU.MoveToFront(ent.order)
	out := make([]kongproto.WSFSDirEntry, len(ent.entries))
	copy(out, ent.entries)
	return out, true
}

// PutDir stores directory entries and seeds individual child stat entries.
// It stores nothing when the folder changed since the caller read Clock: the
// listing was then already out of date when it arrived, and
// storing it would hide a file the program just created for as long as the
// entry lives. It returns the names of the entries the host changed or created
// since the client last asked for them.
func (c *Cache) PutDir(rootAlias, dirPath string, entries []kongproto.WSFSDirEntry, from answer) (changed []string) {
	dk := normCacheKey(rootAlias, dirPath)
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outdatedLocked(dk, from.asked, true) {
		return nil
	}
	if len(entries) > maxCachedDirListing {
		return nil
	}
	cp := make([]kongproto.WSFSDirEntry, len(entries))
	copy(cp, entries)
	c.keepNewerDatesLocked(dk, cp, from.asked)
	gen := c.dirGen
	c.dirGen++
	ent, found := c.dirs[dk]
	if found {
		c.dirsLRU.MoveToFront(ent.order)
		c.dirEntries -= len(ent.entries)
	} else {
		ent.order = c.dirsLRU.PushFront(dk)
		c.countLocked(dk, 1)
	}
	ent.entries = cp
	ent.expiresAt = now.Add(c.metaTTL)
	ent.reported = from.reported
	ent.gen = gen
	c.dirEntries += len(cp)
	c.dirs[dk] = ent
	expiresAt := now.Add(c.metaTTL)
	for _, de := range cp {
		child := de.Name
		if dk.path != "." {
			child = dk.path + "/" + de.Name
		}
		key := pathKey{rootAlias: dk.rootAlias, path: child}
		// The system of the mount may still hold that this one is missing.
		appeared := c.stats[key].negative
		if c.storeStatLocked(key, de.Stat, false, expiresAt, from) || appeared {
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
	if !found || !c.goodLocked(ent.expiresAt, ent.reported, time.Now()) {
		return nil, false
	}
	from, exact := entryIndex(ent.entries, name)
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
	if !found || !c.goodLocked(ent.expiresAt, ent.reported, time.Now()) {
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
	if !c.pageGoodLocked(ent, time.Now()) {
		c.dropPageLocked(elem)
		return nil, fileVersion{}, false
	}
	c.pageLRU.MoveToFront(elem)
	c.pagesUsedAt = time.Now()
	out := make([]byte, len(ent.data))
	copy(out, ent.data)
	return out, ent.version, true
}

// pageGoodLocked tells whether a page may still be used. One of a file the host
// reports on stays as long as the file is the one it was read from. The caller
// holds the lock.
func (c *Cache) pageGoodLocked(ent *pageCacheEntry, now time.Time) bool {
	if c.pageTTL <= 0 || !now.After(ent.expiresAt) {
		return true
	}
	st, found := c.stats[ent.path]
	return found && st.reported && c.statGoodLocked(ent.path, st, now) && versionOf(st.stat) == ent.version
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
// ObserveStat it keeps all of it out when the file changed since the caller
// read Clock, and returns whether the host changed the file. The pages of a
// file over the bypass size are not kept.
func (c *Cache) PutPage(rootAlias, p string, pageIdx int64, data []byte, stat kongproto.WSFSStat, from answer) (changed bool) {
	pk := normCacheKey(rootAlias, p)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.outdatedLocked(pk, from.asked, false) {
		return false
	}
	changed = c.storeStatLocked(pk, stat, false, time.Now().Add(c.metaTTL), from)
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
	c.shedLocked(c.maxBytes)
	return changed
}

// shedLocked lets go of the pages used longest ago until size bytes are left.
func (c *Cache) shedLocked(size int64) {
	for c.curBytes > size && c.pageLRU.Len() > 0 {
		c.dropPageLocked(c.pageLRU.Back())
	}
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
	c.pagesUsedAt = time.Now()
}

// HasPage tells whether a page is cached and fresh, without using it.
func (c *Cache) HasPage(rootAlias, p string, pageIdx int64) bool {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.pages[k][pageIdx]
	return ok && c.pageGoodLocked(elem.Value.(*pageCacheEntry), time.Now())
}

// Forget drops what is cached about p and everything below it, and the listing
// of the directory that holds it.
func (c *Cache) Forget(rootAlias, p string) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forgetLocked(k)
}

func (c *Cache) forgetLocked(k pathKey) {
	c.touchLocked(k, touchBelow, 0)
	c.removeStatLocked(k)
	c.removeDirLocked(k)
	c.dropPagesLocked(k)
	c.removeDirLocked(parentKey(k))
	c.dropBelowLocked(k)
}

// InvalidatePaths forgets what the changed host paths touched, in one pass.
// A change report can name thousands of paths, and every other file
// operation waits while the cache is locked.
func (c *Cache) InvalidatePaths(paths []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidatePathsLocked(paths, 0)
}

func (c *Cache) invalidatePathsLocked(paths []string, gen uint64) {
	if len(paths) == 0 {
		return
	}
	keys := make([]pathKey, 0, len(paths))
	for _, p := range paths {
		keys = append(keys, normCacheKey("", p))
	}
	hadBelow := make(map[pathKey]struct{})
	for _, k := range keys {
		if c.below[k] > 0 {
			hadBelow[k] = struct{}{}
		}
	}
	for _, k := range keys {
		c.touchLocked(k, touchBelow, gen)
		c.removeStatLocked(k)
		c.removeDirLocked(k)
		c.dropPagesLocked(k)
		c.folderChangedLocked(k)
	}
	if len(hadBelow) == 0 {
		return
	}
	// A reported path may be a directory that moved, so what is known below it
	// goes as well.
	below := func(path pathKey) bool {
		for i := len(path.path) - 1; i > 0; i-- {
			if path.path[i] != '/' {
				continue
			}
			if _, hit := hadBelow[pathKey{rootAlias: path.rootAlias, path: path.path[:i]}]; hit {
				return true
			}
		}
		return false
	}
	c.dropWhereLocked(below)
}

// dropWhereLocked forgets everything cached about the paths that gone accepts.
// The caller holds the lock.
func (c *Cache) dropWhereLocked(gone func(pathKey) bool) {
	for k := range c.pages {
		if gone(k) {
			c.dropPagesLocked(k)
		}
	}
	for k := range c.dirs {
		if gone(k) {
			c.removeDirLocked(k)
		}
	}
	for k := range c.stats {
		if gone(k) {
			c.removeStatLocked(k)
		}
	}
}

// folderChangedLocked forgets the listing of the folder that holds k, and its
// date, which a change in it moved along. The caller holds the lock.
func (c *Cache) folderChangedLocked(k pathKey) {
	if k.path == "." {
		return
	}
	dir := parentKey(k)
	c.removeDirLocked(dir)
	if ent, found := c.stats[dir]; found && ent.reported {
		ent.expiresAt, ent.reported = time.Time{}, false
		c.stats[dir] = ent
	}
	if dir.path != "." {
		c.removeDirLocked(parentKey(dir))
	}
}

// dropBelowLocked forgets everything below k. The caller holds the lock.
func (c *Cache) dropBelowLocked(k pathKey) {
	if c.below[k] == 0 {
		return
	}
	under := underPath(k)
	c.dropWhereLocked(func(other pathKey) bool { return other.rootAlias == k.rootAlias && under(other.path) })
}

// Clear wipes all cached metadata and file bytes immediately (zero disk persistence).
func (c *Cache) Clear() {
	c.mu.Lock()
	// Whatever is on its way was asked for before this.
	c.clock += 2
	c.touched, c.touchedGen = c.touched[:0], 0
	clear(c.stats)
	clear(c.dirs)
	clear(c.below)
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
