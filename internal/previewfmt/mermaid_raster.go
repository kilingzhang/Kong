package previewfmt

import (
	"container/list"
	"sync"

	"github.com/egoist/mygo/ui"
)

const (
	mermaidRasterMaxSide = 4096
	mermaidRasterBudget  = 32 << 20
	mermaidRasterLimit   = 4 * mermaidCacheLimit
)

type mermaidRasterKey struct {
	svg  *ui.SVG
	w, h int
}

func (k mermaidRasterKey) size() int { return 4 * k.w * k.h }

type mermaidRaster struct {
	key    mermaidRasterKey
	bitmap *ui.Bitmap
}

type mermaidRasterCache struct {
	mu      sync.Mutex
	entries map[mermaidRasterKey]*list.Element
	recent  list.List
	bytes   int
}

var mermaidRasters mermaidRasterCache

// RasterizedBitmap reuses an exact-size bitmap while it is in the shared
// cache. A visible card holds its own reference so a large diagram or an
// eviction never forces it to rasterize again on every frame.
func (r *MermaidRendered) RasterizedBitmap(pw, ph int) *ui.Bitmap {
	if r == nil || r.SVG == nil || pw <= 0 || ph <= 0 {
		return nil
	}
	key := mermaidRasterKey{svg: r.SVG, w: min(pw, mermaidRasterMaxSide), h: min(ph, mermaidRasterMaxSide)}
	if bitmap := mermaidRasters.get(key); bitmap != nil {
		return bitmap
	}
	pixels := key.svg.Image(key.w, key.h, nil)
	if pixels == nil {
		return nil
	}
	return mermaidRasters.put(key, ui.NewBitmap(pixels))
}

func (c *mermaidRasterCache) get(key mermaidRasterKey) *ui.Bitmap {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getLocked(key)
}

func (c *mermaidRasterCache) getLocked(key mermaidRasterKey) *ui.Bitmap {
	if entry := c.entries[key]; entry != nil {
		c.recent.MoveToFront(entry)
		return entry.Value.(mermaidRaster).bitmap
	}
	return nil
}

func (c *mermaidRasterCache) put(key mermaidRasterKey, bitmap *ui.Bitmap) *ui.Bitmap {
	size := key.size()
	if size > mermaidRasterBudget {
		return bitmap
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if current := c.getLocked(key); current != nil {
		return current
	}
	if c.entries == nil {
		c.entries = make(map[mermaidRasterKey]*list.Element)
	}
	for c.bytes+size > mermaidRasterBudget || c.recent.Len() >= mermaidRasterLimit {
		oldest := c.recent.Back()
		oldKey := c.recent.Remove(oldest).(mermaidRaster).key
		delete(c.entries, oldKey)
		c.bytes -= oldKey.size()
	}
	c.entries[key] = c.recent.PushFront(mermaidRaster{key: key, bitmap: bitmap})
	c.bytes += size
	return bitmap
}
