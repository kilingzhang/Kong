package toolcards

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// webSearch is the card of what the web answered.
func (c card) webSearch(item Item) CardPrep {
	query := kit.FirstNonEmptyString(item.Query, c.Tx.AgentToolWebSearchDefault())
	found := kit.SplitLines(item.Output)
	win, long := ComputeLineWindow(len(found), 5, 0, 1), CommandClamped(query)
	short := make([]string, win.HeadEnd)
	shortened := false
	for i := range short {
		var clamped bool
		short[i], clamped = clampWebSearchPreviewLine(found[i], webSearchPreviewMaxUnits)
		shortened = shortened || clamped
	}
	prep := CardPrep{Actions: copies(nil, c.Tx.AgentCopyOutput(), kit.FirstNonEmptyString(strings.TrimRight(item.Output, "\r\n"), query))}
	if len(found) == 0 && !long {
		return prep
	}
	prep.HasMore, prep.HiddenLines = win.HiddenCount > 0 || long || shortened, win.HiddenCount
	prep.RenderBody = func(full bool) {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			if long && (full || len(found) == 0) {
				ground := s.Of()
				if len(found) > 0 {
					ground = s.Background(c.ct.SubHeaderBg)
				}
				part(full, 0, ground, func() {
					ui.Text(query).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(c.P.Text), s.Width(s.Fill), s.MinWidth(0))
				})
				if len(found) > 0 {
					c.rule()
				}
			}
			if len(found) == 0 {
				return
			}
			w, text := window(win, len(found), full), short
			if full {
				text = found[:w.HeadEnd]
			}
			part(full, 2.5, s.Of(), func() {
				RenderAgentMarkdownElement(AgentMarkdownElementOpts{Source: live.Just(FormatWebSearchMarkdown(text)), Opts: c.markdown()})
				if w.HiddenCount > 0 {
					more(c.Tones, s.Of())
				}
			})
		})
	}
	return prep
}
