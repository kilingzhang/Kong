package chat

import (
	"kong/internal/agentproto"
	"kong/internal/citation"
	"strings"

	"github.com/egoist/mygo/ui"

	s "github.com/egoist/mygo/style"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// forkedFrom is a line at the top of a forked chat that names the one it was
// forked from, and leads there.
func (cp chatPane) forkedFrom() {
	from := strings.TrimSpace(cp.Sess().Lineage.ForkedFromID)
	if from == "" {
		return
	}
	cp.divider(func() {
		ui.Row().Style(s.Gap(6), s.Shrink(1), s.MinWidth(0)).Children(func() {
			agentForkIcon.StandardView(cp.Tones.Tertiary).Style(s.NoShrink(true))
			note := func(text string, look ...s.Attr) {
				ui.Text(text).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Tertiary), s.SingleLine(true), s.Of(look...))
			}
			note(cp.Tx.AgentForkedFrom(), s.NoShrink(true))
			live.Show(func() bool { _, ok := cp.AgentFindSessionAny(from); return ok }, func() {
				title := live.Of(func() string {
					source, _ := cp.AgentFindSessionAny(from)
					if strings.TrimSpace(source.Title) == "" {
						return cp.Tx.AgentUntitledSession()
					}
					return citation.PromptDisplayText(source.Title)
				})
				ui.ButtonBase().Style(s.Height(22), s.Padding(0, 6), s.Radius(6), s.MinWidth(0), s.Shrink(1), s.Hover(s.Background(cp.P.Hover))).
					Label(func() string {
						return cp.Tx.AgentForkedFrom() + " " + agentproto.CleanSubagentResultPreview(title(), 0)
					}).Tooltip(cp.Tx.AgentForkedFromHint()).
					OnClick(func() { cp.agentForkSourceOpen(from) }).Children(func() {
					cp.RenderAgentMarkdown(AgentMarkdownRenderOpts{
						BlockID: cp.Blk.ID, Source: title, Style: agentMarkdownExcerptStyle, Tone: cp.Tones.Secondary, MaxLines: 1, Look: s.Of(s.Grow(1), s.Shrink(1), s.MinWidth(0)),
					})
				})
			}, func() { note(cp.Tx.AgentForkedFromMissing(), s.MinWidth(0)) })
		})
	})
}

// agentForkSourceOpen jumps to the source session of a fork. An archived source
// is restored first so the active pane has a session to show.
func (a *Controller) agentForkSourceOpen(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	if _, ok := a.AgentFindSession(sessionID); ok {
		a.Host.Companion().FocusSessionBlock(sessionID)
		return
	}
	if _, ok := a.AgentFindSessionAny(sessionID); ok {
		a.AgentUnarchiveSessionWithDone(sessionID, func() {
			a.Host.Companion().FocusSessionBlock(sessionID)
		})
		return
	}
	a.Host.ActionBlockedToast(a.Host.Tx().AgentForkedFrom(), a.Host.Tx().AgentForkedFromMissing())
}
