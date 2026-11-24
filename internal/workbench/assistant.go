package workbench

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var defaultMarkdownOptions = markdown.Options{
	ColorLiterals: true,
	RichTokens:    true,
}

// RenderMarkdown renders Markdown with the streaming parser when streaming is true.
func RenderMarkdown(c *ui.Context, text string, opts *markdown.Options, streaming bool) ui.Element {
	text = NormalizeMarkdownEscapedCodeSpans(text)
	text = NormalizeMarkdownFileDestinations(text)
	if opts == nil {
		opts = &defaultMarkdownOptions
	}
	if streaming {
		return markdown.Stream(c, text, opts)
	}
	return markdown.View(c, text, opts)
}
