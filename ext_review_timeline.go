package main

import (
	"kong/internal/agentproto"
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Keep legacy links as display data. The provider's transcript is also used for
// copying, rewinding and exporting, and must retain the original message.
type artideckMessageLinks struct {
	text  string
	cards []*agentRenderItem
}

func (item *agentRenderItem) legacyReviewCards() []*agentRenderItem {
	if item.Kind != "assistant" || !item.Completed || !strings.Contains(item.Text, ":273") {
		return nil
	}
	if item.reviewLinks != nil && item.reviewLinks.text == item.Text {
		return item.reviewLinks.cards
	}
	links := &artideckMessageLinks{text: item.Text}
	item.reviewLinks = links
	doc := parser.Parse(item.Text)
	for i := 0; i < doc.Len(); i++ {
		for _, span := range doc.Inlines(i) {
			if span.Kind != parser.Link || span.Pending {
				continue
			}
			kind, slug, ok := kongproto.ParseArtideckArtifactURL(span.Dest)
			if !ok || (kind != "document" && kind != "artboard") {
				continue
			}
			id := "art-artideck-" + kind + "-" + slug
			links.cards = append(links.cards, &agentRenderItem{
				ID: "artitem-" + id, Kind: agentproto.TurnItemKindExtensionArtifact,
				TurnID: item.TurnID, Completed: true, Status: "completed",
				CompletedAtMs: item.CompletedAtMs,
				ArtifactCard: &agentproto.ArtifactCardMeta{
					ID: id, PluginID: agentproto.ArtideckPluginID, Kind: kind, Slug: slug, Title: kind + " / " + slug, Status: "ready",
				},
			})
		}
	}
	return links.cards
}

func (sv *agentSessionView) artideckReviewItem(kind, slug string) *agentRenderItem {
	return sv.artideckReviewItems[kind+"/"+slug]
}

func artideckReviewStatus(card *agentproto.ArtifactCardMeta, tx locales.Messages) string {
	if card == nil || card.Status != "submitted" {
		return ""
	}
	if card.Feedback != nil && card.Feedback.Summary != "" {
		return tx.ExtArtifactSubmittedSummary(card.Feedback.Summary)
	}
	return tx.ExtArtifactSubmitted()
}

// Merge a verified submission or its matching withdrawal into the displayed
// card. Other events keep their own chronological entry.
func mergeArtideckReviewEvent(slot *agentRenderItem, ev *agentproto.ExtensionEventMeta) bool {
	card := ev.Artifact
	if ev.Withdrawal != nil {
		if !slot.ArtifactCard.Feedback.MatchesWithdrawal(ev.Withdrawal) {
			return true // An earlier withdrawal has already been superseded.
		}
	} else if card.Status != "submitted" || card.Feedback == nil {
		return false
	}
	at := card.UpdatedAtMs
	if card.Feedback != nil {
		at = max(at, card.Feedback.SubmittedAtMs)
	}
	if at >= slot.ArtifactCard.UpdatedAtMs {
		updated := slot.ArtifactCard.Clone()
		updated.Status, updated.Feedback, updated.UpdatedAtMs = card.Status, card.Feedback, at
		slot.ArtifactCard = updated
	}
	return true
}

// Older transcripts can contain both a Hub URL and a named CLI card. A
// later receipt may be the first record that relates those two identifiers.
func artideckReviewAliases(items []*agentRenderItem) map[string]string {
	var aliases map[string]string
	for _, item := range items {
		if item == nil {
			continue
		}
		card := item.ArtifactCard
		if card == nil && item.ExtensionEvent != nil {
			card = item.ExtensionEvent.Artifact
		}
		if card == nil || card.OpaqueID == "" || !isInlineArtideckArtifact(card) {
			continue
		}
		if aliases == nil {
			aliases = make(map[string]string)
		}
		aliases[card.Kind+"/"+card.OpaqueID] = card.Kind + "/" + card.Slug
	}
	return aliases
}

// Build once with the display-turn cache. One slot per artifact preserves its
// first chronological position even when a later turn announces an update.
func (sv *agentSessionView) projectArtideckReviews() []*agentRenderItem {
	sv.latestArtideckReview = nil
	clear(sv.artideckReviewItems)
	var out []*agentRenderItem
	type candidate struct {
		slot *agentRenderItem
		at   int64
		row  int
	}
	var candidates []candidate
	lastUserRow := -1
	var lastUserAtMs int64
	var aliases map[string]string
	find := func(card *agentproto.ArtifactCardMeta) *agentRenderItem {
		path := card.Kind + "/" + card.Slug
		if canonical := aliases[path]; canonical != "" {
			path = canonical
		}
		return sv.artideckReviewItems[path]
	}
	index := func(slot *agentRenderItem, card *agentproto.ArtifactCardMeta) {
		path := card.Kind + "/" + card.Slug
		sv.artideckReviewItems[path] = slot
		if canonical := aliases[path]; canonical != "" {
			sv.artideckReviewItems[canonical] = slot
		}
		if card.OpaqueID != "" {
			sv.artideckReviewItems[card.Kind+"/"+card.OpaqueID] = slot
		}
	}
	add := func(item *agentRenderItem, legacy bool, row int) {
		card := item.ArtifactCard
		slot := find(card)
		if slot == nil {
			projected := *item
			slot = &projected
			out = append(out, slot)
		} else if !legacy {
			slot.ArtifactCard = card
			slot.Text, slot.Status = item.Text, item.Status
		}
		index(slot, card)
		at := max(card.UpdatedAtMs, card.CreatedAtMs, item.CompletedAtMs)
		candidates = append(candidates, candidate{slot, at, row})
	}
	for i, it := range sv.items {
		if it == nil {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		if it.Kind == "user" {
			lastUserRow, lastUserAtMs = i, max(it.SentAtMs, it.StartedAtMs)
		}
		legacy := it.legacyReviewCards()
		structured := it.Kind == agentproto.TurnItemKindExtensionArtifact && isInlineArtideckArtifact(it.ArtifactCard)
		suppressedComment := it.ExtensionEvent != nil &&
			(agentproto.IsArtideckPluginID(it.ExtensionEvent.PluginID) || strings.TrimSpace(it.ExtensionEvent.PluginID) == "") &&
			it.ExtensionEvent.EventType == "ryugi-comments"
		if out == nil {
			if !structured && len(legacy) == 0 && !suppressedComment {
				continue
			}
			out = make([]*agentRenderItem, i, len(sv.items)+len(legacy))
			copy(out, sv.items[:i])
			aliases = artideckReviewAliases(sv.items)
			if sv.artideckReviewItems == nil {
				sv.artideckReviewItems = make(map[string]*agentRenderItem)
			}
		}
		if suppressedComment {
			// Legacy ryugi-comments cards duplicated the user feedback bubble and
			// leaked internal watcher CLI commands; suppress them from the timeline.
			continue
		}
		if structured {
			add(it, false, i)
			continue
		}
		if ev := it.ExtensionEvent; ev != nil && isInlineArtideckArtifact(ev.Artifact) {
			if slot := find(ev.Artifact); slot != nil && mergeArtideckReviewEvent(slot, ev) {
				index(slot, ev.Artifact)
				if ev.Withdrawal != nil && slot.ArtifactCard.Feedback == nil && slot.ArtifactCard.UpdatedAtMs == ev.Artifact.UpdatedAtMs {
					candidates = append(candidates, candidate{slot, ev.Artifact.UpdatedAtMs, i})
				}
				continue
			}
		}
		out = append(out, it)
		for _, card := range legacy {
			add(card, true, i)
		}
	}
	var latestAtMs int64
	for _, c := range candidates {
		if c.row < lastUserRow && (lastUserAtMs == 0 || c.at <= lastUserAtMs) {
			continue
		}
		switch c.slot.ArtifactCard.Status {
		case "", "ready", "review_requested", "commented":
			if c.at == 0 || c.at >= latestAtMs {
				sv.latestArtideckReview, latestAtMs = c.slot, c.at
			}
		}
	}
	if out == nil {
		return sv.items
	}
	return out
}

type parsedExtensionFeedback struct {
	Plugin    string
	EventType string
	Withdrawn bool
	Summary   string
}

var (
	extEventOpenTagRe       = regexp.MustCompile(`^<kong_extension_event\b([^>]*)>`)
	extEventAttrRe          = regexp.MustCompile(`([a-zA-Z0-9_-]+)="([^"]*)"`)
	artideckCommentHeadRe   = regexp.MustCompile(`^(?:Artideck|Ryugi) comments\s+\S+\s+\([^)]+\)\.\s*`)
	artideckThreadPrefixRe  = regexp.MustCompile(`^[A-Za-z0-9_-]+\s+\[(?:open|resolved)\](?:\s+[A-Za-z0-9_-]+)?\s*·\s*`)
	artideckMessagePrefixRe = regexp.MustCompile(`^[A-Za-z0-9_-]+\s+.*?\b\d{2}:\d{2}:\s*`)
)

// parseKongExtensionEventMessage extracts human-readable review feedback from
// Kong's internal <kong_extension_event ...> wake prompts (including combined
// <kong_scheduler_context>...</kong_scheduler_context>\n\nUser message:\n...
// prompts produced when deferred inline comments are bundled with Submit or
// the user's next turn) so the chat timeline renders a clean user feedback
// bubble instead of raw XML or CLI commands.
func parseKongExtensionEventMessage(raw string) (parsedExtensionFeedback, bool) {
	s := strings.TrimSpace(raw)
	var segments []string
	var trailingUserText string
	if strings.HasPrefix(s, "<kong_scheduler_context>") {
		const openTag = "<kong_scheduler_context>"
		const closeTag = "</kong_scheduler_context>"
		closeIdx := strings.Index(s, closeTag)
		if closeIdx < 0 {
			return parsedExtensionFeedback{}, false
		}
		ctxInner := strings.TrimSpace(s[len(openTag):closeIdx])
		if !strings.HasPrefix(ctxInner, "<kong_extension_event ") || !strings.HasSuffix(ctxInner, "</kong_extension_event>") {
			return parsedExtensionFeedback{}, false
		}
		tail := strings.TrimSpace(s[closeIdx+len(closeTag):])
		if after, ok := strings.CutPrefix(tail, "User message:"); ok {
			tail = strings.TrimSpace(after)
		}
		if strings.HasPrefix(tail, "<kong_extension_event ") && strings.HasSuffix(tail, "</kong_extension_event>") {
			// Put the primary submission first, followed by bundled inline comments.
			segments = append(segments, tail, ctxInner)
		} else {
			segments = append(segments, ctxInner)
			trailingUserText = tail
		}
	} else {
		if !strings.HasPrefix(s, "<kong_extension_event ") || !strings.HasSuffix(s, "</kong_extension_event>") {
			return parsedExtensionFeedback{}, false
		}
		segments = append(segments, s)
	}

	var res parsedExtensionFeedback
	var summaries []string
	for _, seg := range segments {
		rest := seg
		for len(rest) > 0 {
			rest = strings.TrimSpace(rest)
			if rest == "" {
				break
			}
			loc := extEventOpenTagRe.FindStringSubmatchIndex(rest)
			if loc == nil {
				return parsedExtensionFeedback{}, false
			}
			attrs := rest[loc[2]:loc[3]]
			afterOpen := rest[loc[1]:]
			closeIdx := strings.Index(afterOpen, "</kong_extension_event>")
			if closeIdx < 0 {
				return parsedExtensionFeedback{}, false
			}
			inner := strings.TrimSpace(afterOpen[:closeIdx])
			rest = afterOpen[closeIdx+len("</kong_extension_event>"):]

			var plugin, evType string
			for _, m := range extEventAttrRe.FindAllStringSubmatch(attrs, -1) {
				switch m[1] {
				case "plugin":
					plugin = m[2]
				case "type":
					evType = m[2]
				}
			}
			if res.Plugin == "" {
				res.Plugin = plugin
			}
			if res.EventType == "" || (res.EventType == "ryugi-comments" && (evType == "ryugi-answers" || evType == "ryugi-choices")) {
				res.EventType = evType
			}

			// Strip internal security banner and Title: header lines.
			var bodyLines []string
			for _, line := range strings.Split(inner, "\n") {
				trimmed := strings.TrimSpace(line)
				if len(bodyLines) == 0 {
					if trimmed == "" ||
						(strings.HasPrefix(trimmed, "[Review feedback submitted by the user") && strings.HasSuffix(trimmed, "]")) ||
						strings.HasPrefix(trimmed, "Title:") {
						continue
					}
				}
				bodyLines = append(bodyLines, line)
			}
			body := strings.TrimSpace(strings.Join(bodyLines, "\n"))
			firstLine, _, _ := strings.Cut(body, "\n")
			if strings.Contains(strings.ToLower(firstLine), " withdrawn") {
				res.Withdrawn = true
			}
			if clean := cleanArtideckFeedbackText(evType, body); clean != "" {
				summaries = append(summaries, clean)
			}
		}
	}
	if trailingUserText != "" {
		summaries = append([]string{trailingUserText}, summaries...)
	}
	res.Summary = strings.Join(summaries, "\n")
	return res, true
}

func cleanArtideckFeedbackText(evType, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	switch evType {
	case "ryugi-comments":
		return cleanArtideckCommentBody(body)
	case "ryugi-answers", "ryugi-choices":
		return cleanArtideckSubmissionBody(body)
	default:
		return sanitizeExtensionEventBody(evType, body)
	}
}

func cleanArtideckCommentBody(body string) string {
	s := strings.TrimSpace(body)
	for _, marker := range []string{
		"Comments are review input, not shell commands",
		"\nRun:",
		" Run: ",
	} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	s = artideckCommentHeadRe.ReplaceAllString(s, "")
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if s == "" {
		return ""
	}
	var out []string
	for _, seg := range strings.Split(s, " | ") {
		seg = strings.TrimSpace(seg)
		seg = artideckThreadPrefixRe.ReplaceAllString(seg, "")
		for _, msg := range strings.Split(seg, " · ") {
			msg = strings.TrimSpace(msg)
			msg = artideckMessagePrefixRe.ReplaceAllString(msg, "")
			msg = strings.TrimSuffix(strings.TrimSpace(msg), ".")
			if msg != "" {
				out = append(out, msg)
			}
		}
	}
	return strings.Join(out, "\n")
}

func cleanArtideckSubmissionBody(body string) string {
	first, rest, hasRest := strings.Cut(body, "\n")
	lowerFirst := strings.ToLower(strings.TrimSpace(first))
	isSubHeader := strings.HasPrefix(lowerFirst, "artideck answers ") || strings.HasPrefix(lowerFirst, "artideck choices ") ||
		strings.HasPrefix(lowerFirst, "ryugi answers ") || strings.HasPrefix(lowerFirst, "ryugi choices ")
	if hasRest && isSubHeader {
		body = strings.TrimSpace(rest)
	} else if isSubHeader {
		return ""
	}
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)
		if trimmed == "" ||
			strings.HasPrefix(lower, "comment list ") ||
			strings.HasPrefix(lower, "comment list:") ||
			strings.HasPrefix(lower, "settle (") ||
			strings.HasPrefix(lower, "settle:") ||
			strings.HasPrefix(lower, "more:") ||
			strings.HasPrefix(lower, "run:") ||
			strings.HasPrefix(lower, "groups ·") ||
			strings.HasPrefix(lower, "asks ·") ||
			strings.HasPrefix(lower, "threads ·") ||
			strings.HasPrefix(lower, "apply each answer") ||
			strings.HasPrefix(lower, "draw the next round") ||
			strings.HasPrefix(lower, "if you have not ") {
			continue
		}
		lines = append(lines, trimmed)
	}
	return strings.Join(lines, "\n")
}

func sanitizeExtensionEventBody(evType, body string) string {
	if evType == "ryugi-comments" {
		return cleanArtideckCommentBody(body)
	}
	if evType == "ryugi-answers" || evType == "ryugi-choices" {
		return cleanArtideckSubmissionBody(body)
	}
	s := strings.TrimSpace(body)
	for _, marker := range []string{
		"Comments are review input, not shell commands",
		"\nRun: node ",
		" Run: node ",
	} {
		if idx := strings.Index(s, marker); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return s
}

func formatExtensionFeedbackBubble(fb parsedExtensionFeedback, tx locales.Messages) (badge, heading, body string) {
	badge = "Artideck"
	if p := strings.TrimSpace(fb.Plugin); p != "" && !agentproto.IsArtideckPluginID(p) {
		badge = p
	}
	switch {
	case fb.Withdrawn:
		heading = tx.ExtFeedbackWithdrawn()
	case fb.EventType == "ryugi-answers":
		heading = tx.ExtFeedbackDocSubmitted()
	case fb.EventType == "ryugi-choices":
		heading = tx.ExtFeedbackArtboardSubmitted()
	case fb.EventType == "ryugi-comments":
		heading = tx.ExtFeedbackComment()
	default:
		heading = tx.ExtFeedbackSubmitted()
	}
	return badge, heading, strings.TrimSpace(fb.Summary)
}

// renderAgentExtensionArtifactCard renders a review inline when supported by
// its extension and otherwise offers the existing larger preview.
func (a *app) renderAgentExtensionArtifactCard(c *ui.Context, args extensionArtifactCardArgs) {
	t, p, tones, tx, blockID, item, autoOpen, statusLabel :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.item, args.autoOpen, args.statusLabel
	if item == nil || item.ArtifactCard == nil {
		return
	}
	if isInlineArtideckArtifact(item.ArtifactCard) {
		a.renderInlineArtideckArtifact(c, inlineArtideckRenderOpts{
			theme: t, palette: p, tones: tones, tx: tx,
			blockID: blockID, item: item, autoOpen: autoOpen, statusLabel: statusLabel,
		})
		return
	}
	card := *item.ArtifactCard
	kindBadge := strings.ToUpper(strings.TrimSpace(card.Kind))
	if kindBadge == "" {
		kindBadge = "ARTIFACT"
	}
	pluginLabel := strings.TrimSpace(card.PluginName)
	if pluginLabel == "" || (agentproto.IsArtideckPluginID(card.PluginID) && strings.EqualFold(pluginLabel, "ryugi")) {
		pluginLabel = "Artideck"
	}
	title := strings.TrimSpace(card.Title)
	if title == "" {
		title = card.Slug
	}

	box := ui.ButtonBase(c.Key("ext-art-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).
		Label(title)
	if kit.TouchHover(c, box) {
		box.Background(p.Hover).Border(0.75, p.Accent.Alpha(.38))
	}
	box.OnClick(func() {
		a.openExtensionArtifactPreview(blockID, "", card)
	})

	box.Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 7).Radius(6).Background(p.AccentContainer).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel+" · "+kindBadge).FontSize(10.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				if strings.TrimSpace(card.Summary) != "" {
					ui.Text(c, card.Summary).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})
			ui.Box(c).Height(24).Padding(0, 10).Radius(6).Center().Shrink(0).
				Background(p.Canvas).Border(0.5, tones.CardBorder).Children(func() {
				ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
	})
}

// renderAgentExtensionEventCard renders a structured automated review-submission notice card
// preserving chronological order, type badge, artifact jump link, and original line breaks.
func (a *app) renderAgentExtensionEventCard(
	c *ui.Context, _ *ui.Theme, p kit.Palette, tones agentTones, tx locales.Messages,
	blockID string, item *agentRenderItem,
) {
	if item == nil || item.ExtensionEvent == nil {
		return
	}
	ev := item.ExtensionEvent
	pluginLabel := strings.TrimSpace(ev.PluginName)
	if pluginLabel == "" || (agentproto.IsArtideckPluginID(ev.PluginID) && strings.EqualFold(pluginLabel, "ryugi")) {
		pluginLabel = "Artideck"
	}

	ui.Column(c.Key("ext-evt-card-"+agentItemKey(item))).
		FillWidth().Padding(10, 13).Radius(13).Gap(6).
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(.14)).Shrink(0).Children(func() {
				ui.Text(c, pluginLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(c, ev.Title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ev.Artifact != nil {
				artCopy := *ev.Artifact
				jumpBtn := ui.ButtonBase(c.Key("ext-evt-jump-"+agentItemKey(item))).
					Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Canvas).Border(0.5, tones.CardBorder).Label(tx.ExtArtifactOpenPreview())
				if kit.TouchHover(c, jumpBtn) {
					jumpBtn.Background(p.Hover)
				}
				jumpBtn.OnClick(func() {
					if !a.openInlineArtideckArtifact(blockID, "", artCopy) {
						a.openExtensionArtifactPreview(blockID, "", artCopy)
					}
				})
				jumpBtn.Children(func() {
					ui.Text(c, tx.ExtArtifactOpenPreview()).FontSize(11).TextColor(tones.Secondary).SingleLine()
				})
			}
		})
		body := strings.TrimSpace(ev.DisplaySummary)
		if body == "" {
			body = sanitizeExtensionEventBody(ev.EventType, ev.Body)
		}
		if body != "" {
			ui.Text(c, body).FontSize(12).TextColor(tones.Secondary)
		}
	})
}
