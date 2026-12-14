package workbench

import (
	"sync"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/streamreveal"
)

var defaultMarkdownOptions = markdown.Options{
	ColorLiterals: true,
	RichTokens:    true,
}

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

// RenderNormalizedMarkdown renders Markdown text that has already passed
// through NormalizeMarkdownText.
func RenderNormalizedMarkdown(c *ui.Context, text string, opts *markdown.Options, streaming bool) ui.Element {
	if opts == nil {
		opts = &defaultMarkdownOptions
	}
	return streamreveal.RenderMarkdown(c, text, opts, streaming)
}

// MarkdownRevealed reports whether a Markdown element finished streaming reveal.
func MarkdownRevealed(el ui.Element) bool {
	return streamreveal.Revealed(el)
}

// RenderMarkdown renders Markdown with the streaming parser when streaming is true.
func RenderMarkdown(c *ui.Context, text string, opts *markdown.Options, streaming bool) ui.Element {
	text = NormalizeMarkdownText(text)
	return RenderNormalizedMarkdown(c, text, opts, streaming)
}
