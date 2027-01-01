package chat

import (
	s "github.com/egoist/mygo/style"

	"kong/internal/agentproto"
	"kong/internal/citation"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// AgentPreviewMarkdown renders the Markdown source of a session's latest reply
// with the transcript's excerpt style, so emphasis, lists, code and links read
// as they do in the chat, in textColor and cut to maxLines of its text.
//
// The source is cut from a longer reply, so it is shown as Stream shows a
// reply being written: its end reads as the syntax it most likely becomes,
// not as a stray "**" or "`" where the cut landed.
func (a *Controller) AgentPreviewMarkdown(sess agentproto.Session, src string, maxLines int, textColor s.Color) {
	if maxLines <= 0 {
		return
	}
	l, blockID := a.lookHere(), a.chatBlockOf(sess.ID)
	opts := l.excerptMarkdown(textPlace{Block: blockID, Root: a.agentBlockProjectRoot(blockID, sess.ID)})
	th := opts.Theme
	th.FontSize, th.Text, th.Strong = l.Host.ScaledDocFont(kit.FontLabel), textColor, textColor
	// Blocks read as continuous lines, as the plain snippet did, so the line
	// clamp in the shared renderer cuts between lines rather than through one.
	// The theme takes zero as unset, so the gaps are made negligible rather
	// than zero, and a heading keeps its weight at the size of the text around
	// it.
	th.BlockSpacing, th.ItemSpacing = previewBlockGapEm, previewBlockGapEm
	for i := range th.Headings {
		h := &th.Headings[i]
		h.Size, h.Top, h.Bottom, h.LineHeight = 1, previewBlockGapEm, previewBlockGapEm, th.LineHeight
	}
	toolcards.RenderAgentMarkdownElement(toolcards.AgentMarkdownElementOpts{
		Source: live.Just(src), Opts: opts, MaxLines: maxLines, Streaming: live.Just(true),
	})
}

// chatBlockOf is the block that shows a chat, if any.
func (a *Controller) chatBlockOf(sessionID string) string {
	if blk := a.findChatBlockForSession(sessionID); blk != nil {
		return blk.ID
	}
	return ""
}

// AgentSessionTitleMarkdownOpts describes one agent-authored session title.
type AgentSessionTitleMarkdownOpts struct {
	Session    agentproto.Session
	Source     func() string
	FontSize   float32
	FontWeight s.Weight
	MaxLines   int
	TextColor  s.Color
	Look       s.Attr
}

// AgentSessionTitleMarkdown renders an agent-authored session title through
// the transcript Markdown pipeline while preserving the title's type scale.
func (a *Controller) AgentSessionTitleMarkdown(o AgentSessionTitleMarkdownOpts) {
	a.RenderAgentMarkdown(AgentMarkdownRenderOpts{
		BlockID: a.chatBlockOf(o.Session.ID),
		// A stored title can predate prompt-reference cleanup. A title is display
		// text, so the Markdown pipeline never receives the wire payload.
		Source: func() string { return citation.PromptDisplayText(o.Source()) },
		Title:  true, FontSize: o.FontSize, FontWeight: o.FontWeight, Tone: o.TextColor, MaxLines: o.MaxLines, Look: o.Look,
	})
}

// previewBlockGapEm is the block gap of a preview: small enough to read as
// none, positive because the Markdown theme takes zero as unset.
const previewBlockGapEm = 0.01
