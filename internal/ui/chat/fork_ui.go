package chat

import (
	"kong/internal/agentproto"
	"kong/internal/citation"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// renderCodexForkContextBanner shows a "Forked from <source>" system line at
// the top of a forked session's timeline. The source title is clickable and
// takes the user back to the session this one was forked from.
func (a *Controller) renderAgentForkContextBanner(c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages, blk *kit.UIBlock, sess agentproto.Session) {
	sourceID := strings.TrimSpace(sess.Lineage.ForkedFromID)
	if sourceID == "" {
		return
	}
	source, hasSource := a.AgentFindSessionAny(sourceID)
	sourceTitle := tx.AgentUntitledSession()
	if hasSource && strings.TrimSpace(source.Title) != "" {
		sourceTitle = citation.PromptDisplayText(source.Title)
	}
	key := "fork-context-" + blk.ID

	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(12).Height(1).Shrink(1).Background(tones.CardBorder)
		ui.Row(c.Key(key + "-center")).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			agentForkIcon.StandardView(c, tones.Tertiary).Shrink(0)
			ui.Text(c, tx.AgentForkedFrom()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Shrink(0)
			if !hasSource {
				ui.Text(c, tx.AgentForkedFromMissing()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).
					SingleLine().Ellipsis("…").MinWidth(0)
				return
			}
			openBtn := ui.ButtonBase(c.Key(key+"-open")).Height(22).Padding(0, 6).Radius(6).MinWidth(0).Shrink(1).
				Label(tx.AgentForkedFrom() + " " + agentproto.CleanSubagentResultPreview(sourceTitle, 0)).
				Tooltip(tx.AgentForkedFromHint())
			if openBtn.Hovered() {
				openBtn.Background(p.Hover)
			}
			openBtn.Children(func() {
				md := a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
					BlockID: blk.ID, Source: sourceTitle, Style: agentMarkdownExcerptStyle,
					Tone: tones.Secondary, MaxLines: 1,
				})
				md.Grow(1).Shrink(1).MinWidth(0)
			})
			openBtn.OnClick(func() {
				a.agentForkSourceOpen(sourceID)
				c.Services().Invalidate()
			})
		})
		ui.Box(c).Grow(1).MinWidth(12).Height(1).Shrink(1).Background(tones.CardBorder)
	})
}

// codexForkSourceOpen jumps to the source session of a fork. An archived source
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
	a.Host.ActionBlockedToast(a.Host.Msg().AgentForkedFrom(), a.Host.Msg().AgentForkedFromMissing())
}
