//go:build !ios && !android

package wsfsclient

import (
	"context"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// A program that walks a project asks for its folders one after another, a
// round trip each. A host that reports every change can hand over all listings
// at once instead: they stay true until a report says otherwise.

const (
	// maxTreeEntries bounds what is fetched of a large project. The folders
	// come from the top down, and the rest is asked for as it is needed.
	maxTreeEntries = 20000
	// The tree is fetched again only after treeMinGap, and after
	// treeShare times as long as the last one took.
	treeMinGap = 10 * time.Second
	treeShare  = 20
	// treeUnknownPaths is how many changed paths without their new state
	// make fetching the whole tree again worth it.
	treeUnknownPaths = 64
)

// aheadFetch tells when something of the project is to be fetched before a
// program asks for it.
type aheadFetch struct {
	mu        sync.Mutex
	wanted    bool
	loading   bool
	notBefore time.Time
}

func (t *aheadFetch) want() {
	t.mu.Lock()
	t.wanted = true
	t.mu.Unlock()
}

// begin tells whether the caller is the one to fetch it now.
func (t *aheadFetch) begin(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.wanted || t.loading || now.Before(t.notBefore) {
		return false
	}
	t.wanted, t.loading = false, true
	return true
}

func (t *aheadFetch) end(notBefore time.Time, again bool) {
	t.mu.Lock()
	t.loading, t.notBefore = false, notBefore
	t.wanted = t.wanted || again
	t.mu.Unlock()
}

// forgetAll drops every copy, because changes were missed.
func (c *Client) forgetAll() {
	c.cache.Clear()
	c.tree.want()
	c.startTexts.want()
	c.reportInvalidated(nil)
}

// ExpectAgent says that an agent is about to work in the project. What it looks
// at first comes ahead of it, unless it is here already: the listings, and the
// texts that agents read when they start.
func (c *Client) ExpectAgent() {
	now := time.Now()
	if c.tree.begin(now) {
		go c.fetchTree(c.pieces.ctx)
	}
	if c.startTexts.begin(now) {
		go c.fetchStartTexts(c.pieces.ctx)
	}
}

func (c *Client) fetchStartTexts(ctx context.Context) {
	from := answer{asked: c.cache.Clock()}
	var out kongproto.WSFSReadFilesOutput
	err := c.callRPC(ctx, "wsfs.read_files", &kongproto.WSFSReadFilesInput{AtStart: true}, &out)
	c.observeGen(out.WorkspaceGen)
	from.gen = out.WorkspaceGen
	for _, file := range out.Files {
		c.reportChanged(c.keepPages("", file.Path, 0, file.Data, file.Stat, from), file.Path)
	}
	// From a host that does not know which texts these are, a program gets them
	// one by one.
	c.startTexts.end(time.Now().Add(treeMinGap), err != nil && ClassifyError(err) != ErrorKindUnsupported)
}

// notCached notes that the host has to be asked about the project. A mount that
// has nothing, or lost what it had, then gets all listings.
func (c *Client) notCached() {
	if c.osMount.Load() && c.tree.begin(time.Now()) {
		go c.fetchTree(c.pieces.ctx)
	}
}

func (c *Client) fetchTree(ctx context.Context) {
	began := time.Now()
	entries, after := 0, ""
	for entries < maxTreeEntries {
		asked := c.cache.Clock()
		var out kongproto.WSFSTreeOutput
		if err := c.callRPC(ctx, "wsfs.tree", &kongproto.WSFSTreeInput{After: after}, &out); err != nil {
			// A host without this method lists its folders one by one.
			c.tree.end(time.Now().Add(treeMinGap), ClassifyError(err) != ErrorKindUnsupported)
			return
		}
		c.observeGen(out.WorkspaceGen)
		from := answer{asked: asked, gen: out.WorkspaceGen, reported: true}
		for _, folder := range out.Folders {
			after = folder.Path
			entries += len(folder.Entries)
			c.keepListing(folder.Path, folder.Entries, from)
			if folder.Self != nil {
				c.reportChanged(c.cache.ObserveStat("", folder.Path, *folder.Self, false, from), folder.Path)
			}
		}
		if !out.HasMore || len(out.Folders) == 0 {
			break
		}
	}
	c.tree.end(time.Now().Add(max(treeMinGap, treeShare*time.Since(began))), false)
}

// keepListing adds what only the mount shows to a listing of the host, caches it
// and tells the mount of what changed in it.
func (c *Client) keepListing(mountRelPath string, all []kongproto.WSFSDirEntry, from answer) []kongproto.WSFSDirEntry {
	rootAlias, relPath, _ := ParseVirtualPath(mountRelPath)
	if rootAlias == "" && relPath == "." {
		all = append(all, kongproto.WSFSDirEntry{
			Name: VirtualNoIndexFile,
			Stat: kongproto.WSFSStat{Name: VirtualNoIndexFile, Kind: kongproto.WSFSKindFile, Size: 0, Mode: 0444, ReadOnly: true},
		})
		if len(c.lease.Load().ExtraRoots) > 0 {
			all = append(all, kongproto.WSFSDirEntry{
				Name: VirtualExtraDir,
				Stat: kongproto.WSFSStat{Name: VirtualExtraDir, Kind: kongproto.WSFSKindDir, Mode: 0555, ReadOnly: true},
			})
		}
	}
	slices.SortFunc(all, func(a, b kongproto.WSFSDirEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	if changed := c.cache.PutDir(rootAlias, relPath, all, from); len(changed) > 0 {
		for i, name := range changed {
			changed[i] = path.Join(mountRelPath, name)
		}
		c.reportInvalidated(changed)
	}
	return all
}
