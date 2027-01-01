package answerview

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/genui/answerui"
	"kong/internal/streamreveal"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// textLook is how a run of text is set.
type textLook struct {
	size       float32
	weight     s.Weight
	color      s.Color
	lineHeight float32
	align      s.Alignment
	lines      int
}

func (l textLook) style() s.Attr {
	return s.Of(s.FontSize(l.size), s.FontWeight(max(l.weight, kit.WeightRegular)), s.TextColor(l.color), s.LineHeight(l.lineHeight), s.TextAlign(l.align))
}

// textVariant is the look of a Text by its variant.
func textVariant(v View, variant string) textLook {
	switch variant {
	case "title":
		return textLook{size: v.fs(kit.FontTitle), weight: kit.WeightStrong, color: v.P.Text, lineHeight: 1.3}
	case "heading":
		return textLook{size: v.fs(kit.FontHeading), weight: kit.WeightStrong, color: v.P.Text, lineHeight: 1.35}
	case "label":
		return textLook{size: v.fs(kit.FontLabel), weight: kit.WeightMedium, color: v.Tones.Secondary, lineHeight: 1.35}
	case "caption":
		return textLook{size: v.fs(kit.FontLabel), color: v.Tones.Secondary, lineHeight: 1.4}
	default:
		return textLook{size: v.fs(kit.FontBody), color: v.P.Text, lineHeight: 1.5}
	}
}

func (d part) text() {
	look := textVariant(d.View, d.n.String("variant"))
	if d.n.Bool("muted") {
		look.color = d.Tones.Secondary
	}
	if tone := d.n.String("tone"); tone != "" && tone != "neutral" {
		look.color = d.tone(tone)
	}
	if d.n.Bool("bold") {
		look.weight = kit.WeightStrong
	}
	look.align = d.align
	switch d.n.String("align") {
	case "center":
		look.align = s.Center
	case "end", "right":
		look.align = s.End
	}
	if lines, ok := d.n.Number("lines"); ok && lines >= 1 {
		look.lines = int(lines)
	}
	if body := strings.TrimSpace(inlineMarkdown(d.n)); body != "" {
		drawInline(d.View, body, look)
	}
}

// inlineMarkdown is a Text's content as Markdown: its text, with Code,
// Link and other components inside it written as Markdown of their own.
func inlineMarkdown(n *answerui.Node) string {
	var b strings.Builder
	for i := range n.Children {
		ch := &n.Children[i]
		switch {
		case ch.IsText():
			b.WriteString(ch.Text)
		case ch.Type == "Code":
			code := strings.TrimSpace(ch.TextContent())
			fence := "`"
			for strings.Contains(code, fence) {
				fence += "`"
			}
			b.WriteString(fence + code + fence)
		case ch.Type == "Link" && ch.String("href") != "":
			label := strings.TrimSpace(ch.TextContent())
			if label == "" {
				label = ch.String("href")
			}
			b.WriteString("[" + label + "](" + ch.String("href") + ")")
		default:
			b.WriteString(inlineMarkdown(ch))
		}
	}
	return b.String()
}

// drawInline draws text as inline Markdown: bold, italic, code and struck
// text as spans; links, lists, quotes and the like through the
// conversation's Markdown, set in the same look.
func drawInline(v View, text string, look textLook) {
	if needsMarkdown(text) {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
			if v.MdOpts == nil {
				ui.Text(text).Style(look.style())
				return
			}
			workbench.ShowMarkdown(live.Just(text), v.markdownFor(look))
		})
		return
	}
	el := ui.Spans(live.Of(func() []ui.Span { return inlineSpans(v, text, look) })).Style(look.style(), s.MinWidth(0))
	if v.inRow {
		// Beside others in a row, text takes its own width and wraps when
		// the row runs short.
		el.Style(s.Shrink(1))
	} else {
		el.Style(s.Width(s.Fill))
	}
	if look.lines > 0 {
		el.Style(s.MaxLines(look.lines))
	}
}

// markdownFor returns the conversation's Markdown options set in look.
func (v View) markdownFor(look textLook) *markdown.Options {
	th := *markdown.DefaultTheme(v.T)
	if v.MdOpts.Theme != nil {
		th = *v.MdOpts.Theme
	}
	th.FontSize, th.Text = look.size, look.color
	o := &markdown.Options{}
	streamreveal.CopyMarkdownOptions(o, v.MdOpts)
	o.Theme = &th
	return o
}

// needsMarkdown reports whether text is more than bold, italic, code and
// struck runs: a link, or a block such as a list or a quote.
func needsMarkdown(text string) bool {
	return strings.Contains(text, "](") || strings.Contains(text, "<http") || hasBlockSyntax(text)
}

// codeSpan is code among text of size.
func (v View) codeSpan(code string, size, pad float32) ui.Span {
	return ui.Span{Text: code, Style: s.Of(s.Font(v.codeFont()), s.FontSize(size*0.92), s.FontWeight(kit.WeightRegular),
		s.Background(v.P.Text.Alpha(0.07)), s.Radius(4), s.PaddingX(pad))}
}

// inlineSpans reads text's bold, italic, code and struck runs into spans.
func inlineSpans(v View, text string, look textLook) []ui.Span {
	var spans []ui.Span
	var bold, italic, strike bool
	streaming := v.Streaming()
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		st := s.Of()
		if bold {
			st = s.Of(st, s.FontWeight(kit.WeightStrong))
		}
		if italic {
			st = s.Of(st, s.Italic(true))
		}
		if strike {
			st = s.Of(st, s.Strikethrough(true))
		}
		spans = append(spans, ui.Span{Text: b.String(), Style: st})
		b.Reset()
	}
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\\' && i+1 < len(text) && strings.IndexByte("*_`~\\", text[i+1]) >= 0:
			b.WriteByte(text[i+1])
			i += 2
		case strings.HasPrefix(text[i:], "**") || strings.HasPrefix(text[i:], "__"):
			if closes(text, i+2, text[i:i+2]) || bold || streaming {
				flush()
				bold = !bold
				i += 2
				continue
			}
			b.WriteString(text[i : i+2])
			i += 2
		case strings.HasPrefix(text[i:], "~~"):
			if closes(text, i+2, "~~") || strike || streaming {
				flush()
				strike = !strike
				i += 2
				continue
			}
			b.WriteString("~~")
			i += 2
		case text[i] == '*' || (text[i] == '_' && (i == 0 || !isWordByte(text[i-1]))):
			if italic || closes(text, i+1, text[i:i+1]) {
				flush()
				italic = !italic
				i++
				continue
			}
			b.WriteByte(text[i])
			i++
		case text[i] == '`':
			end := strings.IndexByte(text[i+1:], '`')
			if end < 0 {
				b.WriteByte('`')
				i++
				continue
			}
			flush()
			spans = append(spans, v.codeSpan(text[i+1:i+1+end], look.size, 3))
			i += end + 2
		default:
			b.WriteByte(text[i])
			i++
		}
	}
	flush()
	return spans
}

// codeFont is the font of code in the conversation.
func (v View) codeFont() string {
	if v.MdOpts != nil && v.MdOpts.Theme != nil && v.MdOpts.Theme.CodeFont != "" {
		return v.MdOpts.Theme.CodeFont
	}
	return kit.SystemCodeFont
}

// closes reports whether marker appears again in text from i, so an opening
// one is markup rather than a lone character.
func closes(text string, i int, marker string) bool {
	return i < len(text) && text[i] != ' ' && strings.Contains(text[i:], marker)
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// hasBlockSyntax reports whether some line of text starts a Markdown block.
func hasBlockSyntax(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(t, "#"), strings.HasPrefix(t, "> "), strings.HasPrefix(t, "- "),
			strings.HasPrefix(t, "* "), strings.HasPrefix(t, "+ "), strings.HasPrefix(t, "```"),
			strings.HasPrefix(t, "|"):
			return true
		}
		if i := strings.IndexAny(t, ".)"); i > 0 && i < 4 && strings.Trim(t[:i], "0123456789") == "" && strings.HasPrefix(t[i+1:], " ") {
			return true
		}
	}
	return strings.Contains(text, "\n\n")
}

func normalizeTone(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "positive", "success", "good":
		return "positive"
	case "negative", "danger", "error":
		return "negative"
	case "warn", "warning":
		return "warn"
	case "accent", "info", "primary":
		return "accent"
	}
	return "neutral"
}

// pill shows a word or two on a tint.
func pill(text string, size float32, fg, bg s.Color, pad float32) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true),
		s.Padding(1, pad), s.Radius(5), s.Background(bg), s.NoShrink(true))
}

func (d part) badge() {
	text := strings.TrimSpace(d.n.TextContent())
	if text == "" {
		return
	}
	fg, bg := d.Tones.Secondary, d.P.Text.Alpha(0.07)
	if t := normalizeTone(d.n.String("tone")); t != "neutral" {
		fg = d.tone(t)
		bg = fg.Alpha(0.12)
	}
	pill(text, d.fs(kit.FontLabel), fg, bg, 7).Style(d.place())
}

// sizeOf reads a size attribute: a number in DIPs, or sm, md, lg.
func sizeOf(n *answerui.Node, name string, sm, md, lg float32) float32 {
	if f, ok := n.Number(name); ok && f > 0 {
		return min(float32(f), 4*lg)
	}
	switch n.String(name) {
	case "sm", "small":
		return sm
	case "lg", "large":
		return lg
	}
	return md
}

func (d part) avatar() {
	// Avatars grow with the text, by half as much.
	size := sizeOf(d.n, "size", 24, 32, 44) * (1 + (max(1, d.Scale)-1)/2)
	look := s.Of(s.Width(size), s.Height(size), s.NoShrink(true), d.place())
	name := strings.TrimSpace(d.n.String("name"))
	if name == "" {
		name = strings.TrimSpace(d.n.TextContent())
	}
	initials := func() { ui.Avatar(name, nil).Style(look, s.FontSize(size/2)) }
	src := strings.TrimSpace(d.n.String("src"))
	if src == "" {
		initials()
		return
	}
	// Its initials stand in until it comes, and when it does not.
	pic := d.picture(src, avatarSide)
	ui.Show(func() bool { return pic.now().Source != nil }, func() {
		pic.show().Label(name).Style(look, s.Radius(size/2))
	}, initials)
}

// icons are the names an Icon takes, drawn with Kong's own icons.
var icons = map[string]kit.IconRef{
	"search": kit.SearchIcon, "settings": kit.SettingsIcon, "globe": kit.GlobeIcon, "web": kit.GlobeIcon,
	"info": kit.InfoIcon, "add": kit.AddIcon, "plus": kit.AddIcon, "check": kit.CheckIcon,
	"close": kit.CloseIcon, "x": kit.CloseIcon, "play": kit.PlayIcon, "pause": kit.PauseIcon,
	"mic": kit.MicIcon, "copy": kit.CopyIcon, "file": kit.FileDocIcon, "doc": kit.FileDocIcon,
	"code": kit.FileCodeIcon, "image": kit.FileImageIcon, "video": kit.FileVideoIcon,
	"table": kit.FileTableIcon, "git": kit.GitIcon, "terminal": kit.TerminalIcon,
	"done": kit.StatusDoneIcon, "error": kit.StatusErrorIcon, "warning": kit.StatusBlockedIcon,
	"working": kit.StatusWorkingIcon, "quote": kit.QuoteIcon, "usage": kit.UsageIcon,
}

func (d part) icon() {
	icon, ok := icons[strings.ToLower(strings.TrimSpace(d.n.String("name")))]
	if !ok {
		return
	}
	col := d.Tones.Secondary
	if tone := normalizeTone(d.n.String("tone")); tone != "neutral" {
		col = d.tone(tone)
	}
	size := sizeOf(d.n, "size", 13, kit.UIIconSize, 22)
	ui.Box().Style(s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), d.place()).Children(func() {
		icon.DrawView(size, col, icon.Weight, true)
	})
}

// place of a picture: how wide it may be and its shape, 0 for its own.
type pictureRoom struct{ width, ratio float32 }

func roomOf(n *answerui.Node) (room pictureRoom) {
	if w, ok := n.Number("width"); ok && w > 0 {
		room.width = float32(w)
	}
	if r := n.String("ratio"); r != "" {
		var a, b float32
		if _, err := fmt.Sscanf(r, "%f/%f", &a, &b); err == nil && a > 0 && b > 0 {
			room.ratio = a / b
		} else if f, ok := n.Number("ratio"); ok && f > 0 {
			room.ratio = float32(f)
		}
	}
	return room
}

func (d part) image() {
	src, alt := strings.TrimSpace(d.n.String("src")), strings.TrimSpace(d.n.String("alt"))
	if src == "" {
		// Nothing to show yet, as while the block streams in.
		return
	}
	room := roomOf(d.n)
	width := func() float32 {
		if room.width > 0 {
			return min(d.Width(), room.width)
		}
		return d.Width()
	}
	// Asked for again, it is another picture on its way.
	ui.DynamicOn(kept(&d.State.tries, src, 0).Get, func(int) {
		pic := d.picture(src, 0)
		ratio := func() float32 {
			if room.ratio > 0 {
				return room.ratio
			}
			if w, h := ui.ImageSize(pic.now().Source); w > 0 && h > 0 {
				return w / h
			}
			return 16.0 / 10
		}
		look := s.Of(s.Width(width), s.MaxWidth(s.Percent(100)), s.AspectRatio(ratio), s.Radius(10), s.Overflow(s.Clip),
			s.Align(s.Center), s.Justify(s.Center), s.Background(d.P.Text.Alpha(0.05)))
		// A place smaller than this has no room for words.
		words := func() bool { return width() >= 160 && width()/ratio() >= 110 }
		ui.DynamicOn(func() pictureStage { return stageOf(pic.now()) }, func(at pictureStage) {
			switch at {
			case pictureCame:
				ui.Box().Label(alt).Style(look).Children(func() { pic.show().Style(s.Width(s.Fill), s.Height(s.Fill)) })
			case pictureFailed:
				d.failedPicture(alt, words).Style(look).OnClick(func() { d.State.retry(src) })
			default:
				ui.Box().Label(alt).Style(look).Children(func() { d.comingPicture(alt, words) })
			}
		})
	})
}

// pictureStage is how far a picture is.
type pictureStage int

const (
	pictureComing pictureStage = iota
	pictureCame
	pictureFailed
)

func stageOf(p netimage.Picture) pictureStage {
	switch {
	case p.Source != nil:
		return pictureCame
	case p.Err != nil:
		return pictureFailed
	}
	return pictureComing
}

// comingPicture fills the place of a picture on its way.
func (d part) comingPicture(alt string, words func() bool) {
	ui.Column().Style(s.Gap(8), s.Padding(8), s.MaxWidth(s.Percent(100)), s.Align(s.Center)).Children(func() {
		kit.RenderPixelOrbitSpinner(16, d.T.Dark, d.P, kit.MotionContextDisabled())
		ui.Show(func() bool { return alt != "" && words() }, func() {
			ui.Text(alt).Style(s.FontSize(d.fs(kit.FontLabel)), s.TextColor(d.Tones.Tertiary), s.TextAlign(s.Center), s.MaxLines(2))
		})
	})
}

// failedPicture says which picture did not load. The whole place of it is a
// button, for asking for it again.
func (d part) failedPicture(alt string, words func() bool) ui.Element {
	btn := ui.ButtonBase().Label(strings.TrimPrefix(alt+". ", ". ") + kit.ImageFailureUnreadable.Text(d.Tx) + ". " + d.Tx.AgentRetryAction())
	btn.Style(kit.Hovered(s.Background(d.P.Text.Alpha(0.08))), s.Pressed(s.Background(d.P.Text.Alpha(0.08))))
	return btn.Children(func() {
		ui.Show(words, func() {
			ui.Column().Style(s.Gap(4), s.Padding(8), s.MaxWidth(s.Percent(100)), s.Align(s.Center), s.TextAlign(s.Center)).Children(func() {
				if alt != "" {
					ui.Text(alt).Style(s.FontSize(d.fs(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(d.P.Text), s.MaxLines(2))
				}
				ui.Text(kit.ImageFailureUnreadable.Text(d.Tx)).Style(s.FontSize(d.fs(kit.FontCaption)), s.TextColor(d.Tones.Secondary))
				ui.Row().Style(s.MarginTop(6), s.Padding(5, 11), s.Radius(6), s.Gap(6), s.Justify(s.Center),
					s.Background(d.P.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(d.P.BorderStrong)).Children(func() {
					kit.RefreshIcon.StandardView(d.P.Text)
					ui.Text(d.Tx.AgentRetryAction()).Style(s.FontSize(d.fs(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(d.P.Text), s.SingleLine(true))
				})
			})
		}, func() { kit.RefreshIcon.StandardView(d.Tones.Secondary) })
	})
}

func (d part) link() {
	href, label := strings.TrimSpace(d.n.String("href")), strings.TrimSpace(d.n.TextContent())
	if href == "" || !workbench.Leads(href, d.MdOpts) {
		if label != "" {
			drawInline(d.View, label, textVariant(d.View, ""))
		}
		return
	}
	if label == "" {
		label = href
	}
	btn := ui.ButtonBase().Label(label).Role(ui.RoleLink).OnClick(func() {
		if d.MdOpts != nil && d.MdOpts.OnLink != nil {
			d.MdOpts.OnLink(href)
			return
		}
		ui.Current().OpenURL(href)
	})
	btn.Style(s.MinWidth(0), s.Shrink(1), d.place(), s.FontSize(d.fs(kit.FontBody)), s.TextColor(d.P.Accent))
	var tip func(ui.Element)
	if d.MdOpts != nil && d.MdOpts.Preview != nil {
		tip = d.MdOpts.Preview(href)
	}
	if tip != nil {
		ui.TooltipBase(btn, href, tip)
	} else {
		btn.Tooltip(href)
	}
	btn.Children(func() { ui.Text(label).Style(s.MinWidth(0), s.Underline(kit.Over(btn))) })
}

func (d part) code() {
	code, look := d.n.TextContent(), textVariant(d.View, "")
	if d.n.Bool("block") || strings.Contains(strings.TrimSpace(code), "\n") {
		fence := "```"
		for strings.Contains(code, fence) {
			fence += "`"
		}
		drawInline(d.View, fence+d.n.String("lang")+"\n"+strings.Trim(code, "\n")+"\n"+fence, look)
		return
	}
	ui.Spans([]ui.Span{d.codeSpan(strings.TrimSpace(code), look.size, 4)}).Style(s.FontSize(look.size), s.TextColor(look.color), s.MinWidth(0), d.place())
}
