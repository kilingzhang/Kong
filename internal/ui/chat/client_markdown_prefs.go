package chat

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/gateway"
	"kong/internal/genui/answerui"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/streamreveal"
	markdownui "kong/internal/ui/chat/markdown"
	"kong/internal/ui/kit"
	"kong/locales"
	"net/url"
	"slices"
	"strings"
	"time"
)

func (a *Controller) openMarkdownLink(blockID, sid, dest string, services ui.Services) {
	if _, ok := agentproto.ParseIssueURI(dest); ok {
		a.Host.OpenTask(blockID, dest)
		services.Invalidate()
		return
	}
	if a.AgentOpenInternalURL(blockID, sid, dest) {
		services.Invalidate()
		return
	}
	if u, err := url.Parse(strings.TrimSpace(dest)); err == nil && strings.EqualFold(u.Scheme, "mailto") && a.Host.RuntimeReady() {
		target := u.String()
		go func() { _ = mygo.Shell.OpenExternal(target) }()
	}
}

// openLinkOutside opens a link in this computer's own browser, or a file in its
// own app. It reports false for what only Kong can show: a task, or a file or a
// localhost address of another computer.
func (a *Controller) openLinkOutside(blockID, sid, dest, projectRoot string, remoteFS bool, services ui.Services) bool {
	if target, ok := kit.ParseHostFilePreviewTarget(dest, projectRoot, remoteFS); ok {
		if !a.fileOpensOutside(blockID, sid, target.Path, remoteFS) || !a.Host.RuntimeReady() {
			return false
		}
		go func() { _ = mygo.Shell.OpenPath(target.Path) }()
		return true
	}
	if !a.Host.WebLinkWorksOutside(sid, dest) {
		return false
	}
	services.OpenURL(strings.TrimSpace(dest))
	return true
}

// fileOpensOutside reports whether a linked file is on this computer.
func (a *Controller) fileOpensOutside(blockID, sid, path string, remoteFS bool) bool {
	return !remoteFS && a.FileServerID(blockID, path) == sid && a.Host.IsDesktopPlatform()
}

func (a *Controller) configureAgentMarkdownLinks(c *ui.Context, opts *markdown.Options, args agentMarkdownLinkArgs) {
	pv, blockID, serverID, projectRoot, remoteFS, tx := args.Pv, args.BlockID, args.ServerID, args.ProjectRoot, args.remoteFS, args.Tx
	services := c.Services()
	dark := c.Theme().Dark
	p := a.Host.ThemePalette(dark, kit.Colors(dark))
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID && serverID == "" {
		sid = a.FilesServerID(blockID)
	}
	if pv != nil {
		pv.MdLayout.mdFrameServices = services
		pv.MdLayout.mdFrameTx = tx
	}
	getServices := func() ui.Services {
		if pv != nil {
			return pv.MdLayout.mdFrameServices
		}
		return services
	}
	getTx := func() locales.Messages {
		if pv != nil {
			return pv.MdLayout.mdFrameTx
		}
		return tx
	}
	a.Host.Markdown().ConfigureRichTokens(opts, getServices, getTx, dark, p)
	opts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		return kit.MarkdownFileLinkIcon(dest, projectRoot, size, dark, p)
	}
	opts.LinkColor = func(dest string) (ui.Color, bool) {
		// Code that became a link has no icon, so only the link color tells.
		if strings.HasPrefix(dest, "file:") {
			return ui.Color{}, false
		}
		return kit.MarkdownFileLinkColor(dest, projectRoot, dark, p)
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		services := getServices()
		if cit, ok := citpkg.ParseHref(dest); ok && pv != nil {
			blk := a.Host.EnsureLayout().Blocks[blockID]
			a.agentRevealCitation(c, blk, pv, cit, nil)
			services.Invalidate()
			return
		}
		if kit.OpensOutside(a.Host.HeldKeys()) && a.openLinkOutside(blockID, sid, dest, projectRoot, remoteFS, services) {
			return
		}
		if target, ok := kit.ParseHostFilePreviewTarget(dest, projectRoot, remoteFS); ok {
			a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, target)
			services.Invalidate()
			return
		}
		a.openMarkdownLink(blockID, sid, dest, services)
	}
	_, chatSID := a.blockServers(blockID)
	lookup := a.textLinkLookup(pv, sid, chatSID, projectRoot, remoteFS)
	opts.CodeLink = lookup
	opts.Preview = a.linkTip
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		services := getServices()
		curTx := getTx()
		if kit.ControlClick(a.Host.HeldKeys()) && a.openLinkOutside(blockID, sid, dest, projectRoot, remoteFS, services) {
			return // a menu without items does not show
		}
		if task, ok := a.Host.TaskAt(dest); ok {
			a.taskLinkMenu(m, blockID, dest, task, curTx, services)
		} else if target, ok := kit.ParseHostFilePreviewTarget(dest, projectRoot, remoteFS); ok {
			if m.Item(curTx.FilePreviewOpenSplit()).Chosen() {
				a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, target)
				services.Invalidate()
			}
			if a.fileOpensOutside(blockID, sid, target.Path, remoteFS) {
				if m.Item(curTx.FilePreviewOpenExternal()).Chosen() {
					if a.Host.RuntimeReady() {
						go func(p string) { _ = mygo.Shell.OpenPath(p) }(target.Path)
					}
				}
				if m.Item(curTx.FilePreviewRevealInFinder()).Chosen() {
					if a.Host.RuntimeReady() {
						go func(p string) { mygo.Shell.ShowItemInFolder(p) }(target.Path)
					}
				}
			}
			if m.Item(curTx.AgentCopyPath()).Chosen() {
				services.WriteClipboard(target.Path)
			}
			if target.Line > 0 {
				if m.Item(curTx.FilePreviewCopyPathWithLine()).Chosen() {
					services.WriteClipboard(target.FormatPathWithLine())
				}
			}
		} else {
			if m.Item(curTx.AgentOpenURL()).Chosen() {
				a.openMarkdownLink(blockID, sid, dest, services)
			}
			if a.Host.WebLinkWorksOutside(sid, dest) && m.Item(curTx.RpBrowserOpenExternal()).Chosen() {
				services.OpenURL(strings.TrimSpace(dest))
			}
			if m.Item(curTx.AgentCopyURL()).Chosen() {
				services.WriteClipboard(dest)
			}
		}
		m.Separator()
		m.EditItems()
	}
	if pv != nil {
		opts.LoadImage = a.Host.NewMarkdownImageLoader(slices.Compact([]string{sid, chatSID}), projectRoot, remoteFS, args.OwnWords)
		serverOf := func(path string) (string, bool) {
			server, _, pending := a.pathServer(sid, chatSID, projectRoot, path)
			return server, pending && sid != chatSID
		}
		a.Host.Markdown().ConfigureMediaBlock(opts, markdownui.MediaBlockArgs{
			ServerID: sid, ServerOf: serverOf, BlockID: blockID, BaseDir: projectRoot, RemoteFS: remoteFS, Web: args.OwnWords,
		})
	}
	opts.FindLinks, opts.TextLink = nil, nil
	if !args.Excerpt {
		opts.FindLinks, opts.TextLink = scanTextLinks, lookup
	}
}

func acquireAgentMarkdownOptionsSlot(slot **markdown.Options, cachedKey *AgentMdOptsKey, blockID, serverID, projectRoot string, remoteFS, wrapCode bool) *markdown.Options {
	if *slot == nil || (cachedKey.inited && (cachedKey.BlockID != blockID || cachedKey.ServerID != serverID || cachedKey.ProjectRoot != projectRoot || cachedKey.remoteFS != remoteFS)) {
		*slot = &markdown.Options{
			ShareSelection: true,
			WrapCode:       wrapCode,
		}
	}
	return *slot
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

var (
	agentStreamReveal = &markdown.Reveal{
		Unit:    markdown.ByWord,
		CatchUp: 150 * time.Millisecond,
		Fade:    140 * time.Millisecond,
	}
	agentInstantReveal = &markdown.Reveal{
		Unit: markdown.AtOnce,
		Fade: -1,
	}
)

// streamReveal says how text an agent is writing comes in. What was written
// before the pane opened the session stands there at once, and only what comes
// after it types itself in.
func (a *Controller) streamReveal(c *ui.Context, pv *PaneView) *markdown.Reveal {
	switch {
	case a.Host.AgentMotionDisabled(c):
		return agentInstantReveal
	case pv != nil && pv.MdLayout.textWasWritten:
		return streamreveal.AlreadyWritten
	}
	return agentStreamReveal
}

func (a *Controller) AgentMarkdownOptions(c *ui.Context, t *ui.Theme, pv *PaneView, blockID, projectRoot string, tx locales.Messages, style AgentMarkdownStyle) *markdown.Options {
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.Host.AgentChatTones(t, p)
	serverID, chatServerID := a.blockServers(blockID)
	remoteFS := a.gwMgr.UsesGatewayFS(serverID)
	compact := style == agentMarkdownExcerptStyle
	userBubble := style == agentMarkdownUserStyle
	compactViewport := !compact && a.Host.Viewport().IsCompact()
	key := a.agentMarkdownLookKey(t.Dark, p, tones, compact)
	key.BlockID = blockID
	key.ServerID, key.chatServerID = serverID, chatServerID
	key.ProjectRoot = projectRoot
	key.remoteFS = remoteFS
	key.compactViewport = compactViewport
	key.userBubble = userBubble
	if compact {
		pv = nil
	}
	var opts *markdown.Options
	var cachedKey *AgentMdOptsKey
	if pv != nil {
		slot := &pv.MdLayout.MdOptsLight
		cachedKey = &pv.MdLayout.mdOptsKeyLight
		if t.Dark {
			slot = &pv.MdLayout.MdOptsDark
			cachedKey = &pv.MdLayout.mdOptsKeyDark
		}
		if userBubble {
			slot = &pv.MdLayout.userMdOptsLight
			cachedKey = &pv.MdLayout.userMdOptsKeyLight
			if t.Dark {
				slot = &pv.MdLayout.userMdOptsDark
				cachedKey = &pv.MdLayout.userMdOptsKeyDark
			}
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
		pv.MdLayout.mdFrameServices = c.Services()
		pv.MdLayout.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: !compact,
			WrapCode:       compact,
		}
	}
	if !compact {
		opts.WrapCode = compactViewport || userBubble
	}
	opts.Reveal = agentInstantReveal
	if !compact && !userBubble {
		opts.Reveal = a.streamReveal(c, pv)
	}
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	opts.Theme = agentMarkdownTheme(key, p, tones, compact, compactViewport)
	if !compact {
		if userBubble {
			// A user's own message shows code as written: no Run button and
			// no diagram editor in their bubble.
			opts.Code = nil
			a.Host.Markdown().ConfigureStaticCodeBlock(opts)
		} else {
			a.Host.Markdown().ConfigureCodeBlock(opts, blockID)
			uiArgs := answerUIArgs{BlockID: blockID, ProjectRoot: projectRoot, Pv: pv, Tx: tx, MdOpts: opts}
			opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
				"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
					curDark := mc.Theme().Dark
					curP := a.Host.ThemePalette(curDark, kit.Colors(curDark))
					a.Host.RenderMermaidBlock(mc, curP, b)
				},
				answerui.Language: func(mc *ui.Context, b *markdown.CodeBlockView) {
					a.renderAnswerUIBlock(mc, uiArgs, b)
				},
			}
		}
	}
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		Pv: pv, BlockID: blockID, ServerID: serverID, ProjectRoot: projectRoot, remoteFS: remoteFS, Tx: tx, Excerpt: compact,
		OwnWords: !userBubble,
	})
	if userBubble {
		a.configureAgentUserMessageSkillChips(userMessageInlineChipArgs{
			Opts:        opts,
			BlockID:     blockID,
			ProjectRoot: projectRoot,
			Pv:          pv,
			P:           p,
			Tones:       tones,
			Dark:        t.Dark,
		})
	}
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

// agentMarkdownLookKey returns what an agent Markdown theme is built from:
// the fonts, sizes, and colors, without the block the options serve.
func (a *Controller) agentMarkdownLookKey(dark bool, p kit.Palette, tones kit.AgentTones, compact bool) AgentMdOptsKey {
	key := AgentMdOptsKey{
		inited:      true,
		Dark:        dark,
		uiFont:      a.Host.UIFontFamily(),
		monoFont:    a.Host.MonoFontFamily(),
		fontSize:    a.Host.ContentFontSize(),
		lineHeight:  a.Host.ProseLineHeight(),
		textColor:   p.Text,
		mutedColor:  tones.Secondary,
		accentColor: p.Accent,
		cardBg:      tones.CardBg,
		cardBorder:  tones.CardBorder,
	}
	if compact {
		key.fontSize = a.Host.ScaledDocFont(kit.FontCaption)
		key.lineHeight = max(1.25, a.Host.ProseLineHeight()-0.18)
	}
	return key
}

// agentMarkdownTheme builds the transcript Markdown theme for key: the
// excerpt variant when compact, otherwise the chat variant at the viewport's
// density.
func agentMarkdownTheme(key AgentMdOptsKey, p kit.Palette, tones kit.AgentTones, compact, compactViewport bool) *markdown.Theme {
	codeBg := p.Text.Alpha(0.052)
	ruleCol := p.Text.Alpha(0.10)
	if key.Dark {
		codeBg = p.Text.Alpha(0.095)
		ruleCol = p.Text.Alpha(0.12)
	}
	th := &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            key.fontSize,
		LineHeight:          key.lineHeight,
		CodeLineHeight:      max(1.25, key.lineHeight-0.07),
		CodeSize:            0.87,
		Text:                p.Text,
		Strong:              p.Text,
		StrongWeight:        600,
		Muted:               tones.Secondary,
		Link:                p.Accent.Mix(p.Text, 0.12),
		LinkWeight:          500,
		Code:                p.Text.Alpha(0.88),
		CodeBackground:      codeBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		ListIndent:          1.48,
		Rule:                ruleCol,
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
	if !compact {
		kit.ApplyMarkdownReadingTheme(th, kit.MarkdownAnswer, key.Dark, compactViewport, p.Text, tones.CardBorder)
		if compactViewport {
			th.CodeSize = 0.86
		}
		return th
	}
	// An excerpt keeps its few lines close.
	kit.ApplyMarkdownTableTheme(th, key.Dark, p.Text, tones.CardBorder, compactViewport, true)
	th.BlockSpacing = 0.3
	th.ItemSpacing = 0.14
	for i := range th.Headings {
		th.Headings[i].Top *= 0.5
		th.Headings[i].Bottom *= 0.7
	}
	return th
}

func (a *Controller) AgentTraceMarkdownOptions(c *ui.Context, args AgentMarkdownOptsArgs) *markdown.Options {
	t, p, tones, pv, blockID, projectRoot, tx := args.T, args.P, args.Tones, args.Pv, args.BlockID, args.ProjectRoot, args.Tx
	serverID, chatServerID := a.blockServers(blockID)
	remoteFS := a.gwMgr.UsesGatewayFS(serverID)
	compactViewport := a.Host.Viewport().IsCompact()
	fontSize := a.Host.ScaledDocFont(kit.FontBody)
	lineHeight := max(1.5, a.Host.ProseLineHeight()-0.04)
	key := AgentMdOptsKey{
		inited:          true,
		Dark:            t.Dark,
		uiFont:          a.Host.UIFontFamily(),
		monoFont:        a.Host.MonoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		BlockID:         blockID,
		ServerID:        serverID,
		chatServerID:    chatServerID,
		ProjectRoot:     projectRoot,
		remoteFS:        remoteFS,
		compactViewport: compactViewport,
		textColor:       p.Text,
		mutedColor:      tones.Secondary,
		accentColor:     p.Accent,
		cardBg:          tones.CardBg,
		cardBorder:      tones.CardBorder,
	}
	var opts *markdown.Options
	var cachedKey *AgentMdOptsKey
	if pv != nil {
		slot := &pv.MdLayout.traceMdOptsLight
		cachedKey = &pv.MdLayout.traceMdOptsKeyLight
		if t.Dark {
			slot = &pv.MdLayout.traceMdOptsDark
			cachedKey = &pv.MdLayout.traceMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
		pv.MdLayout.mdFrameServices = c.Services()
		pv.MdLayout.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: true,
		}
	}
	opts.Reveal = nil
	opts.WrapCode = compactViewport
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	// Commentary stays a step quieter than the final answer, but it must still
	// read clearly: body text leans toward the main text color, inline code gets
	// a tint that differs from the card behind it, and headings are visibly
	// larger so a section title is not mistaken for another body line.
	bodyCol := tones.Secondary.Mix(p.Text, 0.38)
	strongCol := p.Text.Mix(tones.Secondary, 0.08)
	codeBg := p.Text.Alpha(0.055)
	if t.Dark {
		codeBg = p.Text.Alpha(0.095)
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            fontSize,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.28, a.Host.ProseLineHeight()-0.12),
		CodeSize:            0.92,
		Text:                bodyCol,
		Strong:              strongCol,
		StrongWeight:        600,
		Muted:               tones.Tertiary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.86),
		CodeBackground:      codeBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		QuoteBar:            tones.Rail,
		QuoteText:           tones.Secondary,
	}
	kit.ApplyMarkdownReadingTheme(opts.Theme, kit.MarkdownNotes, t.Dark, compactViewport, p.Text, tones.CardBorder)
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		Pv: pv, BlockID: blockID, ServerID: serverID, ProjectRoot: projectRoot, remoteFS: remoteFS, Tx: tx,
		OwnWords: true,
	})
	a.Host.Markdown().ConfigureCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

// agentNoteMarkdownOptions is how the notes an agent leaves as it works read:
// as its answer in every size, in the quieter colors of the trace. A text that
// comes in may turn out to be either, and is not to move when it does.
func (a *Controller) agentNoteMarkdownOptions(c *ui.Context, tc AgentTimelineTraceCtx) *markdown.Options {
	quiet := a.AgentTraceMarkdownOptions(c, AgentMarkdownOptsArgs{
		T: tc.T, P: tc.P, Tones: tc.Tones, Pv: tc.Pv, BlockID: tc.BlockID, ProjectRoot: tc.ProjectRoot, Tx: tc.Tx,
	}).Theme
	answer := a.AgentMarkdownOptions(c, tc.T, tc.Pv, tc.BlockID, tc.ProjectRoot, tc.Tx, AgentMarkdownChatStyle)
	kept := &noteTheme{}
	if tc.Pv != nil {
		kept = &tc.Pv.MdLayout.noteTheme
	}
	if kept.theme == nil || kept.answer != answer.Theme || kept.quiet != quiet {
		th := *answer.Theme
		th.Text, th.Strong, th.Muted, th.Link, th.Code = quiet.Text, quiet.Strong, quiet.Muted, quiet.Link, quiet.Code
		th.CodeBackground, th.QuoteBar, th.QuoteText = quiet.CodeBackground, quiet.QuoteBar, quiet.QuoteText
		for i := range th.Headings {
			th.Headings[i].Color = quiet.Strong
		}
		*kept = noteTheme{answer: answer.Theme, quiet: quiet, theme: &th}
	}
	opts := &markdown.Options{}
	streamreveal.CopyMarkdownOptions(opts, answer)
	opts.Theme = kept.theme
	return opts
}

// noteTheme keeps the theme of notes for the two it is made of.
type noteTheme struct{ answer, quiet, theme *markdown.Theme }

func (a *Controller) AgentCardMarkdownOptions(c *ui.Context, args AgentMarkdownOptsArgs) *markdown.Options {
	t, p, tones, ct, pv, blockID, projectRoot, tx := args.T, args.P, args.Tones, args.Ct, args.Pv, args.BlockID, args.ProjectRoot, args.Tx
	serverID, chatServerID := a.blockServers(blockID)
	remoteFS := a.gwMgr.UsesGatewayFS(serverID)
	compactViewport := a.Host.Viewport().IsCompact()
	fontSize := a.Host.ScaledDocFont(kit.FontLabel)
	lineHeight := max(1.25, a.Host.ProseLineHeight()-0.08)
	key := AgentMdOptsKey{
		inited:          true,
		Dark:            t.Dark,
		uiFont:          a.Host.UIFontFamily(),
		monoFont:        a.Host.MonoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		BlockID:         blockID,
		ServerID:        serverID,
		chatServerID:    chatServerID,
		ProjectRoot:     projectRoot,
		remoteFS:        remoteFS,
		compactViewport: compactViewport,
		textColor:       p.Text,
		mutedColor:      tones.Secondary,
		accentColor:     p.Accent,
		cardSubHeader:   ct.SubHeaderBg,
		cardHeaderBg:    ct.HeaderBg,
		cardFooterBg:    ct.FooterBg,
		cardSep:         ct.Sep,
		cardBadgeBg:     ct.BadgeBg,
	}
	var opts *markdown.Options
	var cachedKey *AgentMdOptsKey
	if pv != nil {
		slot := &pv.MdLayout.cardMdOptsLight
		cachedKey = &pv.MdLayout.cardMdOptsKeyLight
		if t.Dark {
			slot = &pv.MdLayout.cardMdOptsDark
			cachedKey = &pv.MdLayout.cardMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, true)
		pv.MdLayout.mdFrameServices = c.Services()
		pv.MdLayout.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: true,
			WrapCode:       true,
		}
	}
	opts.Reveal = nil
	opts.WrapCode = true
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		FontSize:            fontSize,
		CodeFont:            key.monoFont,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.20, a.Host.ProseLineHeight()-0.16),
		CodeSize:            0.90,
		Text:                p.Text.Alpha(0.88),
		Strong:              p.Text,
		StrongWeight:        600,
		Muted:               tones.Secondary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.92),
		CodeBackground:      ct.BadgeBg,
		CodeBlockBackground: ct.SubHeaderBg,
		CodeBlockBorder:     ct.Sep,
		CodeBlockRadius:     6,
		CodeBlockPadding:    0.55,
		BlockSpacing:        0.38,
		ItemSpacing:         0.14,
		ListIndent:          1.30,
		Rule:                ct.Sep,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		TableBorder:         ct.Sep,
		TableHeader:         ct.HeaderBg,
		TableStripe:         ct.FooterBg,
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
	if compactViewport {
		opts.Theme.TableCellPadding = [2]float32{0.46, 0.38}
		opts.Theme.TableMaxColumn = 8.8
	}
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		Pv: pv, BlockID: blockID, ServerID: serverID, ProjectRoot: projectRoot, remoteFS: remoteFS, Tx: tx,
	})
	a.Host.Markdown().ConfigureCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func agentPromptSuggestionDismissKey(sessionID, turnID string) string {
	return sessionID + "\x00" + turnID
}

func (a *Controller) agentIsPromptSuggestionDismissed(sessionID, turnID string) bool {
	if a == nil || sessionID == "" || turnID == "" || len(a.State.dismissedSuggestions) == 0 {
		return false
	}
	return a.State.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)]
}

func (a *Controller) agentDismissPromptSuggestion(sessionID, turnID string) {
	if a == nil || sessionID == "" || turnID == "" {
		return
	}
	if a.State.dismissedSuggestions == nil {
		a.State.dismissedSuggestions = make(map[string]bool)
	}
	a.State.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)] = true
}

func (a *Controller) agentOfferedPromptSuggestion(blk *kit.UIBlock, pv *PaneView, sv *SessionView, running, isDraft bool) string {
	if a == nil || isDraft || running || blk == nil || blk.SessionID == "" || pv == nil || sv == nil {
		return ""
	}
	if !a.gwMgr.PromptSuggestionsEnabledForSession(blk.SessionID) {
		return ""
	}
	if pv.Creating.CreatingSession || a.Host.Voice().IsActive(blk.ID) {
		return ""
	}
	if pv.Draft != "" || agentHasSendableContent(pv) || len(sv.PendingRequests) > 0 || len(sv.Sched.QueuedTurns) > 0 || len(sv.Sched.PendingSystemEvents) > 0 {
		return ""
	}
	if pv.PickerUI.ModelPickerOpen || pv.ReqDeck.ReviewPopoverOpen || pv.ReqDeck.HooksPopoverOpen || pv.ReqDeck.ContextPopoverOpen || pv.ReqDeck.CreationPopoverOpen || a.Host.TDBlockingOrMenuOpen(blk.ID) {
		return ""
	}
	if sv.ActiveTurnID != "" || sv.Status == "running" || sv.Interrupted || sv.Status == "interrupted" || sv.Status == "error" {
		return ""
	}
	sess, ok := a.AgentFindSession(blk.SessionID)
	if !ok || sess.IsCreation() || sess.HasActiveWork() {
		return ""
	}
	if sv.PromptSuggestion == nil {
		return ""
	}
	tid := strings.TrimSpace(sv.PromptSuggestion.TurnID)
	text := strings.TrimSpace(sv.PromptSuggestion.Text)
	if tid == "" || text == "" {
		return ""
	}
	if sv.LatestTurnID != "" && sv.LatestTurnID != tid {
		return ""
	}
	if a.agentIsPromptSuggestionDismissed(blk.SessionID, tid) {
		return ""
	}
	return text
}

func (a *Controller) applyAgentHydratePromptSuggestion(sv *SessionView, res agentproto.HydrateResult, statusAuthoritative bool) bool {
	if sv == nil {
		return false
	}
	if !a.gwMgr.PromptSuggestionsEnabledForSession(res.Session.ID) {
		if sv.PromptSuggestion != nil {
			sv.PromptSuggestion = nil
			return true
		}
		return false
	}
	if statusAuthoritative && (res.ActiveTurnID != "" || sv.Status == "running" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || len(res.PendingSystemEvents) > 0 || sv.Interrupted || sv.Status == "error") {
		if sv.PromptSuggestion != nil {
			sv.PromptSuggestion = nil
			return true
		}
		return false
	}
	if res.PromptSuggestion != nil &&
		strings.TrimSpace(res.PromptSuggestion.Text) != "" &&
		strings.TrimSpace(res.PromptSuggestion.TurnID) != "" {
		tid := strings.TrimSpace(res.PromptSuggestion.TurnID)
		txt := strings.TrimSpace(res.PromptSuggestion.Text)
		if len(res.Turns) == 0 || sv.LatestTurnID == "" || sv.LatestTurnID == tid {
			changed := sv.PromptSuggestion == nil || sv.PromptSuggestion.TurnID != tid || sv.PromptSuggestion.Text != txt
			sv.PromptSuggestion = &agentproto.PromptSuggestion{
				TurnID: tid,
				Text:   txt,
			}
			if len(res.Turns) == 0 && (sv.LatestTurnID == "" || statusAuthoritative) {
				sv.LatestTurnID = tid
			} else if sv.LatestTurnID == "" {
				sv.LatestTurnID = tid
			}
			return changed
		}
		return false
	}
	if sv.PromptSuggestion != nil {
		lastTurnID := ""
		if nTurns := len(res.Turns); nTurns > 0 {
			lastTurnID = strings.TrimSpace(res.Turns[nTurns-1].TurnID)
		}
		if (lastTurnID != "" && lastTurnID != sv.PromptSuggestion.TurnID) ||
			(sv.LatestTurnID != "" && sv.LatestTurnID != sv.PromptSuggestion.TurnID) {
			sv.PromptSuggestion = nil
			return true
		}
	}
	return false
}

func (a *Controller) clearAllPromptSuggestions() {
	if a == nil {
		return
	}
	for _, sv := range a.State.Sessions {
		if sv != nil {
			sv.PromptSuggestion = nil
		}
	}
}

func (a *Controller) SyncAgentExperimentalSettings() {
	if a == nil {
		return
	}
	a.State.settingSyncs.experimental++
	enabled := a.prefs.Developer.PromptSuggestions
	if !enabled {
		a.clearAllPromptSuggestions()
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) {
		return
	}
	cfg := agentproto.ExperimentalConfig{PromptSuggestions: enabled}
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		_ = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.experimental.configure", cfg, nil)
	})
}

// agentExperimentalStatusFetch is swapped in tests to make the pull-on-connect
// race deterministic; it always targets the local server client.
var AgentExperimentalStatusFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ExperimentalState, error) {
	var st agentproto.ExperimentalState
	err := client.Call(ctx, "agent.experimental.status", nil, &st)
	return st, err
}

var AgentExperimentalRunOnMain = mygo.RunOnMain

// refreshAgentExperimentalStatusAsync pulls the local server's experimental
// switches. The server stays authoritative across reconnects; a stale response
// is dropped when the user has toggled a switch in the meantime.
func (a *Controller) RefreshAgentExperimentalStatusAsync() {
	if a == nil {
		return
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) && !a.Host.ServerConnected() {
		return
	}
	client := a.Host.ActiveKongdClient()
	seq := a.State.settingSyncs.experimental
	gen := a.Host.ServerGen()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			st  agentproto.ExperimentalState
			err error
		)
		if client != nil {
			st, err = AgentExperimentalStatusFetch(ctx, client)
		} else {
			err = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.experimental.status", nil, &st)
		}
		if err != nil {
			return
		}
		AgentExperimentalRunOnMain(func() {
			if a.Host.ServerGen() != gen || a.State.settingSyncs.experimental != seq {
				return
			}
			a.applyAgentExperimentalState(st)
		})
	}()
}

func (a *Controller) applyAgentExperimentalState(st agentproto.ExperimentalState) {
	if a == nil {
		return
	}
	a.State.settingSyncs.experimental++
	if !st.Config.PromptSuggestions {
		a.clearAllPromptSuggestions()
	}
	if a.prefs.Developer.PromptSuggestions != st.Config.PromptSuggestions {
		a.prefs.Developer.PromptSuggestions = st.Config.PromptSuggestions
		a.Host.InvalidateAllWindows()
	}
}

func (a *Controller) SyncAgentArchivePolicySettings() {
	if a == nil {
		return
	}
	a.State.settingSyncs.archivePolicy++
	cfg := agentproto.NormalizeArchivePolicyConfig(agentproto.ArchivePolicyConfig{
		SettledAfter: a.prefs.Archive.AutoArchiveSettledAfter,
	})
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) {
		return
	}
	a.gwMgr.RunAgentRPC(func() {
		// The chats it archives leave the list by the server's own events.
		_ = a.gwMgr.CallServerNode(context.Background(), gateway.LocalServerID, "agent.archive_policy.configure", cfg, nil)
	})
}

var agentArchivePolicyFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ArchivePolicyConfig, error) {
	var cfg agentproto.ArchivePolicyConfig
	err := client.Call(ctx, "agent.archive_policy.status", nil, &cfg)
	return cfg, err
}

func (a *Controller) RefreshAgentArchivePolicyAsync() {
	if a == nil {
		return
	}
	if !a.gwMgr.HasControlBackendFor(gateway.LocalServerID) && !a.Host.ServerConnected() {
		return
	}
	client := a.Host.ActiveKongdClient()
	seq := a.State.settingSyncs.archivePolicy
	gen := a.Host.ServerGen()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			cfg agentproto.ArchivePolicyConfig
			err error
		)
		if client != nil {
			cfg, err = agentArchivePolicyFetch(ctx, client)
		} else {
			err = a.gwMgr.CallServerNode(ctx, gateway.LocalServerID, "agent.archive_policy.status", nil, &cfg)
		}
		if err != nil {
			return
		}
		AgentExperimentalRunOnMain(func() {
			if a.Host.ServerGen() != gen || a.State.settingSyncs.archivePolicy != seq {
				return
			}
			a.ApplyAgentArchivePolicy(cfg)
		})
	}()
}

func (a *Controller) ApplyAgentArchivePolicy(cfg agentproto.ArchivePolicyConfig) {
	if a == nil {
		return
	}
	a.State.settingSyncs.archivePolicy++
	norm := agentproto.NormalizeArchivePolicyConfig(cfg)
	if a.prefs.Archive.AutoArchiveSettledAfter != norm.SettledAfter {
		a.prefs.Archive.AutoArchiveSettledAfter = norm.SettledAfter
		a.Host.InvalidateAllWindows()
	}
}
