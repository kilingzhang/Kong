package extensions

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ExtractLegacyReviewCards extracts inline Artideck review cards referenced by legacy loopback URLs.
func ExtractLegacyReviewCards(text string) []agentproto.ArtifactCardMeta {
	return kit.ExtractLegacyReviewCards(text)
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
	return kit.MergeArtideckReviewEvent(current, ev)
}

// ParsedFeedback is the normalized user feedback parsed from a wake prompt XML payload.
type ParsedFeedback = kit.ParsedFeedback

// ParseExtensionEventMessage extracts human-readable review feedback from Kong's
// internal <kong_extension_event ...> wake prompts.
func ParseExtensionEventMessage(raw string) (ParsedFeedback, bool) {
	return kit.ParseExtensionEventMessage(raw)
}

// SanitizeExtensionEventBody strips internal CLI commands from structured extension events.
func SanitizeExtensionEventBody(evType, body string) string {
	return kit.SanitizeExtensionEventBody(evType, body)
}

// FormatFeedbackBubble formats the badge, heading, and body for an extension feedback user bubble.
func FormatFeedbackBubble(fb ParsedFeedback, tx locales.Messages) (badge, heading, body string) {
	return kit.FormatFeedbackBubble(fb, tx)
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
