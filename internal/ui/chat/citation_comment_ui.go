package chat

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
)

func (a *Controller) renderAgentCitationCommentEditor(
	c *ui.Context, args AgentComposerDeckArgs, group ui.Element, onSend func(string),
) {
	t, p, tx, blk, pv := args.T, args.P, args.Tx, args.Blk, args.Pv
	state := pv.Citations.CitationComment
	if state == nil {
		return
	}
	if state.action != 0 {
		action := state.action
		state.action = 0
		a.finishAgentCitationComment(c, pv, action, true, onSend)
		if pv.Citations.CitationComment == nil {
			return
		}
	}

	bounds := group.Bounds()
	anchor := state.anchor
	if anchor.W <= 0 || anchor.H <= 0 {
		anchor = bounds
	}
	marker := ui.Box(c.Key("citation-comment-anchor-"+blk.ID)).
		Size(max(1, anchor.W), max(1, anchor.H)).Absolute().
		Left(anchor.X - bounds.X).Top(anchor.Y - bounds.Y).IgnoreInput(true)
	at, self := ui.AnchorTopStart, ui.AnchorBottomStart
	if state.removeOnCancel {
		at, self = ui.AnchorBottomStart, ui.AnchorTopStart
	}

	surf := a.Host.AgentSurfaces(t, p)
	bg := p.SurfaceRaised
	bg.A = 255
	if a.Host.Viewport().IsCompactOrShort() || a.Host.Viewport().KeyboardOpen {
		dialogOpen := true
		kit.DialogBase(c.Key("citation-comment-dialog-"+blk.ID), &dialogOpen, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
			sheet, _ := a.Host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
			card := panel.Column().
				Role(ui.RolePopup).Label(tx.AgentCitationComment()).
				Gap(12).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24)).Clip()
			if sheet {
				kit.ApplyMobileSheetGlass(c, card, bg)
			} else {
				card.Background(bg)
			}
			a.Host.StyleAdaptiveDialogPanel(c, card, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 13, TopPad: 24, HorizPad: 16, BottomPad: 14})
			if a.Host.BindAdaptiveSheetGesture(c, backdrop, card, kit.AdaptiveSheetGestureOpts{Key: "citation-comment-dialog-" + blk.ID, Sheet: sheet, OnDismiss: func() {
				a.finishAgentCitationComment(c, pv, citationCommentCancel, true, onSend)
			}, BaseAlpha: 0.36, BorderColor: surf.PopoverBorder}) {
				return
			}
			card.Children(func() {
				a.renderAgentCitationCommentBody(c, args, true, sheet, onSend)
			})
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				a.finishAgentCitationComment(c, pv, citationCommentCancel, true, onSend)
			})
		})
		if !dialogOpen {
			a.finishAgentCitationComment(c, pv, citationCommentSave, false, onSend)
		}
		return
	}
	ui.Overlay(c, func() {
		card := ui.Column(c.Key("citation-comment-"+blk.ID)).
			Role(ui.RolePopup).Label(tx.AgentCitationComment()).
			Width(320).MaxWidthPercent(92).
			Padding(12).Radius(12).Gap(8).
			Background(bg).Border(0.5, surf.PopoverBorder).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, kit.MapBoolFloat(t.Dark, 0.36, 0.17))).
			AttachTo(marker, at, self).Margin(6, 0).AttachEdgeMargin(10)
		card.Children(func() {
			a.renderAgentCitationCommentBody(c, args, false, false, onSend)
		})
		if card.OverlayShortcut(0, ui.KeyEscape) {
			a.finishAgentCitationComment(c, pv, citationCommentCancel, true, onSend)
		} else if card.PressedOutside() {
			a.finishAgentCitationComment(c, pv, citationCommentSave, false, onSend)
		}
	})
}

func (a *Controller) renderAgentCitationCommentBody(
	c *ui.Context, args AgentComposerDeckArgs, isDialog, isSheet bool, onSend func(string),
) {
	t, p, tones, tx, blk, pv := args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv
	state := pv.Citations.CitationComment
	surf := a.Host.AgentSurfaces(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	isEditing := !state.removeOnCancel && citpkg.Comment(state.Citation) != ""
	title := tx.AgentCitationAddComment()
	if isEditing {
		title = tx.AgentCitationEditComment()
	}
	quotePreview := strings.TrimSpace(assistantCitationFlatText(state.Citation.Text))
	if quotePreview == "" && state.Citation.IsFile() {
		quotePreview = fileCitationTooltip(state.Citation)
	}
	touch := kit.UsesTouchControls(c) || isSheet
	iconSz, titleSize := float32(13), kit.FontBody
	if isDialog || touch {
		iconSz, titleSize = 14, kit.FontHeading
	}
	ui.Row(c.Key("citation-comment-hdr-" + blk.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		if state.Citation.IsFile() {
			fileCitationIcon(state.Citation).View(c, iconSz, p.Accent).Shrink(0)
		} else {
			ui.Image(c, kit.CitationQuoteSVG).Size(iconSz, iconSz).Shrink(0).TextColor(p.Accent)
		}
		ui.Text(c, title).FontSize(titleSize).FontWeight(kit.WeightStrong).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
		a.renderAgentCitationQuickAnswers(c, args, touch, onSend)
	})
	if isDialog && quotePreview != "" {
		ui.Row(c.Key("citation-comment-quote-"+blk.ID)).FillWidth().Padding(8, 10).Radius(9).
			Background(tones.CardBg).Border(0.5, tones.CardBorder.Alpha(0.8)).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2.5).Radius(1.25).Background(p.Accent.Alpha(0.55)).Shrink(0)
			ui.Text(c, quotePreview).FontSize(kit.FontBody).LineHeight(1.4).TextColor(tones.Secondary).
				MaxLines(2).Ellipsis("…").Grow(1).MinWidth(0)
		})
	}
	fieldPadY, fieldPadX, fieldRadius := float32(7), float32(10), float32(8)
	inputFontSize := a.Host.ContentFontSize()
	if touch {
		fieldPadY, fieldPadX, fieldRadius = 10, 12, 10
		inputFontSize = max(kit.FontReading, inputFontSize)
	}
	tooLong := citpkg.RuneLen(state.Draft) > citpkg.MaxCommentLength
	input := ui.TextAreaBase(c.Key("citation-comment-in-"+blk.ID), &state.Draft).
		Bind(&pv.Citations.citationCommentHandle).
		FillWidth().MinWidth(0).Lines(2, 5).
		Padding(fieldPadY, fieldPadX).Radius(fieldRadius).
		FontSize(inputFontSize).LineHeight(1.45).TextColor(p.Text).
		Label(tx.AgentCitationComment()).
		Placeholder(tx.AgentCitationCommentPlaceholder()).
		PlaceholderColor(tones.Tertiary)
	kit.AgentTrayFieldSurface(input, t.Dark, p, tones, kit.TouchHover(c, input), false)
	if tooLong {
		input.Border(1, p.Danger)
	} else if input.Focused() {
		input.Border(1, surf.ComposerFocusEdge)
	}
	if state.needsFocus {
		state.needsFocus = false
		input.SetTextSelection(utf8.RuneCountInString(state.Draft), utf8.RuneCountInString(state.Draft))
		pv.Citations.citationCommentHandle.Focus(c)
	}
	send := func() { a.finishAgentCitationComment(c, pv, citationCommentSend, true, onSend) }
	input.OnShortcut(ui.Cmd, ui.KeyEnter, send)
	if ui.Cmd != ui.Ctrl {
		input.OnShortcut(ui.Ctrl, ui.KeyEnter, send)
	}
	input.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEscape && k.Mods == 0:
			state.action = citationCommentCancel
		case k.Key == ui.KeyEnter && k.Mods == 0:
			state.action = citationCommentSave
		default:
			return false
		}
		state.Draft = k.Text()
		return true
	})
	if tooLong {
		ui.Text(c, tx.AgentCitationCommentTooLong()).FontSize(kit.FontLabel).TextColor(p.Danger)
	}
	btnH, btnRadius, btnFontSize := float32(26), float32(7), kit.FontLabel
	cancelPadX, savePadX, btnGap, minBtnW := float32(12), float32(14), float32(6), float32(0)
	if touch {
		btnH, btnRadius, btnFontSize, cancelPadX, savePadX, btnGap, minBtnW = 40, 10, kit.FontReading, 18, 20, 8, 72
	}
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(btnGap).Children(func() {
		cancel := ui.ButtonBase(c.Key("citation-comment-cancel-"+blk.ID)).
			Height(btnH).MinWidth(minBtnW).Padding(0, cancelPadX).Radius(btnRadius).Center().Shrink(0).
			Label(tx.AgentCitationCancel())
		kit.AgentTrayFieldSurface(cancel, t.Dark, p, tones, kit.TouchHover(c, cancel), cancel.Pressed())
		kit.ApplyTouchPressScale(c, cancel, 0.95, disableMotion)
		cancel.Children(func() {
			ui.Text(c, tx.AgentCitationCancel()).FontSize(btnFontSize).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		})
		cancel.OnClick(func() {
			a.Host.TouchHapticLight(c)
			a.finishAgentCitationComment(c, pv, citationCommentCancel, true, onSend)
		})
		save := ui.ButtonBase(c.Key("citation-comment-save-"+blk.ID)).
			Height(btnH).MinWidth(minBtnW).Padding(0, savePadX).Radius(btnRadius).Center().Shrink(0).
			Label(tx.AgentCitationSave()).Disabled(tooLong)
		if tooLong {
			save.Background(p.Accent.Alpha(0.45)).Opacity(0.55)
		} else {
			save.InsetShadow(0, 1, 0, 0, ui.RGBA(255, 255, 255, 0.24))
			if save.Pressed() {
				save.Background(p.Accent.Alpha(0.84))
			} else if kit.TouchHover(c, save) {
				save.Background(p.Accent.Alpha(0.92))
			} else {
				save.Background(p.Accent)
			}
			kit.ApplyTouchPressScale(c, save, 0.95, disableMotion)
		}
		save.Children(func() {
			ui.Text(c, tx.AgentCitationSave()).FontSize(btnFontSize).FontWeight(kit.WeightStrong).
				TextColor(p.AccentOnSolid).SingleLine()
		})
		save.OnClick(func() {
			a.Host.TouchHapticSuccess(c)
			a.finishAgentCitationComment(c, pv, citationCommentSave, true, onSend)
		})
	})
}

// renderAgentCitationQuickAnswers shows one-click Yes and No answers while the
// draft is empty or already one of them, so typed text is never replaced.
func (a *Controller) renderAgentCitationQuickAnswers(c *ui.Context, args AgentComposerDeckArgs, touch bool, onSend func(string)) {
	t, p, tones, tx, blk, pv := args.T, args.P, args.Tones, args.Tx, args.Blk, args.Pv
	state := pv.Citations.CitationComment
	answers := []string{tx.AgentCitationQuickYes(), tx.AgentCitationQuickNo()}
	draft := strings.TrimSpace(state.Draft)
	if draft != "" && !strings.EqualFold(draft, answers[0]) && !strings.EqualFold(draft, answers[1]) {
		return
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
	h, padX, radius, fontSize, minW, gap := float32(22), float32(9), float32(6), kit.FontLabel, float32(0), float32(4)
	if touch {
		h, padX, radius, fontSize, minW, gap = 32, 14, 9, kit.FontReading, 52, 6
	}
	ui.Row(c).Gap(gap).AlignItems(ui.Center).Shrink(0).Children(func() {
		for i, answer := range answers {
			selected := strings.EqualFold(draft, answer)
			btn := ui.ButtonBase(c.Key("citation-comment-quick-"+blk.ID+"-"+strconv.Itoa(i))).
				Height(h).MinWidth(minW).Padding(0, padX).Radius(radius).Center().Shrink(0).
				Label(answer)
			ink := p.Text
			if selected {
				ink = p.Accent
				btn.Background(p.Accent.Alpha(kit.MapBoolFloat(btn.Pressed(), 0.2, 0.12))).Border(0.5, p.Accent.Alpha(0.45))
			} else {
				kit.AgentTrayFieldSurface(btn, t.Dark, p, tones, kit.TouchHover(c, btn), btn.Pressed())
			}
			kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
			btn.Children(func() {
				ui.Text(c, answer).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(ink).SingleLine()
			})
			btn.OnClick(func() {
				a.Host.TouchHapticSuccess(c)
				state.Draft = answer
				a.finishAgentCitationComment(c, pv, citationCommentSave, true, onSend)
			})
		}
	})
}

func (a *Controller) finishAgentCitationComment(c *ui.Context, pv *PaneView, action agentCitationCommentAction, focusComposer bool, onSend func(string)) {
	state := pv.Citations.CitationComment
	if state == nil || (action != citationCommentCancel && citpkg.RuneLen(state.Draft) > citpkg.MaxCommentLength) {
		return
	}

	pv.Citations.CitationComment = nil
	in := c.Resolve(pv.CompFocus.ComposerHandle)
	if !in.Valid() {
		c.Invalidate()
		return
	}
	for _, match := range citpkg.Collect(pv.Draft) {
		start, end := AssistantCitationByteRangeToRune(pv.Draft, match.Start, match.End)
		if start != state.Start || citpkg.Serialize(match.Citation) != citpkg.Serialize(state.Citation) {
			continue
		}
		if action != citationCommentCancel {
			in.ReplaceText(start, end, citpkg.Serialize(citpkg.WithComment(match.Citation, state.Draft)))
		} else if state.removeOnCancel {
			in.ReplaceText(state.insertionStart, state.insertionEnd, state.replaced)
		}
		if action == citationCommentSend {
			text := pv.Draft
			in.ReplaceText(0, utf8.RuneCountInString(text), "")
			onSend(text)
		}
		break
	}
	if focusComposer {
		pv.CompFocus.ComposerHandle.Focus(c)
	}
	c.Invalidate()
}
