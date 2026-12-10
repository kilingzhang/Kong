package chat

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
	Citation       citpkg.Citation
	Start          int
	anchor         ui.Rect
	Draft          string
	action         agentCitationCommentAction
	removeOnCancel bool
	insertionStart int
	insertionEnd   int
	replaced       string
	needsFocus     bool
}

func (pv *PaneView) openAgentCitationComment(citation citpkg.Citation, start int, anchor ui.Rect) {
	pv.Citations.CitationComment = &agentCitationCommentState{
		Citation: citation, Start: start, anchor: anchor,
		Draft: citpkg.Comment(citation), needsFocus: true,
	}
}

func (pv *PaneView) OpenNewAgentCitationComment(citation citpkg.Citation, start, insertionStart, insertionEnd int, anchor ui.Rect, replaced string) {
	pv.openAgentCitationComment(citation, start, anchor)
	state := pv.Citations.CitationComment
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

func AssistantCitationStandalone(text string, match citpkg.Match) bool {
	lineStart := strings.LastIndexByte(text[:match.Start], '\n') + 1
	lineEnd := len(text)
	if i := strings.IndexByte(text[match.End:], '\n'); i >= 0 {
		lineEnd = match.End + i
	}
	return strings.TrimSpace(text[lineStart:match.Start]) == "" &&
		strings.TrimSpace(text[match.End:lineEnd]) == ""
}

func AssistantCitationByteRangeToRune(text string, start, end int) (int, int) {
	start = max(0, min(start, len(text)))
	end = max(start, min(end, len(text)))
	return len([]rune(text[:start])), len([]rune(text[:end]))
}

// registerAgentCitationRoot maps a rendered assistant text element back to the
// item that authored it. Final answers, bilingual replies and live progress
// notes all use this so selecting any visible reply text produces a citation
// card instead of a plain Markdown blockquote.
func (a *Controller) registerAgentCitationRoot(
	c *ui.Context,
	p kit.Palette,
	pv *PaneView,
	itemID string,
	mdEl ui.Element,
	boundsEl ui.Element,
) {
	if pv == nil || itemID == "" || !mdEl.Valid() {
		return
	}
	root := mdEl.ID()
	if pv.Citations.CitationMessageIDs == nil {
		pv.Citations.CitationMessageIDs = make(map[uint64]string)
	}
	pv.Citations.CitationMessageIDs[root] = itemID
	if pv.Citations.CitationMessageElementIDs == nil {
		pv.Citations.CitationMessageElementIDs = make(map[string][]uint64)
	}
	ids := pv.Citations.CitationMessageElementIDs[itemID]
	registered := false
	for _, id := range ids {
		if id == root {
			registered = true
			break
		}
	}
	if !registered {
		pv.Citations.CitationMessageElementIDs[itemID] = append(ids, root)
	}
	if pv.MdLayout.itemBounds == nil {
		pv.MdLayout.itemBounds = make(map[string]ui.Rect)
	}
	if boundsEl.Valid() {
		if bounds := boundsEl.Bounds(); bounds.H > 0 {
			pv.MdLayout.itemBounds[itemID] = bounds
		}
	}
	a.RenderAgentCitationHighlight(c, p, pv, itemID, root, boundsEl)
}

func AssistantCitationCardSpans(cit citpkg.Citation, p kit.Palette, tones kit.AgentTones) []ui.Span {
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

func (a *Controller) renderAgentCitationCard(c *ui.Context, args agentCitationCardArgs) ui.Element {
	if args.cit.IsFile() {
		return a.renderAgentFileContextChip(c, args)
	}
	t, p, tones, tx, blockID, pv, cit, altCit, translatedQuote, translatedComment, key, sidebarPreview :=
		args.T, args.P, args.Tones, args.Tx, args.BlockID, args.Pv, args.cit, args.altCit, args.translatedQuote, args.translatedComment, args.Key, args.sidebarPreview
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
		kit.ApplyTouchPressScale(c, card, 0.98, a.Host.AgentMotionDisabled(c))
		if card.FocusVisible() {
			card.Border(1, p.Accent.Alpha(0.55))
		}
		card.OnClick(func() {
			a.Host.TouchHapticSelection(c)
			wl := a.Host.EnsureLayout()
			blk := wl.Blocks[blockID]
			view := pv
			if blockID == "" {
				if blk = a.focusedWorkspaceChat(wl.ActiveWindow()); blk == nil {
					a.BindActivePaneToSession(cit.ThreadID)
					blk = a.focusedWorkspaceChat(wl.ActiveWindow())
				}
				if blk != nil {
					view = a.State.EnsurePaneView(blk.ID)
				}
			}
			a.agentRevealCitation(c, blk, view, cit, altCit)
		})
		card.Children(func() {
			cleanTransQuote := strings.TrimSpace(assistantCitationFlatText(translatedQuote))
			cleanOrigQuote := strings.TrimSpace(assistantCitationFlatText(cit.Text))
			showTransQuote := !sidebarPreview && cleanTransQuote != "" && cleanTransQuote != cleanOrigQuote
			if !showTransQuote {
				quote := ui.RichText(c, AssistantCitationCardSpans(cit, p, tones)...).
					FontSize(max(11.5, a.Host.ContentFontSize()-1.5)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0).Shrink(1)
				if sidebarPreview {
					quote.SingleLine()
				}
				return
			}
			ui.Column(c).MinWidth(0).Shrink(1).Gap(3).Children(func() {
				ui.RichText(c, AssistantCitationCardSpans(cit, p, tones)...).
					FontSize(max(11.5, a.Host.ContentFontSize()-1.5)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0)
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+cleanTransQuote).
					FontSize(11).LineHeight(1.35).MaxLines(2).Ellipsis("…").
					TextColor(tones.Tertiary).MinWidth(0)
			})
		})
		if comment := citpkg.Comment(cit); comment != "" {
			ui.Text(c, comment).
				FontSize(a.Host.ContentFontSize()).LineHeight(a.Host.ProseLineHeight()).
				TextColor(p.Text).MinWidth(0)
			if !sidebarPreview && strings.TrimSpace(translatedComment) != "" && strings.TrimSpace(translatedComment) != strings.TrimSpace(comment) {
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+strings.TrimSpace(translatedComment)).
					FontSize(11.5).LineHeight(1.45).TextColor(tones.Tertiary).MinWidth(0)
			}
		}
	})
	return card
}

func (a *Controller) renderAgentUserCitationBody(c *ui.Context, args agentCitationCardArgs) {
	p, tones, tx, blockID, key, text, refs, item, sidebarPreview :=
		args.P, args.Tones, args.Tx, args.BlockID, args.Key, args.Text, args.refs, args.Item, args.sidebarPreview
	pv := args.Pv
	if pv == nil && blockID != "" {
		pv = a.State.Panes[blockID]
	}
	var altCitations []citpkg.Match
	enOnly := a.translationPrefsForBlock(blockID).ReadingMode == prefs.TranslationModeEnglish
	if !sidebarPreview && item != nil {
		if ov := a.Host.Translation().ItemOverlay(a.TranslationSnapshotForBlock(blockID, item)); ov != nil && ov.OriginalText != "" {
			altSource := item.Text
			if enOnly {
				altSource = ov.OriginalText
			}
			altCitations = citpkg.Collect(citpkg.RestoreInPrompt(altSource))
		}
	}
	mc := userMessageBodyRenderCtx{
		Tones: tones, P: p, Tx: tx, pv: pv,
		location: a.AgentMessageLocation(blockID, args.ProjectRoot),
		Item:     item, itemKey: key, sidebarPreview: sidebarPreview,
	}
	firstText := true
	renderText := func(part string, atStart bool) {
		if strings.TrimSpace(part) != "" {
			part = strings.Trim(part, "\r\n")
			if sidebarPreview {
				part = strings.Join(strings.Fields(part), " ")
				ui.Text(c, part).FontSize(a.Host.ContentFontSize()).
					LineHeight(a.Host.ProseLineHeight()).TextColor(p.Text).MinWidth(0).
					SingleLine().Ellipsis("…")
				return
			}
			a.renderUserMessageMarkdownSegment(c, mc, part, atStart && firstText)
			firstText = false
		}
	}
	isInlineRef := func(i int) bool { return isUserInlineRef(refs[i]) }
	renderInlineRef := func(i int, refKey string) {
		match := refs[i]
		if match.Session != nil {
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
			a.configureAgentSessionReferenceLink(link, match.Session, label)
			link.Children(func() {
				kit.EngineBrandIcon(match.Session.AgentType).DrawView(c, 14, p.AccentOnContainer, 0, false).Shrink(0)
				ui.Text(c, "· "+match.Session.displayTitle(tx)).FontSize(12).FontWeight(500).TextColor(p.AccentOnContainer).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			return
		}
		chip := a.renderAgentCitationCard(c, agentCitationCardArgs{
			P: p, Tx: tx, BlockID: blockID, ProjectRoot: args.ProjectRoot, cit: match.Citation,
			Key: refKey, sidebarPreview: sidebarPreview,
		})
		kit.KeepPreviewControlInView(chip, sidebarPreview)
	}

	renderInlineSegText := func(part string, atStart bool) {
		trimmed := strings.Trim(part, " \t\r\n")
		if trimmed == "" {
			return
		}
		if el := a.renderUserMessageMarkdownSegment(c, mc, trimmed, atStart && firstText); el.Valid() {
			el.MinWidth(0).Shrink(1)
		}
		firstText = false
	}

	cursor := 0
	citIdx := 0
	for i := 0; i < len(refs); i++ {
		match := refs[i]
		if isInlineRef(i) && !sidebarPreview {
			var citDelta int
			cursor, i, citDelta = a.renderUserInlineRefGroup(c, userInlineRefGroupArgs{
				text: text, refs: refs, key: key, cursor: cursor, index: i,
				renderText: renderText, renderInlineSegText: renderInlineSegText, renderInlineRef: renderInlineRef,
			})
			citIdx += citDelta
			continue
		}

		renderText(text[cursor:match.Start], cursor == 0)
		refKey := fmt.Sprintf("%s-%d", key, i)
		if isInlineRef(i) && match.Citation.IsFile() {
			last := i
			for last+1 < len(refs) && refs[last+1].Session == nil && refs[last+1].Citation.IsFile() &&
				strings.TrimSpace(text[refs[last].End:refs[last+1].Start]) == "" {
				last++
			}
			ui.Row(c.Key("user-file-refs-" + refKey)).Wrap().Gap(6).MinWidth(0).Children(func() {
				for j := i; j <= last; j++ {
					renderInlineRef(j, fmt.Sprintf("%s-%d", key, j))
				}
			})
			citIdx += last - i + 1
			cursor, i = refs[last].End, last
			continue
		}
		if match.Session != nil {
			renderInlineRef(i, refKey)
		} else {
			transQuote := ""
			transComment := ""
			var altCit *citpkg.Citation
			if citIdx < len(altCitations) {
				alt := altCitations[citIdx].Citation
				if alt.MessageID == match.Citation.MessageID && alt.Start == match.Citation.Start && alt.End == match.Citation.End {
					altCit = &alt
					if !enOnly {
						transQuote = alt.Text
						transComment = citpkg.Comment(alt)
					}
				}
			}
			citIdx++
			card := a.renderAgentCitationCard(c, agentCitationCardArgs{
				T: c.Theme(), P: p, Tones: tones, Tx: tx, BlockID: blockID, ProjectRoot: args.ProjectRoot, Pv: pv,
				cit: match.Citation, altCit: altCit, translatedQuote: transQuote, translatedComment: transComment,
				Key: refKey, sidebarPreview: sidebarPreview,
			})
			kit.KeepPreviewControlInView(card, sidebarPreview)
		}
		cursor = match.End
	}
	renderText(text[cursor:], cursor == 0)
}

func isUserInlineRef(match AgentPromptReference) bool {
	return match.Session != nil || match.Citation.IsFile()
}

type userInlineRefGroupArgs struct {
	text                string
	refs                []AgentPromptReference
	key                 string
	cursor              int
	index               int
	renderText          func(part string, atStart bool)
	renderInlineSegText func(part string, atStart bool)
	renderInlineRef     func(i int, refKey string)
}

// renderUserInlineRefGroup renders one run of inline references that share a
// paragraph line with their prose. It returns the cursor and ref index the
// caller resumes from plus how many quote citations the run consumed.
func (a *Controller) renderUserInlineRefGroup(c *ui.Context, g userInlineRefGroupArgs) (cursor, last, citDelta int) {
	text, refs, key := g.text, g.refs, g.key
	i := g.index
	match := refs[i]
	cursor = g.cursor
	// Collect contiguous inline refs and single-line prose up to the next
	// blank line / block break or non-inline quote citation card.
	last = i
	hasProseBefore := strings.TrimSpace(text[cursor:match.Start]) != "" && !strings.ContainsRune(text[cursor:match.Start], '\n')
	if hasProseBefore {
		// Find start of the paragraph line that owns match.Start so preceding
		// block paragraphs still render normally.
		segText := text[cursor:match.Start]
		if nl := strings.LastIndexByte(segText, '\n'); nl >= 0 {
			g.renderText(segText[:nl+1], cursor == 0)
			cursor += nl + 1
		}
	} else {
		g.renderText(text[cursor:match.Start], cursor == 0)
		cursor = match.Start
	}

	for last+1 < len(refs) && isUserInlineRef(refs[last+1]) && !strings.ContainsRune(text[refs[last].End:refs[last+1].Start], '\n') {
		last++
	}
	// Extend trailing text on the same paragraph line up to the next newline (or end / next quote ref).
	endLimit := len(text)
	if last+1 < len(refs) {
		endLimit = refs[last+1].Start
	}
	trailEnd := endLimit
	if nl := strings.IndexByte(text[refs[last].End:endLimit], '\n'); nl >= 0 {
		trailEnd = refs[last].End + nl + 1
	}
	// If there are adjacent inline refs with only whitespace on a line, or mixed single-line prose + inline refs,
	// place them together inside one wrapping Row so authored cards stay inline.
	mixedProse := strings.TrimSpace(text[cursor:match.Start]) != "" ||
		strings.TrimSpace(text[refs[last].End:trailEnd]) != ""
	for j := i; j < last; j++ {
		if strings.TrimSpace(text[refs[j].End:refs[j+1].Start]) != "" {
			mixedProse = true
			break
		}
	}
	if !mixedProse && refs[i].Citation.IsFile() {
		// Preserve consecutive standalone file-chip row grouping when there is no prose.
		standaloneLast := i
		for standaloneLast+1 < len(refs) && refs[standaloneLast+1].Session == nil && refs[standaloneLast+1].Citation.IsFile() &&
			strings.TrimSpace(text[refs[standaloneLast].End:refs[standaloneLast+1].Start]) == "" {
			standaloneLast++
		}
		last = standaloneLast
		trailEnd = refs[last].End
	}

	rowKey := fmt.Sprintf("user-file-refs-%s-%d", key, i)
	if mixedProse {
		rowKey = fmt.Sprintf("user-inline-refs-%s-%d", key, i)
	}
	ui.Row(c.Key(rowKey)).Wrap().Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
		segCursor := cursor
		for j := i; j <= last; j++ {
			g.renderInlineSegText(text[segCursor:refs[j].Start], segCursor == 0)
			g.renderInlineRef(j, fmt.Sprintf("%s-%d", key, j))
			if refs[j].Session == nil {
				citDelta++
			}
			segCursor = refs[j].End
		}
		g.renderInlineSegText(text[segCursor:trailEnd], segCursor == 0)
	})
	return trailEnd, last, citDelta
}

func (a *Controller) renderAgentAssistantBody(c *ui.Context, args agentCitationCardArgs) (ui.Element, bool) {
	t, p, tones, tx, pv, blockID, item, mdOpts :=
		args.T, args.P, args.Tones, args.Tx, args.Pv, args.BlockID, args.Item, args.mdOpts
	if item == nil {
		return ui.Text(c, ""), true
	}
	if !item.Completed || item.Status == "running" {
		return workbench.RenderMarkdown(c, item.Text, mdOpts, true), true
	}
	snap := a.TranslationSnapshotForBlock(blockID, item)
	renderText := a.Host.Translation().AssistantDisplayTextForRender(snap)
	streamingChinese := false
	if ov := a.Host.Translation().ItemOverlay(snap); ov != nil &&
		a.translationPrefsForBlock(blockID).ReadingMode == prefs.TranslationModeChinese &&
		ov.Status == "translating" && strings.TrimSpace(ov.Translated) != "" {
		streamingChinese = true
	}
	matches := citpkg.Collect(renderText)
	standalone := make([]citpkg.Match, 0, len(matches))
	for _, match := range matches {
		if AssistantCitationStandalone(renderText, match) {
			standalone = append(standalone, match)
		}
	}
	if len(standalone) == 0 {
		if _, _, isBilingual := a.Host.Translation().BilingualOverlayText(snap); isBilingual {
			var paneTr *translationui.PaneState
			if pv != nil {
				paneTr = &pv.TransUI
			}
			return a.Host.Translation().RenderBilingualMarkdown(c, translationui.BilingualOpts{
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
				T: t, P: p, Tones: tones, Tx: tx, BlockID: blockID, Pv: pv,
				cit: match.Citation, Key: fmt.Sprintf("%s-%d", agentchat.ItemKey(item), i),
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

func (a *Controller) agentRevealCitation(c *ui.Context, blk *kit.UIBlock, pv *PaneView, cit citpkg.Citation, altCit *citpkg.Citation) {
	if cit.IsFile() {
		if blk != nil {
			a.openFileCitation(blk.ID, cit)
		}
		return
	}
	if pv == nil {
		return
	}
	var altCopy *citpkg.Citation
	if altCit != nil {
		cp := *altCit
		altCopy = &cp
	}
	if cit.ThreadID != "" && blk != nil && cit.ThreadID != blk.SessionID {
		if citSess, ok := a.AgentFindSession(cit.ThreadID); ok && citSess.IsHiddenChild() {
			rootID := a.Host.Companion().RootCompanionParentID(citSess.ID)
			parentBlockID := a.Host.Companion().SideChatBlockFor(rootID)
			if parentBlockID == "" && a.Host.Companion().SideChatBlockFor(citSess.ID) == "" {
				a.BindActivePaneToSession(rootID)
				parentBlockID = a.Host.Companion().SideChatBlockFor(rootID)
			}
			var sideBlockID string
			if citSess.IsSubagent() {
				sideBlockID = a.Host.Companion().OpenSubagentPane(citSess.ID, parentBlockID)
			} else {
				sideBlockID = a.Host.Companion().OpenSideChatPane(citSess.ID, parentBlockID)
			}
			if sideBlockID != "" {
				spv := a.State.EnsurePaneView(sideBlockID)
				spv.Citations.citationPendingReveal = &cit
				spv.Citations.citationPendingRevealAlt = altCopy
				c.Invalidate()
			}
			return
		}
		if current, ok := a.AgentFindSession(blk.SessionID); ok && current.IsHiddenChild() {
			a.Host.Companion().FocusSessionBlock(cit.ThreadID)
			if targetBlockID := a.Host.Companion().SideChatBlockFor(cit.ThreadID); targetBlockID != "" {
				tpv := a.State.EnsurePaneView(targetBlockID)
				tpv.Citations.citationPendingReveal = &cit
				tpv.Citations.citationPendingRevealAlt = altCopy
				c.Invalidate()
			}
			return
		}
		pv.Citations.citationPendingReveal = &cit
		pv.Citations.citationPendingRevealAlt = altCopy
		a.SwitchBlockSessionWithDraftProject(blk, cit.ThreadID, "")
		a.RecordWorkspaceNav()
		a.SyncAgentAttachments()
		a.Host.InvalidateAllWindows()
		c.Invalidate()
		return
	}
	rect, ok := pv.MdLayout.itemBounds[cit.MessageID]
	if !ok || rect.H <= 0 {
		pv.Citations.citationPendingReveal = &cit
		pv.Citations.citationPendingRevealAlt = altCopy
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

func (a *Controller) agentScrollToCitation(c *ui.Context, pv *PaneView, rect ui.Rect, cit citpkg.Citation, altCit *citpkg.Citation) {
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
	if chat := c.Resolve(pv.MdLayout.ChatColHandle); chat.Valid() {
		roots := pv.Citations.CitationMessageElementIDs[cit.MessageID]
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
	viewport := pv.MdLayout.ChatViewportBounds
	target := pv.Scroll.Y + rect.Y - viewport.Y - 120
	target = max(float32(0), min(target, pv.Scroll.MaxY))
	var glide ui.Animation
	if !a.Host.AgentMotionDisabled(c) {
		glide = a.Host.AgentScrollGlideAnim()
	}
	pv.Scroll.ScrollTo(0, target, glide)
	pv.Citations.CitationHighlight = matchedCit
	pv.Citations.CitationHighlightAlt = fallbackAlt
	pv.Citations.citationHighlightUntil = c.Now().Add(citationHighlightTime)
	pv.ScrollAnchor.PinnedTopFollow = false
	pv.Creating.PinnedBottom = false
}

// agentHighlightFrame returns the accent alpha of a highlight that started
// elapsed ago and ends at citationHighlightTime, scheduling the frame the next
// phase needs. done is true once the highlight has ended.
func agentHighlightFrame(pt *ui.Painter, elapsed time.Duration, disableMotion bool) (alpha float32, done bool) {
	if elapsed >= citationHighlightTime {
		return 0, true
	}
	if disableMotion {
		pt.After(citationHighlightTime - elapsed)
		return 0.22, false
	}
	if elapsed < citationPulseDuration {
		const halfPulse = 325 * time.Millisecond
		phase := elapsed % (2 * halfPulse)
		if phase > halfPulse {
			phase = 2*halfPulse - phase
		}
		fraction := float32(phase) / float32(halfPulse)
		pt.AnimationFrame()
		return 0.22 * (0.3 + 0.7*fraction*fraction*(3-2*fraction)), false
	}
	if elapsed < citationHighlightHold {
		pt.After(citationHighlightHold - elapsed)
		return 0.22, false
	}
	pt.AnimationFrame()
	return 0.22 * float32(citationHighlightTime-elapsed) / float32(citationHighlightTime-citationHighlightHold), false
}

func (a *Controller) RenderAgentCitationHighlight(c *ui.Context, p kit.Palette, pv *PaneView, messageID string, root uint64, el ui.Element) {
	cit := pv.Citations.CitationHighlight
	altCit := pv.Citations.CitationHighlightAlt
	until := pv.Citations.citationHighlightUntil
	comment := pv.Citations.CitationComment
	commenting := comment != nil && comment.Citation.MessageID == messageID &&
		(comment.Citation.ThreadID == "" || comment.Citation.ThreadID == pv.ScrollAnchor.LastSessionID)
	if commenting {
		cit = comment.Citation
		altCit = nil
	} else if cit.MessageID != messageID || !c.Now().Before(until) {
		return
	}

	chat := c.Resolve(pv.MdLayout.ChatColHandle)
	if !chat.Valid() {
		return
	}
	disableMotion := a.Host.AgentMotionDisabled(c)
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
			var done bool
			if alpha, done = agentHighlightFrame(pt, elapsed, disableMotion); done {
				return
			}
		}
		for _, rect := range rects {
			pt.Fill(ui.Rect{X: rect.X, Y: rect.Y + 1, W: rect.W, H: max(0, rect.H-2)}, p.Accent.Alpha(alpha), 3)
		}
	})
}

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
		ui.DialogBase(c.Key("citation-comment-dialog-"+blk.ID), &dialogOpen, func(backdrop, panel ui.Element) {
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
	iconSz, titleSize := float32(13), float32(12.5)
	if isDialog || touch {
		iconSz, titleSize = 14, 15
	}
	ui.Row(c.Key("citation-comment-hdr-" + blk.ID)).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
		if state.Citation.IsFile() {
			fileCitationIcon(state.Citation).View(c, iconSz, p.Accent).Shrink(0)
		} else {
			ui.Image(c, kit.CitationQuoteSVG).Size(iconSz, iconSz).Shrink(0).TextColor(p.Accent)
		}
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
	inputFontSize := a.Host.ContentFontSize()
	if touch {
		fieldPadY, fieldPadX, fieldRadius = 10, 12, 10
		inputFontSize = max(14, inputFontSize)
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
			ui.Text(c, tx.AgentCitationSave()).FontSize(btnFontSize).FontWeight(600).
				TextColor(p.AccentOnSolid).SingleLine()
		})
		save.OnClick(func() {
			a.Host.TouchHapticSuccess(c)
			a.finishAgentCitationComment(c, pv, citationCommentSave, true, onSend)
		})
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
