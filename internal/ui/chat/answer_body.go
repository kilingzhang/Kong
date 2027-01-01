package chat

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	citpkg "kong/internal/citation"
	"kong/internal/genui"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/live"
)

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

// bodyPart is a part of an answer as it is drawn. Parts are only ever added to
// the end of an answer, so that its key is the same while the answer comes in.
type bodyPart struct {
	answerPart
	key string
	// run is the number of a text among the texts.
	run int
	// last says that text may still be added to it: what stands before a card
	// was there as the card came.
	last    bool
	reading translationui.Reading
}

func (i answerItem) parts() []bodyPart {
	parts := answerParts(i.Item.Text)
	readings := answerReadings(parts, i.Host.Translation().ItemReading(i.snapshot()))
	out := make([]bodyPart, 0, len(parts))
	runs, cards := 0, 0
	for at, part := range parts {
		one := bodyPart{answerPart: part}
		switch {
		case part.Card != nil:
			one.key = "card" + strconv.Itoa(cards)
			cards++
		case part.Citation != nil:
			one.key = "quote" + strconv.Itoa(at)
		default:
			one.key, one.run, one.last, one.reading = "text"+strconv.Itoa(runs), runs, at == len(parts)-1, readings[runs]
			runs++
		}
		out = append(out, one)
	}
	if len(out) == 0 {
		// The text that is about to come.
		out = append(out, bodyPart{key: "text0", last: true})
	}
	return out
}

// body shows the answer: its text with its translation, and the cards it refers
// to where they stand. comingIn holds while the text is still coming in, also
// after it was all written.
func (i answerItem) body() (comingIn func() bool) {
	item, at := i.Item, i.place()
	at.Item = i.key()
	opts := i.answerMarkdown(at)
	parts := live.Memo(i.parts)
	writing := func() bool { return !item.Completed || item.Status == "running" }
	runs := map[string]func() bool{}
	made := ui.NewSignal(0).OwnedWrite()
	ui.Column().Style(s.MinWidth(0), s.Gap(8)).Children(func() {
		live.Each(parts, func(part bodyPart) string { return part.key }, func(key string, now func() bodyPart) {
			switch part := ui.Untrack(now); {
			case part.Card != nil:
				i.card(key, now, opts)
			case part.Citation != nil:
				i.citation(*part.Citation)
			default:
				reply := i.Host.Translation().RenderReply(translationui.ReplyOpts{
					P: i.P, Secondary: i.Tones.Secondary, Tertiary: i.Tones.Tertiary, MdOpts: opts, Written: i.Written,
					Text:      func() string { return now().Text },
					Streaming: func() bool { return writing() && now().last },
					Reading:   func() translationui.Reading { return now().reading },
				})
				i.quotable(item, reply.Element)
				runs[key] = reply.ComingIn
				made.Update(func(n int) int { return n + 1 })
				ui.OnCleanup(func() { delete(runs, key) })
			}
		})
	})
	return ui.NewMemo(func() bool {
		made.Get()
		for _, run := range runs {
			if run() {
				return true
			}
		}
		return false
	}).Get
}

// card is one that the answer shows within its text.
func (i answerItem) card(key string, now func() bodyPart, opts *markdown.Options) {
	live.From(func() genui.Ref { return *now().Card }, func(ref genui.Ref) {
		title := strings.TrimSpace(ref.Title)
		if title == "" {
			title = genui.DefaultTitle(ref)
		}
		visualCard{chatPane: i.chatPane, Key: i.key() + "-viz-" + key, Path: ref.Path, Title: title, Kind: ref.Kind, MdOpts: opts}.render()
	})
}

// citation is a card for what is quoted on a line of its own.
func (cp chatPane) citation(cit citpkg.Citation) {
	if cit.IsFile() {
		fileChip{look: cp.look, At: cp.AgentMessageLocation(cp.Blk.ID, cp.Root), Cit: cit}.render()
		return
	}
	quoteCard{look: cp.look, At: cp.place(), Cit: cit}.render()
}
