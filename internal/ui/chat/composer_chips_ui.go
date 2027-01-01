package chat

import (
	"iter"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// chipBox shows the chips of a message box where its text leaves room for them.
// The text of a quote is a link with buttons after it, on top of the text. All
// other chips are painted under it, so that the selection and the caret show.
type chipBox struct {
	composer
	in    *ui.TextAreaElement
	slot  ui.Element
	chips func() []composerChip
}

// at is where chip stands in the box of the text, and false while it does not
// show.
func (b chipBox) at(chip composerChip) (ui.Rect, bool) {
	for _, r := range b.in.RangeRects(chip.Start, chip.Start+1) {
		if r.W > 1 && r.H > 1 {
			return r, true
		}
	}
	return ui.Rect{}, false
}

// inSlot is how far the text stands from the corner of its slot.
func (b chipBox) inSlot() (dx, dy float32) {
	in, slot := b.in.LayoutBounds(), b.slot.LayoutBounds()
	return in.X - slot.X, in.Y - slot.Y
}

// paint draws the cards of commands, skills, files and tasks.
func (b chipBox) paint() {
	type card struct{ text, fill, border s.Color }
	var plain, named card
	plain.text, plain.fill, plain.border = agentAccentInlineChipColors(b.P, b.T.Dark)
	named.text, named.fill, named.border = agentMentionInlineChipColors(b.P, b.Tones, b.T.Dark)
	b.slot.Draw(func(pt *ui.Painter, box ui.Rect) {
		pt.Clip(box, 0, func() {
			for chip, at := range b.cards(box) {
				look := plain
				if chip.Kind == composerChipMention || chip.Kind == composerChipTask {
					look = named
				}
				pt.Fill(at, look.fill, composerTokenChipRadius)
				pt.Border(at, look.border, .5, composerTokenChipRadius)
				x, y := at.X+(at.W-chip.textW)/2, at.Y+(at.H-chip.textH)/2
				text := ui.Span{Text: chip.Text, Style: s.Of(s.FontSize(b.Host.ContentFontSize()), s.FontWeight(agentSkillTokenWeight), s.TextColor(look.text))}
				if chip.textW+2*composerTokenChipPadX <= at.W+.5 {
					pt.RichText(x, y, 0, text)
					continue
				}
				inner := ui.Rect{X: at.X + composerTokenChipPadX, Y: at.Y, W: max(0, at.W-2*composerTokenChipPadX), H: at.H}
				pt.Clip(inner, 0, func() { pt.RichText(inner.X, y, 0, text) })
			}
		})
	})
	b.Pv.CompFocus.cards = func() []ui.Rect {
		var out []ui.Rect
		for _, at := range b.cards(b.slot.LayoutBounds()) {
			out = append(out, at)
		}
		return out
	}
	lines := b.in.TrackLines()
	ui.Effect(func() {
		lines.Get()
		b.chips()
		b.slot.Repaint()
	})
}

// cards are the chips that show as cards, each with where it stands in the slot,
// which is box.
func (b chipBox) cards(box ui.Rect) iter.Seq2[composerChip, ui.Rect] {
	return func(yield func(composerChip, ui.Rect) bool) {
		dx, dy := b.inSlot()
		for _, chip := range ui.Untrack(b.chips) {
			r, shows := b.at(chip)
			if chip.Kind == composerChipQuote || !shows {
				continue
			}
			r.X, r.Y = box.X+dx+r.X, box.Y+dy+r.Y
			if !yield(chip, chip.card(r, box)) {
				return
			}
		}
	}
}

// card is where the card of chip stands that has room in r, in the slot box: in
// the middle of its line, or at the edge that cuts the line off.
func (chip composerChip) card(r, box ui.Rect) ui.Rect {
	high := chip.textH + 2*composerTokenChipPadY
	y := r.Y + (r.H-high)/2
	if r.H < high-.5 && box.H > 0 {
		if r.Y <= box.Y+.5 {
			y = r.Y + r.H - high
		} else if r.Y+r.H >= box.Y+box.H-.5 {
			y = r.Y
		}
	}
	return ui.Rect{X: r.X, Y: y, W: chip.Width, H: high}
}

// quotes are the links and the buttons of the quotes, which are made in the
// slot.
func (b chipBox) quotes() {
	lines := b.in.TrackLines()
	// What a quote says is part of its key: another one is another element.
	type quote struct {
		key  string
		chip composerChip
	}
	quotes := live.Of(func() []quote {
		var out []quote
		for _, chip := range b.chips() {
			if chip.Kind == composerChipQuote {
				out = append(out, quote{strconv.Itoa(len(out)) + " " + chip.Label + " " + citation.Comment(chip.Ref.Citation), chip})
			}
		}
		return out
	})
	live.Each(quotes, func(q quote) string { return q.key }, func(_ string, now func() quote) {
		place := func() ui.Rect {
			lines.Get()
			r, _ := b.at(now().chip)
			return r
		}
		left := func() float32 { r := place(); dx, _ := b.inSlot(); return r.X + dx }
		top := func() float32 { r := place(); _, dy := b.inSlot(); return r.Y + dy }
		live.Show(func() bool { r := place(); return r.H > 0 && r.W >= now().chip.chrome }, func() {
			ui.Row().Style(s.Position(s.Absolute), s.Left(left), s.Top(top), s.Width(func() float32 { return place().W }), s.Height(func() float32 { return place().H }),
				s.Gap(b.chipSizes(0).gap), s.ZIndex(1)).Children(func() { b.quote(func() composerChip { return now().chip }, place) })
		})
	})
}

func (b chipBox) quote(now func() composerChip, place func() ui.Rect) {
	chip := ui.Untrack(now)
	ref, label, z, ink, tx, id := chip.Ref, chip.Label, b.chipSizes(0), b.P.AccentOnContainer, b.Tx, b.Blk.ID
	link := ui.ButtonBase().Key("composer-citation-open").Role(ui.RoleLink).Label(label).Group().
		Style(s.Height(s.Fill), s.MinWidth(0), s.Grow(1), s.Basis(0), s.Gap(z.gap), s.Justify(s.Start), s.Radius(3), s.Cursor(s.CursorPointer))
	link.Children(func() {
		switch {
		case ref.Session != nil:
			kit.EngineBrandIcon(ref.Session.AgentType).DrawView(z.icon, ink, 0, false).Style(s.NoShrink(true))
		case ref.Citation.IsFile():
			fileCitationIcon(ref.Citation).View(z.icon, ink).Style(s.NoShrink(true))
		default:
			ui.Image(kit.CitationQuoteSVG).Style(s.Width(z.icon), s.Height(z.icon), s.NoShrink(true), s.TextColor(ink))
		}
		text := ui.Text(live.Of(func() string { return now().Text })).Style(s.FontSize(z.font), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0), s.Shrink(1), s.UnderlineOffset(2))
		text.Style(s.Underline(func() bool { return kit.Over(link)() || link.FocusVisible() }))
	})
	media, isMedia := quotedMedia(ref)
	switch {
	case ref.Session != nil:
		b.configureAgentSessionReferenceLink(link, ref.Session, label)
		return
	case isMedia:
		tip := fileCitationTooltip(ref.Citation)
		if agentMediaHasRichPreview(media) {
			tip = tx.AgentPreviewFileTooltip(AgentMediaDisplayName(tx, media))
		}
		link.Tooltip(tip).OnClick(func() { b.Host.PreviewComposerMedia(id, b.Root, -1, media, label, nil) })
		switch {
		case composerImageCitationEditable(media):
			b.quoteButton(z, "composer-citation-image-edit", live.Just(tx.AgentImageEdit()), nil, func() {
				kit.WSEditIcon.View(z.icon-1, ink)
			}).OnClick(func() {
				kit.PlayTouchHapticSelection()
				b.Host.Media().OpenEditorForComposer(id, -1, media, label)
			})
		case composerAudioCitationPlayable(media):
			b.quotedSound(z, media)
		}
	case ref.Citation.IsFile():
		link.Tooltip(fileCitationTooltip(ref.Citation)).OnClick(func() { b.openFileCitation(id, ref.Citation) })
	default:
		link.Tooltip(label).OnClick(func() { b.agentRevealCitation(b.Blk, b.Pv, ref.Citation, nil) })
	}
	note := tx.AgentCitationAddComment()
	if citation.Comment(ref.Citation) != "" {
		note = tx.AgentCitationEditComment()
	}
	b.quoteButton(z, "composer-citation-comment", live.Just(note), nil, func() {
		if ref.Citation.IsFile() {
			kit.CitationCommentIcon.View(z.icon-1, ink)
			return
		}
		ui.Image(kit.CitationEditSVG).Style(s.Width(z.icon-1), s.Height(z.icon-1), s.TextColor(ink))
	}).OnClick(func() {
		at, in := place(), b.in.LayoutBounds()
		at.X, at.Y = at.X+in.X, at.Y+in.Y
		b.Pv.openAgentCitationComment(ref.Citation, now().Start, at)
	})
}

// quoteButton is a small button after the name of a quote, lit while on.
func (b chipBox) quoteButton(z chipSizes, key string, label func() string, on func() bool, icon func()) ui.Element {
	lit := s.Background(b.P.Accent.Alpha(.12))
	btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).
		Style(s.Width(z.button), s.Height(s.Fill), s.NoShrink(true), s.Radius(3), s.Cursor(s.CursorPointer), kit.Hovered(lit), s.FocusVisible(lit))
	if on != nil {
		btn.Style(kit.Holds(on, lit))
	}
	btn.Children(icon)
	return btn
}

// quotedSound plays a sound that was quoted, and stops it.
func (b chipBox) quotedSound(z chipSizes, media agentproto.MediaInput) {
	voice, tx := b.Host.Voice(), b.Tx
	server, src := b.Host.BlockWorkspaceServerIDByID(b.Blk.ID), AgentMediaItemSource(media)
	playing := live.Of(func() bool {
		active, playing, _, _, _ := voice.AudioPlaybackState(voice.ResolvedAudioSource(server, src))
		return active && playing
	})
	loading := live.Of(func() bool { return voice.RemoteAudioLoading(server, src) })
	b.quoteButton(z, "composer-citation-audio-play", live.Of(func() string {
		switch {
		case loading():
			return tx.FilePreviewLoading()
		case playing():
			return tx.AgentAudioStop()
		}
		return tx.AgentAudioPlay()
	}), playing, func() {
		ink := b.P.AccentOnContainer
		live.Show(loading, func() { kit.StatusWorkingIcon.View(z.icon-1, ink) }, func() {
			live.Show(playing, func() { kit.PauseIcon.View(z.icon-1, ink) }, func() { kit.PlayIcon.View(z.icon-1, ink) })
		})
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		voice.ToggleAudioPlaybackForServer(server, src)
	})
}
