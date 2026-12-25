//go:build !ios && !android

package wsfsclient

import (
	"container/list"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func fileStat(name string, size int64) kongproto.WSFSStat {
	return kongproto.WSFSStat{Name: name, Kind: kongproto.WSFSKindFile, Size: size, Mode: 0644}
}

func dirStat(name string) kongproto.WSFSStat {
	return kongproto.WSFSStat{Name: name, Kind: kongproto.WSFSKindDir, Mode: 0755}
}

// checkCacheIndexes fails when the lists that order the entries no longer
// match their maps. A mismatch means entries that can neither be found nor
// evicted, which is memory that never comes back.
func checkCacheIndexes(t *testing.T, c *Cache) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()

	listed := func(l *list.List) map[any]bool {
		keys := make(map[any]bool)
		for e := l.Front(); e != nil; e = e.Next() {
			keys[e.Value] = true
		}
		return keys
	}
	stats := listed(c.statsLRU)
	if len(stats) != len(c.stats) {
		t.Fatalf("stat list has %d entries, the map %d", len(stats), len(c.stats))
	}
	for k := range c.stats {
		if !stats[k] {
			t.Fatalf("stat %+v is in the map and not in the list", k)
		}
	}
	dirs := listed(c.dirsLRU)
	if len(dirs) != len(c.dirs) {
		t.Fatalf("directory list has %d entries, the map %d", len(dirs), len(c.dirs))
	}
	for k := range c.dirs {
		if !dirs[k] {
			t.Fatalf("directory %+v is in the map and not in the list", k)
		}
	}

	pageDifference, dirEntries := 0, 0
	var bytes int64
	for e := c.pageLRU.Front(); e != nil; e = e.Next() {
		ent := e.Value.(*pageCacheEntry)
		if c.pages[ent.path][ent.pageIndex] != e {
			t.Fatalf("page %+v is in the list and not in the map", ent)
		}
		pageDifference++
		bytes += int64(len(ent.data))
	}
	for _, pages := range c.pages {
		pageDifference -= len(pages)
	}
	for _, ent := range c.dirs {
		dirEntries += len(ent.entries)
	}
	if pageDifference != 0 {
		t.Fatalf("page list and page map differ by %d entries", pageDifference)
	}
	if bytes != c.curBytes {
		t.Fatalf("page bytes = %d, counted %d", c.curBytes, bytes)
	}
	if dirEntries != c.dirEntries {
		t.Fatalf("directory entries = %d, counted %d", c.dirEntries, dirEntries)
	}
	below := make(map[pathKey]int)
	count := func(k pathKey) {
		for k.path != "." {
			k = parentKey(k)
			below[k]++
		}
	}
	for k := range c.stats {
		count(k)
	}
	for k := range c.dirs {
		count(k)
	}
	if !maps.Equal(below, c.below) {
		t.Fatalf("below the folders are %v, counted %v", below, c.below)
	}
}

func TestCacheStatLRUEvictsTheLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	c := NewCache(1 << 20)
	const total = maxStatEntries + 500
	for i := 0; i < total; i++ {
		c.PutStat("", fmt.Sprintf("dir/file-%d", i), fileStat("f", int64(i)), false)
	}
	if len(c.stats) != maxStatEntries {
		t.Fatalf("stat entries = %d, want the cap %d", len(c.stats), maxStatEntries)
	}
	if _, _, ok := c.GetStat("", "dir/file-0"); ok {
		t.Fatal("the oldest entry must be evicted first")
	}
	for _, i := range []int{total - 1, total - 2} {
		if _, _, ok := c.GetStat("", fmt.Sprintf("dir/file-%d", i)); !ok {
			t.Fatalf("entry %d is among the newest and must be kept", i)
		}
	}

	// An entry that was read is more recent than the others of its age,
	// so it outlives them.
	const kept = 600
	if _, _, ok := c.GetStat("", fmt.Sprintf("dir/file-%d", kept)); !ok {
		t.Fatal("entry that is about to be read is missing")
	}
	// One entry short of the cap leaves room for the entry that was read.
	for i := 0; i < maxStatEntries-1; i++ {
		c.PutStat("", fmt.Sprintf("new-%d", i), fileStat("n", 0), false)
	}
	if _, _, ok := c.GetStat("", fmt.Sprintf("dir/file-%d", kept)); !ok {
		t.Fatal("a read entry must outlive entries that were not read")
	}
	if _, _, ok := c.GetStat("", fmt.Sprintf("dir/file-%d", kept+1)); ok {
		t.Fatal("an entry that was not read must be evicted")
	}
	if _, _, ok := c.GetStat("", fmt.Sprintf("new-%d", maxStatEntries-2)); !ok {
		t.Fatal("the newest entry must be kept")
	}
	checkCacheIndexes(t, c)
}

func TestCacheDirLRUAndSharedEntryCap(t *testing.T) {
	t.Parallel()
	c := NewCache(1 << 20)
	entry := []kongproto.WSFSDirEntry{
		{Name: "a", Stat: fileStat("a", 1)},
		{Name: "b", Stat: fileStat("b", 2)},
	}
	const total = maxDirEntries + 300
	for i := 0; i < total; i++ {
		c.PutDir("", fmt.Sprintf("dir-%d", i), entry, answer{})
	}
	if len(c.dirs) != maxDirEntries {
		t.Fatalf("listings = %d, want the cap %d", len(c.dirs), maxDirEntries)
	}
	if _, ok := c.GetDir("", "dir-0"); ok {
		t.Fatal("the oldest listing must be evicted first")
	}
	if _, ok := c.GetDir("", fmt.Sprintf("dir-%d", total-1)); !ok {
		t.Fatal("the newest listing must be kept")
	}
	checkCacheIndexes(t, c)

	// Few listings with very many entries share a cap of their own, and
	// storing a listing again does not count its entries twice.
	big := NewCache(1 << 20)
	const perListing = 40000
	names := make([]kongproto.WSFSDirEntry, perListing)
	for i := range names {
		names[i] = kongproto.WSFSDirEntry{Name: fmt.Sprintf("f%d", i), Stat: fileStat("f", 1)}
	}
	for i := 0; i < 6; i++ {
		big.PutDir("", fmt.Sprintf("big-%d", i), names, answer{})
	}
	if big.dirEntries != 6*perListing {
		t.Fatalf("directory entries = %d, want %d", big.dirEntries, 6*perListing)
	}
	big.PutDir("", "big-0", names, answer{})
	if big.dirEntries != 6*perListing {
		t.Fatalf("storing a listing again changed the count to %d, want %d", big.dirEntries, 6*perListing)
	}
	big.PutDir("", "big-6", names, answer{})
	if big.dirEntries > maxCachedDirEntries || big.dirEntries != 6*perListing {
		t.Fatalf("directory entries = %d, want the oldest listing gone and %d left", big.dirEntries, 6*perListing)
	}
	if _, ok := big.GetDir("", "big-1"); ok {
		t.Fatal("the least recently used listing must go first")
	}
	if _, ok := big.GetDir("", "big-0"); !ok {
		t.Fatal("a listing stored again is the most recent one before the new one and must be kept")
	}
	if _, ok := big.GetDir("", "big-6"); !ok {
		t.Fatal("the listing just stored must be kept")
	}
	checkCacheIndexes(t, big)

	// A listing above the entry limit is not kept at all.
	over := make([]kongproto.WSFSDirEntry, maxCachedDirListing+1)
	big.PutDir("", "over", over, answer{})
	if _, ok := big.GetDir("", "over"); ok {
		t.Fatal("a listing above the limit must not be cached")
	}
}

func TestCacheKeepsOutWhatArrivedAfterAnInvalidation(t *testing.T) {
	t.Parallel()
	c := NewCache(1 << 20)
	entries := []kongproto.WSFSDirEntry{{Name: "child", Stat: fileStat("child", 3)}}

	// The listing was requested, a write landed, then the listing came
	// back: it is older than the write and must not hide the new file.
	since := c.Clock()
	c.Forget("", "a")
	c.PutDir("", "a", entries, answer{asked: since})
	if _, ok := c.GetDir("", "a"); ok {
		t.Fatal("a listing that predates an invalidation must not be stored")
	}
	if _, _, ok := c.GetStat("", "a/child"); ok {
		t.Fatal("the stats of such a listing must not be stored either")
	}

	fresh := c.Clock()
	c.PutDir("", "a", entries, answer{asked: fresh})
	if _, ok := c.GetDir("", "a"); !ok {
		t.Fatal("a listing fetched after the last invalidation must be stored")
	}
	if st, neg, ok := c.GetStat("", "a/child"); !ok || neg || st.Size != 3 {
		t.Fatalf("child stat = (%+v, %v, %v)", st, neg, ok)
	}
}

func TestCacheInvalidatePathsDropsThePagesBelowAReportedDirectory(t *testing.T) {
	t.Parallel()
	c := NewCache(1 << 20)
	c.PutPage("", "src/lib/a.go", 0, []byte("a"), kongproto.WSFSStat{}, answer{})
	c.PutPage("", "src/lib/b.go", 0, []byte("b"), kongproto.WSFSStat{}, answer{})
	c.PutPage("", "src/main.go", 0, []byte("m"), kongproto.WSFSStat{}, answer{})
	c.PutPage("", "doc/readme.md", 0, []byte("r"), kongproto.WSFSStat{}, answer{})
	c.PutDir("", "src", []kongproto.WSFSDirEntry{
		{Name: "lib", Stat: dirStat("lib")},
		{Name: "main.go", Stat: fileStat("main.go", 1)},
	}, answer{})

	c.InvalidatePaths([]string{"src/lib", "src/main.go"})
	if _, _, ok := c.GetPage("", "src/lib/a.go", 0); ok {
		t.Fatal("a page below a reported directory must be dropped")
	}
	if _, _, ok := c.GetPage("", "src/lib/b.go", 0); ok {
		t.Fatal("a page below a reported directory must be dropped")
	}
	if _, _, ok := c.GetPage("", "src/main.go", 0); ok {
		t.Fatal("the page of a reported file must be dropped")
	}
	if _, _, ok := c.GetPage("", "doc/readme.md", 0); !ok {
		t.Fatal("a page nowhere near the reported paths must be kept")
	}
	if _, ok := c.GetDir("", "src"); ok {
		t.Fatal("the listing of the directory that holds a reported path must be dropped")
	}
	checkCacheIndexes(t, c)
}

func TestCacheIndexesSurviveMixedOperations(t *testing.T) {
	t.Parallel()
	c := NewCache(64 << 10)
	for round := 0; round < 200; round++ {
		name := fmt.Sprintf("d%d/file-%d", round%7, round)
		c.PutStat("", name, fileStat("f", int64(round)), round%9 == 0)
		if round%3 == 0 {
			c.PutDir("", fmt.Sprintf("d%d", round%7), []kongproto.WSFSDirEntry{
				{Name: fmt.Sprintf("file-%d", round), Stat: fileStat("f", 1)},
			}, answer{})
			c.PutDir("", fmt.Sprintf("d%d/deep/er", round%7), []kongproto.WSFSDirEntry{{Name: "f", Stat: fileStat("f", 1)}}, answer{})
		}
		for page := 0; page < 3; page++ {
			c.PutPage("", name, int64(page), []byte(strings.Repeat("x", 1000)), kongproto.WSFSStat{}, answer{})
		}
		c.GetStat("", name)
		switch round % 4 {
		case 0:
			c.Forget("", name)
		case 1:
			c.Forget("", fmt.Sprintf("d%d", round%7))
		case 2:
			c.InvalidatePaths([]string{name, ".", fmt.Sprintf("d%d", round%7)})
		case 3:
			c.GetPage("", name, 1)
		}
		if round%50 == 49 {
			c.Clear()
		}
	}
	checkCacheIndexes(t, c)
}

func TestCacheClearKeepsNothingAndCountsOn(t *testing.T) {
	t.Parallel()
	c := NewCache(1 << 20)
	c.PutPage("", "a", 0, []byte("a"), kongproto.WSFSStat{}, answer{})
	before := c.Clock()
	c.Clear()
	if got := c.BytesUsed(); got != 0 {
		t.Fatalf("bytes used after Clear = %d", got)
	}
	// Clear is an invalidation too: what was requested before it does
	// not belong in the cache afterwards.
	c.PutPage("", "a", 0, []byte("b"), kongproto.WSFSStat{}, answer{asked: before})
	if _, _, ok := c.GetPage("", "a", 0); ok {
		t.Fatal("a page requested before Clear must not be stored")
	}
	checkCacheIndexes(t, c)
}

func TestCacheEntriesExpire(t *testing.T) {
	c := NewCache(1 << 20)
	c.SetTTLs(20*time.Millisecond, 20*time.Millisecond)
	c.PutStat("", "gone", fileStat("g", 1), false)
	c.PutPage("", "gone", 0, []byte("a"), kongproto.WSFSStat{}, answer{})
	if _, _, ok := c.GetStat("", "gone"); !ok {
		t.Fatal("stat must be fresh right after it was stored")
	}
	time.Sleep(40 * time.Millisecond)
	if _, _, ok := c.GetStat("", "gone"); ok {
		t.Fatal("an expired stat must not be served")
	}
	if _, _, ok := c.GetPage("", "gone", 0); ok {
		t.Fatal("an expired page must not be served")
	}
	if got := c.BytesUsed(); got != 0 {
		t.Fatalf("an expired page gave back nothing: bytes used = %d", got)
	}
	checkCacheIndexes(t, c)
}
