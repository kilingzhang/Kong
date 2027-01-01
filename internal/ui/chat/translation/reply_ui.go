package translation

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/streamreveal"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// Reading is how a reply reads with its translation.
type Reading struct {
	// Enabled says that translation is on where the reply was written: it may
	// get a translation once it is finished.
	Enabled bool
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
	tp := ctrl.PrefsForServer(item.ServerID)
	r := Reading{Enabled: tp.Enabled, Only: tp.ReadingMode == prefs.TranslationModeChinese}
	ov := ctrl.ItemOverlay(item)
	if ov == nil || !item.Completed || item.Status == "running" {
		return r
	}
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
	P         kit.Palette
	Secondary s.Color
	Tertiary  s.Color
	Text      func() string
	Streaming func() bool
	Reading   func() Reading
	MdOpts    *markdown.Options
	// Trace is set for the notes an agent leaves as it works.
	Trace bool
	// Written is set for a reply that has been read before, or was written
	// while nobody looked: what there is of it stands there at once.
	Written bool
}

// Reply is the text of a reply, drawn.
type Reply struct {
	ui.Element
	// ComingIn reports whether the last of the text has still to come in.
	ComingIn func() bool
}

// RenderReply draws the text of a reply with its translation.
//
// The reply is one view from its first word on, and a translation only ever
// adds to it: each paragraph's opens under it, once it is written to its end,
// and stays there. So what a reader looks at moves for a translation once at
// most, softly, and nothing they read is drawn anew.
func (ctrl *Controller) RenderReply(o ReplyOpts) Reply {
	said := ui.NewMemo(live.Of(o.Text))
	readable := ui.NewMemo(func() string { return citation.ReadableLinks(said.Get()) })
	v := &replyView{ReplyOpts: o, text: live.Of(readable.Get), reading: live.Memo(o.Reading), coming: ui.NewSignal(false)}
	body := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		live.View(func() {
			if o.MdOpts == nil || o.MdOpts.Theme == nil || !live.Read(func() bool { return o.Reading().Enabled }) {
				v.reply(o.MdOpts)
				return
			}
			v.show()
		})
	})
	return Reply{body, v.coming.Get}
}

// replyView draws a reply that may have a translation.
type replyView struct {
	ReplyOpts
	text    func() string
	reading func() Reading
	// coming says that the last of the reply has still to come in.
	coming *ui.Signal[bool]
	// come is what of the translation shows.
	come *ui.Signal[*translated]
	// phrases counts the expressions pointed out, for the text to be read
	// again as they change, and headings are the titles, which show none.
	phrases  *ui.Signal[int]
	exprs    []string
	headings map[string]bool
	looks    replyLooks
}

// translated is as much of a reply's translation as shows.
type translated struct {
	// under is the translation of each block, by where in the reply it starts,
	// and with has the blocks whose translation is part of a later one's.
	under map[int]string
	with  map[int]bool
	// whole is the translation as it was written, when it has other lists than
	// the reply and is to stand in its place.
	whole string
}

// reply draws what the reply says, as it comes in.
func (v *replyView) reply(opts *markdown.Options) {
	shown := workbench.RenderReply(v.text, live.Of(v.Streaming), streamreveal.Options{Markdown: opts, Written: v.Written})
	ui.Watch(shown.ComingIn, func(now, _ bool) { v.coming.Set(now) })
	ui.OnCleanup(func() { v.coming.Set(false) })
	v.Written = true // drawn another way, it has been read
}

func (v *replyView) show() {
	v.come, v.phrases = ui.NewSignal(&translated{}), ui.NewSignal(0)
	v.looks = replyLooks{o: &v.ReplyOpts}
	ui.Show(func() bool { return v.come.Get().whole != "" }, func() {
		// The translation has other lists than the reply, and reads as it was
		// written.
		kit.ApplyFadeEnter(ui.Column().Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() {
			workbench.ShowMarkdown(live.Of(func() string { return v.come.Get().whole }), v.MdOpts)
		})
	}, func() {
		v.reply(v.options())
	})
	v.follow(v.coming.Get)
}

// options are those of the reply's own view: what it says, with the
// translation of a block beneath it.
func (v *replyView) options() *markdown.Options {
	opts := &markdown.Options{}
	streamreveal.CopyMarkdownOptions(opts, v.MdOpts)
	opts.Around = v.around
	mark := s.Background(v.P.Accent.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.26, 0.16)))
	opts.Find = func(text string) []markdown.Found {
		var found []markdown.Found
		if v.MdOpts.Find != nil {
			found = v.MdOpts.Find(text)
		}
		if len(v.exprs) == 0 || v.headings[text] {
			return found
		}
		found = slices.Clone(found)
		for _, at := range translate.FindExpressions(text, v.exprs) {
			found = append(found, markdown.Found{Start: at[0], End: at[1], Look: mark})
		}
		return found
	}
	opts.FindRev = func() int {
		rev := v.phrases.Get()
		if v.MdOpts.FindRev != nil {
			rev += v.MdOpts.FindRev()
		}
		return rev
	}
	return opts
}

// follow takes in the translation as it is written. While one is being
// written, what shows stays, also when it is begun anew.
func (v *replyView) follow(coming func() bool) {
	type input struct {
		on, only, done bool
		reply, text    string
		exprs          string
	}
	ui.Watch(func() input {
		r := v.reading()
		if !r.On || v.Streaming() || coming() {
			return input{}
		}
		in := input{on: true, only: r.Only, done: r.Done, text: r.Text,
			reply: workbench.LiveLinks(workbench.NormalizeMarkdownText(v.text()), v.MdOpts)}
		for _, p := range r.Phrases {
			in.exprs += strings.TrimSpace(p.Expression) + "\n"
		}
		return in
	}, func(in, before input) {
		if !in.on {
			v.point(nil, nil)
			v.come.Set(&translated{})
			return
		}
		reply := parser.Parse(in.reply)
		v.point(strings.FieldsFunc(in.exprs, func(r rune) bool { return r == '\n' }), reply)
		whole := workbench.NormalizeMarkdownText(citation.ReadableLinks(in.text))
		if !in.done {
			whole = whole[:strings.LastIndexByte(whole, '\n')+1]
		}
		pairs := pairReply(reply, parser.Parse(whole), in.done)
		now := &translated{under: map[int]string{}, with: map[int]bool{}}
		if !in.done && before.on && before.reply == in.reply {
			maps.Copy(now.under, v.come.Peek().under)
			maps.Copy(now.with, v.come.Peek().with)
		}
		for i, text := range pairs.under {
			now.under[reply.Block(i).Start] = text
		}
		for i := range pairs.with {
			now.with[reply.Block(i).Start] = true
		}
		if in.only && in.done && in.text != "" && !pairs.exact {
			now.whole = whole
		}
		v.come.Set(now)
	})
}

// point has the reply's text point exprs out, but for its headings.
func (v *replyView) point(exprs []string, reply *parser.Document) {
	slices.SortStableFunc(exprs, func(a, b string) int { return len(b) - len(a) })
	if slices.Equal(exprs, v.exprs) {
		return
	}
	v.exprs, v.headings = exprs, map[string]bool{}
	for i := 0; reply != nil && i < reply.Len(); i++ {
		if reply.Block(i).Kind == parser.Heading {
			var title strings.Builder
			for _, in := range reply.Inlines(i) {
				title.WriteString(in.Text)
			}
			v.headings[title.String()] = true
		}
	}
	v.phrases.Update(func(n int) int { return n + 1 })
}

// blockPlace is where in a reply a block stands.
type blockPlace struct {
	quoted, inList bool
	// gap is the room between the block and its translation.
	gap float32
}

// placeOf tells where block i stands, and whether a translation may go with it.
func placeOf(d *parser.Document, i int) (at blockPlace, ok bool) {
	b := d.Block(i)
	if !isLeaf(b.Kind) {
		return at, false
	}
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		switch above := d.Block(p); {
		case above.Kind == parser.FootnoteDefinition:
			return at, false
		case above.Kind == parser.Item:
			at.inList = true
		case above.Kind == parser.Quote && above.Alert == parser.NoAlert:
			at.quoted = true
		}
	}
	switch {
	case b.Kind == parser.Heading:
		at.gap = 2
	case b.Kind == parser.Table:
		at.gap = 8
	case at.inList:
		at.gap = 3
	default:
		at.gap = 3.5
	}
	return at, true
}

// around draws a block of the reply, which own makes, with its translation.
func (v *replyView) around(d *parser.Document, block func() int, own func()) {
	i := block()
	at, ok := placeOf(d, i)
	if !ok {
		own()
		return
	}
	start, still := d.Block(i).Start, kit.MotionContextDisabled()
	text := live.Of(func() string { return workbench.LiveLinks(v.come.Get().under[start], v.MdOpts) })
	has := func() bool { return v.come.Get().under[start] != "" }
	ui.DynamicOn(func() bool { return v.reading().Only }, func(only bool) {
		if !only {
			own()
			kit.Reveal("translation", still, has, func() { v.beneath(at, text) })
			return
		}
		// One fades into the other, as the place takes the new height.
		moves := func() bool { return !still && v.reading().On }
		kit.RevealWhile("text", moves, func() bool { return !v.come.Get().with[start] }, func() {
			ui.Show(has, func() {
				kit.ApplyFadeEnter(ui.Column().Style(s.Width(s.Fill), s.MinWidth(0))).Children(func() { markdown.View(text, v.looks.instead(at)) })
			}, func() {
				reply := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(own)
				kit.FadesOut(reply, still)
			})
		})
	})
}

// beneath draws the translation of a block under it.
func (v *replyView) beneath(at blockPlace, text func() string) {
	kit.ApplyFadeEnter(ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.PaddingTop(at.gap), s.Align(s.Stretch))).Children(func() {
		if !at.inList {
			translationBar(v.P).Style(s.MarginRight(8))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() { markdown.View(text, v.looks.beneath(at)) })
	})
}

// translationBar is the line beside a translation.
func translationBar(p kit.Palette) ui.Element {
	return ui.Box().Style(s.Width(1.5), s.Radius(1), s.NoShrink(true), s.Background(p.Accent.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.28, 0.24))))
}

// replyLooks are the options of the views in a reply, made as they are needed:
// for plain and for quoted text.
type replyLooks struct {
	o          *ReplyOpts
	under, own [2]*markdown.Options
}

// theme is what a text of the reply itself looks like where at tells.
func (l *replyLooks) theme(at blockPlace) *markdown.Theme {
	theme := *l.o.MdOpts.Theme
	if at.quoted {
		theme.Text = cmp.Or(theme.QuoteText, theme.Muted, markdown.DefaultTheme(kit.Theme()).QuoteText)
	}
	return &theme
}

func (l *replyLooks) options(theme *markdown.Theme) *markdown.Options {
	opts := &markdown.Options{}
	streamreveal.CopyMarkdownOptions(opts, l.o.MdOpts)
	opts.Theme, opts.Block, opts.Anchor, opts.ShareSelection = theme, nil, nil, true
	opts.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	return opts
}

func (at blockPlace) tone() int {
	if at.quoted {
		return 1
	}
	return 0
}

// instead is for a translation that stands in the place of its original.
func (l *replyLooks) instead(at blockPlace) *markdown.Options {
	kept := &l.own[at.tone()]
	if *kept == nil {
		*kept = l.options(l.theme(at))
	}
	return *kept
}

// beneath is for a translation under its original.
func (l *replyLooks) beneath(at blockPlace) *markdown.Options {
	kept := &l.under[at.tone()]
	if *kept != nil {
		return *kept
	}
	o, base := l.o, l.theme(at)
	size, line := kit.Smaller(base.FontSize), max(1.45, base.LineHeight-0.06)
	if o.Trace {
		line = max(1.38, base.LineHeight-0.04)
	}
	text := o.Secondary
	if at.quoted {
		text = base.Text
	}
	theme := kit.TranslatedMarkdownTheme(base, kit.TranslatedMarkdownLook{
		Palette: o.P, Dark: kit.IsDark(), FontSize: size, LineHeight: line, Text: text, Muted: o.Tertiary,
	})
	for i := range theme.Headings {
		theme.Headings[i] = markdown.HeadingStyle{Size: 1, Weight: kit.WeightMedium, Color: text}
	}
	*kept = l.options(theme)
	return *kept
}

// TranslatedTextOpts says how to draw a translation by itself.
type TranslatedTextOpts struct {
	P         kit.Palette
	Secondary s.Color
	Tertiary  s.Color
	Text      func() string
	MdOpts    *markdown.Options
}

// RenderTranslatedText draws a translation by itself under what it is of, as
// on the cards an agent asks with.
func (ctrl *Controller) RenderTranslatedText(o TranslatedTextOpts) {
	if o.MdOpts == nil || o.MdOpts.Theme == nil {
		return
	}
	looks := replyLooks{o: &ReplyOpts{P: o.P, Secondary: o.Secondary, Tertiary: o.Tertiary, MdOpts: o.MdOpts}}
	live.Show(func() bool { return strings.TrimSpace(o.Text()) != "" }, func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Stretch)).Children(func() {
			translationBar(o.P)
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				markdown.View(live.Of(func() string {
					return workbench.LiveLinks(workbench.NormalizeMarkdownText(citation.ReadableLinks(o.Text())), o.MdOpts)
				}), looks.beneath(blockPlace{}))
			})
		})
	})
}
