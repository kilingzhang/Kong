package main

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// markdownTheme is how Markdown looks where it is written: as the chats show it,
// in the type scale of a surface. A size of 0 is that of the chats.
func (a *app) markdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	th := a.chatCtrl().AgentMarkdownOptions(c, c.Theme(), nil, "", "", a.tx(c), chat.AgentMarkdownUserStyle).Theme
	if size > 0 {
		th.FontSize = size
	}
	kit.ApplyMarkdownReadingTheme(th, surface, c.Theme().Dark, a.viewport.IsCompact(), th.Text, th.CodeBlockBorder)
	return th
}

// The screens where Markdown is written (kit.MarkdownThemeOf).

func (h *settingsHost) MarkdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(c, surface, size)
}

func (h *issuesUIHost) MarkdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(c, surface, size)
}

func (h *botsUIHost) MarkdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(c, surface, size)
}

func (h *workflowsUIHost) MarkdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(c, surface, size)
}

func (h *roomUIHost) MarkdownTheme(c *ui.Context, surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(c, surface, size)
}
