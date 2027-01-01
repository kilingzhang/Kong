package main

import (
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// markdownTheme is how Markdown looks where it is written: as the chats show it,
// in the type scale of a surface. A size of 0 is that of the chats.
func (a *app) markdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	th := a.chatCtrl().AgentMarkdownOptions(nil, "", "", chat.AgentMarkdownUserStyle).Theme
	if size > 0 {
		th.FontSize = size
	}
	kit.ApplyMarkdownReadingTheme(th, surface, kit.IsDark(), a.viewport.IsCompact(), th.Text, th.CodeBlockBorder)
	return th
}

// The screens where Markdown is written (kit.MarkdownThemeOf).

func (h *settingsHost) MarkdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(surface, size)
}

func (h *issuesUIHost) MarkdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(surface, size)
}

func (h *botsUIHost) MarkdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(surface, size)
}

func (h *workflowsUIHost) MarkdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(surface, size)
}

func (h *roomUIHost) MarkdownTheme(surface kit.MarkdownSurface, size float32) *markdown.Theme {
	return h.a.markdownTheme(surface, size)
}
