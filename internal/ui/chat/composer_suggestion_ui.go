package chat

import (
	"math"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderComposerSuggestionAccept draws the button that takes the suggestion
// into the field. It is hitHeight tall for a finger, and looks as tall as
// chipHeight.
func (a *Controller) renderComposerSuggestionAccept(c *ui.Context, fc *composerRenderCtx, chipHeight, hitHeight float32) {
	p, tones, surf, tx, blk, pv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Pv
	touchSug := kit.UsesTouchControls(c)
	pillPadX := float32(7)
	pillRadius := float32(6)
	pillFontSize := kit.FontCaption
	pillBg := surf.SegmentTrackBg
	pillBorder := tones.CardBorder
	pillTextCol := tones.Secondary
	if touchSug {
		pillPadX = composerSuggestionPadX
		pillRadius = chipHeight / 2
		pillFontSize = kit.FontLabel
		pillBg = p.Accent.Alpha(0.11)
		pillBorder = p.Accent.Alpha(0.24)
		pillTextCol = p.Accent
	}
	acceptBtn := ui.ButtonBase(c.Key("composer-accept-suggestion-" + blk.ID)).
		Height(max(chipHeight, hitHeight)).Radius(pillRadius).Center().Shrink(0).
		Label(tx.AgentPromptSuggestionAcceptAction())
	if !touchSug {
		acceptBtn.Tooltip(tx.AgentPromptSuggestionAcceptHint())
	}
	if fc.row.wordless {
		pillPadX = 0
	}
	if acceptBtn.Pressed() {
		pillBg = p.Pressed
	} else if kit.TouchHover(c, acceptBtn) {
		pillBg = surf.RowHover
	}
	kit.ApplyTouchPressScale(c, acceptBtn, 0.96, fc.DisableMotion)
	acceptBtn.Children(func() {
		chip := ui.Row(c.Key("chip")).Height(chipHeight).MinWidth(chipHeight).Padding(0, pillPadX).Radius(pillRadius).Center().Shrink(0).
			Border(0.75, pillBorder).Background(pillBg)
		kit.ApplyHoverColorTransition(c, chip)
		chip.Children(func() {
			pillLabel := tx.AgentPromptSuggestionTabPill()
			if touchSug {
				pillLabel = tx.AgentPromptSuggestionTouchPill()
			}
			if fc.row.wordless {
				kit.CheckIcon.StandardView(c, pillTextCol)
				return
			}
			ui.Text(c, pillLabel).FontSize(pillFontSize).FontWeight(kit.WeightMedium).TextColor(pillTextCol).SingleLine()
		})
	})
	suggested := fc.offeredSuggestion
	kit.BindTouchClick(c, acceptBtn, func() {
		a.Host.TouchHapticSelection(c)
		pv.TriggerUI.PendingTextReplace = &AgentPendingReplace{Start: 0, End: math.MaxInt, Text: suggested}
		pv.CompFocus.ComposerHandle.Focus(c)
		a.Host.InvalidateAllWindows()
	})
}

// composerSuggestionChipHeight is how tall the suggestion buttons look next to
// buttons of actionHeight.
func composerSuggestionChipHeight(c *ui.Context, actionHeight float32) float32 {
	if kit.UsesTouchControls(c) {
		return max(26, min(actionHeight-4, float32(30)))
	}
	return 22
}

func (a *Controller) renderComposerSuggestionChips(c *ui.Context, fc *composerRenderCtx, actionHeight float32) {
	p, tones, surf, tx, blk, sv := fc.P, fc.Tones, fc.Surf, fc.Tx, fc.Blk, fc.Sv
	pillH := composerSuggestionChipHeight(c, actionHeight)
	a.renderComposerSuggestionAccept(c, fc, pillH, pillH)
	if kit.UsesTouchControls(c) && sv != nil && sv.PromptSuggestion != nil && blk != nil && blk.SessionID != "" {
		sessID := blk.SessionID
		turnID := sv.PromptSuggestion.TurnID
		dismissBtn := ui.ButtonBase(c.Key("composer-dismiss-suggestion-"+blk.ID)).
			Size(pillH, pillH).Radius(pillH/2).Center().Shrink(0).
			Background(p.SurfaceSubtle).Border(0.5, tones.CardBorder).
			Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
		if dismissBtn.Pressed() {
			dismissBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, dismissBtn) {
			dismissBtn.Background(surf.RowHover)
		}
		kit.ApplyHoverColorTransition(c, dismissBtn)
		kit.ApplyTouchPressScale(c, dismissBtn, 0.92, fc.DisableMotion)
		dismissBtn.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
		kit.BindTouchClick(c, dismissBtn, func() {
			a.Host.TouchHapticLight(c)
			a.agentDismissPromptSuggestion(sessID, turnID)
			a.Host.InvalidateAllWindows()
		})
	}
}

const composerSuggestionPadX = 10

// composerSuggestionAcceptWidth is how wide the button that takes the
// suggestion is under a finger.
func composerSuggestionAcceptWidth(c *ui.Context, tx locales.Messages) float32 {
	w, _ := c.MeasureText(0, ui.Span{Text: tx.AgentPromptSuggestionTouchPill(), Size: kit.FontLabel, Weight: kit.WeightMedium})
	return ceil32(w) + 2*composerSuggestionPadX + 2
}
