package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// sideChatBegins is a side chat in which nothing was said. While the message box
// is untouched, it offers questions that begin the chat with one press.
func (cp chatPane) sideChatBegins() {
	ui.Column().Style(s.Width(s.Fill), s.Padding(40, 18, 26, 18), s.Gap(9), s.Align(s.Center)).Children(func() {
		kit.RenderEmptyMark(cp.P)
		ui.Text(cp.Tx.AgentSideChatEmpty()).Style(s.FontSize(kit.FontReading), s.TextColor(cp.Tones.Secondary), s.TextAlign(s.Center))
		ui.Text(cp.Tx.AgentSideChatRunsBeside()).Style(s.FontSize(kit.FontLabel), s.TextColor(cp.Tones.Tertiary), s.TextAlign(s.Center), s.MaxWidth(280))
		live.Show(func() bool {
			parent, ok := cp.AgentFindSession(cp.Sess().Lineage.ParentSessionID)
			return ok && parent.ArchivedAt == nil && sideChatComposerEmpty(cp.Pv)
		}, func() {
			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(296), s.Gap(6), s.PaddingTop(12)).Children(func() {
				for _, one := range sideChatSuggestions(cp.Tx) {
					cp.sideChatSuggestion(one)
				}
			})
		})
	})
}

func (cp chatPane) sideChatSuggestion(one sideChatSuggestion) {
	btn := ui.ButtonBase().Style(s.Width(s.Fill), s.Height(kit.MapBoolFloat(kit.UsesTouchControls(), 38, 30)), s.Radius(8), s.Padding(0, 10), s.Gap(8), s.Justify(s.Start),
		s.BorderWidth(.5), s.BorderColor(cp.Tones.CardBorder), s.Background(cp.Tones.CardBg), kit.Hovered(s.Background(cp.P.Hover)), s.Pressed(s.Background(cp.P.Pressed))).
		Label(one.prompt).Tooltip(one.prompt)
	kit.ApplyTouchPressScale(btn, .98, kit.MotionContextDisabled())
	btn.Children(func() {
		kit.AgentSparkIcon.StandardView(cp.P.Accent).Style(s.NoShrink(true))
		ui.Text(one.prompt).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(cp.Tones.Secondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
	})
	btn.OnClick(func() {
		kit.PlayTouchHapticSelection()
		cp.AgentSubmitOrSteer(cp.Blk.ID, one.prompt)
	})
}
