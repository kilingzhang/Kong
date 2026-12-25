package kit

import (
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"
)

// ScrollViewH is how tall sc was in the last frame. Before its first one it is
// the window, so that a long list draws a windowful of rows and not all of them.
func ScrollViewH(c *ui.Context, sc ui.Element) float32 {
	if h := sc.LayoutBounds().H; h > 0 {
		return h
	}
	_, h := c.Size()
	return h
}

func VirtualRowRange(scrollY, viewH, sectionY, rowH, gap float32, n int, overscan float32) (first, last int, topH, botH float32, active bool) {
	if n <= 16 || viewH <= 0 || rowH <= 0 {
		return 0, n, 0, 0, false
	}
	stride := rowH + gap
	if stride <= 0 {
		return 0, n, 0, 0, false
	}
	totalH := float32(n)*rowH + float32(max(0, n-1))*gap
	relTop := scrollY - sectionY - overscan
	relBot := scrollY + viewH - sectionY + overscan
	if relBot <= 0 || relTop >= totalH {
		return 0, 0, totalH, 0, true
	}
	first = int(relTop / stride)
	if first < 0 {
		first = 0
	}
	last = int(relBot/stride) + 1
	if last > n {
		last = n
	}
	if first >= last {
		return 0, 0, totalH, 0, true
	}
	if first == 0 && last == n {
		return 0, n, 0, 0, false
	}
	if first > 0 {
		topH = max(0, float32(first)*stride-gap)
	}
	if last < n {
		botH = max(0, float32(n-last)*stride-gap)
	}
	return first, last, topH, botH, true
}

type virtualChunkKey struct {
	key string
}

type virtualChunkCache struct {
	keySig  string
	total   int
	chunkSz int
	heights []float32
	live    []bool
	mounts  map[int]*virtualChunkMount
}

// virtualChunkMount is a chunk that comes on screen, until its real height is
// known: the one it had may be from before the view got another width.
type virtualChunkMount struct {
	handle ui.Handle
	est    float32
}

// VirtualChunkOpts describes a list of rows of different heights, ListY below
// the top of what Scroll scrolls. Without Scroll its top is in view.
type VirtualChunkOpts struct {
	CacheKey  string
	KeySig    string
	Total     int
	ChunkSize int
	Scroll    *ui.ScrollState
	ListY     float32
	ViewH     float32
	Gap       float32
	Overscan  float32
	FillWidth bool
	KeepAll   bool // draws every row
	KeepLive  bool // keeps the rows that are drawn, for a selection that spans them
	EstRowH   func(int) float32
	RenderRow func(int)
	// Moved is told, before the window shows the frame, that rows above the
	// view are taller by than expected, which moved what is in view. Without
	// it, the list scrolls along.
	Moved func(by float32)
}

// viewY is where the view begins, counted from the top of the list.
func (o VirtualChunkOpts) viewY() float32 {
	if o.Scroll == nil {
		return 0
	}
	y := o.Scroll.Y
	if o.Scroll.MaxY > 0 {
		y = min(y, o.Scroll.MaxY) // a view kept at the end asks for more than there is
	}
	return y - o.ListY
}

// TextInUse reports whether text was pressed since it is about topic. A
// selection, and Select All, take only rows that are drawn, so from then on a
// list keeps them: see KeepAll and KeepLive.
func TextInUse(text ui.Element, topic string) bool {
	pressed := ui.Local(text, "text-in-use", func() string { return "" })
	text.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown {
			*pressed = topic
		}
	})
	return topic != "" && *pressed == topic
}

// measure keeps the heights of the chunks of one list and forgets those of another.
func (ch *virtualChunkCache) measure(o VirtualChunkOpts) int {
	n := (o.Total + o.ChunkSize - 1) / o.ChunkSize
	switch {
	case ch.keySig != o.KeySig || ch.chunkSz != o.ChunkSize:
		*ch = virtualChunkCache{keySig: o.KeySig, chunkSz: o.ChunkSize, heights: make([]float32, n), live: make([]bool, n)}
	case ch.total != o.Total:
		if last := min(ch.total, o.Total) / o.ChunkSize; last < len(ch.heights) {
			ch.heights = ch.heights[:last] // the last chunk of the shorter list is not full
		}
		ch.heights = append(ch.heights, make([]float32, n-len(ch.heights))...)
		if n < len(ch.live) {
			ch.live = ch.live[:n]
		}
		ch.live = append(ch.live, make([]bool, n-len(ch.live))...)
	}
	ch.total = o.Total
	return n
}

// RenderVirtualChunks draws the rows in and around the view, a chunk at a time,
// and leaves room for the others: as much as they took, or a guess.
func RenderVirtualChunks(c *ui.Context, o VirtualChunkOpts) {
	if o.Total <= 0 {
		return
	}
	if o.ChunkSize <= 0 {
		o.ChunkSize = 16
	}
	if o.ViewH <= 0 {
		_, o.ViewH = c.Size()
	}
	ch := ui.Local(c.Root(), virtualChunkKey{key: o.CacheKey}, func() virtualChunkCache { return virtualChunkCache{} })
	n := ch.measure(o)
	overscan := o.Overscan
	if overscan <= 0 {
		overscan = max(float32(280), o.ViewH*0.8)
	}
	topBand, botBand := o.viewY()-overscan, o.viewY()+o.ViewH+overscan
	fill := func(el ui.Element) ui.Element {
		if o.FillWidth {
			return el.FillWidth().MinWidth(0)
		}
		return el.MinWidthPercent(100)
	}
	list := fill(ui.Column(c.Key(o.CacheKey + "-vlist")).Gap(o.Gap).PassThrough())
	list.Draw(func(_ *ui.Painter, r ui.Rect) { ch.keepPlace(c, o, r.Y) })
	list.Children(func() {
		var y float32
		// One box stands for all the chunks between two that are drawn.
		hiddenFrom, hiddenH := -1, float32(0)
		placeHidden := func() {
			if hiddenFrom >= 0 {
				ui.Box(c.Key(o.CacheKey + "-vph-" + strconv.Itoa(hiddenFrom))).FillWidth().Height(hiddenH).Shrink(0)
				hiddenFrom, hiddenH = -1, 0
			}
		}
		for b := range n {
			from := b * o.ChunkSize
			to := min(o.Total, from+o.ChunkSize)
			h := ch.heights[b]
			if h <= 0 {
				for i := from; i < to; i++ {
					h += o.EstRowH(i)
				}
				h += float32(to-from-1) * o.Gap
			}
			wasLive := ch.live[b]
			ch.live[b] = o.KeepAll || o.KeepLive && ch.live[b] || y+h >= topBand && y <= botBand
			if !ch.live[b] {
				if hiddenFrom < 0 {
					hiddenFrom = b
				} else {
					hiddenH += o.Gap
				}
				hiddenH += h
				y += h + o.Gap
				continue
			}
			placeHidden()
			chunk := fill(ui.Column(c.Key(o.CacheKey + "-vc-" + strconv.Itoa(b))).Gap(o.Gap).PassThrough())
			chunk.Children(func() {
				for i := from; i < to; i++ {
					o.RenderRow(i)
				}
			})
			if lb := chunk.LayoutBounds(); lb.H > 0 {
				ch.heights[b], h = lb.H, lb.H
			}
			if !wasLive {
				if ch.mounts == nil {
					ch.mounts = map[int]*virtualChunkMount{}
				}
				ch.mounts[b] = &virtualChunkMount{est: h}
			}
			if m := ch.mounts[b]; m != nil {
				chunk.Bind(&m.handle)
			}
			y += h + o.Gap
		}
		placeHidden()
	})
}

// keepPlace learns how tall the new chunks are, now that they are laid out.
// The view may have been scrolled since they were built.
func (ch *virtualChunkCache) keepPlace(c *ui.Context, o VirtualChunkOpts, listTop float32) {
	var moved float32
	viewTop := listTop + o.viewY()
	for b, m := range ch.mounts {
		if r := m.handle.Bounds(c); r.H > 0 {
			ch.heights[b] = r.H
			if r.Y < viewTop {
				moved += r.H - m.est
			}
		}
	}
	clear(ch.mounts)
	switch s := o.Scroll; {
	case s == nil || math.Abs(float64(moved)) <= 0.5:
	case o.Moved != nil:
		o.Moved(moved)
	case !s.Scrolling():
		s.Y = max(0, min(s.Y+moved, s.MaxY))
		c.Invalidate()
	}
}
