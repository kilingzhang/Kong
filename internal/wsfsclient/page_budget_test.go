//go:build !ios && !android

package wsfsclient

import (
	"fmt"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func fillPages(c *Cache, n int) {
	for i := range n {
		c.PutPage("", fmt.Sprintf("f%d", i), 0, make([]byte, DefaultPageBytes), kongproto.WSFSStat{Kind: kongproto.WSFSKindFile, Size: DefaultPageBytes}, answer{})
	}
}

func TestWorkspacesShareOnePageBudget(t *testing.T) {
	b := &pageBudget{max: 10 * DefaultPageBytes}
	old, busy := NewCache(0), NewCache(0)
	b.join(old)
	b.join(busy)
	fillPages(old, 8)
	b.grown()
	fillPages(busy, 6)
	b.grown()
	if got, want := busy.BytesUsed(), int64(6*DefaultPageBytes); got != want {
		t.Errorf("the workspace in use holds %d bytes, want %d", got, want)
	}
	if got, want := old.BytesUsed(), int64(4*DefaultPageBytes); got != want {
		t.Errorf("the other workspace holds %d bytes, want %d", got, want)
	}
	if !old.HasPage("", "f7", 0) || old.HasPage("", "f0", 0) {
		t.Error("the oldest pages have to go first")
	}
	b.leave(old)
	fillPages(busy, 10)
	b.grown()
	if got, want := busy.BytesUsed(), int64(10*DefaultPageBytes); got != want {
		t.Errorf("alone, a workspace holds %d bytes, want all %d", got, want)
	}
	b.idle.Stop()
}

func TestIdleWorkspaceGivesItsPagesBack(t *testing.T) {
	b := &pageBudget{max: DefaultCacheMaxBytes}
	idle, busy := NewCache(0), NewCache(0)
	b.join(idle)
	b.join(busy)
	fillPages(idle, 3)
	fillPages(busy, 3)
	idle.pagesUsedAt = time.Now().Add(-pageIdleAfter)
	b.dropIdle()
	if idle.BytesUsed() != 0 || busy.BytesUsed() == 0 {
		t.Errorf("idle holds %d bytes, busy %d", idle.BytesUsed(), busy.BytesUsed())
	}
	if b.idle == nil {
		t.Fatal("nobody looks again for the workspace in use")
	}
	b.idle.Stop()
}
