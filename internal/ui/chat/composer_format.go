package chat

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/ui/kit"
)

// paneComposerFormat is how the message box of a pane shows the Markdown that is
// typed in it: as the message will read once it is sent.
type paneComposerFormat struct {
	ink    kit.MarkdownInk
	typing kit.MarkdownTyping
	theme  *markdown.Theme
	look   AgentMdOptsKey // what theme was made from
	lines  [2]int         // the least and the most the box is high
}

// formatComposer formats what is typed in the message box. Its citations and its
// chips stay as they are.
func (a *Controller) formatComposer(
	c *ui.Context, fc *composerRenderCtx, inSlot, in ui.Element, citations []agentComposerCitation, tokens []agentComposerTokenChip,
) {
	f := &fc.Pv.Format
	key := a.agentMarkdownLookKey(fc.T.Dark, fc.P, fc.Tones, false)
	key.uiFont, key.compactViewport = fc.T.Font, a.Host.Viewport().IsCompact()
	if f.theme == nil || f.look != key {
		f.look, f.theme = key, agentMarkdownTheme(key, fc.P, fc.Tones, false, key.compactViewport)
	}
	metrics := (ui.Font{Family: fc.T.Font, Size: key.fontSize}).Metrics()
	chips := make([]kit.InkChip, 0, len(citations)+len(tokens))
	for _, chip := range citations {
		chips = append(chips, kit.InkChip{Start: chip.Start, End: chip.End, Width: chip.width, Ascent: metrics.Ascent, Descent: metrics.Descent})
	}
	for _, chip := range tokens {
		chips = append(chips, kit.InkChip{
			Start: chip.Start, End: chip.End, Width: chip.CardW, Ascent: metrics.Ascent + composerTokenChipPadY, Descent: metrics.Descent + composerTokenChipPadY,
		})
	}
	// Beside the text of a card is its edge, and in the shapes of a phone there
	// are buttons.
	bleed := min(8, fc.sideRoom)
	if fc.look == composerLookPill || fc.vpFlags.compactCapsuleInline {
		bleed = 2
	}
	f.ink.Apply(c, inSlot, in, &fc.Pv.Draft, kit.MarkdownInkOpts{
		Theme: f.theme, Bleed: bleed, Chips: chips, Lines: f.lines, Locked: a.Host.Voice().BlocksSubmission(fc.Blk.ID),
	})
}
