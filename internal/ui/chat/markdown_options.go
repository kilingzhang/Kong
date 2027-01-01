package chat

import (
	"net/url"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/genui/answerui"
	"kong/internal/pathfmt"
	"kong/internal/streamreveal"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// textPlace says where a text stands.
type textPlace struct {
	// Pv is the pane of a chat's own text, which shows pictures and leads to the
	// places it cites, and nil for any other.
	Pv    *PaneView
	Block string
	// Root is the folder its files are in, that of the block's project if empty.
	Root string
	// Item is the message that the text is, if it is one. What an answer draws
	// with a program goes on where it was when the message comes back into view.
	Item string
}

type AgentMarkdownStyle uint8

const (
	AgentMarkdownChatStyle AgentMarkdownStyle = iota
	agentMarkdownExcerptStyle
	agentMarkdownUserStyle
	agentMarkdownCardStyle
)

// AgentMarkdownPreviewStyle selects the compact excerpt typography used by
// collapsed summaries and one-line agent-content previews.
const AgentMarkdownPreviewStyle = agentMarkdownExcerptStyle

// AgentMarkdownUserStyle selects the user-message Markdown variant. It keeps
// the composer's text readable without offering agent-only code actions.
const AgentMarkdownUserStyle = agentMarkdownUserStyle

// AgentMarkdownCardStyle selects the compact tool-card Markdown variant for
// secondary prose inside cards, popovers, and approval surfaces.
const AgentMarkdownCardStyle = agentMarkdownCardStyle

// AgentMarkdownOptions is how a text in a style reads and what its links do. Pv
// is the pane of a chat's own text, and nil for any other.
func (a *Controller) AgentMarkdownOptions(pv *PaneView, blockID, projectRoot string, style AgentMarkdownStyle) *markdown.Options {
	return a.lookHere().markdown(textPlace{Pv: pv, Block: blockID, Root: projectRoot}, style)
}

func (l look) markdown(at textPlace, style AgentMarkdownStyle) *markdown.Options {
	switch style {
	case agentMarkdownExcerptStyle:
		return l.excerptMarkdown(at)
	case agentMarkdownUserStyle:
		return l.userMarkdown(at, live.Just(sentWords{}))
	case agentMarkdownCardStyle:
		return l.cardMarkdown(at)
	}
	return l.answerMarkdown(at)
}

// answerMarkdown is how the answer of an agent reads.
func (l look) answerMarkdown(at textPlace) *markdown.Options {
	opts := &markdown.Options{ShareSelection: true, WrapCode: l.narrow(), Theme: l.answerTheme()}
	l.links(opts, at, textLinks{ownWords: true})
	l.Host.Markdown().ConfigureCodeBlock(opts, at.Block)
	opts.Code = map[string]func(*markdown.CodeBlockView){
		"mermaid": func(b *markdown.CodeBlockView) { l.Host.RenderMermaidBlock(l.P, b) },
		answerui.Language: func(b *markdown.CodeBlockView) {
			l.answerProgram(at, opts, b)
		},
	}
	return opts
}

// userMarkdown is how the user's own message reads, with chips for the commands,
// skills and files it names. It shows code as written: no Run button and no
// diagram editor in a bubble.
func (l look) userMarkdown(at textPlace, words func() sentWords) *markdown.Options {
	opts := &markdown.Options{ShareSelection: true, WrapCode: true, Theme: l.answerTheme()}
	l.links(opts, at, textLinks{named: l.sentNames(at, words)})
	l.Host.Markdown().ConfigureStaticCodeBlock(opts)
	return opts
}

// excerptMarkdown is how a few lines of a text read within another control. The
// words have no selection of their own, which would take the clicks meant for it.
func (l look) excerptMarkdown(at textPlace) *markdown.Options {
	opts := &markdown.Options{ShareSelection: true, WrapCode: true, Theme: l.excerptTheme()}
	at.Pv = nil
	l.links(opts, at, textLinks{excerpt: true})
	return opts
}

// traceMarkdown is how the steps an agent took read.
func (l look) traceMarkdown(at textPlace) *markdown.Options {
	opts := &markdown.Options{ShareSelection: true, WrapCode: l.narrow(), Theme: l.traceTheme()}
	l.links(opts, at, textLinks{ownWords: true})
	l.Host.Markdown().ConfigureCodeBlock(opts, at.Block)
	return opts
}

// noteMarkdown is how the notes an agent leaves as it works read: as its answer
// in every size, in the quieter colors of the trace. A text that comes in may
// turn out to be either, and is not to move when it does.
func (l look) noteMarkdown(at textPlace) *markdown.Options {
	quiet, opts := l.traceTheme(), &markdown.Options{}
	streamreveal.CopyMarkdownOptions(opts, l.answerMarkdown(at))
	th := *opts.Theme
	th.Text, th.Strong, th.Muted, th.Link, th.Code = quiet.Text, quiet.Strong, quiet.Muted, quiet.Link, quiet.Code
	th.CodeBackground, th.QuoteBar, th.QuoteText = quiet.CodeBackground, quiet.QuoteBar, quiet.QuoteText
	for i := range th.Headings {
		th.Headings[i].Color = quiet.Strong
	}
	opts.Theme = &th
	return opts
}

// cardMarkdown is how prose within a card reads.
func (l look) cardMarkdown(at textPlace) *markdown.Options {
	opts := &markdown.Options{ShareSelection: true, WrapCode: true, Theme: l.cardTheme()}
	l.links(opts, at, textLinks{})
	l.Host.Markdown().ConfigureCodeBlock(opts, at.Block)
	return opts
}

// narrow reports whether text stands on a phone's page.
func (l look) narrow() bool { return kit.IsPhoneWorkspace() }

// proseTheme is the look of prose in every size an answer and an excerpt share.
func (l look) proseTheme(size, lineHeight float32) *markdown.Theme {
	dark, p, tones := l.T.Dark, l.P, l.Tones
	return &markdown.Theme{
		Font:                l.Host.UIFontFamily(),
		CodeFont:            l.Host.MonoFontFamily(),
		FontSize:            size,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.25, lineHeight-0.07),
		CodeSize:            0.87,
		Text:                p.Text,
		Strong:              p.Text,
		StrongWeight:        kit.WeightStrong,
		Muted:               tones.Secondary,
		Link:                p.Accent.Mix(p.Text, 0.12),
		LinkWeight:          kit.WeightMedium,
		Code:                p.Text.Alpha(0.88),
		CodeBackground:      p.Text.Alpha(kit.MapBoolFloat(dark, 0.095, 0.052)),
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		ListIndent:          1.48,
		Rule:                p.Text.Alpha(kit.MapBoolFloat(dark, 0.12, 0.10)),
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.30, Weight: kit.WeightStrong, Color: p.Text, Top: 1.25, Bottom: 0.42},
			{Size: 1.18, Weight: kit.WeightStrong, Color: p.Text, Top: 1.15, Bottom: 0.38},
			{Size: 1.08, Weight: kit.WeightStrong, Color: p.Text, Top: 1.00, Bottom: 0.32},
			{Size: 1.02, Weight: kit.WeightStrong, Color: p.Text, Top: 0.80, Bottom: 0.24},
			{Size: 0.98, Weight: kit.WeightMedium, Color: p.Text, Top: 0.64, Bottom: 0.20},
			{Size: 0.94, Weight: kit.WeightMedium, Color: tones.Secondary, Top: 0.54, Bottom: 0.18},
		},
	}
}

func (l look) answerTheme() *markdown.Theme {
	th := l.proseTheme(l.Host.ContentFontSize(), l.Host.ProseLineHeight())
	kit.ApplyMarkdownReadingTheme(th, kit.MarkdownAnswer, l.T.Dark, l.narrow(), l.P.Text, l.Tones.CardBorder)
	if l.narrow() {
		th.CodeSize = 0.86
	}
	return th
}

// excerptTheme keeps the few lines of an excerpt close.
func (l look) excerptTheme() *markdown.Theme {
	th := l.proseTheme(l.Host.ScaledDocFont(kit.FontCaption), max(1.25, l.Host.ProseLineHeight()-0.18))
	kit.ApplyMarkdownTableTheme(th, l.T.Dark, l.P.Text, l.Tones.CardBorder, false, true)
	th.BlockSpacing = 0.3
	th.ItemSpacing = 0.14
	for i := range th.Headings {
		th.Headings[i].Top *= 0.5
		th.Headings[i].Bottom *= 0.7
	}
	kit.HeadingLines(th)
	return th
}

// traceTheme is a step quieter than the final answer, but still reads clearly:
// body text leans toward the main text color, inline code gets a tint that
// differs from the card behind it, and headings are visibly larger so a section
// title is not mistaken for another body line.
func (l look) traceTheme() *markdown.Theme {
	dark, p, tones, prose := l.T.Dark, l.P, l.Tones, l.Host.ProseLineHeight()
	th := &markdown.Theme{
		Font:                l.Host.UIFontFamily(),
		CodeFont:            l.Host.MonoFontFamily(),
		FontSize:            l.Host.ScaledDocFont(kit.FontBody),
		LineHeight:          max(1.5, prose-0.04),
		CodeLineHeight:      max(1.28, prose-0.12),
		CodeSize:            0.92,
		Text:                tones.Secondary.Mix(p.Text, 0.38),
		Strong:              p.Text.Mix(tones.Secondary, 0.08),
		StrongWeight:        kit.WeightStrong,
		Muted:               tones.Tertiary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.86),
		CodeBackground:      p.Text.Alpha(kit.MapBoolFloat(dark, 0.095, 0.055)),
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		QuoteBar:            tones.Rail,
		QuoteText:           tones.Secondary,
	}
	kit.ApplyMarkdownReadingTheme(th, kit.MarkdownNotes, dark, l.narrow(), p.Text, tones.CardBorder)
	return th
}

func (l look) cardTheme() *markdown.Theme {
	p, tones, card, prose := l.P, l.Tones, l.cards(), l.Host.ProseLineHeight()
	th := &markdown.Theme{
		Font:                l.Host.UIFontFamily(),
		FontSize:            l.Host.ScaledDocFont(kit.FontLabel),
		CodeFont:            l.Host.MonoFontFamily(),
		LineHeight:          max(1.25, prose-0.08),
		CodeLineHeight:      max(1.20, prose-0.16),
		CodeSize:            0.90,
		Text:                p.Text.Alpha(0.88),
		Strong:              p.Text,
		StrongWeight:        kit.WeightStrong,
		Muted:               tones.Secondary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.92),
		CodeBackground:      card.BadgeBg,
		CodeBlockBackground: card.SubHeaderBg,
		CodeBlockBorder:     card.Sep,
		CodeBlockRadius:     6,
		CodeBlockPadding:    0.55,
		BlockSpacing:        0.38,
		ItemSpacing:         0.14,
		ListIndent:          1.30,
		Rule:                card.Sep,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		TableBorder:         card.Sep,
		TableHeader:         card.HeaderBg,
		TableStripe:         card.FooterBg,
		TableCellPadding:    [2]float32{0.62, 0.42},
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.16, Weight: kit.WeightStrong, Color: p.Text, Top: 0.48, Bottom: 0.20},
			{Size: 1.10, Weight: kit.WeightStrong, Color: p.Text, Top: 0.44, Bottom: 0.18},
			{Size: 1.05, Weight: kit.WeightStrong, Color: p.Text, Top: 0.38, Bottom: 0.14},
			{Size: 1.00, Weight: kit.WeightStrong, Color: p.Text, Top: 0.32, Bottom: 0.12},
			{Size: 0.97, Weight: kit.WeightMedium, Color: p.Text, Top: 0.28, Bottom: 0.10},
			{Size: 0.94, Weight: kit.WeightMedium, Color: tones.Secondary, Top: 0.28, Bottom: 0.10},
		},
	}
	if l.narrow() {
		th.TableCellPadding = [2]float32{0.46, 0.38}
		th.TableMaxColumn = 8.8
	}
	kit.HeadingLines(th)
	return th
}

// textLinks says what the links of a text may be.
type textLinks struct {
	// excerpt is a text within another control: nothing in its prose is a link.
	excerpt bool
	// ownWords says that the user's agent wrote the text, which may then show
	// pictures and videos from the web.
	ownWords bool
	// named is what the text names with chips.
	named *sentNames
}

// links has the links of a text open what they name, and finds more of them in
// its words. Opts has its Theme already.
func (l look) links(opts *markdown.Options, at textPlace, of textLinks) {
	a, pv, blockID, dark, p := l.Controller, at.Pv, at.Block, l.T.Dark, l.P
	where := a.linksOf(blockID, at.Root)
	// The computer and the folder are those as the link is pressed.
	server := func() string {
		files, _ := a.blockServers(blockID)
		sid := pathfmt.NormalizeServerID(files)
		if sid == gateway.LocalServerID && files == "" {
			sid = a.FilesServerID(blockID)
		}
		return sid
	}
	target := func(dest string) (kit.FilePreviewTarget, bool) {
		now := ui.Untrack(where)
		return kit.ParseHostFilePreviewTarget(dest, now.root, now.remote)
	}
	opts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		if isSentName(dest) {
			return markdown.InlineObject{}, false
		}
		return kit.MarkdownFileLinkIcon(dest, where().root, size, dark, p)
	}
	opts.LinkColor = func(dest string) (s.Color, bool) {
		// Code that became a link has no icon, so only the link color tells.
		if strings.HasPrefix(dest, "file:") || isSentName(dest) {
			return s.Color{}, false
		}
		return kit.MarkdownFileLinkColor(dest, where().root, dark, p)
	}
	opts.OnLink = func(dest string) bool {
		if dest == "" {
			return true
		}
		if cit, ok := citpkg.ParseHref(dest); ok && pv != nil {
			a.agentRevealCitation(a.Host.EnsureLayout().Blocks[blockID], pv, cit, nil)
			return true
		}
		if kit.OpensOutside(ui.Current().Modifiers()) && a.openLinkOutside(blockID, server(), dest, target) {
			return true
		}
		if file, ok := target(dest); ok {
			a.Host.OpenFilePreviewFromBlock(blockID, ui.Untrack(where).root, file)
			return true
		}
		a.openMarkdownLink(blockID, server(), dest)
		return true
	}
	opts.CodeLink = func(code string) (string, bool) { return a.textLink(where().linkPlace, code) }
	opts.Preview = a.linkTip
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		if kit.ControlClick(ui.Current().Modifiers()) && a.openLinkOutside(blockID, server(), dest, target) {
			m.Nothing()
			return
		}
		if task, ok := a.Host.TaskAt(dest); ok {
			m.Item(l.Tx.IssueOpen()).OnClick(func() { a.Host.OpenTask(blockID, dest) })
			m.Item(l.Tx.IssueCopyName()).OnClick(func() { ui.Current().WriteClipboard(task.Name) })
		} else if file, ok := target(dest); ok {
			l.fileLinkMenu(m, blockID, server(), ui.Untrack(where), file)
		} else {
			m.Item(l.Tx.AgentOpenURL()).OnClick(func() { a.openMarkdownLink(blockID, server(), dest) })
			if a.Host.WebLinkWorksOutside(server(), dest) {
				m.Item(l.Tx.RpBrowserOpenExternal()).OnClick(func() { ui.Current().OpenURL(strings.TrimSpace(dest)) })
			}
			m.Item(l.Tx.AgentCopyURL()).OnClick(func() { ui.Current().WriteClipboard(dest) })
		}
		m.Separator()
		m.EditItems()
	}
	if !of.excerpt {
		opts.Find = func(text string) []markdown.Found { return a.findLinks(where().linkPlace, text) }
		opts.FindRev = func() int { return where().number() }
	}
	if of.named != nil {
		of.named.mark(opts)
	}
	if pv != nil {
		now := live.Read(where)
		opts.LoadImage = a.Host.NewMarkdownImageLoader(slices.Compact([]string{now.files, now.chat}), now.root, now.remote, of.ownWords)
		a.Host.Markdown().ConfigureMediaBlock(opts, markdownui.MediaBlockArgs{
			ServerID: now.files, BlockID: blockID, BaseDir: now.root, Web: of.ownWords,
			RemoteFS: func() bool { return where().remote },
			ServerOf: func(path string) (string, bool) {
				at := where()
				server, _, pending := a.pathServer(at.files, at.chat, at.root, path)
				return server, pending && at.files != at.chat
			},
		})
	}
	a.Host.Markdown().ConfigureRichTokens(opts)
}

func (l look) fileLinkMenu(m *ui.Menu, blockID, server string, at linksNow, file kit.FilePreviewTarget) {
	m.Item(l.Tx.FilePreviewOpenSplit()).OnClick(func() { l.Host.OpenFilePreviewFromBlock(blockID, at.root, file) })
	if l.fileOpensOutside(blockID, server, file.Path, at.remote) {
		m.Item(l.Tx.FilePreviewOpenExternal()).OnClick(func() {
			if l.Host.RuntimeReady() {
				go func() { _ = mygo.Shell.OpenPath(file.Path) }()
			}
		})
		m.Item(l.Tx.FilePreviewRevealInFinder()).OnClick(func() {
			if l.Host.RuntimeReady() {
				go func() { mygo.Shell.ShowItemInFolder(file.Path) }()
			}
		})
	}
	m.Item(l.Tx.AgentCopyPath()).OnClick(func() { ui.Current().WriteClipboard(file.Path) })
	if file.Line > 0 {
		m.Item(l.Tx.FilePreviewCopyPathWithLine()).OnClick(func() { ui.Current().WriteClipboard(file.FormatPathWithLine()) })
	}
}

func (a *Controller) openMarkdownLink(blockID, sid, dest string) {
	if _, ok := agentproto.ParseIssueURI(dest); ok {
		a.Host.OpenTask(blockID, dest)
		return
	}
	if a.AgentOpenInternalURL(blockID, sid, dest) {
		return
	}
	if u, err := url.Parse(strings.TrimSpace(dest)); err == nil && strings.EqualFold(u.Scheme, "mailto") && a.Host.RuntimeReady() {
		go func() { _ = mygo.Shell.OpenExternal(u.String()) }()
	}
}

// openLinkOutside opens a link in this computer's own browser, or a file in its
// own app. It reports false for what only Kong can show: a task, or a file or a
// localhost address of another computer.
func (a *Controller) openLinkOutside(blockID, sid, dest string, file func(dest string) (kit.FilePreviewTarget, bool)) bool {
	if target, ok := file(dest); ok {
		if !a.fileOpensOutside(blockID, sid, target.Path, a.gwMgr.UsesGatewayFS(sid)) || !a.Host.RuntimeReady() {
			return false
		}
		go func() { _ = mygo.Shell.OpenPath(target.Path) }()
		return true
	}
	if !a.Host.WebLinkWorksOutside(sid, dest) {
		return false
	}
	ui.Current().OpenURL(strings.TrimSpace(dest))
	return true
}

// fileOpensOutside reports whether a linked file is on this computer.
func (a *Controller) fileOpensOutside(blockID, sid, path string, remoteFS bool) bool {
	return !remoteFS && a.FileServerID(blockID, path) == sid && a.Host.IsDesktopPlatform()
}
