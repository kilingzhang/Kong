//go:build !ios && !android

package wsfsclient

import (
	"cmp"
	"slices"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// pageIdleAfter is how long the pages of a workspace stay after the last one
// was read. A program that comes back later fetches them again.
const pageIdleAfter = 30 * time.Minute

// pageBudget is what the page caches of all workspaces of this process share.
// Each one alone may fill all of it, and three mounted projects took three
// times that.
type pageBudget struct {
	max int64

	mu     sync.Mutex
	caches map[*Cache]struct{}
	idle   *time.Timer
}

var sharedPages = pageBudget{max: DefaultCacheMaxBytes}

func (b *pageBudget) join(c *Cache) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.caches == nil {
		b.caches = make(map[*Cache]struct{})
	}
	b.caches[c] = struct{}{}
}

func (b *pageBudget) leave(c *Cache) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.caches, c)
}

// pageUse is what one cache holds, and when a page of it was last used.
type pageUse struct {
	cache *Cache
	bytes int64
	used  time.Time
}

// usesLocked lists the caches that hold pages, the one used longest ago first.
func (b *pageBudget) usesLocked() (uses []pageUse, held int64) {
	for c := range b.caches {
		c.mu.Lock()
		use := pageUse{cache: c, bytes: c.curBytes, used: c.pagesUsedAt}
		c.mu.Unlock()
		if use.bytes > 0 {
			uses, held = append(uses, use), held+use.bytes
		}
	}
	slices.SortFunc(uses, func(x, y pageUse) int { return cmp.Compare(x.used.UnixNano(), y.used.UnixNano()) })
	return uses, held
}

// grown makes room after a cache took a page. The caller holds no cache's lock.
func (b *pageBudget) grown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	uses, held := b.usesLocked()
	for _, use := range uses {
		if held <= b.max {
			break
		}
		less := min(held-b.max, use.bytes)
		use.cache.shed(use.bytes - less)
		held -= less
	}
	if b.idle == nil {
		b.idle = time.AfterFunc(pageIdleAfter, b.dropIdle)
	}
}

// dropIdle lets go of the pages of the workspaces nobody reads from, and looks
// again while some hold pages.
func (b *pageBudget) dropIdle() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.idle = nil
	next := time.Duration(0)
	uses, _ := b.usesLocked()
	for _, use := range uses {
		left := pageIdleAfter - time.Since(use.used)
		if left <= 0 {
			use.cache.shed(0)
		} else if next == 0 || left < next {
			next = left
		}
	}
	if next > 0 {
		b.idle = time.AfterFunc(next, b.dropIdle)
	}
}

// ReleaseMemory lets go of the file pages every workspace keeps. They are read
// from the host again when a program needs them.
func ReleaseMemory() {
	sharedPages.mu.Lock()
	defer sharedPages.mu.Unlock()
	for c := range sharedPages.caches {
		c.shed(0)
	}
}

// MemoryUsed is what the file pages of all workspaces take.
func MemoryUsed() int64 {
	sharedPages.mu.Lock()
	defer sharedPages.mu.Unlock()
	_, held := sharedPages.usesLocked()
	return held
}

func (c *Cache) shed(size int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shedLocked(size)
}

// keepPages is Cache.PutPage within what all workspaces may hold together.
func (c *Client) keepPages(rootAlias, p string, pageIdx int64, data []byte, stat kongproto.WSFSStat, from answer) (changed bool) {
	changed = c.cache.PutPage(rootAlias, p, pageIdx, data, stat, from)
	sharedPages.grown()
	return changed
}
