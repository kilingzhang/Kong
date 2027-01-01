package chat

import (
	"strings"
	"unicode"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
)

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

// AssistantCitationCardSpans are the quoted words, with a little of what was
// around them.
func AssistantCitationCardSpans(cit citpkg.Citation, p kit.Palette, tones kit.AgentTones) []ui.Span {
	quiet := s.TextColor(tones.Secondary)
	quote := assistantCitationFlatText(cit.Text)
	if cit.Prefix == "" && cit.Suffix == "" {
		return []ui.Span{{Text: strings.TrimSpace(quote), Style: quiet}}
	}
	spans := make([]ui.Span, 0, 3)
	if prefix := assistantCitationFlatText(cit.Prefix); prefix != "" {
		spans = append(spans, ui.Span{Text: "…" + prefix, Style: quiet})
	}
	spans = append(spans, ui.Span{Text: quote, Style: s.Of(s.TextColor(p.Text), s.Background(p.Accent.Alpha(0.13)), s.Radius(2))})
	if suffix := assistantCitationFlatText(cit.Suffix); suffix != "" {
		spans = append(spans, ui.Span{Text: suffix + "…", Style: quiet})
	}
	return spans
}

// quoteCard is a passage of a chat quoted in a message, which leads back to it.
type quoteCard struct {
	look
	At  textPlace
	Cit citpkg.Citation
	// Alt is the same quote in the other of a message's two languages.
	Alt *citpkg.Citation
	// Quote and Comment are their translation, if it is to show.
	Quote, Comment string
	// Low is one within a row of a list.
	Low bool
}

func (q quoteCard) render() {
	p, tones := q.P, q.Tones
	size := s.Of(s.FontSize(q.Host.ScaledDocFont(kit.FontBody)), s.LineHeight(1.35), s.MinWidth(0))
	comment := citpkg.Comment(q.Cit)
	ui.Column().Style(s.MinWidth(0), s.Gap(5)).Children(func() {
		rest, over := float32(0.055), float32(0.09)
		if q.T.Dark {
			rest, over = 0.24, 0.34
		}
		shade := func(a float32) s.Attr { return s.Background(s.RGBA(0, 0, 0, a)) }
		card := ui.ButtonBase().Style(
			s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.MaxWidth(480), s.MinWidth(0), s.Padding(5, 8), s.Radius(8),
			s.Align(s.Start), s.Justify(s.Start), s.BorderWidth(0.5), s.BorderColor(p.Text.Alpha(0.08)), s.Cursor(s.CursorPointer),
			shade(rest), kit.Hovered(shade(over)), s.Pressed(shade(over*1.25)), s.FocusVisible(s.BorderColor(p.Accent.Alpha(0.55))),
		)
		if q.Low {
			card.Style(s.Padding(0, 8), s.Height(kit.AgentSidebarPreviewControlHeight), s.Align(s.Center))
		}
		kit.ApplyTouchPressScale(card, 0.98, kit.MotionContextDisabled())
		card.Role(ui.RoleLink).Label(q.Tx.AgentCitationCardLabel()).OnClick(q.open)
		kit.KeepPreviewControlInView(card, q.Low)
		card.Children(func() {
			translated := strings.TrimSpace(assistantCitationFlatText(q.Quote))
			if q.Low || translated == strings.TrimSpace(assistantCitationFlatText(q.Cit.Text)) {
				translated = ""
			}
			ui.Column().Style(s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Spans(AssistantCitationCardSpans(q.Cit, p, tones)).Style(size, s.MaxLines(2), s.When(q.Low, s.SingleLine(true)))
				if translated != "" {
					ui.Text(q.Tx.ChatTransEnglishPrefix()+" · "+translated).Style(
						s.FontSize(kit.FontCaption), s.LineHeight(1.35), s.MaxLines(2), s.TextColor(tones.Tertiary), s.MinWidth(0))
				}
			})
		})
		if comment == "" {
			return
		}
		ui.Text(comment).Style(s.FontSize(q.Host.ContentFontSize()), s.LineHeight(q.Host.ProseLineHeight()), s.TextColor(p.Text), s.MinWidth(0))
		if other := strings.TrimSpace(q.Comment); !q.Low && other != "" && other != strings.TrimSpace(comment) {
			ui.Text(q.Tx.ChatTransEnglishPrefix()+" · "+other).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(tones.Tertiary), s.MinWidth(0))
		}
	})
}

// open leads to what was quoted, in the chat that is used when the card is in
// none.
func (q quoteCard) open() {
	kit.PlayTouchHapticSelection()
	wl := q.Host.EnsureLayout()
	blk, pv := wl.Blocks[q.At.Block], q.At.Pv
	if q.At.Block == "" {
		if blk = q.focusedWorkspaceChat(wl.ActiveWindow()); blk == nil {
			q.BindActivePaneToSession(q.Cit.ThreadID)
			blk = q.focusedWorkspaceChat(wl.ActiveWindow())
		}
		if blk != nil {
			pv = q.State.EnsurePaneView(blk.ID)
		}
	}
	q.agentRevealCitation(blk, pv, q.Cit, q.Alt)
}

// agentRevealCitation leads from blk to what cit quotes, in the chat that has
// it.
func (a *Controller) agentRevealCitation(blk *kit.UIBlock, pv *PaneView, cit citpkg.Citation, alt *citpkg.Citation) {
	if cit.IsFile() {
		if blk != nil {
			a.openFileCitation(blk.ID, cit)
		}
		return
	}
	if pv == nil {
		return
	}
	there := paneReveal{Item: cit.MessageID, Cit: &cit, Alt: alt, Pending: true}
	if cit.ThreadID == "" || blk == nil || cit.ThreadID == blk.SessionID {
		pv.Reveal = there
		return
	}
	beside := a.Host.Companion()
	if sess, ok := a.AgentFindSession(cit.ThreadID); ok && sess.IsHiddenChild() {
		rootID := beside.RootCompanionParentID(sess.ID)
		parent := beside.SideChatBlockFor(rootID)
		if parent == "" && beside.SideChatBlockFor(sess.ID) == "" {
			a.BindActivePaneToSession(rootID)
			parent = beside.SideChatBlockFor(rootID)
		}
		var id string
		if sess.IsSubagent() {
			id = beside.OpenSubagentPane(sess.ID, parent)
		} else {
			id = beside.OpenSideChatPane(sess.ID, parent)
		}
		if id != "" {
			a.State.EnsurePaneView(id).Reveal = there
		}
		return
	}
	if current, ok := a.AgentFindSession(blk.SessionID); ok && current.IsHiddenChild() {
		beside.FocusSessionBlock(cit.ThreadID)
		if id := beside.SideChatBlockFor(cit.ThreadID); id != "" {
			a.State.EnsurePaneView(id).Reveal = there
		}
		return
	}
	a.SwitchBlockSessionWithDraftProject(blk, cit.ThreadID, "")
	pv.Reveal = there
	a.RecordWorkspaceNav()
	a.SyncAgentAttachments()
}
