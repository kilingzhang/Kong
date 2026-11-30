package previewfmt

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestMermaidRasterCacheEvictsLeastRecentlyUsedPixels(t *testing.T) {
	var cache mermaidRasterCache
	svg := &ui.SVG{}
	first := mermaidRasterKey{svg: svg, w: 2048, h: 2048}
	second := mermaidRasterKey{svg: svg, w: 2047, h: 2048}
	third := mermaidRasterKey{svg: svg, w: 2046, h: 2048}
	firstBitmap, secondBitmap, thirdBitmap := &ui.Bitmap{}, &ui.Bitmap{}, &ui.Bitmap{}
	cache.put(first, firstBitmap)
	cache.put(second, secondBitmap)
	if cache.get(first) != firstBitmap {
		t.Fatal("same dimensions did not reuse the cached bitmap")
	}
	cache.put(third, thirdBitmap)
	if cache.get(first) != firstBitmap || cache.get(second) != nil || cache.get(third) != thirdBitmap {
		t.Fatal("byte budget did not evict the least recently used bitmap")
	}
	if cache.bytes != first.size()+third.size() || cache.bytes > mermaidRasterBudget {
		t.Fatalf("unexpected raster cache size %d", cache.bytes)
	}
	large := mermaidRasterKey{svg: svg, w: 4096, h: 4096}
	largeBitmap := &ui.Bitmap{}
	if cache.put(large, largeBitmap) != largeBitmap || cache.get(large) != nil || cache.get(first) != firstBitmap || cache.get(third) != thirdBitmap {
		t.Fatal("oversized raster displaced cached images")
	}
}
