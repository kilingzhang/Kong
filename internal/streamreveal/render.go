package streamreveal

import (
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

type revealStateKey struct{}

// RevealHostState tracks the reveal lifecycle of one rendered Markdown element.
type RevealHostState struct {
	initialized bool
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

type activeStreamMapKey struct{}

type activeStreamEntry struct {
	src string
	at  time.Time
}

type activeStreamTrackers struct {
	items []activeStreamEntry
}

func markActiveStream(c *ui.Context, src string, now time.Time) {
	if c == nil || !c.Root().Valid() || src == "" {
		return
	}
	tr := ui.Local(c.Root(), activeStreamMapKey{}, func() activeStreamTrackers { return activeStreamTrackers{} })
	pruneActiveStreams(tr, now)
	for i := range tr.items {
		if src == tr.items[i].src || strings.HasPrefix(src, tr.items[i].src) {
			tr.items[i].src = src
			tr.items[i].at = now
			return
		}
	}
	if len(tr.items) >= 32 {
		tr.items = append(tr.items[1:], activeStreamEntry{src: src, at: now})
		return
	}
	tr.items = append(tr.items, activeStreamEntry{src: src, at: now})
}

func hasActiveStreamPrefix(c *ui.Context, src string, now time.Time) bool {
	if c == nil || !c.Root().Valid() || src == "" {
		return false
	}
	tr := ui.Local(c.Root(), activeStreamMapKey{}, func() activeStreamTrackers { return activeStreamTrackers{} })
	pruneActiveStreams(tr, now)
	for _, it := range tr.items {
		if src == it.src || strings.HasPrefix(src, it.src) {
			return true
		}
	}
	return false
}

func clearActiveStream(c *ui.Context, src string) {
	if c == nil || !c.Root().Valid() || src == "" {
		return
	}
	tr := ui.Local(c.Root(), activeStreamMapKey{}, func() activeStreamTrackers { return activeStreamTrackers{} })
	kept := tr.items[:0]
	for _, it := range tr.items {
		if src == it.src || strings.HasPrefix(src, it.src) {
			continue
		}
		kept = append(kept, it)
	}
	tr.items = kept
}

func pruneActiveStreams(tr *activeStreamTrackers, now time.Time) {
	if len(tr.items) == 0 || now.IsZero() {
		return
	}
	kept := tr.items[:0]
	for _, it := range tr.items {
		if now.Sub(it.at) <= 8*time.Second {
			kept = append(kept, it)
		}
	}
	tr.items = kept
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

	// Static or motion-disabled views must return markdown.View/Stream directly
	// without an intermediate wrapper so callers (e.g. AttachPanelSelectable)
	// receive the Selectable markdown root element itself.
	if !cfg.enabled() || (!streaming && !hasActiveStreamPrefix(c, src, now)) {
		atOnce := cloneDirectOptions(c, opts)
		if streaming {
			return markdown.Stream(c, src, atOnce)
		}
		return markdown.View(c, src, atOnce)
	}

	if streaming {
		markActiveStream(c, src, now)
	}

	host := ui.Column(c)
	st := ui.Local(host, revealStateKey{}, func() RevealHostState { return RevealHostState{initialized: true} })
	st.initialized = true
	st.lastCfg = cfg
	if opts.Reveal == AlreadyWritten {
		st.tracker.Show(src, streaming, now, cfg)
	} else {
		st.tracker.Advance(src, streaming, now, cfg)
	}

	wrapped := &st.wrappedOpts
	copyMarkdownOptionsFields(wrapped, opts)
	wrapped.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -1}

	if st.tracker.Revealing() {
		shownEnd := st.tracker.shownByteEnd()
		if shownEnd > len(src) {
			shownEnd = len(src)
		}
		shownSrc := src[:shownEnd]
		origBlock := opts.Block
		activeFrom := st.tracker.activeByteStart(now, cfg)

		wrapped.Block = func(bc *ui.Context, d *parser.Document, i int) bool {
			if origBlock != nil && origBlock(bc, d, i) {
				return true
			}
			b := d.Block(i)
			if b.Kind != parser.Paragraph && b.Kind != parser.Heading {
				return false
			}
			if b.End <= activeFrom {
				return false
			}
			inlines := d.Inlines(i)
			if b.Kind == parser.Paragraph && blockImagesOrMathOnly(inlines, wrapped.InlineMath != nil) {
				return false
			}
			return renderRevealBlock(bc, d, i, &st.tracker, cfg, now, wrapped)
		}

		host.Children(func() {
			if !streaming && shownEnd == len(src) {
				markdown.View(c, shownSrc, wrapped)
			} else {
				markdown.Stream(c, shownSrc, wrapped)
			}
		})
		if st.tracker.Active() {
			c.AnimationFrame()
		}
		return host
	}

	if !streaming {
		clearActiveStream(c, src)
	}
	host.Children(func() {
		if streaming {
			markdown.Stream(c, src, wrapped)
		} else {
			markdown.View(c, src, wrapped)
		}
	})
	return host
}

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
// a byte of the source, as tr reveals them.
func withReveal(opts *markdown.Options, tr *Tracker, cfg Config, now time.Time, from int) {
	block := opts.Block
	opts.Block = func(c *ui.Context, d *parser.Document, i int) bool {
		if block != nil && block(c, d, i) {
			return true
		}
		b := d.Block(i)
		if b.Kind != parser.Paragraph && b.Kind != parser.Heading || b.End <= from {
			return false
		}
		if b.Kind == parser.Paragraph && blockImagesOrMathOnly(d.Inlines(i), opts.InlineMath != nil) {
			return false
		}
		return renderRevealBlock(c, d, i, tr, cfg, now, opts)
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
	copyMarkdownOptionsFields(dst, src)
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
		return !st.tracker.Revealing()
	}
	return markdown.Revealed(el)
}

func copyMarkdownOptionsFields(dst, src *markdown.Options) {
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
	PaddingX      float32
	Radius        float32
	Underline     bool
	Strikethrough bool
}

type resolvedBlockStyle struct {
	Font, CodeFont string
	BaseSize       float32
	LineHeight     float32
	InlineCodeSize float32
	StrongWeight   int
	LinkWeight     int
	Text           ui.Color
	Strong         ui.Color
	Link           ui.Color
	Code           ui.Color
	CodeBg         ui.Color
	Heading        bool
	HeadingLevel   int
	RuleColor      ui.Color
	RulePad        float32
}

func resolveBlockStyle(c *ui.Context, d *parser.Document, blockIdx int, opts *markdown.Options) resolvedBlockStyle {
	t := c.Theme()
	var th markdown.Theme
	if opts != nil && opts.Theme != nil {
		th = *opts.Theme
	}
	font := th.Font
	if font == "" && t != nil {
		font = t.Font
	}
	baseSize := th.FontSize
	if baseSize <= 0 {
		if t != nil && t.FontSize > 0 {
			baseSize = t.FontSize
		} else {
			baseSize = 14
		}
	}
	lh := th.LineHeight
	if lh <= 0 {
		lh = 1.5
	}
	inlineCode := th.InlineCodeSize
	if inlineCode <= 0 {
		inlineCode = th.CodeSize
	}
	if inlineCode <= 0 {
		inlineCode = 0.875
	}
	strongW := th.StrongWeight
	if strongW <= 0 {
		strongW = 600
	}
	textCol := th.Text
	if textCol.A == 0 && t != nil {
		textCol = t.Text
	}
	inQuote := false
	b := d.Block(blockIdx)
	for p := b.Parent; p > 0; p = d.Block(p).Parent {
		if d.Block(p).Kind == parser.Quote {
			inQuote = true
			break
		}
	}
	if inQuote {
		if th.QuoteText.A > 0 {
			textCol = th.QuoteText
		} else if t != nil {
			textCol = t.TextMuted
		}
	}
	strongCol := th.Strong
	if strongCol.A == 0 {
		strongCol = textCol
	}
	linkCol := th.Link
	if linkCol.A == 0 && t != nil {
		linkCol = t.Accent
	}
	codeCol := th.Code
	if codeCol.A == 0 {
		codeCol = textCol
	}
	codeBg := th.CodeBackground
	if codeBg.A == 0 && t != nil {
		codeBg = t.Text.Alpha(0.07)
	}

	out := resolvedBlockStyle{
		Font:           font,
		CodeFont:       th.CodeFont,
		BaseSize:       baseSize,
		LineHeight:     lh,
		InlineCodeSize: inlineCode,
		StrongWeight:   strongW,
		LinkWeight:     th.LinkWeight,
		Text:           textCol,
		Strong:         strongCol,
		Link:           linkCol,
		Code:           codeCol,
		CodeBg:         codeBg,
	}

	if b.Kind == parser.Heading && b.Level >= 1 && b.Level <= 6 {
		out.Heading = true
		out.HeadingLevel = b.Level
		h := th.Headings[b.Level-1]
		defaultSizes := [6]float32{1.75, 1.4, 1.2, 1.05, 1.0, 0.9}
		scale := h.Size
		if scale <= 0 {
			scale = defaultSizes[b.Level-1]
		}
		out.BaseSize = baseSize * scale
		w := h.Weight
		if w <= 0 {
			w = strongW
		}
		out.StrongWeight = w
		if h.Color.A > 0 {
			out.Text = h.Color
			out.Strong = h.Color
		}
		if h.Rule {
			rc := th.Rule
			if rc.A == 0 && t != nil {
				rc = t.Border
			}
			out.RuleColor = rc
			out.RulePad = baseSize * 0.3
		}
	}
	return out
}

func flattenBlockInlines(d *parser.Document, blockIdx int, bs resolvedBlockStyle, opts *markdown.Options) []styledInlineRun {
	inlines := d.Inlines(blockIdx)
	if len(inlines) == 0 {
		return nil
	}
	baseW := 0
	if bs.Heading {
		baseW = bs.StrongWeight
	}
	base := styledInlineRun{
		Font:   bs.Font,
		Size:   bs.BaseSize,
		Weight: baseW,
		Color:  bs.Text,
	}
	var out []styledInlineRun
	var walk func(idx, end int, cur styledInlineRun)
	walk = func(idx, end int, cur styledInlineRun) {
		for idx < end {
			in := inlines[idx]
			nextIdx := in.Next
			if nextIdx <= idx {
				nextIdx = idx + 1
			}
			switch in.Kind {
			case parser.Text, parser.HTML, parser.Math:
				if in.Text != "" {
					r := cur
					r.Text = in.Text
					r.StartByte = in.Start
					r.EndByte = in.End
					out = append(out, r)
				}
			case parser.SoftBreak:
				r := cur
				r.Text = " "
				r.StartByte = in.Start
				r.EndByte = in.End
				out = append(out, r)
			case parser.LineBreak:
				r := cur
				r.Text = "\n"
				r.StartByte = in.Start
				r.EndByte = in.End
				out = append(out, r)
			case parser.Code:
				if in.Text != "" {
					r := cur
					r.Text = in.Text
					r.StartByte = in.Start
					r.EndByte = in.End
					if bs.CodeFont != "" {
						r.Font = bs.CodeFont
					}
					r.Size = bs.BaseSize * bs.InlineCodeSize
					r.Color = bs.Code
					r.Background = bs.CodeBg
					r.PaddingX = 2
					r.Radius = 3
					out = append(out, r)
				}
			case parser.Strong:
				nested := cur
				nested.Weight = bs.StrongWeight
				nested.Color = bs.Strong
				walk(idx+1, nextIdx, nested)
			case parser.Emphasis:
				nested := cur
				nested.Italic = true
				walk(idx+1, nextIdx, nested)
			case parser.Strikethrough:
				nested := cur
				nested.Strikethrough = true
				walk(idx+1, nextIdx, nested)
			case parser.Link, parser.FootnoteRef, parser.Mention, parser.Reference:
				nested := cur
				nested.Underline = true
				if bs.LinkWeight > nested.Weight {
					nested.Weight = bs.LinkWeight
				}
				linkCol := bs.Link
				if opts != nil && opts.LinkColor != nil && in.Dest != "" {
					if custom, ok := opts.LinkColor(in.Dest); ok && custom.A > 0 {
						linkCol = custom
					}
				}
				nested.Color = linkCol
				if nextIdx > idx+1 {
					walk(idx+1, nextIdx, nested)
				} else if in.Text != "" {
					nested.Text = in.Text
					nested.StartByte = in.Start
					nested.EndByte = in.End
					out = append(out, nested)
				}
			default:
				if nextIdx > idx+1 {
					walk(idx+1, nextIdx, cur)
				}
			}
			idx = nextIdx
		}
	}
	walk(0, len(inlines), base)
	return out
}

func (tr *Tracker) groupForByte(byteOff int) (revealGroup, time.Time) {
	n := tr.visibleGroups
	if n > len(tr.groups) {
		n = len(tr.groups)
	}
	if n == 0 {
		return revealGroup{}, time.Time{}
	}
	idx := sort.Search(n, func(i int) bool {
		return tr.groups[i].ByteEnd > byteOff
	})
	if idx >= n {
		idx = n - 1
	}
	var t0 time.Time
	if idx < len(tr.revealAt) {
		t0 = tr.revealAt[idx]
	}
	return tr.groups[idx], t0
}

func renderRevealBlock(c *ui.Context, d *parser.Document, blockIdx int, tr *Tracker, cfg Config, now time.Time, opts *markdown.Options) bool {
	bs := resolveBlockStyle(c, d, blockIdx, opts)
	runs := flattenBlockInlines(d, blockIdx, bs, opts)
	if len(runs) == 0 {
		return false
	}

	var el ui.Element
	switch cfg.Effect {
	case EffectSoftEdge:
		el = renderSoftEdgeBlock(c, bs, runs, tr, cfg)
	case EffectBlurIn:
		el = renderBlurInBlock(c, bs, runs, tr, cfg, now)
	case EffectDecode:
		el = renderDecodeBlock(c, bs, runs, tr, cfg, now)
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
	el.Font(bs.Font).FontSize(bs.BaseSize).LineHeight(bs.LineHeight).TextColor(bs.Text).FillWidth().MinWidth(0)
	if bs.Heading {
		el.Role(ui.RoleHeading).Level(bs.HeadingLevel)
		if bs.RuleColor.A > 0 {
			el.BorderWidth(0, 0, 1, 0).BorderColor(bs.RuleColor).Padding(0, 0, bs.RulePad, 0)
		}
	}
	return true
}
