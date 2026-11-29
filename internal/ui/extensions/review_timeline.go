package extensions

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ExtractLegacyReviewCards extracts inline Artideck review cards referenced by legacy loopback URLs.
func ExtractLegacyReviewCards(text string) []agentproto.ArtifactCardMeta {
	if !strings.Contains(text, ":273") {
		return nil
	}
	doc := parser.Parse(text)
	var cards []agentproto.ArtifactCardMeta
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
			cards = append(cards, agentproto.ArtifactCardMeta{
				ID: id, PluginID: agentproto.ArtideckPluginID, Kind: kind, Slug: slug, Title: kind + " / " + slug, Status: "ready",
			})
		}
	}
	return cards
}

// ArtideckReviewStatus returns the localized status subtitle for a submitted artifact review.
func ArtideckReviewStatus(card *agentproto.ArtifactCardMeta, tx locales.Messages) string {
	if card == nil || card.Status != "submitted" {
		return ""
	}
	if card.Feedback != nil && card.Feedback.Summary != "" {
		return tx.ExtArtifactSubmittedSummary(card.Feedback.Summary)
	}
	return tx.ExtArtifactSubmitted()
}

// MergeArtideckReviewEvent merges a verified submission or matching withdrawal
// into current. Other events keep their own chronological entry.
func MergeArtideckReviewEvent(current *agentproto.ArtifactCardMeta, ev *agentproto.ExtensionEventMeta) (updated *agentproto.ArtifactCardMeta, handled bool) {
	if current == nil || ev == nil || ev.Artifact == nil {
		return nil, false
	}
	card := ev.Artifact
	if ev.Withdrawal != nil {
		if !current.Feedback.MatchesWithdrawal(ev.Withdrawal) {
			return nil, true // An earlier withdrawal has already been superseded.
		}
	} else if card.Status != "submitted" || card.Feedback == nil {
		return nil, false
	}
	at := card.UpdatedAtMs
	if card.Feedback != nil {
		at = max(at, card.Feedback.SubmittedAtMs)
	}
	if at >= current.UpdatedAtMs {
		next := current.Clone()
		next.Status, next.Feedback, next.UpdatedAtMs = card.Status, card.Feedback, at
		return next, true
	}
	return nil, true
}

// ParsedFeedback is the normalized user feedback parsed from a wake prompt XML payload.
type ParsedFeedback struct {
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

// ParseExtensionEventMessage extracts human-readable review feedback from Kong's
// internal <kong_extension_event ...> wake prompts (including combined
// <kong_scheduler_context>...</kong_scheduler_context> prompts produced when
// deferred inline comments are bundled with Submit or the user's next turn).
func ParseExtensionEventMessage(raw string) (ParsedFeedback, bool) {
	s := strings.TrimSpace(raw)
	var segments []string
	var trailingUserText string
	if strings.HasPrefix(s, "<kong_scheduler_context>") {
		const openTag = "<kong_scheduler_context>"
		const closeTag = "</kong_scheduler_context>"
		closeIdx := strings.Index(s, closeTag)
		if closeIdx < 0 {
			return ParsedFeedback{}, false
		}
		ctxInner := strings.TrimSpace(s[len(openTag):closeIdx])
		if !strings.HasPrefix(ctxInner, "<kong_extension_event ") || !strings.HasSuffix(ctxInner, "</kong_extension_event>") {
			return ParsedFeedback{}, false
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
			return ParsedFeedback{}, false
		}
		segments = append(segments, s)
	}

	var res ParsedFeedback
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
				return ParsedFeedback{}, false
			}
			attrs := rest[loc[2]:loc[3]]
			afterOpen := rest[loc[1]:]
			closeIdx := strings.Index(afterOpen, "</kong_extension_event>")
			if closeIdx < 0 {
				return ParsedFeedback{}, false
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
		return SanitizeExtensionEventBody(evType, body)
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

// SanitizeExtensionEventBody strips internal CLI commands from structured extension events.
func SanitizeExtensionEventBody(evType, body string) string {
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

// FormatFeedbackBubble formats the badge, heading, and body for an extension feedback user bubble.
func FormatFeedbackBubble(fb ParsedFeedback, tx locales.Messages) (badge, heading, body string) {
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

// ArtifactCardRenderOpts configures rendering of an extension artifact timeline card.
type ArtifactCardRenderOpts struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	CardBorder  ui.Color
	Secondary   ui.Color
	Tx          locales.Messages
	BlockID     string
	ItemKey     string
	Card        *agentproto.ArtifactCardMeta
	AutoOpen    bool
	StatusLabel string
}

// RenderArtifactCard renders a review inline when supported by its extension and
// otherwise renders a compact button opening the larger preview surface.
func (c *Controller) RenderArtifactCard(uc *ui.Context, opts ArtifactCardRenderOpts) {
	if opts.Card == nil {
		return
	}
	if IsInlineArtideckArtifact(opts.Card) {
		c.RenderInlineArtideckArtifact(uc, InlineArtideckRenderOpts{
			Theme: opts.Theme, Palette: opts.Palette, CardBorder: opts.CardBorder, Secondary: opts.Secondary,
			Tx: opts.Tx, BlockID: opts.BlockID, ItemKey: opts.ItemKey, Card: *opts.Card,
			AutoOpen: opts.AutoOpen, StatusLabel: opts.StatusLabel,
		})
		return
	}
	card := *opts.Card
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
	p, tx := opts.Palette, opts.Tx
	box := ui.ButtonBase(uc.Key("ext-art-card-"+opts.ItemKey)).
		FillWidth().Padding(10, 13).Radius(13).
		Background(p.SurfaceSubtle).Border(0.75, opts.CardBorder).
		Label(title)
	if kit.TouchHover(uc, box) {
		box.Background(p.Hover).Border(0.75, p.Accent.Alpha(.38))
	}
	box.OnClick(func() {
		c.OpenArtifactPreview(opts.BlockID, "", card)
	})

	box.Children(func() {
		ui.Row(uc).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(uc).Padding(2, 7).Radius(6).Background(p.AccentContainer).Shrink(0).Children(func() {
				ui.Text(uc, pluginLabel+" · "+kindBadge).FontSize(10.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
			})
			ui.Column(uc).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(uc, title).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				if strings.TrimSpace(card.Summary) != "" {
					ui.Text(uc, card.Summary).FontSize(11.5).TextColor(opts.Secondary).SingleLine().Ellipsis("…")
				}
			})
			ui.Box(uc).Height(24).Padding(0, 10).Radius(6).Center().Shrink(0).
				Background(p.Canvas).Border(0.5, opts.CardBorder).Children(func() {
				ui.Text(uc, tx.ExtArtifactOpenPreview()).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine()
			})
		})
	})
}

// EventCardRenderOpts configures rendering of an extension review event notice card.
type EventCardRenderOpts struct {
	Palette    kit.Palette
	CardBorder ui.Color
	Secondary  ui.Color
	Tx         locales.Messages
	BlockID    string
	ItemKey    string
	Event      *agentproto.ExtensionEventMeta
}

// RenderEventCard renders a structured automated review-submission notice card.
func (c *Controller) RenderEventCard(uc *ui.Context, opts EventCardRenderOpts) {
	if opts.Event == nil {
		return
	}
	ev, p, tx := opts.Event, opts.Palette, opts.Tx
	pluginLabel := strings.TrimSpace(ev.PluginName)
	if pluginLabel == "" || (agentproto.IsArtideckPluginID(ev.PluginID) && strings.EqualFold(pluginLabel, "ryugi")) {
		pluginLabel = "Artideck"
	}

	ui.Column(uc.Key("ext-evt-card-"+opts.ItemKey)).
		FillWidth().Padding(10, 13).Radius(13).Gap(6).
		Background(p.SurfaceSubtle).Border(0.75, opts.CardBorder).Children(func() {
		ui.Row(uc).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(uc).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(.14)).Shrink(0).Children(func() {
				ui.Text(uc, pluginLabel).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(uc, ev.Title).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			if ev.Artifact != nil {
				artCopy := *ev.Artifact
				jumpBtn := ui.ButtonBase(uc.Key("ext-evt-jump-"+opts.ItemKey)).
					Height(22).Padding(0, 8).Radius(6).Center().Shrink(0).
					Background(p.Canvas).Border(0.5, opts.CardBorder).Label(tx.ExtArtifactOpenPreview())
				if kit.TouchHover(uc, jumpBtn) {
					jumpBtn.Background(p.Hover)
				}
				jumpBtn.OnClick(func() {
					if !c.OpenInlineArtideckArtifact(opts.BlockID, "", artCopy) {
						c.OpenArtifactPreview(opts.BlockID, "", artCopy)
					}
				})
				jumpBtn.Children(func() {
					ui.Text(uc, tx.ExtArtifactOpenPreview()).FontSize(11).TextColor(opts.Secondary).SingleLine()
				})
			}
		})
		body := strings.TrimSpace(ev.DisplaySummary)
		if body == "" {
			body = SanitizeExtensionEventBody(ev.EventType, ev.Body)
		}
		if body != "" {
			ui.Text(uc, body).FontSize(12).TextColor(opts.Secondary)
		}
	})
}
