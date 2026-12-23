package chat

import (
	"fmt"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/genui"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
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
		card = ui.ButtonBase(c.Key("cite-card-"+key)).AlignSelf(ui.Start).MaxWidthPercent(100).MaxWidth(480).MinWidth(0).Shrink(1).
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
					FontSize(a.Host.ScaledDocFont(kit.FontBody)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0).Shrink(1)
				if sidebarPreview {
					quote.SingleLine()
				}
				return
			}
			ui.Column(c).MinWidth(0).Shrink(1).Gap(3).Children(func() {
				ui.RichText(c, AssistantCitationCardSpans(cit, p, tones)...).
					FontSize(a.Host.ScaledDocFont(kit.FontBody)).LineHeight(1.35).
					MaxLines(2).Ellipsis("…").MinWidth(0)
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+cleanTransQuote).
					FontSize(kit.FontCaption).LineHeight(1.35).MaxLines(2).Ellipsis("…").
					TextColor(tones.Tertiary).MinWidth(0)
			})
		})
		if comment := citpkg.Comment(cit); comment != "" {
			ui.Text(c, comment).
				FontSize(a.Host.ContentFontSize()).LineHeight(a.Host.ProseLineHeight()).
				TextColor(p.Text).MinWidth(0)
			if !sidebarPreview && strings.TrimSpace(translatedComment) != "" && strings.TrimSpace(translatedComment) != strings.TrimSpace(comment) {
				ui.Text(c, tx.ChatTransEnglishPrefix()+" · "+strings.TrimSpace(translatedComment)).
					FontSize(kit.FontLabel).LineHeight(1.45).TextColor(tones.Tertiary).MinWidth(0)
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
				AlignSelf(ui.Start).MaxWidthPercent(100).MaxWidth(480).MinWidth(0).Shrink(1).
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
				ui.Text(c, "· "+match.Session.displayTitle(tx)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.AccentOnContainer).
					SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
			return
		}
		chip := a.renderAgentCitationCard(c, agentCitationCardArgs{
			P: p, Tx: tx, BlockID: blockID, ProjectRoot: args.ProjectRoot, cit: match.Citation,
			Key: refKey, sidebarPreview: sidebarPreview, suppressComment: match.Citation.IsFile(),
		})
		kit.KeepPreviewControlInView(chip, sidebarPreview)
	}
	renderFileComment := func(i int, refKey string) {
		cit := refs[i].Citation
		if !cit.IsFile() || sidebarPreview {
			return
		}
		comment := strings.TrimSpace(citpkg.Comment(cit))
		if comment == "" {
			return
		}
		ui.Row(c.Key("user-file-comment-"+refKey)).FillWidth().MinWidth(0).
			Gap(7).AlignItems(ui.Stretch).Padding(0, 3, 2, 3).Children(func() {
			ui.Box(c).Width(2).Radius(1).Background(p.Accent.Alpha(0.38)).Shrink(0)
			ui.Text(c, comment).FontSize(a.Host.ContentFontSize()).
				LineHeight(a.Host.ProseLineHeight()).TextColor(tones.Secondary).
				FillWidth().MinWidth(0)
		})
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
				renderFileComment: renderFileComment,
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
			ui.Row(c.Key("user-file-refs-" + refKey)).Wrap().Gap(6).MaxWidthPercent(100).MinWidth(0).Children(func() {
				for j := i; j <= last; j++ {
					renderInlineRef(j, fmt.Sprintf("%s-%d", key, j))
				}
			})
			for j := i; j <= last; j++ {
				renderFileComment(j, fmt.Sprintf("%s-%d", key, j))
			}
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
	renderFileComment   func(i int, refKey string)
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
	ui.Row(c.Key(rowKey)).Wrap().Gap(5).AlignItems(ui.Center).MaxWidthPercent(100).MinWidth(0).Children(func() {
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
	for j := i; j <= last; j++ {
		g.renderFileComment(j, fmt.Sprintf("%s-%d", key, j))
	}
	return trailEnd, last, citDelta
}

// answerPart is a run of an answer's text, or what stands between two: a card
// it refers to, or a citation on a line of its own.
type answerPart struct {
	Text     string
	Card     *genui.Ref
	Citation *citpkg.Citation
}

// answerParts cuts answer text into its parts. A card's reference that is
// still being written is left out.
func answerParts(text string) []answerPart {
	segments, _ := genui.SplitAnswer(text)
	var out []answerPart
	add := func(text string) {
		if strings.TrimSpace(text) != "" {
			out = append(out, answerPart{Text: text})
		}
	}
	for _, seg := range segments {
		if seg.Ref != nil {
			ref := *seg.Ref
			out = append(out, answerPart{Card: &ref})
			continue
		}
		cursor := 0
		for _, match := range citpkg.Collect(seg.Text) {
			if !AssistantCitationStandalone(seg.Text, match) {
				continue
			}
			add(seg.Text[cursor:match.Start])
			cit := match.Citation
			out = append(out, answerPart{Citation: &cit})
			cursor = match.End
		}
		add(seg.Text[cursor:])
	}
	return out
}

// answerReadings gives each run of text among parts its share of the
// translation, which has the same cards between its own runs.
func answerReadings(parts []answerPart, whole translationui.Reading) []translationui.Reading {
	texts := 0
	for _, part := range parts {
		if part.Text != "" {
			texts++
		}
	}
	out := make([]translationui.Reading, texts)
	for i := range out {
		out[i] = whole
		out[i].Text = ""
	}
	if texts == 0 {
		return out
	}
	var translated []string
	for _, part := range answerParts(whole.Text) {
		if part.Text != "" {
			translated = append(translated, part.Text)
		}
	}
	if whole.Done && len(translated) != texts {
		out[texts-1].Text = strings.Join(translated, "\n\n")
		return out
	}
	for i := range out {
		if i < len(translated) {
			out[i].Text = translated[i]
			out[i].Done = whole.Done || i < len(translated)-1
		}
	}
	return out
}

// renderAgentAssistantBody shows an answer: its text with its translation, and
// the cards it refers to where they stood. It reports whether the element is a
// view of text that comes in as it is written.
func (a *Controller) renderAgentAssistantBody(c *ui.Context, args agentCitationCardArgs) (ui.Element, bool) {
	item := args.Item
	if item == nil {
		return ui.Text(c, ""), true
	}
	key := agentchat.ItemKey(item)
	writing := !item.Completed || item.Status == "running"
	parts := answerParts(item.Text)
	readings := answerReadings(parts, a.Host.Translation().ItemReading(a.TranslationSnapshotForBlock(args.BlockID, item)))
	reply := func(text, key string, writing bool, reading translationui.Reading) ui.Element {
		return a.Host.Translation().RenderReply(c, translationui.ReplyOpts{
			T: args.T, P: args.P, Secondary: args.Tones.Secondary, Tertiary: args.Tones.Tertiary,
			BlockID: args.BlockID, Key: key, Text: text, Streaming: writing, Reading: reading, MdOpts: args.mdOpts,
		})
	}
	if len(parts) == 0 {
		return reply("", key, writing, translationui.Reading{}), true
	}
	if len(parts) == 1 && parts[0].Text != "" {
		return reply(parts[0].Text, key, writing, readings[0]), true
	}
	body := ui.Column(c.Key("msg-genui-" + key)).FillWidth().MinWidth(0).Gap(8)
	body.Children(func() {
		runs, cards := 0, 0
		for i, part := range parts {
			switch {
			case part.Card != nil:
				title := strings.TrimSpace(part.Card.Title)
				if title == "" {
					title = genui.DefaultTitle(*part.Card)
				}
				a.renderAgentVisualCard(c, agentVisualCardArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, Pv: args.Pv,
					BlockID: args.BlockID, ProjectRoot: args.ProjectRoot,
					Key:  fmt.Sprintf("%s-viz-%d", key, cards),
					Path: part.Card.Path, Title: title, Kind: part.Card.Kind,
					MdOpts: args.mdOpts,
				})
				cards++
			case part.Citation != nil:
				a.renderAgentCitationCard(c, agentCitationCardArgs{
					T: args.T, P: args.P, Tones: args.Tones, Tx: args.Tx, BlockID: args.BlockID, Pv: args.Pv,
					cit: *part.Citation, Key: fmt.Sprintf("%s-%d", key, i),
				})
			default:
				// Text comes in after the last card alone: what stands before
				// one was on screen as the card came.
				text := reply(part.Text, fmt.Sprintf("%s-run-%d", key, runs), writing && i == len(parts)-1, readings[runs])
				a.registerAgentCitationRoot(c, args.P, args.Pv, item.ID, text, text)
				runs++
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
	type revealCandidate struct {
		cit citpkg.Citation
		alt bool
	}
	cands := make([]revealCandidate, 0, 4)
	for _, cand := range citpkg.RevealCandidates(cit) {
		cands = append(cands, revealCandidate{cit: cand})
	}
	if altCit != nil && altCit.MessageID == cit.MessageID &&
		(altCit.Text != cit.Text || altCit.Prefix != cit.Prefix || altCit.Suffix != cit.Suffix) {
		for _, cand := range citpkg.RevealCandidates(*altCit) {
			cands = append(cands, revealCandidate{cit: cand, alt: true})
		}
	}
	matchedCit := cit
	var fallbackAlt *citpkg.Citation
	if chat := c.Resolve(pv.MdLayout.ChatColHandle); chat.Valid() {
		roots := pv.Citations.CitationMessageElementIDs[cit.MessageID]
	searchLoop:
		for _, cand := range cands {
			for _, root := range roots {
				if start, end, ok := citpkg.FindRange(chat.SubtreeText(root), cand.cit); ok {
					if bounds, ok := chat.SubtreeRangeBounds(root, start, end); ok {
						rect = bounds
						matchedCit = cand.cit
						if cand.alt {
							cp := cit
							fallbackAlt = &cp
						} else {
							fallbackAlt = nil
						}
						break searchLoop
					}
				}
			}
		}
	}
	rect = a.agentScrollInsideCitationGroup(c, pv, cit, rect)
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

// agentScrollInsideCitationGroup scrolls the thought disclosure that owns cit
// so its quote is visible, then returns the viewport the outer chat scroll
// should reveal. Long thoughts render inside a height-limited inner scroll;
// scrolling only the outer timeline would stop at the clipped body.
func (a *Controller) agentScrollInsideCitationGroup(c *ui.Context, pv *PaneView, cit citpkg.Citation, rect ui.Rect) ui.Rect {
	if pv == nil {
		return rect
	}
	sv := a.State.Sessions[pv.ScrollAnchor.LastSessionID]
	gs := sv.timelineGroupForCitation(cit.MessageID)
	if gs == nil || gs.Scroll == nil {
		return rect
	}
	sc := c.Resolve(gs.ScrollRef)
	if !sc.Valid() {
		return rect
	}
	viewport := sc.Bounds()
	if viewport.H <= 0 {
		return rect
	}
	inset := max(float32(24), min(float32(80), viewport.H*0.3))
	target := gs.Scroll.Y + rect.Y - viewport.Y - inset
	target = max(float32(0), min(target, gs.Scroll.MaxY))
	gs.PinnedBottom = false
	gs.followPhase = 2
	var glide ui.Animation
	if !a.Host.AgentMotionDisabled(c) {
		glide = a.Host.AgentScrollGlideAnim()
	}
	gs.Scroll.ScrollTo(0, target, glide)
	return viewport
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
			var start, end int
			var ok bool
			for _, cand := range citpkg.RevealCandidates(cit) {
				if start, end, ok = citpkg.FindRange(source, cand); ok {
					break
				}
			}
			if !ok && !commenting && altCit != nil && altCit.MessageID == messageID {
				for _, cand := range citpkg.RevealCandidates(*altCit) {
					if start, end, ok = citpkg.FindRange(source, cand); ok {
						break
					}
				}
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
