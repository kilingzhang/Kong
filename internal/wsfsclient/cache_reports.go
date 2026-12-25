//go:build !ios && !android

package wsfsclient

import (
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
)

// HeardReports notes that the host's stream of changes is alive.
func (c *Cache) HeardReports() {
	c.mu.Lock()
	c.heardAt = time.Now()
	c.mu.Unlock()
}

// reportsHeard tells whether that stream was alive a moment ago.
func (c *Cache) reportsHeard() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.heardAt) < reportSilence
}

// SetExactNames says whether the host tells file names apart by case.
func (c *Cache) SetExactNames(exact bool) {
	c.mu.Lock()
	c.exactNames = exact
	c.mu.Unlock()
}

// goodLocked tells whether a copy may still be used: it is young, or the host
// reports its changes and is heard. The caller holds the lock.
func (c *Cache) goodLocked(expiresAt time.Time, reported bool, now time.Time) bool {
	return !now.After(expiresAt) || reported && now.Sub(c.heardAt) < reportSilence
}

// statGoodLocked tells whether a cached stat may still be used. The date of a
// folder is only reported when its entries are. The caller holds the lock.
func (c *Cache) statGoodLocked(k pathKey, ent statCacheEntry, now time.Time) bool {
	reported := ent.reported && (ent.stat.Kind != kongproto.WSFSKindDir || c.dirs[k].reported)
	return c.goodLocked(ent.expiresAt, reported, now)
}

// touchLocked counts one change of k. The caller holds the lock.
func (c *Cache) touchLocked(k pathKey, scope touchScope, gen uint64) {
	c.clock++
	if len(c.touched) >= maxTouched {
		c.touched = append(c.touched[:0], c.touched[maxTouched/2:]...)
	}
	c.touched = append(c.touched, touch{clock: c.clock, path: k, scope: scope, gen: gen})
	c.touchedGen = max(c.touchedGen, gen)
}

// overtakenLocked tells whether a later change of k than the one at gen is known
// already. Reports and replies travel by themselves, so either can arrive after
// news that is newer. The caller holds the lock.
func (c *Cache) overtakenLocked(k pathKey, gen uint64) bool {
	if c.touchedGen <= gen {
		return false
	}
	return slices.ContainsFunc(c.touched, func(t touch) bool {
		return t.gen > gen && t.scope != touchDate &&
			(t.path == k || t.scope == touchBelow && t.path.rootAlias == k.rootAlias && underPath(t.path)(k.path))
	})
}

// outdatedLocked tells whether k, or something above it, changed after the clock
// showed asked. A listing is also outdated by a change of an entry of it, and
// not by one of the folder's date. The caller holds the lock.
func (c *Cache) outdatedLocked(k pathKey, asked uint64, listing bool) bool {
	if asked == 0 || asked == c.clock {
		return false
	}
	if len(c.touched) == 0 || c.touched[0].clock > asked+1 {
		return true
	}
	for i := len(c.touched) - 1; i >= 0 && c.touched[i].clock > asked; i-- {
		t := c.touched[i]
		if listing && t.scope == touchDate {
			continue
		}
		if t.path == k || listing && parentKey(t.path) == k ||
			t.scope == touchBelow && t.path.rootAlias == k.rootAlias && underPath(t.path)(k.path) {
			return true
		}
	}
	return false
}

// Outdated tells whether a path changed after the clock showed asked.
func (c *Cache) Outdated(rootAlias, p string, asked uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.outdatedLocked(normCacheKey(rootAlias, p), asked, false)
}

// inListingLocked answers a lookup from the listing of the folder that holds k.
// known is false when there is none to trust, or when the host could open
// another entry under this spelling. The caller holds the lock.
func (c *Cache) inListingLocked(k pathKey, now time.Time) (stat kongproto.WSFSStat, exists, known bool) {
	if k.path == "." {
		return kongproto.WSFSStat{}, false, false
	}
	dir, found := c.dirs[parentKey(k)]
	if !found || !dir.reported || !c.goodLocked(dir.expiresAt, true, now) {
		return kongproto.WSFSStat{}, false, false
	}
	name := k.path[strings.LastIndexByte(k.path, '/')+1:]
	if i, ok := entryIndex(dir.entries, name); ok {
		st := dir.entries[i].Stat
		if st.Kind == kongproto.WSFSKindDir && !c.dirs[k].reported {
			return kongproto.WSFSStat{}, false, false
		}
		return st, true, true
	}
	return kongproto.WSFSStat{}, false, !c.maybeListedLocked(dir.entries, name)
}

// maybeListedLocked tells whether a name that is not in a listing can be another
// spelling of one that is. The caller holds the lock.
func (c *Cache) maybeListedLocked(entries []kongproto.WSFSDirEntry, name string) bool {
	if c.exactNames {
		return false
	}
	return !plainName(name) || slices.ContainsFunc(entries, func(e kongproto.WSFSDirEntry) bool {
		return strings.EqualFold(e.Name, name)
	})
}

// plainName tells that a Mac or Windows computer knows a file by no other
// spelling than this one, upper and lower case apart: no accents, no short name
// such as PROGRA~1, no stream, and no ending that Windows ignores.
func plainName(name string) bool {
	for i := range len(name) {
		if ch := name[i]; ch >= 0x80 || ch == '~' || ch == ':' {
			return false
		}
	}
	return !strings.HasSuffix(name, ".") && !strings.HasSuffix(name, " ")
}

// relistLocked puts what is at k now into the cached listing of its folder. A
// listing that may have it under another spelling is forgotten instead. The
// caller holds the lock.
func (c *Cache) relistLocked(k pathKey, stat kongproto.WSFSStat, exists bool) {
	dk := parentKey(k)
	dir, found := c.dirs[dk]
	if !found || k.path == "." {
		return
	}
	name := k.path[strings.LastIndexByte(k.path, '/')+1:]
	i, listed := entryIndex(dir.entries, name)
	switch {
	case exists && listed:
		dir.entries[i].Stat = stat
	case exists && c.maybeListedLocked(dir.entries, name):
		c.removeDirLocked(dk)
		return
	case exists:
		dir.entries = slices.Insert(dir.entries, i, kongproto.WSFSDirEntry{Name: name, Stat: stat})
		c.dirEntries++
	case listed:
		dir.entries = slices.Delete(dir.entries, i, i+1)
		c.dirEntries--
	}
	dir.gen = c.dirGen
	c.dirGen++
	c.dirs[dk] = dir
}

// reportedLocked tells whether the host reports the changes of k: it does for
// the entries of a listing it promised that for, by the names in it, and for the
// root when its own listing is one. The caller holds the lock.
func (c *Cache) reportedLocked(k pathKey) bool {
	if k.path == "." {
		return c.dirs[k].reported
	}
	dir := c.dirs[parentKey(k)]
	if !dir.reported {
		return false
	}
	_, listed := entryIndex(dir.entries, k.path[strings.LastIndexByte(k.path, '/')+1:])
	return listed
}

// Wrote stores what a change made here left at p. The rest of the folder stays
// as it is known when the host reports on it.
func (c *Cache) Wrote(rootAlias, p string, stat kongproto.WSFSStat, gen uint64) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overtakenLocked(k, gen) {
		c.forgetLocked(k)
		return
	}
	c.replaceLocked(k, stat, true, gen)
	if dir := parentKey(k); !c.dirs[dir].reported {
		// Nobody says what else happened in the folder.
		c.removeDirLocked(dir)
	}
	c.trimStatsLocked()
}

// Removed forgets what was at p, after a change made here took it away.
func (c *Cache) Removed(rootAlias, p string, gen uint64) {
	k := normCacheKey(rootAlias, p)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.overtakenLocked(k, gen) {
		c.forgetLocked(k)
		return
	}
	c.replaceLocked(k, kongproto.WSFSStat{}, false, gen)
	if dir := parentKey(k); !c.dirs[dir].reported {
		c.removeDirLocked(dir)
	}
}

// replaceLocked takes in what is at k now. The copies of what was there, and of
// everything below it, are gone. The caller holds the lock.
func (c *Cache) replaceLocked(k pathKey, stat kongproto.WSFSStat, exists bool, gen uint64) {
	c.touchLocked(k, touchBelow, gen)
	c.dropPagesLocked(k)
	c.removeDirLocked(k)
	c.dropBelowLocked(k)
	c.relistLocked(k, stat, exists)
	if exists {
		c.storeStatLocked(k, stat, false, time.Now().Add(c.metaTTL), answer{gen: gen})
	} else {
		c.removeStatLocked(k)
	}
}

// Reported takes in what the host says about the paths that changed. What it
// says nothing about is forgotten and asked for again.
func (c *Cache) Reported(changed []string, stats []kongproto.WSFSChangedStat, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	told := make(map[string]bool, len(stats))
	for _, s := range stats {
		k := normCacheKey("", s.Path)
		if s.Folder {
			if s.Stat != nil {
				c.folderDateLocked(k, *s.Stat, gen)
			}
			continue
		}
		if ent, found := c.stats[k]; found && ent.gen >= gen {
			// A reply learned something at the same time or later. When it
			// says something else, only the host knows what is right.
			told[s.Path] = s.Stat != nil && !ent.negative && sameStat(ent.stat, *s.Stat)
			continue
		}
		if c.overtakenLocked(k, gen) {
			continue
		}
		told[s.Path] = true
		if s.Stat == nil {
			c.replaceLocked(k, kongproto.WSFSStat{}, false, gen)
		} else {
			c.replaceLocked(k, *s.Stat, true, gen)
		}
	}
	unknown := make([]string, 0, len(changed))
	for _, p := range changed {
		if !told[p] {
			unknown = append(unknown, p)
		}
	}
	c.trimStatsLocked()
	c.invalidatePathsLocked(unknown, gen)
}

// sameStat compares two stats without the time of the last access, which
// nobody reports.
func sameStat(a, b kongproto.WSFSStat) bool {
	a.AccessTimeUnixMs, b.AccessTimeUnixMs = 0, 0
	return a == b
}

// folderDateLocked takes in the new date of a folder of which the entries are
// reported by themselves. The caller holds the lock.
func (c *Cache) folderDateLocked(k pathKey, stat kongproto.WSFSStat, gen uint64) {
	ent, found := c.stats[k]
	if found && (ent.negative || ent.stat.Kind != kongproto.WSFSKindDir) {
		return
	}
	c.touchLocked(k, touchDate, gen)
	if found && ent.gen >= gen {
		// The one with the later date is the newer one.
		if stat.ModTimeUnixMs <= ent.stat.ModTimeUnixMs {
			return
		}
	}
	if found {
		ent.stat, ent.gen = stat, max(ent.gen, gen)
		c.stats[k] = ent
	}
	c.relistKnownLocked(k, stat)
}

// relistKnownLocked corrects an entry of a cached listing, and adds none. The
// caller holds the lock.
func (c *Cache) relistKnownLocked(k pathKey, stat kongproto.WSFSStat) {
	dir := c.dirs[parentKey(k)]
	if _, listed := entryIndex(dir.entries, k.path[strings.LastIndexByte(k.path, '/')+1:]); listed {
		c.relistLocked(k, stat, true)
	}
}

// keepNewerDatesLocked corrects a listing by the dates of its folders that
// arrived while it was on its way. The caller holds the lock.
func (c *Cache) keepNewerDatesLocked(dk pathKey, entries []kongproto.WSFSDirEntry, asked uint64) {
	for i := len(c.touched) - 1; asked != 0 && i >= 0 && c.touched[i].clock > asked; i-- {
		t := c.touched[i]
		if t.scope != touchDate || t.path.path == "." || parentKey(t.path) != dk {
			continue
		}
		ent, found := c.stats[t.path]
		at, listed := entryIndex(entries, t.path.path[strings.LastIndexByte(t.path.path, '/')+1:])
		if found && listed && !ent.negative && ent.stat.Kind == entries[at].Stat.Kind && ent.stat.ModTimeUnixMs > entries[at].Stat.ModTimeUnixMs {
			entries[at].Stat = ent.stat
		}
	}
}
