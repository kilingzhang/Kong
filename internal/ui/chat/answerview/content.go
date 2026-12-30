package answerview

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
)

// textLook is how a run of text is set.
type textLook struct {
	size       float32
	weight     int
	color      ui.Color
	lineHeight float32
	align      ui.Align
	lines      int
}

// mdLook keys Markdown options derived for one look.
type mdLook struct {
	size  float32
	color ui.Color
}

// codeFont is the font of code in the conversation.
func (v View) codeFont() string {
	if v.MdOpts != nil && v.MdOpts.Theme != nil && v.MdOpts.Theme.CodeFont != "" {
		return v.MdOpts.Theme.CodeFont
	}
	return kit.SystemCodeFont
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

func drawText(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	look := textVariant(v, n.String("variant"))
	if n.Bool("muted") {
		look.color = v.Tones.Secondary
	}
	if tone := n.String("tone"); tone != "" && tone != "neutral" {
		look.color = toneColor(v.T, v.P, tone)
	}
	if n.Bool("bold") {
		look.weight = 600
	}
	look.align = v.align
	switch n.String("align") {
	case "center":
		look.align = ui.Center
	case "end", "right":
		look.align = ui.End
	}
	if lines, ok := n.Number("lines"); ok && lines >= 1 {
		look.lines = int(lines)
	}
	body := strings.TrimSpace(inlineMarkdown(n))
	if body == "" {
		return
	}
	drawInline(c, v, keys.el("-text"), body, look)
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

// drawTextRun draws text a block left bare among components.
func drawTextRun(c *ui.Context, v View, keys blockKeys, text string) {
	if text = strings.TrimSpace(text); text != "" {
		drawInline(c, v, keys.el("-run"), text, textVariant(v, ""))
	}
}

// drawInline draws text as inline Markdown: bold, italic, code and struck
// text as spans; links, lists, quotes and the like through the
// conversation's Markdown, set in the same look.
func drawInline(c *ui.Context, v View, key, text string, look textLook) {
	if spans, ok := inlineSpans(v, text, look); ok {
		el := ui.RichText(c.Key(key), spans...).MinWidth(0).LineHeight(look.lineHeight).TextAlign(look.align)
		if v.inRow {
			// Beside others in a row, text takes its own width and wraps
			// when the row runs short.
			el.Shrink(1)
		} else {
			el.FillWidth()
		}
		if look.lines > 0 {
			el.MaxLines(look.lines).Ellipsis("…")
		}
		return
	}
	opts := v.markdownFor(look)
	ui.Column(c.Key(key)).FillWidth().MinWidth(0).Children(func() {
		if opts == nil {
			ui.Text(c, text).FontSize(look.size).TextColor(look.color).LineHeight(look.lineHeight)
			return
		}
		workbench.RenderMarkdown(c, text, opts, false)
	})
}

// markdownFor returns the conversation's Markdown options set in look,
// derived once per look.
func (v View) markdownFor(look textLook) *markdown.Options {
	base := v.MdOpts
	if base == nil {
		return nil
	}
	key := mdLook{size: look.size, color: look.color}
	s := v.State
	s.mu.Lock()
	defer s.mu.Unlock()
	if o := s.md[key]; o != nil {
		return o
	}
	var th markdown.Theme
	if base.Theme != nil {
		th = *base.Theme
	} else {
		th = *markdown.DefaultTheme(v.T)
	}
	th.FontSize = look.size
	th.Text = look.color
	o := &markdown.Options{
		Theme: &th, Extensions: base.Extensions, LinkMenu: base.LinkMenu, OnLink: base.OnLink,
		LinkColor: base.LinkColor, Resolve: base.Resolve, CodeLink: base.CodeLink,
		FindLinks: base.FindLinks, TextLink: base.TextLink,
		ColorLiterals: base.ColorLiterals, RichTokens: base.RichTokens, Preview: base.Preview,
		LoadImage: base.LoadImage, CodeBlock: base.CodeBlock, WrapCode: base.WrapCode,
		Math: base.Math, InlineMath: base.InlineMath, ShareSelection: base.ShareSelection,
	}
	if s.md == nil {
		s.md = make(map[mdLook]*markdown.Options)
	}
	s.md[key] = o
	return o
}

// inlineSpans reads text's bold, italic, code and struck runs into spans.
// It reports false for text that needs Markdown proper: a link, or a
// block such as a list or a quote.
func inlineSpans(v View, text string, look textLook) ([]ui.Span, bool) {
	if strings.Contains(text, "](") || strings.Contains(text, "<http") || hasBlockSyntax(text) {
		return nil, false
	}
	weight := look.weight
	if weight == 0 {
		weight = kit.WeightRegular
	}
	var spans []ui.Span
	var bold, italic, strike bool
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		sp := ui.Span{Text: b.String(), Size: look.size, Weight: weight, Color: look.color, Italic: italic, Strikethrough: strike}
		if bold {
			sp.Weight = max(weight, 650)
		}
		spans = append(spans, sp)
		b.Reset()
	}
	for i := 0; i < len(text); {
		switch {
		case text[i] == '\\' && i+1 < len(text) && strings.IndexByte("*_`~\\", text[i+1]) >= 0:
			b.WriteByte(text[i+1])
			i += 2
		case strings.HasPrefix(text[i:], "**") || strings.HasPrefix(text[i:], "__"):
			if closes(text, i+2, text[i:i+2]) || bold || v.Streaming {
				flush()
				bold = !bold
				i += 2
				continue
			}
			b.WriteString(text[i : i+2])
			i += 2
		case strings.HasPrefix(text[i:], "~~"):
			if closes(text, i+2, "~~") || strike || v.Streaming {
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
			spans = append(spans, ui.Span{
				Text: text[i+1 : i+1+end], Font: v.codeFont(), Size: look.size * 0.92, Weight: kit.WeightRegular,
				Color: look.color, Background: v.P.Text.Alpha(0.07), Radius: 4, PaddingX: 3,
			})
			i += end + 2
		default:
			b.WriteByte(text[i])
			i++
		}
	}
	flush()
	return spans, true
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

func drawBadge(c *ui.Context, v View, keys blockKeys, text, tone string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	fg, bg := v.Tones.Secondary, v.P.Text.Alpha(0.07)
	if t := normalizeTone(tone); t != "neutral" {
		fg = toneColor(v.T, v.P, t)
		bg = fg.Alpha(0.12)
	}
	v.inline(ui.Box(c.Key(keys.el("-badge")))).Padding(1, 7).Radius(5).Background(bg).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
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

func drawAvatar(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	// Avatars grow with the text, by half as much.
	size := sizeOf(n, "size", 24, 32, 44) * (1 + (max(1, v.Scale)-1)/2)
	name := strings.TrimSpace(n.String("name"))
	if name == "" {
		name = strings.TrimSpace(n.TextContent())
	}
	if src := strings.TrimSpace(n.String("src")); src != "" {
		// Its initials stand in until it comes, and when it does not.
		if pic := v.picture(c, src, avatarSide); pic.src != nil {
			v.inline(pic.draw(c.Key(keys.el("-avatar")))).Size(size, size).Radius(size / 2).Shrink(0).Label(name)
			return
		}
	}
	v.inline(ui.Avatar(c.Key(keys.el("-avatar")), name, nil)).Size(size, size).FontSize(size / 2).Shrink(0)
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

func drawIcon(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	icon, ok := icons[strings.ToLower(strings.TrimSpace(n.String("name")))]
	if !ok {
		return
	}
	col := v.Tones.Secondary
	if tone := normalizeTone(n.String("tone")); tone != "neutral" {
		col = toneColor(v.T, v.P, tone)
	}
	size := sizeOf(n, "size", 13, kit.UIIconSize, 22)
	v.inline(ui.Box(c.Key(keys.el("-icon")))).Shrink(0).Center().Children(func() {
		icon.DrawView(c, size, col, icon.Weight, true)
	})
}

func drawImage(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	src := strings.TrimSpace(n.String("src"))
	alt := strings.TrimSpace(n.String("alt"))
	if src == "" {
		// Nothing to show yet, as while the block streams in.
		return
	}
	width := v.Width
	if w, ok := n.Number("width"); ok && w > 0 {
		width = min(width, float32(w))
	}
	ratio := float32(0)
	if r := n.String("ratio"); r != "" {
		var a, b float32
		if _, err := fmt.Sscanf(r, "%f/%f", &a, &b); err == nil && a > 0 && b > 0 {
			ratio = a / b
		} else if f, ok := n.Number("ratio"); ok && f > 0 {
			ratio = float32(f)
		}
	}
	pic := v.picture(c, src, 0)
	if ratio == 0 {
		ratio = 16.0 / 10
		if pic.src != nil {
			if w, h := ui.ImageSize(pic.src); w > 0 && h > 0 {
				ratio = w / h
			}
		}
	}
	key := c.Key(keys.el("-img"))
	var box ui.Element
	if pic.err != nil {
		// The whole place of a failed picture asks for it again.
		box = ui.ButtonBase(key).Label(strings.TrimPrefix(alt+". ", ". ") + kit.ImageFailureUnreadable.Text(v.Tx) + ". " + v.Tx.AgentRetryAction())
		box.OnClick(func() {
			v.State.retryPicture(src)
			v.Host.Invalidate()
		})
	} else {
		box = ui.Box(key).Label(alt)
	}
	fill := v.P.Text.Alpha(0.05)
	if pic.err != nil && (box.Hovered() || box.Pressed()) {
		fill = v.P.Text.Alpha(0.08)
	}
	box.Width(width).MaxWidthPercent(100).AspectRatio(ratio).Radius(10).Clip().Background(fill).Center()
	box.Children(func() {
		switch {
		case pic.src != nil:
			pic.draw(c).FillWidth().FillHeight()
		case pic.err != nil:
			drawFailedPicture(c, v, alt, width, width/ratio)
		default:
			drawComingPicture(c, v, alt, width, width/ratio)
		}
	})
}

// A picture's place smaller than this has no room for words.
const (
	pictureWordsWidth  = 160
	pictureWordsHeight = 110
)

// drawComingPicture fills the place of a picture on its way.
func drawComingPicture(c *ui.Context, v View, alt string, w, h float32) {
	ui.Column(c).Gap(8).Padding(8).MaxWidthPercent(100).AlignItems(ui.Center).Children(func() {
		kit.RenderPixelOrbitSpinner(c, 16, v.T.Dark, v.P, v.Host.MotionDisabled(c))
		if alt != "" && w >= pictureWordsWidth && h >= pictureWordsHeight {
			ui.Text(c, alt).FontSize(v.fs(kit.FontLabel)).TextColor(v.Tones.Tertiary).TextAlign(ui.Center).MaxLines(2)
		}
	})
}

// drawFailedPicture says which picture did not load, and that a press asks
// for it again.
func drawFailedPicture(c *ui.Context, v View, alt string, w, h float32) {
	if w < pictureWordsWidth || h < pictureWordsHeight {
		kit.RefreshIcon.StandardView(c, v.Tones.Secondary)
		return
	}
	ui.Column(c).Gap(4).Padding(8).MaxWidthPercent(100).AlignItems(ui.Center).Children(func() {
		if alt != "" {
			ui.Text(c, alt).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(v.P.Text).TextAlign(ui.Center).MaxLines(2)
		}
		ui.Text(c, kit.ImageFailureUnreadable.Text(v.Tx)).FontSize(v.fs(kit.FontCaption)).TextColor(v.Tones.Secondary).TextAlign(ui.Center)
		ui.Row(c).Margin(6, 0, 0, 0).Padding(5, 11).Radius(6).Gap(6).Center().
			Background(v.P.SurfaceRaised).Border(0.5, v.P.BorderStrong).Children(func() {
			kit.RefreshIcon.StandardView(c, v.P.Text)
			ui.Text(c, v.Tx.AgentRetryAction()).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(v.P.Text).SingleLine()
		})
	})
}

func drawLink(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	href := strings.TrimSpace(n.String("href"))
	label := strings.TrimSpace(n.TextContent())
	if href == "" || !workbench.Leads(href, v.MdOpts) {
		drawInline(c, v, keys.el("-link"), label, textVariant(v, ""))
		return
	}
	if label == "" {
		label = href
	}
	btn := v.inline(ui.ButtonBase(c.Key(keys.el("-link")))).Row().Label(label).Shrink(1).MinWidth(0).Role(ui.RoleLink)
	var tip func(ui.Element)
	if v.MdOpts != nil && v.MdOpts.Preview != nil {
		tip = v.MdOpts.Preview(c, href)
	}
	if tip != nil {
		ui.TooltipBase(c, btn, tip)
	} else {
		btn.Tooltip(href)
	}
	btn.Children(func() {
		t := ui.Text(c, label).FontSize(v.fs(kit.FontBody)).TextColor(v.P.Accent)
		if btn.Hovered() {
			t.Underline()
		}
	})
	btn.OnClick(func() {
		if v.MdOpts != nil && v.MdOpts.OnLink != nil {
			v.MdOpts.OnLink(href)
			return
		}
		c.Services().OpenURL(href)
	})
}

func drawCode(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	code := n.TextContent()
	if n.Bool("block") || strings.Contains(strings.TrimSpace(code), "\n") {
		fence := "```"
		for strings.Contains(code, fence) {
			fence += "`"
		}
		drawInline(c, v, keys.el("-code"), fence+n.String("lang")+"\n"+strings.Trim(code, "\n")+"\n"+fence, textVariant(v, ""))
		return
	}
	look := textVariant(v, "")
	v.inline(ui.RichText(c.Key(keys.el("-code")), ui.Span{
		Text: strings.TrimSpace(code), Font: v.codeFont(), Size: look.size * 0.92, Color: look.color,
		Background: v.P.Text.Alpha(0.07), Radius: 4, PaddingX: 4,
	})).MinWidth(0)
}
