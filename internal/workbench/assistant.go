package workbench

import (
	"sync"
	"unsafe"

	"kong/internal/streamreveal"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const mdNormalizeCacheSlots = 128

type mdNormalizeCacheEntry struct {
	ptr  uintptr
	n    int
	orig string
	norm string
}

var (
	mdNormalizeCacheMu sync.Mutex
	mdNormalizeCache   [mdNormalizeCacheSlots]mdNormalizeCacheEntry
)

// NormalizeMarkdownText runs Markdown code-span and local-file destination
// normalization with an O(1) identity-backed cache so steady-state frames do
// not rescan unchanged documents on every scroll tick.
func NormalizeMarkdownText(text string) string {
	n := len(text)
	if n == 0 {
		return text
	}
	ptr := uintptr(unsafe.Pointer(unsafe.StringData(text)))
	slot := ((ptr >> 4) ^ uintptr(n)) & (mdNormalizeCacheSlots - 1)

	mdNormalizeCacheMu.Lock()
	e := mdNormalizeCache[slot]
	if e.ptr == ptr && e.n == n && e.orig == text {
		norm := e.norm
		mdNormalizeCacheMu.Unlock()
		return norm
	}
	mdNormalizeCacheMu.Unlock()

	norm := NormalizeMarkdownEscapedCodeSpans(text)
	norm = NormalizeMarkdownFileDestinations(norm)

	mdNormalizeCacheMu.Lock()
	mdNormalizeCache[slot] = mdNormalizeCacheEntry{
		ptr:  ptr,
		n:    n,
		orig: text,
		norm: norm,
	}
	mdNormalizeCacheMu.Unlock()
	return norm
}

// RenderMarkdown renders Markdown as it is written, while streaming says it
// is: text comes in as the user chose.
func RenderMarkdown(text func() string, opts *markdown.Options, streaming func() bool) streamreveal.Reply {
	return RenderReply(text, streaming, streamreveal.Options{Markdown: opts})
}

// RenderReply is RenderMarkdown with more to say about how the text comes in.
func RenderReply(text func() string, streaming func() bool, o streamreveal.Options) streamreveal.Reply {
	return streamreveal.RenderWith(func() string {
		return LiveLinks(NormalizeMarkdownText(text()), o.Markdown)
	}, streaming, o)
}

// ShowMarkdown renders Markdown that is all there.
func ShowMarkdown(text func() string, opts *markdown.Options) ui.Element {
	return RenderMarkdown(text, opts, func() bool { return false }).Element
}
