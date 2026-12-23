package chat

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/citation"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AgentMarkdownRenderOpts describes one agent-generated Markdown surface.
// Callers choose a prose style and, for collapsed rows, a line bound. All
// paths resolve through AgentMarkdownOptions so links, code, tables, and
// citations behave the same way as in the main transcript.
type AgentMarkdownRenderOpts struct {
	T            *ui.Theme
	Pv           *PaneView
	BlockID      string
	ProjectRoot  string
	Tx           locales.Messages
	Source       string
	Style        AgentMarkdownStyle
	MarkdownOpts *markdown.Options
	Tone         ui.Color
	ToneOverride bool
	MaxLines     int
	Streaming    bool
	// Title renders a single-line agent title with the caller's type scale.
	// The title still goes through the transcript Markdown pipeline, but as a
	// heading so plain text keeps its weight and inline syntax renders.
	Title      bool
	FontSize   float32
	FontWeight int
}

// RenderAgentMarkdown renders agent-generated content through the shared
// transcript Markdown pipeline. A one-line bound switches to excerpt
// typography and trims the source before parsing so large results stay
// inexpensive to preview.
func (a *Controller) RenderAgentMarkdown(c *ui.Context, args AgentMarkdownRenderOpts) ui.Element {
	src := strings.TrimSpace(args.Source)
	if src == "" {
		return ui.Element{}
	}
	src = citation.ReadableLinks(src)
	if args.Title {
		args.Source = src
		return a.renderAgentTitleMarkdown(c, args)
	}
	t := args.T
	if t == nil && c != nil {
		t = c.Theme()
	}
	if t == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(src), 0)).
			FontSize(kit.FontLabel).TextColor(args.Tone).FillWidth().MinWidth(0)
	}
	projectRoot := args.ProjectRoot
	if projectRoot == "" && args.BlockID != "" {
		projectRoot = a.agentBlockProjectRoot(args.BlockID, "")
	}
	style := args.Style
	if args.MaxLines == 1 {
		style = agentMarkdownExcerptStyle
	}
	pv := args.Pv
	if style == agentMarkdownExcerptStyle {
		pv = nil
	}
	opts := args.MarkdownOpts
	if opts == nil {
		if style == agentMarkdownCardStyle {
			p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
			tones := a.Host.AgentChatTones(t, p)
			opts = a.AgentCardMarkdownOptions(c, AgentMarkdownOptsArgs{
				T: t, P: p, Tones: tones, Ct: a.Host.AgentCardColors(t, p, tones),
				Pv: pv, BlockID: args.BlockID, ProjectRoot: projectRoot, Tx: args.Tx,
			})
		} else {
			opts = a.AgentMarkdownOptions(c, t, pv, args.BlockID, projectRoot, args.Tx, style)
		}
	}
	el := toolcards.RenderAgentMarkdownElement(c, toolcards.AgentMarkdownElementOpts{
		Source:       src,
		Opts:         opts,
		Tone:         args.Tone,
		ToneOverride: args.ToneOverride,
		MaxLines:     args.MaxLines,
		Streaming:    args.Streaming,
	})
	if args.MaxLines == 1 {
		// A one-line preview labels a row, pill, or button that owns the
		// interaction; the text must not take the pointer from it.
		el = el.IgnoreInput(true)
	}
	return el
}

func (a *Controller) renderAgentTitleMarkdown(c *ui.Context, args AgentMarkdownRenderOpts) ui.Element {
	src := normalizeAgentTitleMarkdownSource(args.Source)
	if src == "" {
		return ui.Element{}
	}
	fontSize := args.FontSize
	if fontSize <= 0 {
		fontSize = kit.FontBody
	}
	fontWeight := args.FontWeight
	if fontWeight <= 0 {
		fontWeight = kit.WeightStrong
	}
	maxLines := args.MaxLines
	if maxLines <= 0 {
		maxLines = 1
	}
	t := args.T
	if t == nil && c != nil {
		t = c.Theme()
	}
	if t == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(src), 0)).
			FontSize(fontSize).FontWeight(fontWeight).TextColor(args.Tone).
			MaxLines(maxLines).Ellipsis("…").MinWidth(0)
	}
	if maxLines == 1 && args.MarkdownOpts == nil {
		// Lists draw every title each frame. One line of rich text needs only
		// the theme, so the full options, whose links and tokens a one-line
		// title never uses, are resolved only for a title that needs more.
		if el, ok := toolcards.RenderSingleLineMarkdown(c, "# "+src, a.agentTitleTheme(t, fontSize, fontWeight, args.Tone), true); ok {
			return el.IgnoreInput(true)
		}
	}
	projectRoot := args.ProjectRoot
	if projectRoot == "" && args.BlockID != "" {
		projectRoot = a.agentBlockProjectRoot(args.BlockID, "")
	}
	opts := args.MarkdownOpts
	if opts == nil {
		opts = a.AgentMarkdownOptions(c, t, nil, args.BlockID, projectRoot, args.Tx, agentMarkdownExcerptStyle)
	}
	opts = toolcards.CloneMarkdownOptions(opts)
	if opts == nil || opts.Theme == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(src), 0)).
			FontSize(fontSize).FontWeight(fontWeight).TextColor(args.Tone).
			MaxLines(maxLines).Ellipsis("…").MinWidth(0)
	}
	theme := *opts.Theme
	applyAgentTitleTheme(&theme, fontSize, fontWeight, args.Tone)
	opts.Theme = &theme
	el := toolcards.RenderAgentMarkdownElement(c, toolcards.AgentMarkdownElementOpts{
		Source:       "# " + src,
		Opts:         opts,
		Tone:         args.Tone,
		ToneOverride: true,
		MaxLines:     maxLines,
		Streaming:    true,
	})
	if maxLines == 1 {
		el = el.IgnoreInput(true)
	}
	return el
}

// applyAgentTitleTheme sets theme to draw a title as its first heading: at
// the title's size and weight, in tone, with no gaps or rule around it.
func applyAgentTitleTheme(theme *markdown.Theme, fontSize float32, fontWeight int, tone ui.Color) {
	theme.FontSize = fontSize
	theme.LineHeight = max(1.22, theme.LineHeight)
	theme.BlockSpacing = 0.01
	theme.ItemSpacing = 0.01
	h := &theme.Headings[0]
	h.Size = 1
	h.Weight = fontWeight
	h.Color = tone
	h.Top = 0.01
	h.Bottom = 0.01
	h.Rule = false
}

// agentTitleThemeKey is what a one-line title theme is built from.
type agentTitleThemeKey struct {
	look       AgentMdOptsKey
	fontSize   float32
	fontWeight int
	tone       ui.Color
}

// maxAgentTitleThemes bounds the title themes kept: a few sizes and tones per
// look. The cache starts over when full.
const maxAgentTitleThemes = 64

// agentTitleTheme returns the theme a one-line title draws with: the excerpt
// theme set for the title, with tone applied as RenderAgentMarkdownElement
// applies a tone override. Lists draw every title each frame, so the theme is
// built once per look, size, weight, and tone, and is shared read-only.
func (a *Controller) agentTitleTheme(t *ui.Theme, fontSize float32, fontWeight int, tone ui.Color) *markdown.Theme {
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.Host.AgentChatTones(t, p)
	key := agentTitleThemeKey{
		look:       a.agentMarkdownLookKey(t.Dark, p, tones, true),
		fontSize:   fontSize,
		fontWeight: fontWeight,
		tone:       tone,
	}
	a.titleThemeMu.Lock()
	defer a.titleThemeMu.Unlock()
	if th, ok := a.titleThemes[key]; ok {
		return th
	}
	th := agentMarkdownTheme(key.look, p, tones, true, false)
	applyAgentTitleTheme(th, fontSize, fontWeight, tone)
	if tone.A != 0 {
		toolcards.ApplyMarkdownTone(th, tone)
	}
	if a.titleThemes == nil || len(a.titleThemes) >= maxAgentTitleThemes {
		a.titleThemes = make(map[agentTitleThemeKey]*markdown.Theme, 8)
	}
	a.titleThemes[key] = th
	return th
}

// normalizeAgentTitleMarkdownSource keeps a title on one line and removes
// leading block markers that would otherwise appear literally inside the
// heading used to preserve the title's weight. Inline emphasis, code, and
// links stay intact for the Markdown renderer.
func normalizeAgentTitleMarkdownSource(raw string) string {
	title := AgentSessionTitleText(raw)
	if agentTitleIsNormalized(title) {
		return title
	}
	return joinAgentTitleLines(title)
}

func joinAgentTitleLines(title string) string {
	lines := strings.Split(strings.ReplaceAll(title, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		line = stripAgentTitleBlockPrefix(strings.TrimSpace(line))
		if line != "" {
			parts = append(parts, strings.Join(strings.Fields(line), " "))
		}
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

// agentTitleIsNormalized reports whether joinAgentTitleLines would return
// title unchanged: one line of single spaces, no surrounding
// space, and no leading block marker. Titles are drawn every frame, and most
// are already in that form.
func agentTitleIsNormalized(title string) bool {
	return agentproto.SingleSpaced(title) && stripAgentTitleBlockPrefix(title) == title
}

func stripAgentTitleBlockPrefix(src string) string {
	for {
		before := src
		if strings.HasPrefix(src, "> ") {
			src = strings.TrimSpace(src[2:])
		}
		if strings.HasPrefix(src, "#") {
			i := 0
			for i < len(src) && src[i] == '#' {
				i++
			}
			if i < len(src) && src[i] == ' ' {
				src = strings.TrimSpace(src[i:])
			}
		}
		if strings.HasPrefix(src, "- ") || strings.HasPrefix(src, "* ") || strings.HasPrefix(src, "+ ") {
			src = strings.TrimSpace(src[2:])
		}
		i := 0
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
		if i > 0 && i+1 < len(src) && (src[i] == '.' || src[i] == ')') && src[i+1] == ' ' {
			src = strings.TrimSpace(src[i+2:])
		}
		if src == before {
			break
		}
	}
	return strings.TrimSpace(src)
}

// renderAgentSummaryMarkdown renders agent-generated summary text with the
// same Markdown renderer and prose options as assistant replies in the main
// transcript.
func (a *Controller) renderAgentSummaryMarkdown(
	c *ui.Context,
	t *ui.Theme,
	pv *PaneView,
	blockID, projectRoot string,
	tx locales.Messages,
	src string,
) ui.Element {
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: t, Pv: pv, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
		Source: src, Style: AgentMarkdownChatStyle,
	})
}

// renderAgentSummaryPreviewMarkdown renders a bounded one-line Markdown
// preview for a collapsed summary, so inline emphasis and code spans read as
// they do in the transcript instead of exposing their source markers.
func (a *Controller) renderAgentSummaryPreviewMarkdown(
	c *ui.Context,
	t *ui.Theme,
	blockID, projectRoot string,
	tx locales.Messages,
	src string,
	tone ui.Color,
) ui.Element {
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		T: t, BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
		Source: src, Style: agentMarkdownExcerptStyle, Tone: tone, MaxLines: 1,
	})
}

// renderAgentLabelMarkdown renders agent-authored text as one bounded line for
// pills, chips, and card headers. The element keeps its intrinsic width so
// adjacent metadata stays in place; callers cap long labels with MaxWidth.
func (a *Controller) renderAgentLabelMarkdown(
	c *ui.Context,
	blockID, projectRoot string,
	tx locales.Messages,
	src string,
	tone ui.Color,
) ui.Element {
	return a.RenderAgentMarkdown(c, AgentMarkdownRenderOpts{
		BlockID: blockID, ProjectRoot: projectRoot, Tx: tx,
		Source: src, Style: AgentMarkdownPreviewStyle, Tone: tone,
		ToneOverride: true, MaxLines: 1,
	})
}

func cleanAgentLabel(source string) string {
	return strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(source), 0))
}
