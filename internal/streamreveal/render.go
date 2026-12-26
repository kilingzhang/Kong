package streamreveal

import (
	"cmp"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type revealStateKey struct{}

// RevealHostState tracks the reveal lifecycle of one rendered Markdown element.
type RevealHostState struct {
	initialized bool
	still       bool // shows its text at once
	// tail is set while the end of the text is painted as it comes in
	// (renderTailBlock, paintCode), rather than built, and code while that is
	// code.
	tail, code  bool
	tracker     Tracker
	lastCfg     Config
	wrappedOpts markdown.Options
}

// AlreadyWritten is the Reveal for a view that opens on a reply still being
// written: the text it has stands there at once, and only what comes after it
// types itself in.
var AlreadyWritten = &markdown.Reveal{Unit: markdown.AtOnce}

// RenderMarkdown renders Markdown text using Kong's active streaming reveal
// effect from c's root context when streaming (or finishing a streaming tail)
// and returns an element compatible with Revealed.
func RenderMarkdown(c *ui.Context, src string, opts *markdown.Options, streaming bool) ui.Element {
	return RenderMarkdownWithConfig(c, src, opts, streaming, FromContext(c))
}

// RenderMarkdownWithConfig renders Markdown text with an explicit reveal Config.
//
// The view always has the same shape, whether its text is still coming or came
// long ago: a reply that ends goes on in place, with what its blocks keep, as
// the cards and tables they drew.
func RenderMarkdownWithConfig(c *ui.Context, src string, opts *markdown.Options, streaming bool, cfg Config) ui.Element {
	if opts == nil {
		opts = &markdown.Options{}
	}
	cfg = normalizeConfig(cfg, c)
	if opts.Reveal != nil && opts.Reveal.Fade < 0 {
		cfg.DisableMotion = true
	}
	now := c.Now()

	host := ui.Column(c)
	st := ui.Local(host, revealStateKey{}, func() RevealHostState { return RevealHostState{initialized: true} })
	st.lastCfg = cfg
	if !cfg.enabled() || !streaming && !st.tracker.startedStreaming {
		st.still = true
		host.Children(func() {
			defer noteComingIn(c, streaming)()
			if streaming {
				markdown.Stream(c, holdTail(holdOpen(src)), cloneDirectOptions(c, opts))
			} else {
				markdown.View(c, src, cloneDirectOptions(c, opts))
			}
		})
		if streaming {
			// Motion coming back reveals only what comes after this.
			st.tracker.Show(src, true, now, cfg)
		}
		return host
	}
	st.still = false
	if streaming {
		src = holdOpen(src)
	}
	if opts.Reveal == AlreadyWritten {
		st.tracker.Show(src, streaming, now, cfg)
	} else {
		st.tracker.Advance(src, streaming, now, cfg)
	}

	wrapped := &st.wrappedOpts
	CopyMarkdownOptions(wrapped, opts)
	wrapped.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}

	shownSrc, whole := src, !streaming
	if st.tracker.Revealing() {
		st.tracker.layAhead(st.tail, st.code)
		shownEnd := min(st.tracker.laidByteEnd(), len(src))
		shownSrc, whole = src[:shownEnd], !streaming && shownEnd == len(src)
	}
	if !whole {
		shownSrc = holdTail(shownSrc)
	}
	if st.tracker.Revealing() {
		withReveal(wrapped, st, cfg, now, st.tracker.activeByteStart(now, cfg), len(strings.TrimRight(shownSrc, " \t\n")))
	}
	st.tail, st.code = false, false
	host.Children(func() {
		defer noteComingIn(c, streaming || st.tracker.Revealing())()
		if whole {
			markdown.View(c, shownSrc, wrapped)
		} else {
			markdown.Stream(c, shownSrc, wrapped)
		}
	})
	st.tracker.wait = 0
	if st.tracker.Active() {
		wait := unpaintedStep
		if !st.tail {
			wait = st.tracker.nextBuild(len(shownSrc))
		}
		st.tracker.wait = wait
		c.After(wait)
		if wait > revealStep {
			lastBuilt.Store(time.Now().UnixNano())
		}
	}
	return host
}

// lastBuilt is what LastBuilt returns, in nanoseconds since 1970.
var lastBuilt atomic.Int64

// LastBuilt returns when a window was last built with text that goes on by
// itself for a while: its end is painted as it comes in, or it is in a row of a
// table, which comes in whole. More of the text may be taken in a little later.
func LastBuilt() time.Time { return time.Unix(0, lastBuilt.Load()) }

type comingInKey struct{}

// noteComingIn sets what ComingIn reports until the returned func is called.
func noteComingIn(c *ui.Context, on bool) func() {
	at := ui.Local(c.Root(), comingInKey{}, func() bool { return false })
	outer := *at
	*at = on
	return func() { *at = outer }
}

// ComingIn reports, from within a view's Block, whether the text RenderMarkdown
// is drawing is still coming in.
func ComingIn(c *ui.Context) bool {
	return *ui.Local(c.Root(), comingInKey{}, func() bool { return false })
}

// withReveal has opts draw the paragraphs and headings that end after from,
// a byte of the source, as st reveals them. The one that ends at end or after
// holds the end of the text.
func withReveal(opts *markdown.Options, st *RevealHostState, cfg Config, now time.Time, from, end int) {
	block := opts.Block
	opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
		if block != nil && block(c, d, i) {
			return true
		}
		b := d.Block(i)
		if b.Kind == parser.CodeBlock && b.Open && b.End >= end && opts.Code[b.Language()] == nil {
			st.code = st.tracker.paintCode(c, opts.Reveal, cfg)
			st.tail = st.code
			return false
		}
		if b.Kind != parser.Paragraph && b.Kind != parser.Heading || b.End <= from {
			return false
		}
		if b.Kind == parser.Paragraph && blockImagesOrMathOnly(d.Inlines(i), opts.InlineMath != nil) {
			return false
		}
		if !renderRevealBlock(c, d, i, &st.tracker, cfg, now, opts) {
			return false
		}
		st.tail = st.tail || paintsTail(cfg.Effect) && b.End >= end
		return true
	}
}

// View renders finished Markdown as the view itself, without the element
// around it that RenderMarkdown reveals text in, for a caller that binds to
// the view's own selection.
func View(c *ui.Context, src string, opts *markdown.Options) ui.Element {
	if opts == nil {
		opts = &markdown.Options{}
	}
	return markdown.View(c, src, cloneDirectOptions(c, opts))
}

type directOptsKey struct{}

func cloneDirectOptions(c *ui.Context, src *markdown.Options) *markdown.Options {
	if c == nil || !c.Root().Valid() {
		return &markdown.Options{
			Theme: src.Theme, Extensions: src.Extensions, LinkMenu: src.LinkMenu, OnLink: src.OnLink,
			LinkIcon: src.LinkIcon, LinkColor: src.LinkColor, Anchor: src.Anchor, AnchorVersion: src.AnchorVersion,
			AnchorBlock: src.AnchorBlock, OnTask: src.OnTask, Resolve: src.Resolve, CodeLink: src.CodeLink,
			FindLinks: src.FindLinks, TextLink: src.TextLink,
			ColorLiterals: src.ColorLiterals, RichTokens: src.RichTokens, InlineChip: src.InlineChip,
			OnTokenClick: src.OnTokenClick, TokenPreview: src.TokenPreview, TokenMenu: src.TokenMenu,
			Preview: src.Preview, LoadImage: src.LoadImage, CodeBlock: src.CodeBlock, Code: src.Code,
			WrapCode: src.WrapCode, Math: src.Math, InlineMath: src.InlineMath, HTML: src.HTML,
			Block: src.Block, ShareSelection: src.ShareSelection,
			Reveal: &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1},
		}
	}
	dst := ui.Local(c.Root(), directOptsKey{}, func() markdown.Options { return markdown.Options{} })
	CopyMarkdownOptions(dst, src)
	dst.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}
	return dst
}

// Revealed reports whether a rendered Markdown element (from RenderMarkdown or
// directly from mygo/ui/markdown) has finished revealing every token and effect.
func Revealed(el ui.Element) bool {
	if !el.Valid() {
		return true
	}
	st := ui.Local(el, revealStateKey{}, func() RevealHostState { return RevealHostState{} })
	if st.initialized {
		return st.still || !st.tracker.Revealing()
	}
	return markdown.Revealed(el)
}

// CopyMarkdownOptions sets what dst shows to what src does. Options cannot be
// copied as a value: it holds the images it loaded.
func CopyMarkdownOptions(dst, src *markdown.Options) {
	if dst == nil || src == nil {
		return
	}
	dst.Theme = src.Theme
	dst.Extensions = src.Extensions
	dst.LinkMenu = src.LinkMenu
	dst.OnLink = src.OnLink
	dst.LinkIcon = src.LinkIcon
	dst.LinkColor = src.LinkColor
	dst.Anchor = src.Anchor
	dst.AnchorVersion = src.AnchorVersion
	dst.AnchorBlock = src.AnchorBlock
	dst.OnTask = src.OnTask
	dst.Resolve = src.Resolve
	dst.CodeLink = src.CodeLink
	dst.FindLinks = src.FindLinks
	dst.TextLink = src.TextLink
	dst.ColorLiterals = src.ColorLiterals
	dst.RichTokens = src.RichTokens
	dst.InlineChip = src.InlineChip
	dst.OnTokenClick = src.OnTokenClick
	dst.TokenPreview = src.TokenPreview
	dst.TokenMenu = src.TokenMenu
	dst.Preview = src.Preview
	dst.LoadImage = src.LoadImage
	dst.CodeBlock = src.CodeBlock
	dst.Code = src.Code
	dst.WrapCode = src.WrapCode
	dst.Math = src.Math
	dst.InlineMath = src.InlineMath
	dst.HTML = src.HTML
	dst.Block = src.Block
	dst.Reveal = src.Reveal
	dst.ShareSelection = src.ShareSelection
}

func blockImagesOrMathOnly(inlines []parser.Inline, hasInlineMath bool) bool {
	if len(inlines) == 0 {
		return false
	}
	if hasInlineMath {
		for _, in := range inlines {
			if in.Kind == parser.Math {
				return true
			}
		}
	}
	hasImage := false
	for _, in := range inlines {
		switch in.Kind {
		case parser.Image:
			hasImage = true
		case parser.SoftBreak, parser.LineBreak:
		default:
			if strings.TrimSpace(in.Text) != "" || in.Kind == parser.Code || in.Kind == parser.Link || in.Kind == parser.Strong || in.Kind == parser.Emphasis {
				return false
			}
		}
	}
	return hasImage
}

type styledInlineRun struct {
	Text          string
	StartByte     int
	EndByte       int
	Font          string
	Size          float32
	Weight        int
	Italic        bool
	Color         ui.Color
	Background    ui.Color
	Radius        float32
	Strikethrough bool
	// Whole shows the run as one, as code on its background.
	Whole bool
	// Object is what is drawn in place of the text, a link's icon or a
	// formula.
	Object *markdown.InlineObject
	// Link says the text is a link's or a code's, which no link found in
	// the text takes in.
	Link bool
}

// resolvedBlockStyle is what the Markdown view draws a paragraph or a heading
// with.
type resolvedBlockStyle struct {
	Font, CodeFont string
	BaseSize       float32
	LineHeight     float32
	InlineCodeSize float32
	// Weight is that of the text, none for a paragraph's, and Bold that of
	// strong text.
	Weight, Bold int
	LinkWeight   int
	// BodySize is the size of a paragraph's text, and CodeSize that of code
	// blocks to it.
	BodySize, CodeSize float32
	Text, Strong, Link ui.Color
	Code, CodeBg       ui.Color
	Muted              ui.Color
	// Colored tells text in a color of its own, which strong text keeps.
	Colored      bool
	HeadingLevel int
	RuleColor    ui.Color
	RulePad      float32
}

func resolveBlockStyle(c *ui.Context, d *parser.Document, blockIdx int, opts *markdown.Options) resolvedBlockStyle {
	def := markdown.DefaultTheme(c.Theme())
	th := def
	if opts.Theme != nil {
		th = opts.Theme
	}
	size := cmp.Or(th.FontSize, def.FontSize)
	codeSize := cmp.Or(th.CodeSize, def.CodeSize)
	out := resolvedBlockStyle{
		Font:           cmp.Or(th.Font, def.Font),
		CodeFont:       cmp.Or(th.CodeFont, def.CodeFont),
		BaseSize:       size,
		BodySize:       size,
		LineHeight:     cmp.Or(th.LineHeight, def.LineHeight),
		CodeSize:       codeSize,
		InlineCodeSize: cmp.Or(th.InlineCodeSize, codeSize),
		Bold:           cmp.Or(th.StrongWeight, def.StrongWeight),
		LinkWeight:     th.LinkWeight,
		Text:           cmp.Or(th.Text, def.Text),
		Link:           cmp.Or(th.Link, def.Link),
		Code:           cmp.Or(th.Code, th.Text, def.Text),
		CodeBg:         cmp.Or(th.CodeBackground, def.CodeBackground),
		Muted:          cmp.Or(th.Muted, def.Muted),
	}
	out.Strong = cmp.Or(th.Strong, out.Text)
	b := d.Block(blockIdx)
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.Quote {
			out.Text, out.Colored = cmp.Or(th.QuoteText, out.Muted), true
			break
		}
	}
	if b.Kind == parser.Heading && b.Level >= 1 && b.Level <= 6 {
		h, dh := th.Headings[b.Level-1], def.Headings[b.Level-1]
		out.HeadingLevel = b.Level
		out.BaseSize = size * cmp.Or(h.Size, dh.Size)
		out.Weight = cmp.Or(h.Weight, dh.Weight)
		own := cmp.Or(th.Text, def.Text)
		if b.Level == 6 {
			own = out.Muted
		}
		out.Text, out.Colored = cmp.Or(h.Color, own), true
		if h.Rule {
			out.RuleColor, out.RulePad = cmp.Or(th.Rule, def.Rule), size*0.3
		}
	}
	return out
}

// groupForByte returns the group laid out at byteOff, when it was revealed and
// how far the front reached for it: not at all, minus infinity, for one that is
// still unseen.
func (tr *Tracker) groupForByte(byteOff int) (revealGroup, time.Time, float64) {
	n := min(max(tr.visibleGroups, tr.laid), len(tr.groups))
	if n == 0 {
		return revealGroup{}, time.Time{}, math.Inf(1)
	}
	idx := sort.Search(n, func(i int) bool {
		return tr.groups[i].ByteEnd > byteOff
	})
	if idx >= n {
		idx = n - 1
	}
	return tr.groups[idx], tr.revealAt[idx], tr.reached[idx]
}

func renderRevealBlock(c *ui.Context, d *parser.Document, blockIdx int, tr *Tracker, cfg Config, now time.Time, opts *markdown.Options) bool {
	bs := resolveBlockStyle(c, d, blockIdx, opts)
	runs, ok := flattenBlockInlines(d, blockIdx, bs, opts)
	if !ok || len(runs) == 0 {
		return false
	}

	var el ui.Element
	switch cfg.Effect {
	case EffectSoftEdge, EffectBlurIn, EffectDecode:
		el = renderTailBlock(c, bs, runs, tr, cfg)
	case EffectPixelTrail:
		el = renderPixelTrailBlock(c, bs, runs, tr, cfg, now)
	case EffectRise:
		el = renderRiseBlock(c, bs, runs, tr, cfg, now)
	default:
		return false
	}
	if !el.Valid() {
		return false
	}
	if !paintsTail(cfg.Effect) {
		drawObjects(el, runs)
	}
	// The font and size are the view's own: a heading's are its text's alone,
	// which its lines are measured by.
	el.FillWidth().MinWidth(0)
	if bs.HeadingLevel > 0 {
		el.Role(ui.RoleHeading).Level(bs.HeadingLevel)
		if bs.RuleColor.A > 0 {
			el.BorderWidth(0, 0, 1, 0).BorderColor(bs.RuleColor).Padding(0, 0, bs.RulePad, 0)
		}
	}
	return true
}
