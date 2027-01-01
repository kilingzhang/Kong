package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/ui/kit"
)

// saidPiece is a run of words in a message, or what it refers to between two of
// them.
type saidPiece struct {
	Text string
	// Begins says that the words are those the message begins with.
	Begins bool
	Ref    *AgentPromptReference
}

// saidPart is a part of a message, which has the width to itself.
type saidPart struct {
	// Line are pieces that share a line, as they were written.
	Line []saidPiece
	// Gap is the room between them.
	Gap float32
	// Quote is a passage of a chat.
	Quote *AgentPromptReference
	// At is which of the message's files and quotes this quote is.
	At int
}

func inlineRef(ref AgentPromptReference) bool { return ref.Session != nil || ref.Citation.IsFile() }

func fileRef(ref AgentPromptReference) bool { return ref.Session == nil && ref.Citation.IsFile() }

// saidParts cuts a message into what stands below each other. Files and chats
// share the line of the words around them, and files that follow each other
// share one. In a low row of a list only the latter do.
func saidParts(text string, refs []AgentPromptReference, low bool) []saidPart {
	var out []saidPart
	begins := true
	words := func(from, to int, trim string) (saidPiece, bool) {
		part := text[from:to]
		if strings.TrimSpace(part) == "" {
			return saidPiece{}, false
		}
		one := saidPiece{Text: strings.Trim(part, trim), Begins: from == 0 && begins}
		begins = false
		return one, true
	}
	block := func(from, to int) {
		if one, ok := words(from, to, "\r\n"); ok {
			out = append(out, saidPart{Line: []saidPiece{one}})
		}
	}
	// files is the last of the files that follow refs[i] with nothing between.
	files := func(i int) int {
		for i+1 < len(refs) && fileRef(refs[i+1]) && strings.TrimSpace(text[refs[i].End:refs[i+1].Start]) == "" {
			i++
		}
		return i
	}
	quotes, cursor := 0, 0
	for i := 0; i < len(refs); i++ {
		first := refs[i]
		if !inlineRef(first) {
			block(cursor, first.Start)
			out = append(out, saidPart{Quote: &refs[i], At: quotes})
			quotes++
			cursor = first.End
			continue
		}
		last, end, from, gap := i, first.End, first.Start, float32(6)
		if low {
			if fileRef(first) {
				last = files(i)
			}
			end = refs[last].End
		} else {
			if strings.ContainsRune(text[cursor:first.Start], '\n') {
				from = first.Start
			} else {
				from = cursor
			}
			for last+1 < len(refs) && inlineRef(refs[last+1]) && !strings.ContainsRune(text[refs[last].End:refs[last+1].Start], '\n') {
				last++
			}
			limit := len(text)
			if last+1 < len(refs) {
				limit = refs[last+1].Start
			}
			end = limit
			if at := strings.IndexByte(text[refs[last].End:limit], '\n'); at >= 0 {
				end = refs[last].End + at + 1
			}
			gap = 5
			if fileRef(first) && !proseAmong(text, refs[i:last+1], from, end) {
				last = files(i)
				end = refs[last].End
			}
		}
		block(cursor, from)
		line := saidPart{Gap: gap}
		at := from
		for j := i; j <= last; j++ {
			if one, ok := words(at, refs[j].Start, " \t\r\n"); ok {
				line.Line = append(line.Line, one)
			}
			line.Line = append(line.Line, saidPiece{Ref: &refs[j]})
			if refs[j].Session == nil {
				quotes++
			}
			at = refs[j].End
		}
		if one, ok := words(at, end, " \t\r\n"); ok {
			line.Line = append(line.Line, one)
		}
		out = append(out, line)
		cursor, i = end, last
	}
	block(cursor, len(text))
	return out
}

// proseAmong reports whether text[from:to] says anything besides refs.
func proseAmong(text string, refs []AgentPromptReference, from, to int) bool {
	for _, ref := range refs {
		if strings.TrimSpace(text[from:ref.Start]) != "" {
			return true
		}
		from = ref.End
	}
	return strings.TrimSpace(text[from:to]) != ""
}

// citedWords draws the words of a message that refers to files, chats or
// passages of them.
func (m userMessage) citedWords(said userSaid, pics *messagePictures, refs []AgentPromptReference) {
	var others []citpkg.Match
	if said.Other != "" {
		other := said.Other
		if pics.cut {
			other = withoutPictures(other)
		}
		others = citpkg.Collect(other)
	}
	for _, part := range saidParts(pics.words, refs, m.Low) {
		switch {
		case part.Quote != nil:
			m.quote(said, part, others)
		case len(part.Line) == 1 && part.Line[0].Ref == nil:
			m.piece(part.Line[0], pics)
		default:
			ui.Row().Style(s.Wrap(true), s.Gap(part.Gap), s.MaxWidth(s.Percent(100)), s.MinWidth(0)).Children(func() {
				for _, one := range part.Line {
					m.piece(one, pics)
				}
			})
			for _, one := range part.Line {
				if one.Ref != nil && fileRef(*one.Ref) && !m.Low {
					if comment := strings.TrimSpace(citpkg.Comment(one.Ref.Citation)); comment != "" {
						m.fileComment(comment)
					}
				}
			}
		}
	}
}

func (m userMessage) piece(one saidPiece, pics *messagePictures) {
	switch {
	case one.Ref != nil && one.Ref.Session != nil:
		m.chatChip(*one.Ref)
	case one.Ref != nil:
		fileChip{look: m.look, At: m.At, Cit: one.Ref.Citation, Pics: pics, Low: m.Low}.render()
	case m.Low:
		ui.Text(strings.Join(strings.Fields(one.Text), " ")).Style(s.FontSize(m.Host.ContentFontSize()), s.LineHeight(m.Host.ProseLineHeight()),
			s.TextColor(m.P.Text), s.SingleLine(true), s.MinWidth(0))
	default:
		m.prose(one.Text, one.Begins && !pics.first).Style(s.MinWidth(0))
	}
}

// chatChip is another chat that the message refers to.
func (m userMessage) chatChip(ref AgentPromptReference) {
	label := m.agentPromptReferenceLabel(m.Tx, ref)
	link := ui.ButtonBase().Style(refChipLook(m.P, false)).Role(ui.RoleLink).Label(label)
	kit.KeepPreviewControlInView(link, m.Low)
	m.configureAgentSessionReferenceLink(link, ref.Session, label)
	link.Children(func() {
		kit.EngineBrandIcon(ref.Session.AgentType).DrawView(14, m.P.AccentOnContainer, 0, false).Style(s.NoShrink(true))
		refChipText(m.P, "· "+ref.Session.displayTitle(m.Tx))
	})
}

// quote is a card with a passage of a chat, and its translation.
func (m userMessage) quote(said userSaid, part saidPart, others []citpkg.Match) {
	card := quoteCard{look: m.look, At: m.place(), Cit: part.Quote.Citation, Low: m.Low}
	if part.At < len(others) {
		other := others[part.At].Citation
		if other.MessageID == card.Cit.MessageID && other.Start == card.Cit.Start && other.End == card.Cit.End {
			card.Alt = &other
			if !said.WordsEnglish {
				card.Quote, card.Comment = other.Text, citpkg.Comment(other)
			}
		}
	}
	card.render()
}
