package workbench

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// RenderMarkdown renders Markdown with the streaming parser when streaming is true.
func RenderMarkdown(c *ui.Context, text string, opts *markdown.Options, streaming bool) ui.Element {
	text = NormalizeMarkdownFileDestinations(text)
	if streaming {
		return markdown.Stream(c, text, opts)
	}
	return markdown.View(c, text, opts)
}
