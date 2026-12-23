package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type sideChatSuggestion struct {
	id     string
	prompt string
}

func sideChatSuggestions(tx locales.Messages) []sideChatSuggestion {
	return []sideChatSuggestion{
		{id: "summary", prompt: tx.AgentSideChatSuggestSummary()},
		{id: "unresolved", prompt: tx.AgentSideChatSuggestUnresolved()},
		{id: "review", prompt: tx.AgentSideChatSuggestReview()},
	}
}

func sideChatComposerEmpty(pv *PaneView) bool {
	if pv == nil {
		return true
	}
	return strings.TrimSpace(pv.Draft) == "" &&
		len(pv.Attachments) == 0 &&
		len(pv.Media) == 0 &&
		len(pv.SelectedSkills) == 0 &&
		len(pv.Mentions) == 0 &&
		!pv.Creating.CreatingSession
}

// renderSideChatEmptyState draws the side chat's empty state. When the composer
// is untouched, it also offers one-click questions that start the first turn.
func (a *Controller) renderSideChatEmptyState(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	sess agentproto.Session, blk *kit.UIBlock, pv *PaneView,
) {
	touch := kit.UsesTouchControls(c)
	disableMotion := a.Host.AgentMotionDisabled(c)
	hasParent := false
	if parent, ok := a.AgentFindSession(sess.Lineage.ParentSessionID); ok && parent.ArchivedAt == nil {
		hasParent = true
	}
	showSuggestions := hasParent && sideChatComposerEmpty(pv)

	ui.Column(c.Key("chat-session-empty-"+sess.ID)).FillWidth().Padding(40, 18, 26, 18).Gap(9).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(36, 36).Radius(10).Center().
			Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
			kit.AgentSideChatIcon.StandardView(c, tones.Secondary)
		})
		ui.Text(c, tx.AgentSideChatEmpty()).FontSize(kit.FontReading).TextColor(tones.Secondary).TextAlign(ui.Center)
		ui.Text(c, tx.AgentSideChatRunsBeside()).FontSize(kit.FontLabel).TextColor(tones.Tertiary).
			TextAlign(ui.Center).MaxWidth(280)
		if showSuggestions {
			ui.Column(c.Key("sidechat-suggestions-"+blk.ID)).FillWidth().MaxWidth(296).Gap(6).
				Padding(12, 0, 0, 0).Children(func() {
				for _, suggestion := range sideChatSuggestions(tx) {
					a.renderSideChatSuggestion(c, p, tones, disableMotion, touch, blk.ID, suggestion)
				}
			})
		}
	})
}

func (a *Controller) renderSideChatSuggestion(
	c *ui.Context, p kit.Palette, tones kit.AgentTones, disableMotion, touch bool,
	blockID string, suggestion sideChatSuggestion,
) {
	rowH := float32(30)
	if touch {
		rowH = 38
	}
	button := ui.ButtonBase(c.Key("sidechat-suggest-"+blockID+"-"+suggestion.id)).
		FillWidth().MinHeight(rowH).Height(rowH).Radius(8).Padding(0, 10).Gap(8).AlignItems(ui.Center).
		Border(0.5, tones.CardBorder).Background(tones.CardBg).
		Label(suggestion.prompt).Tooltip(suggestion.prompt)
	if button.Pressed() {
		button.Background(p.Pressed)
	} else if kit.TouchHover(c, button) {
		button.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, button, 0.98, disableMotion)
	button.Children(func() {
		kit.AgentSparkIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, suggestion.prompt).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tones.Secondary).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	button.OnClick(func() {
		a.Host.TouchHapticSelection(c)
		a.AgentSubmitOrSteer(blockID, suggestion.prompt)
		c.Services().Invalidate()
	})
}
