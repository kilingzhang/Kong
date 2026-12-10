//go:build !ios && !android

package wsfsclient

import (
	"container/list"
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
)

type pathKey struct {
	rootAlias string
	path      string
}

type pageKey struct {
	rootAlias string
	path      string
	pageIndex int64
}

type statCacheEntry struct {
	stat      kongproto.WSFSStat
	expiresAt time.Time
	negative  bool
}

type dirCacheEntry struct {
	entries   []kongproto.WSFSDirEntry
	expiresAt time.Time
}

type pageCacheEntry struct {
	key  pageKey
	data []byte
	gen  uint64
}

// Cache provides strictly bounded in-memory LRU caching for metadata, directory
// listings, negative lookups, and 64 KiB file pages (bypassed for >4 MiB files).
type Cache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	metaTTL  time.Duration
	negTTL   time.Duration

	stats   map[pathKey]statCacheEntry
	dirs    map[pathKey]dirCacheEntry
	pages   map[pageKey]*list.Element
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
		stats:    make(map[pathKey]statCacheEntry),
		dirs:     make(map[pathKey]dirCacheEntry),
		pages:    make(map[pageKey]*list.Element),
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
	if now.After(ent.expiresAt) {
		delete(c.stats, k)
		return kongproto.WSFSStat{}, false, false
	}
	return ent.stat, ent.negative, true
}

// PutStat caches one stat response (and negative=true for ENOENT caching).
func (c *Cache) PutStat(rootAlias, p string, stat kongproto.WSFSStat, negative bool) {
	k := normCacheKey(rootAlias, p)
	ttl := c.metaTTL
	if negative {
		ttl = c.negTTL
	}
	c.mu.Lock()
	c.stats[k] = statCacheEntry{
		stat:      stat,
		negative:  negative,
		expiresAt: time.Now().Add(ttl),
	}
	c.mu.Unlock()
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
		delete(c.dirs, k)
		return nil, false
	}
	out := make([]kongproto.WSFSDirEntry, len(ent.entries))
	copy(out, ent.entries)
	return out, true
}

// PutDir stores directory entries AND seeds individual child stat entries.
func (c *Cache) PutDir(rootAlias, dirPath string, entries []kongproto.WSFSDirEntry) {
	dk := normCacheKey(rootAlias, dirPath)
	now := time.Now()
	c.mu.Lock()
	cp := make([]kongproto.WSFSDirEntry, len(entries))
	copy(cp, entries)
	c.dirs[dk] = dirCacheEntry{
		entries:   cp,
		expiresAt: now.Add(c.metaTTL),
	}
	for _, de := range entries {
		child := de.Name
		if dk.path != "." {
			child = dk.path + "/" + de.Name
		}
		c.stats[pathKey{rootAlias: dk.rootAlias, path: child}] = statCacheEntry{
			stat:      de.Stat,
			expiresAt: now.Add(c.metaTTL),
		}
	}
	c.mu.Unlock()
}

// GetPage retrieves a cached 64 KiB page slice.
func (c *Cache) GetPage(rootAlias, p string, pageIdx int64) ([]byte, bool) {
	k := pageKey{rootAlias: strings.TrimSpace(rootAlias), path: normCacheKey(rootAlias, p).path, pageIndex: pageIdx}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.pages[k]
	if !ok {
		return nil, false
	}
	c.pageLRU.MoveToFront(elem)
	ent := elem.Value.(*pageCacheEntry)
	out := make([]byte, len(ent.data))
	copy(out, ent.data)
	return out, true
}

// PutPage inserts a 64 KiB page into the bounded memory LRU, evicting oldest entries.
func (c *Cache) PutPage(rootAlias, p string, pageIdx int64, data []byte, gen uint64) {
	if int64(len(data)) > c.maxBytes {
		return
	}
	k := pageKey{rootAlias: strings.TrimSpace(rootAlias), path: normCacheKey(rootAlias, p).path, pageIndex: pageIdx}
	cp := make([]byte, len(data))
	copy(cp, data)

	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.pages[k]; ok {
		old := existing.Value.(*pageCacheEntry)
		c.curBytes -= int64(len(old.data))
		old.data = cp
		old.gen = gen
		c.curBytes += int64(len(cp))
		c.pageLRU.MoveToFront(existing)
	} else {
		elem := c.pageLRU.PushFront(&pageCacheEntry{key: k, data: cp, gen: gen})
		c.pages[k] = elem
		c.curBytes += int64(len(cp))
	}
	for c.curBytes > c.maxBytes && c.pageLRU.Len() > 0 {
		back := c.pageLRU.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*pageCacheEntry)
		c.pageLRU.Remove(back)
		delete(c.pages, evicted.key)
		c.curBytes -= int64(len(evicted.data))
	}
}

// InvalidatePath drops stat, parent directory cache, and all data pages for p.
func (c *Cache) InvalidatePath(rootAlias, p string) {
	k := normCacheKey(rootAlias, p)
	parent := "."
	if idx := strings.LastIndexByte(k.path, '/'); idx > 0 {
		parent = k.path[:idx]
	}

	c.mu.Lock()
	delete(c.stats, k)
	delete(c.dirs, k)
	delete(c.dirs, pathKey{rootAlias: k.rootAlias, path: parent})
	for pk, elem := range c.pages {
		if pk.rootAlias == k.rootAlias && (pk.path == k.path || strings.HasPrefix(pk.path, k.path+"/")) {
			ent := elem.Value.(*pageCacheEntry)
			c.pageLRU.Remove(elem)
			delete(c.pages, pk)
			c.curBytes -= int64(len(ent.data))
		}
	}
	if c.curBytes < 0 {
		c.curBytes = 0
	}
	c.mu.Unlock()
}

// Clear wipes all cached metadata and file bytes immediately (zero disk persistence).
func (c *Cache) Clear() {
	c.mu.Lock()
	clear(c.stats)
	clear(c.dirs)
	clear(c.pages)
	c.pageLRU.Init()
	c.curBytes = 0
	c.mu.Unlock()
}

// BytesUsed returns current resident byte count in page LRU.
func (c *Cache) BytesUsed() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.curBytes
}
