package main

import (
	"fmt"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

type agentCitationCommentAction uint8

const (
	citationCommentSave agentCitationCommentAction = iota + 1
	citationCommentSend
	citationCommentCancel
)

type agentCitationCommentState struct {
	citation       citpkg.Citation
	start          int
	anchor         ui.Rect
	draft          string
	action         agentCitationCommentAction
	removeOnCancel bool
	insertionStart int
	insertionEnd   int
	replaced       string
	needsFocus     bool
}

func (pv *agentPaneView) openAgentCitationComment(citation citpkg.Citation, start int, anchor ui.Rect) {
	pv.citations.citationComment = &agentCitationCommentState{
		citation: citation, start: start, anchor: anchor,
		draft: citpkg.Comment(citation), needsFocus: true,
	}
}

func (pv *agentPaneView) openNewAgentCitationComment(citation citpkg.Citation, start, insertionStart, insertionEnd int, anchor ui.Rect, replaced string) {
	pv.openAgentCitationComment(citation, start, anchor)
	state := pv.citations.citationComment
	state.removeOnCancel = true
	state.insertionStart, state.insertionEnd = insertionStart, insertionEnd
	state.replaced = replaced
}

func assistantCitationFlatText(s string) string {
	var out strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !space {
				out.WriteByte(' ')
			}
			space = true
			continue
		}
		out.WriteRune(r)
		space = false
	}
	return out.String()
}

func assistantCitationStandalone(text string, match citpkg.Match) bool {
	lineStart := strings.LastIndexByte(text[:match.Start], '\n') + 1
	lineEnd := len(text)
	if i := strings.IndexByte(text[match.End:], '\n'); i >= 0 {
		lineEnd = match.End + i
	}
	return strings.TrimSpace(text[lineStart:match.Start]) == "" &&
		strings.TrimSpace(text[match.End:lineEnd]) == ""
}

func assistantCitationByteRangeToRune(text string, start, end int) (int, int) {
	start = max(0, min(start, len(text)))
	end = max(start, min(end, len(text)))
	return len([]rune(text[:start])), len([]rune(text[:end]))
}

func assistantCitationCardSpans(cit citpkg.Citation, p kit.Palette, tones agentTones) []ui.Span {
	quote := assistantCitationFlatText(cit.Text)
	if cit.Prefix == "" && cit.Suffix == "" {
		return []ui.Span{{Text: strings.TrimSpace(quote), Color: tones.Secondary}}
	}
	spans := make([]ui.Span, 0, 3)
	if prefix := assistantCitationFlatText(cit.Prefix); prefix != "" {
		spans = append(spans, ui.Span{Text: "…" + prefix, Color: tones.Secondary})
	}
	spans = append(spans, ui.Span{
		Text:       quote,
		Color:      p.Text,
		Background: p.Accent.Alpha(0.13),
		Radius:     2,
	})
	if suffix := assistantCitationFlatText(cit.Suffix); suffix != "" {
		spans = append(spans, ui.Span{Text: suffix + "…", Color: tones.Secondary})
	}
	return spans
}

func (a *app) renderAgentCitationCard(c *ui.Context, args agentCitationCardArgs) ui.Element {
	t, p, tones, tx, blockID, pv, cit, altCit, translatedQuote, translatedComment, key, sidebarPreview :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.pv, args.cit, args.altCit, args.translatedQuote, args.translatedComment, args.key, args.sidebarPreview
	var card ui.Element
	ui.Column(c.Key("cite-embed-" + key)).MinWidth(0).Gap(5).Children(func() {
		card = ui.ButtonBase(c.Key("cite-card-"+key)).AlignSelf(ui.Start).MaxWidth(480).MinWidth(0).
			Padding(5, 8).Radius(8).AlignItems(ui.Start).Justify(ui.Start).
			Border(0.5, p.Text.Alpha(0.08)).Cursor(ui.CursorPointer).
			Role(ui.RoleLink).Label(tx.AgentCitationCardLabel())
		if sidebarPreview {
			card.Padding(0, 8).Height(kit.AgentSidebarPreviewControlHeight).AlignItems(ui.Center)
		}
		shade, hoverShade := float32(0.055), float32(0.09)
		if t.Dark {
			shade, hoverShade = 0.24, 0.34
		}
		if card.Pressed() {
			shade = hoverShade * 1.25
		} else if kit.TouchHover(c, card) {
			shade = hoverShade
		}
		card.Background(ui.RGBA(0, 0, 0, shade))
		kit.ApplyTouchPressScale(c, card, 0.98, a.agentMotionDisabled(c))
		if card.FocusVisible() {
			card.Border(1, p.Accent.Alpha(0.55))
		}
		card.OnClick(func() {
			a.wsCtrl().TouchHapticSelection(c)
			wl := a.wsCtrl().EnsureLayout()
			blk := wl.Blocks[blockID]
			view := pv
			if blockID == "" {
				if blk = a.focusedWorkspaceChat(wl.ActiveWindow()); blk == nil {
					a.bindActivePaneToSession(cit.ThreadID)
					blk = a.focusedWorkspaceChat(wl.ActiveWindow())
				}
				if blk != nil {
					view = a.agent.ensurePaneView(blk.ID)
				}
			}
			a.agentRevealCitation(c, blk, view, cit, altCit)
		})
		card.Children(func() {
			cleanTransQuote := strings.TrimSpace(assistantCitationFlatText(translatedQuote))
			cleanOrigQuote := strings.TrimSpace(assistantCitationFlatText(cit.Text))
			showTransQuote := !sidebarPreview && cleanTransQuote != "" && cleanTransQuote != cleanOrigQuote
			if !showTransQuote {
				quote := ui.RichText(c, assistantCitationCardSpans(cit, p, tones)...).
					FontSize(max(11.5, a.contentFontSize()-1.5)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0).Shrink(1)
				if sidebarPreview {
					quote.SingleLine()
				}
				return
			}
			ui.Column(c).MinWidth(0).Shrink(1).Gap(3).Children(func() {
				ui.RichText(c, assistantCitationCardSpans(cit, p, tones)...).
					FontSize(max(11.5, a.contentFontSize()-1.5)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0)
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+cleanTransQuote).
					FontSize(11).LineHeight(1.35).MaxLines(2).Ellipsis("…").
					TextColor(tones.Tertiary).MinWidth(0)
			})
		})
		if comment := citpkg.Comment(cit); comment != "" {
			ui.Text(c, comment).
				FontSize(a.contentFontSize()).LineHeight(a.proseLineHeight()).
				TextColor(p.Text).MinWidth(0)
			if !sidebarPreview && strings.TrimSpace(translatedComment) != "" && strings.TrimSpace(translatedComment) != strings.TrimSpace(comment) {
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+strings.TrimSpace(translatedComment)).
					FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary).MinWidth(0)
			}
		}
	})
	return card
}

func (a *app) renderAgentUserCitationBody(c *ui.Context, args agentCitationCardArgs) {
	p, tones, tx, blockID, key, text, refs, item, sidebarPreview :=
		args.p, args.tones, args.tx, args.blockID, args.key, args.text, args.refs, args.item, args.sidebarPreview
	pv := a.agent.panes[blockID]
	var altCitations []citpkg.Match
	enOnly := a.prefs.Translation.ReadingMode == prefs.TranslationModeEnglish
	if !sidebarPreview && item != nil {
		if ov := a.translation().ItemOverlay(translationItemSnapshot(item)); ov != nil && ov.OriginalText != "" {
			altSource := item.Text
			if enOnly {
				altSource = ov.OriginalText
			}
			altCitations = citpkg.Collect(citpkg.RestoreInPrompt(altSource))
		}
	}
	renderText := func(part string) {
		if strings.TrimSpace(part) != "" {
			part = strings.Trim(part, "\r\n")
			if sidebarPreview {
				part = strings.Join(strings.Fields(part), " ")
			}
			prose := ui.Text(c, part).FontSize(a.contentFontSize()).
				LineHeight(a.proseLineHeight()).TextColor(p.Text).MinWidth(0)
			if sidebarPreview {
				prose.SingleLine().Ellipsis("…")
			}
		}
	}
	cursor := 0
	citIdx := 0
	for i, match := range refs {
		renderText(text[cursor:match.start])
		refKey := fmt.Sprintf("%s-%d", key, i)
		if match.session != nil {
			label := a.agentPromptReferenceLabel(tx, match)
			link := ui.ButtonBase(c.Key("user-session-reference-"+refKey)).
				AlignSelf(ui.Start).MaxWidth(480).MinWidth(0).
				Padding(5, 8).Gap(5).AlignItems(ui.Center).Radius(8).
				Background(p.Accent.Alpha(0.08)).Cursor(ui.CursorPointer).
				Role(ui.RoleLink).Label(label)
			kit.KeepPreviewControlInView(link, sidebarPreview)
			if link.Hovered() || link.FocusVisible() {
				link.Background(p.Accent.Alpha(0.15))
			}
			a.configureAgentSessionReferenceLink(link, match.session, label)
			link.Children(func() {
				kit.EngineBrandIcon(match.session.AgentType).DrawView(c, 14, p.AccentOnContainer, 0, false).Shrink(0)
				ui.Text(c, "· "+match.session.displayTitle(tx)).FontSize(12).FontWeight(500).TextColor(p.AccentOnContainer).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		} else {
			transQuote := ""
			transComment := ""
			var altCit *citpkg.Citation
			if citIdx < len(altCitations) {
				alt := altCitations[citIdx].Citation
				if alt.MessageID == match.citation.MessageID && alt.Start == match.citation.Start && alt.End == match.citation.End {
					altCit = &alt
					if !enOnly {
						transQuote = alt.Text
						transComment = citpkg.Comment(alt)
					}
				}
			}
			citIdx++
			card := a.renderAgentCitationCard(c, agentCitationCardArgs{
				t: c.Theme(), p: p, tones: tones, tx: tx, blockID: blockID, pv: pv,
				cit: match.citation, altCit: altCit, translatedQuote: transQuote, translatedComment: transComment,
				key: refKey, sidebarPreview: sidebarPreview,
			})
			kit.KeepPreviewControlInView(card, sidebarPreview)
		}
		cursor = match.end
	}
	renderText(text[cursor:])
}

func (a *app) renderAgentAssistantBody(c *ui.Context, args agentCitationCardArgs) (ui.Element, bool) {
	t, p, tones, tx, pv, blockID, item, mdOpts :=
		args.t, args.p, args.tones, args.tx, args.pv, args.blockID, args.item, args.mdOpts
	if item == nil {
		return ui.Text(c, ""), true
	}
	if !item.Completed || item.Status == "running" {
		return workbench.RenderMarkdown(c, item.Text, mdOpts, true), true
	}
	snap := translationItemSnapshot(item)
	renderText := a.translation().AssistantDisplayTextForRender(snap)
	streamingChinese := false
	if ov := a.translation().ItemOverlay(snap); ov != nil &&
		a.prefs.Translation.ReadingMode == prefs.TranslationModeChinese &&
		ov.Status == "translating" && strings.TrimSpace(ov.Translated) != "" {
		streamingChinese = true
	}
	matches := citpkg.Collect(renderText)
	standalone := make([]citpkg.Match, 0, len(matches))
	for _, match := range matches {
		if assistantCitationStandalone(renderText, match) {
			standalone = append(standalone, match)
		}
	}
	if len(standalone) == 0 {
		if _, _, isBilingual := a.translation().BilingualOverlayText(snap); isBilingual {
			var paneTr *translationui.PaneState
			if pv != nil {
				paneTr = &pv.transUI
			}
			return a.translation().RenderBilingualMarkdown(c, translationui.BilingualOpts{
				T: t, P: p, Secondary: tones.Secondary, Tertiary: tones.Tertiary,
				CardBg: tones.CardBg, CardBorder: tones.CardBorder, BlockID: blockID,
				Pane: paneTr, KeyPrefix: "msg-bi-" + snap.Key, Item: snap,
				RenderText: renderText, MdOpts: mdOpts,
			}), false
		}
		return workbench.RenderMarkdown(c, renderText, mdOpts, streamingChinese), true
	}
	body := ui.Column(c.Key("msg-body-" + agentchat.ItemKey(item))).FillWidth().MinWidth(0).Gap(8)
	body.Children(func() {
		cursor := 0
		for i, match := range standalone {
			if match.Start > cursor {
				text := renderText[cursor:match.Start]
				if strings.TrimSpace(text) != "" {
					workbench.RenderMarkdown(c, text, mdOpts, false)
				}
			}
			a.renderAgentCitationCard(c, agentCitationCardArgs{
				t: t, p: p, tones: tones, tx: tx, blockID: blockID, pv: pv,
				cit: match.Citation, key: fmt.Sprintf("%s-%d", agentchat.ItemKey(item), i),
			})
			cursor = match.End
		}
		if cursor < len(renderText) {
			text := renderText[cursor:]
			if strings.TrimSpace(text) != "" {
				workbench.RenderMarkdown(c, text, mdOpts, false)
			}
		}
	})
	return body, false
}

func (a *app) agentRevealCitation(c *ui.Context, blk *UIBlock, pv *agentPaneView, cit citpkg.Citation, altCit *citpkg.Citation) {
	if pv == nil {
		return
	}
	var altCopy *citpkg.Citation
	if altCit != nil {
		cp := *altCit
		altCopy = &cp
	}
	if cit.ThreadID != "" && blk != nil && cit.ThreadID != blk.SessionID {
		if citSess, ok := a.agentFindSession(cit.ThreadID); ok && citSess.IsHiddenChild() {
			rootID := a.companion().RootCompanionParentID(citSess.ID)
			parentBlockID := a.companion().SideChatBlockFor(rootID)
			if parentBlockID == "" && a.companion().SideChatBlockFor(citSess.ID) == "" {
				a.bindActivePaneToSession(rootID)
				parentBlockID = a.companion().SideChatBlockFor(rootID)
			}
			var sideBlockID string
			if citSess.IsSubagent() {
				sideBlockID = a.companion().OpenSubagentPane(citSess.ID, parentBlockID)
			} else {
				sideBlockID = a.companion().OpenSideChatPane(citSess.ID, parentBlockID)
			}
			if sideBlockID != "" {
				spv := a.agent.ensurePaneView(sideBlockID)
				spv.citations.citationPendingReveal = &cit
				spv.citations.citationPendingRevealAlt = altCopy
				c.Invalidate()
			}
			return
		}
		if current, ok := a.agentFindSession(blk.SessionID); ok && current.IsHiddenChild() {
			a.companion().FocusSessionBlock(cit.ThreadID)
			if targetBlockID := a.companion().SideChatBlockFor(cit.ThreadID); targetBlockID != "" {
				tpv := a.agent.ensurePaneView(targetBlockID)
				tpv.citations.citationPendingReveal = &cit
				tpv.citations.citationPendingRevealAlt = altCopy
				c.Invalidate()
			}
			return
		}
		pv.citations.citationPendingReveal = &cit
		pv.citations.citationPendingRevealAlt = altCopy
		a.switchBlockSessionWithDraftProject(blk, cit.ThreadID, "")
		c.Invalidate()
		return
	}
	rect, ok := pv.mdLayout.itemBounds[cit.MessageID]
	if !ok || rect.H <= 0 {
		pv.citations.citationPendingReveal = &cit
		pv.citations.citationPendingRevealAlt = altCopy
		c.Invalidate()
		return
	}
	a.agentScrollToCitation(c, pv, rect, cit, altCopy)
	c.Invalidate()
}

const (
	citationPulseDuration = 975 * time.Millisecond
	citationHighlightHold = 2550 * time.Millisecond
	citationHighlightTime = 3 * time.Second
)

func (a *app) agentScrollToCitation(c *ui.Context, pv *agentPaneView, rect ui.Rect, cit citpkg.Citation, altCit *citpkg.Citation) {
	cands := []citpkg.Citation{cit}
	if altCit != nil && altCit.MessageID == cit.MessageID &&
		(altCit.Text != cit.Text || altCit.Prefix != cit.Prefix || altCit.Suffix != cit.Suffix) {
		cands = append(cands, *altCit)
	}
	matchedCit := cit
	var fallbackAlt *citpkg.Citation
	if len(cands) > 1 {
		cp := cands[1]
		fallbackAlt = &cp
	}
	if chat := c.Resolve(pv.mdLayout.chatColHandle); chat.Valid() {
		roots := pv.citations.citationMessageElementIDs[cit.MessageID]
	searchLoop:
		for idx, cand := range cands {
			for _, root := range roots {
				if start, end, ok := citpkg.FindRange(chat.SubtreeText(root), cand); ok {
					if bounds, ok := chat.SubtreeRangeBounds(root, start, end); ok {
						rect = bounds
						matchedCit = cand
						if idx == 1 {
							cp := cit
							fallbackAlt = &cp
						}
						break searchLoop
					}
				}
			}
		}
	}
	viewport := pv.mdLayout.chatViewportBounds
	target := pv.scroll.Y + rect.Y - viewport.Y - 120
	target = max(float32(0), min(target, pv.scroll.MaxY))
	var glide ui.Animation
	if !a.agentMotionDisabled(c) {
		glide = a.agentScrollGlideAnim()
	}
	pv.scroll.ScrollTo(0, target, glide)
	pv.citations.citationHighlight = matchedCit
	pv.citations.citationHighlightAlt = fallbackAlt
	pv.citations.citationHighlightUntil = c.Now().Add(citationHighlightTime)
	pv.creating.pinnedBottom = false
}

func (a *app) renderAgentCitationHighlight(c *ui.Context, p kit.Palette, pv *agentPaneView, messageID string, root uint64, el ui.Element) {
	cit := pv.citations.citationHighlight
	altCit := pv.citations.citationHighlightAlt
	until := pv.citations.citationHighlightUntil
	comment := pv.citations.citationComment
	commenting := comment != nil && comment.citation.MessageID == messageID &&
		(comment.citation.ThreadID == "" || comment.citation.ThreadID == pv.scrollAnchor.lastSessionID)
	if commenting {
		cit = comment.citation
		altCit = nil
	} else if cit.MessageID != messageID || !c.Now().Before(until) {
		return
	}

	chat := c.Resolve(pv.mdLayout.chatColHandle)
	if !chat.Valid() {
		return
	}
	disableMotion := a.agentMotionDisabled(c)
	var rects []ui.Rect
	var resolved bool
	el.Draw(func(pt *ui.Painter, _ ui.Rect) {
		if !resolved {
			resolved = true
			source := chat.SubtreeText(root)
			start, end, ok := citpkg.FindRange(source, cit)
			if !ok && !commenting && altCit != nil && altCit.MessageID == messageID {
				start, end, ok = citpkg.FindRange(source, *altCit)
			}
			if commenting && comment.removeOnCancel {
				// The active selection identifies its occurrence even in repeated text.
				runes := []rune(source)
				if cit.Start >= 0 && cit.End <= len(runes) && cit.Start < cit.End && string(runes[cit.Start:cit.End]) == cit.Text {
					start, end, ok = cit.Start, cit.End, true
				}
			}
			if ok {
				rects = chat.SubtreeRangeRects(root, start, end)
			}
		}
		if len(rects) == 0 {
			return
		}
		alpha := float32(0.22)
		if !commenting {
			elapsed := citationHighlightTime - until.Sub(pt.Now())
			if elapsed >= citationHighlightTime {
				return
			}
			if disableMotion {
				pt.After(citationHighlightTime - elapsed)
			} else if elapsed < citationPulseDuration {
				const halfPulse = 325 * time.Millisecond
				phase := elapsed % (2 * halfPulse)
				if phase > halfPulse {
					phase = 2*halfPulse - phase
				}
				fraction := float32(phase) / float32(halfPulse)
				alpha *= 0.3 + 0.7*fraction*fraction*(3-2*fraction)
				pt.AnimationFrameRate(60)
			} else if elapsed < citationHighlightHold {
				pt.After(citationHighlightHold - elapsed)
			} else {
				alpha *= float32(citationHighlightTime-elapsed) / float32(citationHighlightTime-citationHighlightHold)
				pt.AnimationFrameRate(60)
			}
		}
		for _, rect := range rects {
			pt.Fill(ui.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: max(0, rect.H-2)}, p.Accent.Alpha(alpha), 3)
		}
	})
}

func (a *app) renderAgentCitationCommentEditor(
	c *ui.Context, args agentComposerDeckArgs, group ui.Element, onSend func(string),
) {
	t, p, tx, blk, pv := args.t, args.p, args.tx, args.blk, args.pv
	state := pv.citations.citationComment
	if state == nil {
		return
	}
	if state.action != 0 {
		action := state.action
		state.action = 0
		a.finishAgentCitationComment(c, pv, action, true, onSend)
		if pv.citations.citationComment == nil {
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

	surf := a.agentSurfaces(t, p)
	bg := p.SurfaceRaised
	bg.A = 255
	if a.viewport.IsCompactOrShort() || a.viewport.KeyboardOpen {
		dialogOpen := true
		ui.DialogBase(c.Key("citation-comment-dialog-"+blk.ID), &dialogOpen, func(backdrop, panel ui.Element) {
			backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
			sheet, _ := a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, 420)
			card := panel.Column().
				Role(ui.RolePopup).Label(tx.AgentCitationComment()).
				Gap(12).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.24)).Clip()
			if sheet {
				kit.ApplyMobileSheetGlass(c, card, bg)
			} else {
				card.Background(bg)
			}
			a.wsCtrl().StyleAdaptiveDialogPanel(c, card, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: surf.PopoverBorder, DesktopRadius: 13, TopPad: 24, HorizPad: 16, BottomPad: 14})
			if a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, card, kit.AdaptiveSheetGestureOpts{Key: "citation-comment-dialog-" + blk.ID, Sheet: sheet, OnDismiss: func() {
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

func (a *app) renderAgentCitationCommentBody(
	c *ui.Context, args agentComposerDeckArgs, isDialog, isSheet bool, onSend func(string),
) {
	t, p, tones, tx, blk, pv := args.t, args.p, args.tones, args.tx, args.blk, args.pv
	state := pv.citations.citationComment
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	isEditing := !state.removeOnCancel && citpkg.Comment(state.citation) != ""
	title := tx.AgentCitationAddComment()
	if isEditing {
		title = tx.AgentCitationEditComment()
	}
	quotePreview := strings.TrimSpace(assistantCitationFlatText(state.citation.Text))
	touch := kit.UsesTouchControls(c) || isSheet
	iconSz, titleSize := float32(13), float32(12.5)
	if isDialog || touch {
		iconSz, titleSize = 14, 15
	}
	ui.Row(c.Key("citation-comment-hdr-" + blk.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		ui.Image(c, kit.CitationQuoteSVG).Size(iconSz, iconSz).Shrink(0).TextColor(p.Accent)
		ui.Text(c, title).FontSize(titleSize).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
	})
	if isDialog && quotePreview != "" {
		ui.Row(c.Key("citation-comment-quote-"+blk.ID)).FillWidth().Padding(8, 10).Radius(9).
			Background(tones.CardBg).Border(0.5, tones.CardBorder.Alpha(0.8)).Gap(8).AlignItems(ui.Stretch).Children(func() {
			ui.Box(c).Width(2.5).Radius(1.25).Background(p.Accent.Alpha(0.55)).Shrink(0)
			ui.Text(c, quotePreview).FontSize(12.5).LineHeight(1.4).TextColor(tones.Secondary).
				MaxLines(2).Ellipsis("…").Grow(1).MinWidth(0)
		})
	}
	fieldPadY, fieldPadX, fieldRadius := float32(7), float32(10), float32(8)
	inputFontSize := a.contentFontSize()
	if touch {
		fieldPadY, fieldPadX, fieldRadius = 10, 12, 10
		inputFontSize = max(14, inputFontSize)
	}
	tooLong := citpkg.RuneLen(state.draft) > citpkg.MaxCommentLength
	input := ui.TextAreaBase(c.Key("citation-comment-in-"+blk.ID), &state.draft).
		Bind(&pv.citations.citationCommentHandle).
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
		input.SetTextSelection(utf8.RuneCountInString(state.draft), utf8.RuneCountInString(state.draft))
		pv.citations.citationCommentHandle.Focus(c)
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
		state.draft = k.Text()
		return true
	})
	if tooLong {
		ui.Text(c, tx.AgentCitationCommentTooLong()).FontSize(11.5).TextColor(p.Danger)
	}
	btnH, btnRadius, btnFontSize := float32(26), float32(7), float32(12)
	cancelPadX, savePadX, btnGap, minBtnW := float32(12), float32(14), float32(6), float32(0)
	if touch {
		btnH, btnRadius, btnFontSize, cancelPadX, savePadX, btnGap, minBtnW = 40, 10, 14, 18, 20, 8, 72
	}
	ui.Row(c).FillWidth().Justify(ui.End).AlignItems(ui.Center).Gap(btnGap).Children(func() {
		cancel := ui.ButtonBase(c.Key("citation-comment-cancel-"+blk.ID)).
			Height(btnH).MinWidth(minBtnW).Padding(0, cancelPadX).Radius(btnRadius).Center().Shrink(0).
			Label(tx.AgentCitationCancel())
		kit.AgentTrayFieldSurface(cancel, t.Dark, p, tones, kit.TouchHover(c, cancel), cancel.Pressed())
		kit.ApplyTouchPressScale(c, cancel, 0.95, disableMotion)
		cancel.Children(func() {
			ui.Text(c, tx.AgentCitationCancel()).FontSize(btnFontSize).FontWeight(500).TextColor(p.Text).SingleLine()
		})
		cancel.OnClick(func() {
			a.wsCtrl().TouchHapticLight(c)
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
			ui.Text(c, tx.AgentCitationSave()).FontSize(btnFontSize).FontWeight(600).
				TextColor(p.AccentOnSolid).SingleLine()
		})
		save.OnClick(func() {
			a.wsCtrl().TouchHapticSuccess(c)
			a.finishAgentCitationComment(c, pv, citationCommentSave, true, onSend)
		})
	})
}

func (a *app) finishAgentCitationComment(c *ui.Context, pv *agentPaneView, action agentCitationCommentAction, focusComposer bool, onSend func(string)) {
	state := pv.citations.citationComment
	if state == nil || (action != citationCommentCancel && citpkg.RuneLen(state.draft) > citpkg.MaxCommentLength) {
		return
	}

	pv.citations.citationComment = nil
	in := c.Resolve(pv.compFocus.composerHandle)
	if !in.Valid() {
		c.Invalidate()
		return
	}
	for _, match := range citpkg.Collect(pv.draft) {
		start, end := assistantCitationByteRangeToRune(pv.draft, match.Start, match.End)
		if start != state.start || citpkg.Serialize(match.Citation) != citpkg.Serialize(state.citation) {
			continue
		}
		if action != citationCommentCancel {
			in.ReplaceText(start, end, citpkg.Serialize(citpkg.WithComment(match.Citation, state.draft)))
		} else if state.removeOnCancel {
			in.ReplaceText(state.insertionStart, state.insertionEnd, state.replaced)
		}
		if action == citationCommentSend {
			text := pv.draft
			in.ReplaceText(0, utf8.RuneCountInString(text), "")
			onSend(text)
		}
		break
	}
	if focusComposer {
		pv.compFocus.composerHandle.Focus(c)
	}
	c.Invalidate()
}
