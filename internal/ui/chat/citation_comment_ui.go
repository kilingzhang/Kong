package chat

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

type agentCitationCommentAction uint8

const (
	citationCommentSave agentCitationCommentAction = iota + 1
	citationCommentSend
	citationCommentCancel
)

// agentCitationCommentState is the comment being written on a quote in the
// message box.
type agentCitationCommentState struct {
	Citation citpkg.Citation
	// Start is where the quote is in the draft.
	Start int
	// anchor is what the editor stands by, in the window.
	anchor ui.Rect
	Draft  string
	// removeOnCancel has a quote go again that was put in for this comment, and
	// what it took the place of come back.
	removeOnCancel bool
	insertionStart int
	insertionEnd   int
	replaced       string
}

func (pv *PaneView) openAgentCitationComment(citation citpkg.Citation, start int, anchor ui.Rect) {
	pv.Citations.CitationComment = &agentCitationCommentState{
		Citation: citation, Start: start, anchor: anchor, Draft: citpkg.Comment(citation),
	}
}

func (pv *PaneView) OpenNewAgentCitationComment(citation citpkg.Citation, start, insertionStart, insertionEnd int, anchor ui.Rect, replaced string) {
	pv.openAgentCitationComment(citation, start, anchor)
	state := pv.Citations.CitationComment
	state.removeOnCancel = true
	state.insertionStart, state.insertionEnd = insertionStart, insertionEnd
	state.replaced = replaced
}

// quoteNote is where a comment on a quote in the message box is written.
type quoteNote struct {
	look
	Pv    *PaneView
	Block string
	// Send sends the message with the comment in it.
	Send func(text string)
}

// render has the editor there while a comment is written: beside the quote, or
// where there is no room for that as a dialog. Without a quote on screen it
// stands by group, the message box.
func (n quoteNote) render(group ui.Element) {
	live.View(func() {
		state := live.Which(func() *agentCitationCommentState { return n.Pv.Citations.CitationComment })
		if state == nil {
			return
		}
		e := noteEditor{quoteNote: n, state: state}
		ground := n.P.SurfaceRaised
		ground.A = 255
		rim := n.surf().PopoverBorder
		room := ui.Untrack(func() kit.ViewportProfile { return n.Host.Viewport() })
		if kit.UsesTouchControls() || room.IsCompactOrShort() {
			e.dialog = true
			open := live.Via(func() bool { return n.Pv.Citations.CitationComment == state }, func(bool) {})
			kit.Dialog(open, kit.DialogOpts{
				Key: "citation-comment-" + n.Block, Title: n.Tx.AgentCitationComment(), Width: 420, Radius: 13,
				Top: 24, Side: 16, Bottom: 14, Gap: 12, Ground: ground, Edge: rim, Shade: 0.36,
				Shadow: s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.24)},
				Shut:   func() { e.finish(citationCommentSave, false) },
			}, func(panel ui.Element, room kit.DialogRoom) {
				panel.OverlayShortcut(0, ui.KeyEscape, func() { e.finish(citationCommentCancel, true) })
				e.body()
			})
			return
		}
		card := func(panel ui.Element) {
			panel.Role(ui.RolePopup).Label(n.Tx.AgentCitationComment()).Style(
				s.Direction(s.Vertical), s.Width(320), s.MaxWidth(s.Percent(92)), s.Padding(12), s.Radius(12), s.Gap(8),
				s.Background(ground), s.BorderWidth(0.5), s.BorderColor(rim),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, kit.MapBoolFloat(n.T.Dark, 0.36, 0.17))}),
			)
			panel.Children(e.body)
			panel.OverlayShortcut(0, ui.KeyEscape, func() { e.finish(citationCommentCancel, true) }).
				OnPressOutside(func() { e.finish(citationCommentSave, false) })
		}
		place := ui.Placement{Side: ui.SideTop, Align: s.Start, EdgeMargin: 10}
		if state.removeOnCancel {
			place.Side = ui.SideBottom
		}
		at := state.anchor
		if at.W <= 0 || at.H <= 0 {
			ui.AttachTo(group, place, card)
			return
		}
		ui.Overlay(func() {
			quote := ui.Box().IgnoreInput(true).Style(s.Position(s.Absolute), s.Left(at.X), s.Top(at.Y), s.Width(at.W), s.Height(at.H))
			ui.AttachTo(quote, place, card)
		})
	})
}

// noteEditor is the editor of one comment.
type noteEditor struct {
	quoteNote
	state *agentCitationCommentState
	// dialog is one in the middle of the window, or a sheet, which says what is
	// commented on.
	dialog bool
}

func (e noteEditor) finish(action agentCitationCommentAction, focus bool) {
	e.finishAgentCitationComment(e.Pv, action, focus, e.Send)
}

// tooLong reports whether the comment can not be kept as it is.
func (e noteEditor) tooLong() bool { return citpkg.RuneLen(e.state.Draft) > citpkg.MaxCommentLength }

func (e noteEditor) body() {
	p, tones, tx, state := e.P, e.Tones, e.Tx, e.state
	title := tx.AgentCitationAddComment()
	if !state.removeOnCancel && citpkg.Comment(state.Citation) != "" {
		title = tx.AgentCitationEditComment()
	}
	touch := kit.UsesTouchControls()
	iconSz, titleSize := float32(13), kit.FontBody
	if e.dialog {
		iconSz, titleSize = 14, kit.FontHeading
	}
	ui.Row().Style(s.Gap(6)).Children(func() {
		if state.Citation.IsFile() {
			fileCitationIcon(state.Citation).View(iconSz, p.Accent).Style(s.NoShrink(true))
		} else {
			ui.Image(kit.CitationQuoteSVG).Style(s.Width(iconSz), s.Height(iconSz), s.NoShrink(true), s.TextColor(p.Accent))
		}
		ui.Text(title).Style(s.FontSize(titleSize), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
		e.quickAnswers(touch)
	})
	if e.dialog {
		quote := strings.TrimSpace(assistantCitationFlatText(state.Citation.Text))
		if quote == "" && state.Citation.IsFile() {
			quote = fileCitationTooltip(state.Citation)
		}
		if quote != "" {
			ui.Row().Style(s.Padding(8, 10), s.Radius(9), s.Background(tones.CardBg), s.BorderWidth(0.5), s.BorderColor(tones.CardBorder.Alpha(0.8)),
				s.Gap(8), s.Align(s.Stretch)).Children(func() {
				ui.Box().Style(s.Width(2.5), s.Radius(1.25), s.Background(p.Accent.Alpha(0.55)), s.NoShrink(true))
				ui.Text(quote).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(tones.Secondary), s.MaxLines(2), s.Grow(1), s.MinWidth(0))
			})
		}
	}
	e.field(touch)
	live.Show(e.tooLong, func() {
		ui.Text(tx.AgentCitationCommentTooLong()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger))
	})
	e.buttons(touch)
}

func (e noteEditor) field(touch bool) {
	p, tones, tx, state := e.P, e.Tones, e.Tx, e.state
	padY, padX, radius, size := float32(7), float32(10), float32(8), e.Host.ContentFontSize()
	if touch {
		padY, padX, radius = 10, 12, 10
		size = max(kit.FontReading, size)
	}
	in := ui.TextAreaBase(live.Field(func() *string { return &state.Draft })).Lines(2, 5).Placeholder(tx.AgentCitationCommentPlaceholder())
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Mods != 0 || k.Key != ui.KeyEscape && k.Key != ui.KeyEnter {
			return false
		}
		state.Draft = k.Text()
		if k.Key == ui.KeyEscape {
			e.finish(citationCommentCancel, true)
		} else {
			e.finish(citationCommentSave, true)
		}
		return true
	})
	in.Label(tx.AgentCitationComment()).Style(
		s.MinWidth(0), s.Padding(padY, padX), s.Radius(radius), s.FontSize(size), s.LineHeight(1.45), s.TextColor(p.Text), s.PlaceholderColor(tones.Tertiary))
	kit.AgentTrayPressSurface(in.Element, e.T.Dark, p, tones)
	in.Style(
		s.Pressed(s.BorderColor(tones.CardBorder)),
		s.Focused(s.BorderWidth(1), s.BorderColor(e.surf().ComposerFocusEdge)),
		kit.Holds(e.tooLong, s.BorderWidth(1), s.BorderColor(p.Danger)), s.When(live.Of(e.tooLong), s.Focused(s.BorderWidth(1), s.BorderColor(p.Danger))),
	)
	send := func() { e.finish(citationCommentSend, true) }
	in.OnShortcut(ui.Cmd, ui.KeyEnter, send)
	if ui.Cmd != ui.Ctrl {
		in.OnShortcut(ui.Ctrl, ui.KeyEnter, send)
	}
	end := utf8.RuneCountInString(state.Draft)
	in.SetTextSelection(end, end)
	in.Focus()
}

func (e noteEditor) buttons(touch bool) {
	p, tones, tx := e.P, e.Tones, e.Tx
	h, radius, size := float32(26), float32(7), kit.FontLabel
	cancelPad, savePad, gap, least := float32(12), float32(14), float32(6), float32(0)
	if touch {
		h, radius, size, cancelPad, savePad, gap, least = 40, 10, kit.FontReading, 18, 20, 8, 72
	}
	still := kit.MotionContextDisabled()
	button := func(label string, pad float32, weight s.Weight, ink s.Color) ui.Element {
		b := ui.ButtonBase().Label(label).Style(s.Height(h), s.MinWidth(least), s.PaddingX(pad), s.Radius(radius), s.NoShrink(true))
		b.Children(func() {
			ui.Text(label).Style(s.FontSize(size), s.FontWeight(weight), s.TextColor(ink), s.SingleLine(true))
		})
		return b
	}
	ui.Row().Style(s.Justify(s.End), s.Gap(gap)).Children(func() {
		cancel := button(tx.AgentCitationCancel(), cancelPad, kit.WeightMedium, p.Text)
		kit.AgentTrayPressSurface(cancel, e.T.Dark, p, tones)
		kit.ApplyTouchPressScale(cancel, 0.95, still)
		cancel.OnClick(func() {
			kit.PlayTouchHapticLight()
			e.finish(citationCommentCancel, true)
		})
		save := button(tx.AgentCitationSave(), savePad, kit.WeightStrong, p.AccentOnSolid)
		save.Style(
			s.Background(p.Accent), s.Shadow(s.BoxShadow{Y: 1, Color: s.RGBA(255, 255, 255, 0.24), Inset: true}),
			kit.Hovered(s.Background(p.Accent.Alpha(0.92))), s.Pressed(s.Background(p.Accent.Alpha(0.84))),
			s.Disabled(s.Background(p.Accent.Alpha(0.45)), s.Opacity(0.275), s.Shadow(s.BoxShadow{})),
		).Disabled(live.Of(e.tooLong))
		kit.ApplyTouchPressScale(save, 0.95, still)
		save.OnClick(func() {
			kit.PlayTouchHapticSuccess()
			e.finish(citationCommentSave, true)
		})
	})
}

// quickAnswers shows one-click Yes and No answers while the draft is empty or
// already one of them, so typed text is never replaced.
func (e noteEditor) quickAnswers(touch bool) {
	p, tones, state := e.P, e.Tones, e.state
	answers := []string{e.Tx.AgentCitationQuickYes(), e.Tx.AgentCitationQuickNo()}
	is := func(answer string) bool { return strings.EqualFold(strings.TrimSpace(state.Draft), answer) }
	h, padX, radius, size, least, gap := float32(22), float32(9), float32(6), kit.FontLabel, float32(0), float32(4)
	if touch {
		h, padX, radius, size, least, gap = 32, 14, 9, kit.FontReading, 52, 6
	}
	live.Show(func() bool { return is("") || is(answers[0]) || is(answers[1]) }, func() {
		ui.Row().Style(s.Gap(gap), s.NoShrink(true)).Children(func() {
			for _, answer := range answers {
				given := func() bool { return is(answer) }
				btn := ui.ButtonBase().Label(answer).Style(s.Height(h), s.MinWidth(least), s.PaddingX(padX), s.Radius(radius), s.NoShrink(true))
				kit.AgentTrayPressSurface(btn, e.T.Dark, p, tones)
				btn.Style(kit.Holds(given, s.Background(p.Accent.Alpha(0.12)), s.BorderColor(p.Accent.Alpha(0.45))),
					s.When(live.Of(given), s.Pressed(s.Background(p.Accent.Alpha(0.2)))))
				kit.ApplyTouchPressScale(btn, 0.95, kit.MotionContextDisabled())
				btn.Children(func() {
					ui.Text(answer).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.SingleLine(true), s.TextColor(live.Of(func() s.Color {
						if given() {
							return p.Accent
						}
						return p.Text
					})))
				})
				btn.OnClick(func() {
					kit.PlayTouchHapticSuccess()
					state.Draft = answer
					e.finish(citationCommentSave, true)
				})
			}
		})
	})
}

func (a *Controller) finishAgentCitationComment(pv *PaneView, action agentCitationCommentAction, focusComposer bool, onSend func(string)) {
	state := pv.Citations.CitationComment
	if state == nil || (action != citationCommentCancel && citpkg.RuneLen(state.Draft) > citpkg.MaxCommentLength) {
		return
	}

	pv.Citations.CitationComment = nil
	in := pv.composer()
	if in == nil {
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
		pv.FocusComposer()
	}
}
