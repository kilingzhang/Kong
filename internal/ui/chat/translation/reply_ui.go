package translation

import (
	"cmp"
	"maps"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/streamreveal"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

// Reading is how a finished reply reads with its translation.
type Reading struct {
	// On is set for a reply that has a translation, one under way, or
	// expressions to learn.
	On bool
	// Only shows the translation in place of the reply.
	Only bool
	// Text is the translation as far as it is written, and Done tells that
	// this is all of it.
	Text string
	Done bool
	// Phrases are the expressions of the reply to point out.
	Phrases []agentproto.TranslationPhrase
}

// ItemReading returns how item reads by the settings of its device.
func (ctrl *Controller) ItemReading(item ItemSnapshot) Reading {
	ov := ctrl.ItemOverlay(item)
	if ov == nil || !item.Completed || item.Status == "running" {
		return Reading{}
	}
	tp := ctrl.PrefsForServer(item.ServerID)
	r := Reading{Only: tp.ReadingMode == prefs.TranslationModeChinese}
	if tp.LearningEnabled && !r.Only {
		r.Phrases = ov.Phrases
	}
	if tp.ReadingMode == prefs.TranslationModeEnglish {
		r.On, r.Done = len(r.Phrases) > 0, true
		return r
	}
	r.On, r.Done = true, ov.Status == "ready"
	if ov.Status == "ready" || ov.Status == "translating" {
		r.Text = cmp.Or(strings.TrimLeft(ov.Translated, "\n"), strings.TrimLeft(ov.ReadingText, "\n"))
	}
	return r
}

// ReplyOpts says how to draw a reply, or a run of its text.
type ReplyOpts struct {
	T         *ui.Theme
	P         kit.Palette
	Secondary ui.Color
	Tertiary  ui.Color
	BlockID   string
	// Key names the text among all replies.
	Key       string
	Text      string
	Streaming bool
	Reading   Reading
	MdOpts    *markdown.Options
	// Trace is set for the notes an agent leaves as it works.
	Trace bool
}

// RenderReply draws the text of a reply with its translation.
//
// The reply is one view from its first word on, and a translation only ever
// adds to it: each paragraph's opens under it, once it is written to its end,
// and stays there. So what a reader looks at moves for a translation once at
// most, softly, and nothing they read is drawn anew.
func (ctrl *Controller) RenderReply(c *ui.Context, o ReplyOpts) ui.Element {
	text := workbench.LiveLinks(workbench.NormalizeMarkdownText(citation.ReadableLinks(o.Text)), o.MdOpts)
	if ctrl == nil || !o.Reading.On || o.MdOpts == nil || o.MdOpts.Theme == nil {
		return workbench.RenderMarkdown(c, text, o.MdOpts, o.Streaming)
	}
	st := ctrl.replyState(o.Key)
	st.follow(text, o.Reading, c.Now())
	if o.Reading.Only && o.Reading.Done && o.Reading.Text != "" && !st.exact {
		// The translation has other lists than the reply, and reads as it was
		// written.
		whole := kit.ApplyFadeEnter(c, ui.Column(c.Key("translation")).FillWidth().MinWidth(0))
		whole.Children(func() { workbench.RenderMarkdown(c, st.whole, o.MdOpts, false) })
		return whole
	}
	st.prepare(o)
	opts := &markdown.Options{}
	streamreveal.CopyMarkdownOptions(opts, o.MdOpts)
	opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
		if o.MdOpts.Block != nil && o.MdOpts.Block(c, d, i) {
			return true
		}
		return ctrl.drawReplyBlock(c, d, i, o, st)
	}
	return workbench.RenderMarkdown(c, text, opts, o.Streaming)
}

// replyTone is where in a reply a text stands, which colors it.
type replyTone uint8

const (
	replyPlain replyTone = iota
	replyQuoted
	replyTones
)

// replyState is what a reply shown with its translation keeps.
type replyState struct {
	source  string
	reading Reading
	// shown is the translation of each block by its index. While one is being
	// written, what is shown stays, also when it is begun anew.
	shown map[int]string
	with  map[int]bool
	exact bool
	whole string
	// changed is when shown last did.
	changed time.Time
	texts   map[int]string

	lookOf            *markdown.Theme
	secondary, accent ui.Color
	dark              bool
	original          [replyTones]markdown.Options
	under             [replyTones]markdown.Options
}

// settledAfter is how long what a translation added may take to open.
const settledAfter = 800 * time.Millisecond

// mostReplies is how many replies keep their state.
const mostReplies = 256

func (ctrl *Controller) replyState(key string) *replyState {
	st := ctrl.replies[key]
	if st == nil {
		if ctrl.replies == nil || len(ctrl.replies) >= mostReplies {
			ctrl.replies = map[string]*replyState{}
		}
		st = &replyState{}
		ctrl.replies[key] = st
	}
	return st
}

func (st *replyState) follow(source string, r Reading, now time.Time) {
	if st.source != source {
		*st = replyState{}
	}
	if st.shown == nil || len(st.reading.Phrases) != len(r.Phrases) {
		st.texts = map[int]string{}
	}
	same := st.shown != nil && st.reading.Text == r.Text && st.reading.Done == r.Done
	st.source, st.reading = source, r
	if same {
		return
	}
	st.whole = workbench.NormalizeMarkdownText(citation.ReadableLinks(r.Text))
	if !r.Done {
		st.whole = st.whole[:strings.LastIndexByte(st.whole, '\n')+1]
	}
	pairs := pairReply(parser.Parse(source), parser.Parse(st.whole), r.Done)
	st.exact, st.changed = pairs.exact, now
	if r.Done || st.shown == nil {
		st.shown, st.with = pairs.under, pairs.with
		return
	}
	maps.Copy(st.with, pairs.with)
	maps.Copy(st.shown, pairs.under)
}

// prepare sets the options of the views in the reply for this frame.
func (st *replyState) prepare(o ReplyOpts) {
	base := o.MdOpts.Theme
	if st.lookOf != base || st.secondary != o.Secondary || st.accent != o.P.Accent || st.dark != o.T.Dark {
		st.lookOf, st.secondary, st.accent, st.dark = base, o.Secondary, o.P.Accent, o.T.Dark
		size, line := kit.Smaller(base.FontSize), max(1.45, base.LineHeight-0.06)
		if o.Trace {
			size, line = kit.Smaller(base.FontSize), max(1.38, base.LineHeight-0.04)
		}
		for tone := range replyTones {
			original := *base
			original.Mark = o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.26, 0.16))
			text := o.Secondary
			if tone == replyQuoted {
				original.Text = cmp.Or(base.QuoteText, base.Muted, markdown.DefaultTheme(o.T).QuoteText)
				text = original.Text
			}
			st.original[tone].Theme = &original
			under := kit.TranslatedMarkdownTheme(&original, kit.TranslatedMarkdownLook{
				Palette: o.P, Dark: o.T.Dark, FontSize: size, LineHeight: line, Text: text, Muted: o.Tertiary,
			})
			for i := range under.Headings {
				under.Headings[i] = markdown.HeadingStyle{Size: 1, Weight: kit.WeightMedium, Color: text}
			}
			st.under[tone].Theme = under
		}
	}
	for tone := range replyTones {
		for _, view := range []*markdown.Options{&st.original[tone], &st.under[tone]} {
			theme := view.Theme
			streamreveal.CopyMarkdownOptions(view, o.MdOpts)
			view.Theme, view.Block, view.ShareSelection = theme, nil, true
			view.Anchor, view.AnchorVersion = "", 0
			view.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
		}
	}
}

// drawReplyBlock draws block i of a reply that is all there, with its
// translation, and leaves to the view what has none of its own.
func (ctrl *Controller) drawReplyBlock(c *ui.Context, d *parser.Document, i int, o ReplyOpts, st *replyState) bool {
	b := d.Block(i)
	if !isLeaf(b.Kind) || streamreveal.ComingIn(c) || d.Source() != st.source {
		return false
	}
	tone, inList := replyPlain, false
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		switch above := d.Block(p); {
		case above.Kind == parser.FootnoteDefinition:
			return false
		case above.Kind == parser.Item:
			inList = true
		case above.Kind == parser.Quote && above.Alert == parser.NoAlert:
			tone = replyQuoted
		}
	}
	translation := st.shown[i]
	// A place that opened stands still from then on: its text is laid out anew
	// as the window is resized, and is not to lag behind.
	still := c.Now().Sub(st.changed) > settledAfter
	col := ui.Column(c).AlignSelf(ui.Stretch).MinWidth(0)
	col.Children(func() {
		if o.Reading.Only && st.with[i] {
			ctrl.reveal(c, "text", o.BlockID, still, nil)
			return
		}
		if o.Reading.Only {
			// One fades into the other, as the place takes the new height.
			ctrl.reveal(c, "text", o.BlockID, still, func() {
				if translation != "" {
					instead := kit.ApplyFadeEnter(c, ui.Column(c.Key("translation")).FillWidth().MinWidth(0))
					instead.Children(func() { markdown.View(c, workbench.LiveLinks(translation, o.MdOpts), &st.original[tone]) })
					return
				}
				original := ui.Column(c.Key("original")).FillWidth().MinWidth(0)
				original.Children(func() { markdown.View(c, st.text(d, i), &st.original[tone]) })
				kit.FadesOut(c, original, still)
			})
			return
		}
		ui.Column(c.Key("original")).MinWidth(0).Children(func() {
			markdown.View(c, st.text(d, i), &st.original[tone])
		})
		gap := float32(3.5)
		switch {
		case b.Kind == parser.Heading:
			gap = 2
		case b.Kind == parser.Table:
			gap = 8
		case inList:
			gap = 3
		}
		if translation == "" {
			ctrl.reveal(c, "translation", o.BlockID, still, nil)
			return
		}
		ctrl.reveal(c, "translation", o.BlockID, still, func() {
			row := ui.Row(c.Key("translation")).FillWidth().MinWidth(0).Padding(gap, 0, 0, 0).AlignItems(ui.Stretch)
			kit.ApplyFadeEnter(c, row).Children(func() {
				if !inList {
					ui.Box(c).Width(1.5).Radius(1).Margin(0, 8, 0, 0).Shrink(0).
						Background(o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.28, 0.24)))
				}
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					markdown.View(c, workbench.LiveLinks(translation, o.MdOpts), &st.under[tone])
				})
			})
		})
	})
	return true
}

// reveal is a place for what a translation adds, which opens up softly with
// the chat staying at its end.
func (ctrl *Controller) reveal(c *ui.Context, key, blockID string, still bool, content func()) {
	if kit.Reveal(c, key, still || kit.MotionContextDisabled(c), content) {
		ctrl.host.KeepFollowing(blockID)
	}
}

// text is the Markdown of block i of the reply, with the expressions to learn
// marked and what its links refer to.
func (st *replyState) text(d *parser.Document, i int) string {
	if text, ok := st.texts[i]; ok {
		return text
	}
	text := blockSource(d, i)
	if phrases := st.reading.Phrases; len(phrases) > 0 && d.Block(i).Kind != parser.Heading {
		say := make([]translate.Phrase, len(phrases))
		for k, p := range phrases {
			say[k] = translate.Phrase{Expression: p.Expression, Meaning: p.Meaning, Example: p.Example}
		}
		text = translate.HighlightExpressions(text, say)
	}
	if strings.Contains(text, "][") || strings.Contains(text, "[]") {
		for _, line := range strings.Split(st.source, "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "[") && strings.Contains(line, "]:") {
				text += "\n\n" + line
			}
		}
	}
	st.texts[i] = text
	return text
}

// RenderTranslatedText draws a translation by itself under what it is of, as
// on the cards an agent asks with.
func (ctrl *Controller) RenderTranslatedText(c *ui.Context, o ReplyOpts, key string) {
	if c == nil || strings.TrimSpace(o.Text) == "" || o.T == nil || o.MdOpts == nil || o.MdOpts.Theme == nil {
		return
	}
	st := ctrl.replyState(o.Key)
	st.prepare(o)
	ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Stretch).Children(func() {
		ui.Box(c).Width(1.5).Radius(1).Background(o.P.Accent.Alpha(kit.MapBoolFloat(o.T.Dark, 0.28, 0.24))).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			markdown.View(c, workbench.LiveLinks(workbench.NormalizeMarkdownText(citation.ReadableLinks(o.Text)), o.MdOpts), &st.under[replyPlain])
		})
	})
}
