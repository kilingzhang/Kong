package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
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
	opts = toolcards.CloneMarkdownOptions(opts)
	if opts == nil || opts.Theme == nil {
		return ui.Element{}
	}
	theme := *opts.Theme
	theme.FontSize = a.Host.ScaledDocFont(kit.FontLabel)
	theme.Text = textColor
	theme.Strong = textColor
	// Blocks read as continuous lines, as the plain snippet did, so the line
	// clamp in the shared renderer cuts between lines rather than through one.
	// The theme takes zero as unset, so the gaps are made negligible rather
	// than zero, and a heading keeps its weight at the size of the text around
	// it.
	theme.BlockSpacing = previewBlockGapEm
	theme.ItemSpacing = previewBlockGapEm
	for i := range theme.Headings {
		h := &theme.Headings[i]
		h.Size, h.Top, h.Bottom = 1, previewBlockGapEm, previewBlockGapEm
	}
	opts.Theme = &theme
	return toolcards.RenderAgentMarkdownElement(c, toolcards.AgentMarkdownElementOpts{
		Source:    src,
		Opts:      opts,
		MaxLines:  maxLines,
		Streaming: true,
	})
}

// AgentSessionTitleMarkdownOpts describes one agent-authored session title.
type AgentSessionTitleMarkdownOpts struct {
	Theme      *ui.Theme
	Session    agentproto.Session
	Source     string
	FontSize   float32
	FontWeight int
	MaxLines   int
	TextColor  ui.Color
}

// AgentSessionTitleMarkdown renders an agent-authored session title through
// the transcript Markdown pipeline while preserving the title's type scale.
func (a *Controller) AgentSessionTitleMarkdown(c *ui.Context, opts AgentSessionTitleMarkdownOpts) ui.Element {
	blockID := ""
	if blk := a.findChatBlockForSession(opts.Session.ID); blk != nil {
		blockID = blk.ID
	}
	// A stored title can predate prompt-reference cleanup. A title is display
	// text, so the Markdown pipeline never receives the wire payload.
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: opts.Theme, BlockID: blockID, Tx: a.Host.Tx(c),
		Source: citation.PromptDisplayText(opts.Source), Title: true, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
		Tone: opts.TextColor, MaxLines: opts.MaxLines,
	})
}

// previewBlockGapEm is the block gap of a preview: small enough to read as
// none, positive because the Markdown theme takes zero as unset.
const previewBlockGapEm = 0.01
