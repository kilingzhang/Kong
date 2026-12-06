package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/workbench"
)

// AgentPreviewMarkdown renders the Markdown source of a session's latest reply
// with the transcript's excerpt style, so emphasis, lists, code and links read
// as they do in the chat, in textColor and cut to maxLines of its text.
//
// The source is cut from a longer reply, so it is shown as Stream shows a
// reply being written: its end reads as the syntax it most likely becomes,
// not as a stray "**" or "`" where the cut landed.
func (a *Controller) AgentPreviewMarkdown(c *ui.Context, t *ui.Theme, sess agentproto.Session, src string, maxLines int, textColor ui.Color) ui.Element {
	if strings.TrimSpace(src) == "" || maxLines <= 0 {
		return ui.Element{}
	}
	var blockID string
	if blk := a.findChatBlockForSession(sess.ID); blk != nil {
		blockID = blk.ID
	}
	opts := a.AgentMarkdownOptions(c, t, nil, blockID, a.agentBlockProjectRoot(blockID, sess.ID), a.Host.Tx(c), agentMarkdownExcerptStyle)
	opts.Theme.FontSize = a.Host.ScaledDocFont(11.5)
	opts.Theme.Text = textColor
	opts.Theme.Strong = textColor
	// Blocks read as continuous lines, as the plain snippet did, so the line
	// clamp below cuts between lines rather than through one. The theme takes
	// zero as unset, so the gaps are made negligible rather than zero, and a
	// heading keeps its weight at the size of the text around it.
	opts.Theme.BlockSpacing = previewBlockGapEm
	opts.Theme.ItemSpacing = previewBlockGapEm
	for i := range opts.Theme.Headings {
		h := &opts.Theme.Headings[i]
		h.Size, h.Top, h.Bottom = 1, previewBlockGapEm, previewBlockGapEm
	}
	el := workbench.RenderMarkdown(c, src, opts, true)
	lineH := opts.Theme.FontSize * (opts.Theme.LineHeight + previewBlockGapEm)
	return el.FillWidth().MinWidth(0).MaxHeight(float32(maxLines) * lineH).Clip()
}

// previewBlockGapEm is the block gap of a preview: small enough to read as
// none, positive because the Markdown theme takes zero as unset.
const previewBlockGapEm = 0.01
