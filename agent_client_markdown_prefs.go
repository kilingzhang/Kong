package main

import (
	"context"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
	"time"
)

func (a *app) configureAgentMarkdownLinks(c *ui.Context, opts *markdown.Options, args agentMarkdownLinkArgs) {
	pv, blockID, serverID, projectRoot, remoteFS, tx := args.pv, args.blockID, args.serverID, args.projectRoot, args.remoteFS, args.tx
	services := c.Services()
	dark := c.Theme().Dark
	p := a.themePalette(dark, kit.Colors(dark))
	sid := normalizeServerID(serverID)
	if sid == localServerID && serverID == "" {
		sid = a.blockWorkspaceServerIDByID(blockID)
	}
	if pv != nil {
		pv.mdLayout.mdFrameServices = services
		pv.mdLayout.mdFrameTx = tx
	}
	getServices := func() ui.Services {
		if pv != nil {
			return pv.mdLayout.mdFrameServices
		}
		return services
	}
	getTx := func() locales.Messages {
		if pv != nil {
			return pv.mdLayout.mdFrameTx
		}
		return tx
	}
	a.configureMarkdownRichTokens(opts, getServices, getTx, dark, p)
	opts.LinkIcon = func(dest string, size float32) (markdown.InlineObject, bool) {
		return agentMarkdownFileLinkIcon(dest, projectRoot, size, dark, p)
	}
	opts.LinkColor = func(dest string) (ui.Color, bool) {
		return agentMarkdownFileLinkColor(dest, projectRoot, dark, p)
	}
	opts.OnLink = func(dest string) {
		if dest == "" {
			return
		}
		services := getServices()
		if a.openAgentArtideckArtifactLink(blockID, sid, dest) {
			services.Invalidate()
			return
		}
		if target, ok := parseFilePreviewTarget(dest, projectRoot); ok {
			a.openFilePreviewFromBlock(blockID, projectRoot, target)
			services.Invalidate()
			return
		}
		if a.winLifecycle.runtimeReady {
			go func() { _ = mygo.Shell.OpenExternal(dest) }()
		}
	}
	opts.CodeLink = func(code string) (string, bool) {
		if pv != nil {
			if pv.mdLayout.codeLinkCacheRoot != projectRoot || pv.mdLayout.codeLinkCacheRemoteFS != remoteFS || pv.mdLayout.codeLinkCacheServerID != sid {
				clear(pv.mdLayout.codeLinkCache)
				pv.mdLayout.codeLinkCacheRoot = projectRoot
				pv.mdLayout.codeLinkCacheRemoteFS = remoteFS
				pv.mdLayout.codeLinkCacheServerID = sid
			}
			if cached, ok := pv.mdLayout.codeLinkCache[code]; ok {
				return cached.url, cached.ok
			}
		}
		target, ok := resolveInlineCodeFileTarget(code, projectRoot, nil)
		if !ok {
			if pv != nil {
				a.cacheAgentCodeLink(pv, code, "", false)
			}
			return "", false
		}
		exists, pending := a.agentCachedFileExistsForServer(sid, target.Path)
		encoded := ""
		if exists {
			encoded = encodeFilePreviewURL(target)
		}
		if pv != nil && !pending {
			a.cacheAgentCodeLink(pv, code, encoded, exists)
		}
		return encoded, exists
	}
	opts.LinkMenu = func(m *ui.Menu, dest string) {
		services := getServices()
		curTx := getTx()
		if target, ok := parseFilePreviewTarget(dest, projectRoot); ok {
			if m.Item(curTx.FilePreviewOpenSplit()).Chosen() {
				a.openFilePreviewFromBlock(blockID, projectRoot, target)
				services.Invalidate()
			}
			if !remoteFS && a.isDesktopPlatform() {
				if m.Item(curTx.FilePreviewOpenExternal()).Chosen() {
					if a.winLifecycle.runtimeReady {
						go func(p string) { _ = mygo.Shell.OpenPath(p) }(target.Path)
					}
				}
				if m.Item(curTx.FilePreviewRevealInFinder()).Chosen() {
					if a.winLifecycle.runtimeReady {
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
				if a.openAgentArtideckArtifactLink(blockID, sid, dest) {
					services.Invalidate()
				} else if a.winLifecycle.runtimeReady {
					go func() { _ = mygo.Shell.OpenExternal(dest) }()
				}
			}
			if m.Item(curTx.AgentCopyURL()).Chosen() {
				services.WriteClipboard(dest)
			}
		}
		m.Separator()
		m.EditItems()
	}
	if pv != nil {
		var localClient *kongrpc.Client
		if sid == localServerID && a.server.connected {
			localClient = a.activeKongdClient()
		}
		opts.LoadImage = a.newMarkdownImageLoader(sid, localClient, projectRoot, remoteFS)
		a.configureMarkdownMediaBlock(opts, sid, blockID, projectRoot, remoteFS)
	}
}

func acquireAgentMarkdownOptionsSlot(slot **markdown.Options, cachedKey *agentMdOptsKey, blockID, serverID, projectRoot string, remoteFS, wrapCode bool) *markdown.Options {
	if *slot == nil || (cachedKey.inited && (cachedKey.blockID != blockID || cachedKey.serverID != serverID || cachedKey.projectRoot != projectRoot || cachedKey.remoteFS != remoteFS)) {
		*slot = &markdown.Options{
			ShareSelection: true,
			WrapCode:       wrapCode,
		}
	}
	return *slot
}

func applyMarkdownTableTheme(th *markdown.Theme, dark bool, text, border ui.Color, compactViewport, compactExcerpt bool) {
	if th == nil {
		return
	}
	if border != (ui.Color{}) {
		th.TableBorder = border
	}
	if dark {
		th.TableBorder = text.Alpha(0.12)
		th.TableHeader = text.Alpha(0.072)
		th.TableStripe = text.Alpha(0.012)
	} else {
		th.TableBorder = text.Alpha(0.11)
		th.TableHeader = text.Alpha(0.048)
		th.TableStripe = text.Alpha(0.008)
	}
	th.TableRadius = 10
	th.TableFillWidth = !compactViewport && !compactExcerpt
	switch {
	case compactExcerpt:
		th.TableRadius = 7
		th.TableCellPadding = [2]float32{0.50, 0.34}
		th.TableMaxColumn = 13.5
	case compactViewport:
		th.TableRadius = 8
		th.TableCellPadding = [2]float32{0.62, 0.44}
		th.TableMaxColumn = 14.5
	default:
		th.TableCellPadding = [2]float32{0.95, 0.72}
		th.TableMaxColumn = 18
	}
}

type agentMarkdownStyle uint8

const (
	agentMarkdownChatStyle agentMarkdownStyle = iota
	agentMarkdownExcerptStyle
)

func (a *app) agentMarkdownOptions(c *ui.Context, t *ui.Theme, pv *agentPaneView, blockID, projectRoot string, tx locales.Messages, style agentMarkdownStyle) *markdown.Options {
	p := a.themePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.agentChatTones(t, p)
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
	key := agentMdOptsKey{
		inited:      true,
		dark:        t.Dark,
		uiFont:      a.uiFontFamily(),
		monoFont:    a.monoFontFamily(),
		fontSize:    a.contentFontSize(),
		lineHeight:  a.proseLineHeight(),
		blockID:     blockID,
		serverID:    serverID,
		projectRoot: projectRoot,
		remoteFS:    remoteFS,
		textColor:   p.Text,
		mutedColor:  tones.Secondary,
		accentColor: p.Accent,
		cardBg:      tones.CardBg,
		cardBorder:  tones.CardBorder,
	}
	compact := style == agentMarkdownExcerptStyle
	compactViewport := !compact && a.viewport.IsCompact()
	key.compactViewport = compactViewport
	if compact {
		key.fontSize = a.scaledDocFont(11)
		key.lineHeight = max(1.25, a.proseLineHeight()-0.18)
		pv = nil
	}
	var opts *markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.mdLayout.mdOptsLight
		cachedKey = &pv.mdLayout.mdOptsKeyLight
		if t.Dark {
			slot = &pv.mdLayout.mdOptsDark
			cachedKey = &pv.mdLayout.mdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
		pv.mdLayout.mdFrameServices = c.Services()
		pv.mdLayout.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: !compact,
			WrapCode:       compact,
		}
	}
	if !compact {
		opts.WrapCode = compactViewport
	}
	if compact || a.agentMotionDisabled(c) {
		opts.Reveal = agentInstantReveal
	} else {
		opts.Reveal = agentStreamReveal
	}
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	codeBg := p.Text.Alpha(0.052)
	ruleCol := p.Text.Alpha(0.10)
	if t.Dark {
		codeBg = p.Text.Alpha(0.095)
		ruleCol = p.Text.Alpha(0.12)
	}
	opts.Theme = &markdown.Theme{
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
		BlockSpacing:        0.74,
		ItemSpacing:         0.34,
		ListIndent:          1.48,
		Rule:                ruleCol,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           tones.Secondary,
		Headings: [6]markdown.HeadingStyle{
			{Size: 1.30, Weight: 600, Color: p.Text, Top: 1.25, Bottom: 0.42},
			{Size: 1.18, Weight: 600, Color: p.Text, Top: 1.15, Bottom: 0.38},
			{Size: 1.08, Weight: 600, Color: p.Text, Top: 1.00, Bottom: 0.32},
			{Size: 1.02, Weight: 600, Color: p.Text, Top: 0.80, Bottom: 0.24},
			{Size: 0.98, Weight: 500, Color: p.Text, Top: 0.64, Bottom: 0.20},
			{Size: 0.94, Weight: 500, Color: tones.Secondary, Top: 0.54, Bottom: 0.18},
		},
	}
	applyMarkdownTableTheme(opts.Theme, t.Dark, p.Text, tones.CardBorder, compactViewport, compact)
	if compact {
		opts.Theme.BlockSpacing = 0.3
		opts.Theme.ItemSpacing = 0.14
		for i := range opts.Theme.Headings {
			opts.Theme.Headings[i].Top *= 0.5
			opts.Theme.Headings[i].Bottom *= 0.7
		}
	} else {
		if compactViewport {
			opts.Theme.CodeSize = 0.86
			opts.Theme.CodeBlockPadding = 0.70
		}
		a.configureMarkdownCodeBlock(opts, blockID)
		opts.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
			"mermaid": func(mc *ui.Context, b *markdown.CodeBlockView) {
				curDark := mc.Theme().Dark
				curP := a.themePalette(curDark, kit.Colors(curDark))
				a.renderMermaidBlock(mc, curP, b)
			},
		}
	}
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		pv: pv, blockID: blockID, serverID: serverID, projectRoot: projectRoot, remoteFS: remoteFS, tx: tx,
	})
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentTraceMarkdownOptions(c *ui.Context, args agentMarkdownOptsArgs) *markdown.Options {
	t, p, tones, pv, blockID, projectRoot, tx := args.t, args.p, args.tones, args.pv, args.blockID, args.projectRoot, args.tx
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
	compactViewport := a.viewport.IsCompact()
	fontSize := max(12, a.scaledDocFont(12.5))
	lineHeight := max(1.42, a.proseLineHeight()-0.06)
	key := agentMdOptsKey{
		inited:          true,
		dark:            t.Dark,
		uiFont:          a.uiFontFamily(),
		monoFont:        a.monoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		blockID:         blockID,
		serverID:        serverID,
		projectRoot:     projectRoot,
		remoteFS:        remoteFS,
		compactViewport: compactViewport,
		textColor:       p.Text,
		mutedColor:      tones.Secondary,
		accentColor:     p.Accent,
		cardBg:          tones.CardBg,
		cardBorder:      tones.CardBorder,
	}
	var opts *markdown.Options
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.mdLayout.traceMdOptsLight
		cachedKey = &pv.mdLayout.traceMdOptsKeyLight
		if t.Dark {
			slot = &pv.mdLayout.traceMdOptsDark
			cachedKey = &pv.mdLayout.traceMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, false)
		pv.mdLayout.mdFrameServices = c.Services()
		pv.mdLayout.mdFrameTx = tx
	} else {
		opts = &markdown.Options{
			ShareSelection: true,
		}
	}
	opts.Reveal = nil
	if cachedKey != nil && *cachedKey == key && opts.Theme != nil {
		return opts
	}
	opts.Theme = &markdown.Theme{
		Font:                key.uiFont,
		CodeFont:            key.monoFont,
		FontSize:            fontSize,
		LineHeight:          lineHeight,
		CodeLineHeight:      max(1.28, a.proseLineHeight()-0.12),
		CodeSize:            0.92,
		Text:                tones.Secondary,
		Strong:              p.Text.Mix(tones.Secondary, 0.25),
		Muted:               tones.Tertiary,
		Link:                p.Accent,
		Code:                p.Text.Alpha(0.86),
		CodeBackground:      tones.CardBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     12,
		CodeBlockPadding:    0.86,
		BlockSpacing:        0.5,
		ItemSpacing:         0.28,
		ListIndent:          1.15,
		QuoteBar:            tones.Rail,
		QuoteText:           tones.Secondary,
	}
	applyMarkdownTableTheme(opts.Theme, t.Dark, p.Text, tones.CardBorder, compactViewport, false)
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		pv: pv, blockID: blockID, serverID: serverID, projectRoot: projectRoot, remoteFS: remoteFS, tx: tx,
	})
	a.configureMarkdownCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func (a *app) agentCardMarkdownOptions(c *ui.Context, args agentMarkdownOptsArgs) *markdown.Options {
	t, p, tones, ct, pv, blockID, projectRoot, tx := args.t, args.p, args.tones, args.ct, args.pv, args.blockID, args.projectRoot, args.tx
	serverID := normalizeServerID(a.blockWorkspaceServerIDByID(blockID))
	remoteFS := a.usesGatewayFS(serverID)
	compactViewport := a.viewport.IsCompact()
	fontSize := a.scaledDocFont(11.5)
	lineHeight := max(1.25, a.proseLineHeight()-0.08)
	key := agentMdOptsKey{
		inited:          true,
		dark:            t.Dark,
		uiFont:          a.uiFontFamily(),
		monoFont:        a.monoFontFamily(),
		fontSize:        fontSize,
		lineHeight:      lineHeight,
		blockID:         blockID,
		serverID:        serverID,
		projectRoot:     projectRoot,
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
	var cachedKey *agentMdOptsKey
	if pv != nil {
		slot := &pv.mdLayout.cardMdOptsLight
		cachedKey = &pv.mdLayout.cardMdOptsKeyLight
		if t.Dark {
			slot = &pv.mdLayout.cardMdOptsDark
			cachedKey = &pv.mdLayout.cardMdOptsKeyDark
		}
		opts = acquireAgentMarkdownOptionsSlot(slot, cachedKey, blockID, serverID, projectRoot, remoteFS, true)
		pv.mdLayout.mdFrameServices = c.Services()
		pv.mdLayout.mdFrameTx = tx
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
		CodeLineHeight:      max(1.20, a.proseLineHeight()-0.16),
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
			{Size: 1.16, Weight: 600, Color: p.Text, Top: 0.48, Bottom: 0.20},
			{Size: 1.10, Weight: 600, Color: p.Text, Top: 0.44, Bottom: 0.18},
			{Size: 1.05, Weight: 600, Color: p.Text, Top: 0.38, Bottom: 0.14},
			{Size: 1.00, Weight: 600, Color: p.Text, Top: 0.32, Bottom: 0.12},
			{Size: 0.97, Weight: 500, Color: p.Text, Top: 0.28, Bottom: 0.10},
			{Size: 0.94, Weight: 500, Color: tones.Secondary, Top: 0.28, Bottom: 0.10},
		},
	}
	if compactViewport {
		opts.Theme.TableCellPadding = [2]float32{0.56, 0.38}
		opts.Theme.TableMaxColumn = 13.5
	}
	a.configureAgentMarkdownLinks(c, opts, agentMarkdownLinkArgs{
		pv: pv, blockID: blockID, serverID: serverID, projectRoot: projectRoot, remoteFS: remoteFS, tx: tx,
	})
	a.configureMarkdownCodeBlock(opts, blockID)
	if cachedKey != nil {
		*cachedKey = key
	}
	return opts
}

func agentPromptSuggestionDismissKey(sessionID, turnID string) string {
	return sessionID + "\x00" + turnID
}

func (a *app) agentIsPromptSuggestionDismissed(sessionID, turnID string) bool {
	if a == nil || sessionID == "" || turnID == "" || len(a.agent.dismissedSuggestions) == 0 {
		return false
	}
	return a.agent.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)]
}

func (a *app) agentDismissPromptSuggestion(sessionID, turnID string) {
	if a == nil || sessionID == "" || turnID == "" {
		return
	}
	if a.agent.dismissedSuggestions == nil {
		a.agent.dismissedSuggestions = make(map[string]bool)
	}
	a.agent.dismissedSuggestions[agentPromptSuggestionDismissKey(sessionID, turnID)] = true
}

func (a *app) agentOfferedPromptSuggestion(blk *UIBlock, pv *agentPaneView, sv *agentSessionView, running, isDraft bool) string {
	if a == nil || isDraft || running || blk == nil || blk.SessionID == "" || pv == nil || sv == nil {
		return ""
	}
	if !a.promptSuggestionsEnabledForSession(blk.SessionID) {
		return ""
	}
	if pv.creating.creatingSession || a.agentVoiceIsActive(blk.ID) {
		return ""
	}
	if pv.draft != "" || agentHasSendableContent(pv) || len(sv.pendingRequests) > 0 || len(sv.schedUI.queuedTurns) > 0 {
		return ""
	}
	if pv.pickerUI.modelPickerOpen || pv.reqDeck.reviewPopoverOpen || pv.reqDeck.contextPopoverOpen || pv.reqDeck.creationPopoverOpen || pv.wsGitA.workspacePopoverOpen || pv.tdLayout.tdCommitDialogOpen || pv.tdMenusB.tdScriptModalOpen {
		return ""
	}
	if sv.activeTurnID != "" || sv.status == "running" || sv.interrupted || sv.status == "interrupted" || sv.status == "error" {
		return ""
	}
	sess, ok := a.agentFindSession(blk.SessionID)
	if !ok || sess.IsCreation() || sess.HasActiveWork() {
		return ""
	}
	if sv.promptSuggestion == nil {
		return ""
	}
	tid := strings.TrimSpace(sv.promptSuggestion.TurnID)
	text := strings.TrimSpace(sv.promptSuggestion.Text)
	if tid == "" || text == "" {
		return ""
	}
	if sv.latestTurnID != "" && sv.latestTurnID != tid {
		return ""
	}
	if a.agentIsPromptSuggestionDismissed(blk.SessionID, tid) {
		return ""
	}
	return text
}

func (a *app) applyAgentHydratePromptSuggestion(sv *agentSessionView, res agentproto.HydrateResult, statusAuthoritative bool) bool {
	if sv == nil {
		return false
	}
	if !a.promptSuggestionsEnabledForSession(res.Session.ID) {
		if sv.promptSuggestion != nil {
			sv.promptSuggestion = nil
			return true
		}
		return false
	}
	if statusAuthoritative && (res.ActiveTurnID != "" || sv.status == "running" || res.Session.HasActiveWork() || len(res.QueuedTurns) > 0 || sv.interrupted || sv.status == "error") {
		if sv.promptSuggestion != nil {
			sv.promptSuggestion = nil
			return true
		}
		return false
	}
	if res.PromptSuggestion != nil &&
		strings.TrimSpace(res.PromptSuggestion.Text) != "" &&
		strings.TrimSpace(res.PromptSuggestion.TurnID) != "" {
		tid := strings.TrimSpace(res.PromptSuggestion.TurnID)
		txt := strings.TrimSpace(res.PromptSuggestion.Text)
		if len(res.Turns) == 0 || sv.latestTurnID == "" || sv.latestTurnID == tid {
			changed := sv.promptSuggestion == nil || sv.promptSuggestion.TurnID != tid || sv.promptSuggestion.Text != txt
			sv.promptSuggestion = &agentproto.PromptSuggestion{
				TurnID: tid,
				Text:   txt,
			}
			if len(res.Turns) == 0 && (sv.latestTurnID == "" || statusAuthoritative) {
				sv.latestTurnID = tid
			} else if sv.latestTurnID == "" {
				sv.latestTurnID = tid
			}
			return changed
		}
		return false
	}
	if sv.promptSuggestion != nil {
		lastTurnID := ""
		if nTurns := len(res.Turns); nTurns > 0 {
			lastTurnID = strings.TrimSpace(res.Turns[nTurns-1].TurnID)
		}
		if (lastTurnID != "" && lastTurnID != sv.promptSuggestion.TurnID) ||
			(sv.latestTurnID != "" && sv.latestTurnID != sv.promptSuggestion.TurnID) {
			sv.promptSuggestion = nil
			return true
		}
	}
	return false
}

func (a *app) clearAllPromptSuggestions() {
	if a == nil {
		return
	}
	for _, sv := range a.agent.sessions {
		if sv != nil {
			sv.promptSuggestion = nil
		}
	}
}

func (a *app) syncAgentExperimentalSettings() {
	if a == nil {
		return
	}
	a.agent.experimentalSyncSeq++
	enabled := a.prefs.Developer.PromptSuggestions
	if !enabled {
		a.clearAllPromptSuggestions()
	}
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	cfg := agentproto.ExperimentalConfig{PromptSuggestions: enabled}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = a.callServerNode(ctx, localServerID, "agent.experimental.configure", cfg, nil)
	})
}

// agentExperimentalStatusFetch is swapped in tests to make the pull-on-connect
// race deterministic; it always targets the local server client.
var agentExperimentalStatusFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ExperimentalState, error) {
	var st agentproto.ExperimentalState
	_, err := client.Call(ctx, "agent.experimental.status", nil, &st)
	return st, err
}

var agentExperimentalRunOnMain = mygo.RunOnMain

// refreshAgentExperimentalStatusAsync pulls the local server's experimental
// switches. The server stays authoritative across reconnects; a stale response
// is dropped when the user has toggled a switch in the meantime.
func (a *app) refreshAgentExperimentalStatusAsync() {
	if a == nil {
		return
	}
	if !a.hasControlBackendFor(localServerID) && !a.server.connected {
		return
	}
	client := a.activeKongdClient()
	seq := a.agent.experimentalSyncSeq
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			st  agentproto.ExperimentalState
			err error
		)
		if client != nil {
			st, err = agentExperimentalStatusFetch(ctx, client)
		} else {
			_, err = a.callServerNode(ctx, localServerID, "agent.experimental.status", nil, &st)
		}
		if err != nil {
			return
		}
		agentExperimentalRunOnMain(func() {
			if a.server.gen != gen || a.agent.experimentalSyncSeq != seq {
				return
			}
			a.applyAgentExperimentalState(st)
		})
	}()
}

func (a *app) applyAgentExperimentalState(st agentproto.ExperimentalState) {
	if a == nil {
		return
	}
	a.agent.experimentalSyncSeq++
	if !st.Config.PromptSuggestions {
		a.clearAllPromptSuggestions()
	}
	if a.prefs.Developer.PromptSuggestions != st.Config.PromptSuggestions {
		a.prefs.Developer.PromptSuggestions = st.Config.PromptSuggestions
		a.preferencesChanged()
	}
}

func (a *app) syncAgentArchivePolicySettings() {
	if a == nil {
		return
	}
	a.agent.archivePolicySyncSeq++
	cfg := agentproto.NormalizeArchivePolicyConfig(agentproto.ArchivePolicyConfig{
		SettledAfter: a.prefs.Archive.AutoArchiveSettledAfter,
	})
	if !a.hasControlBackendFor(localServerID) {
		return
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out agentproto.ArchivePolicyConfig
		if _, err := a.callServerNode(ctx, localServerID, "agent.archive_policy.configure", cfg, &out); err == nil {
			var idx agentproto.IndexSnapshot
			if _, idxErr := a.callServerNode(ctx, localServerID, "agent.index.list", kongproto.AgentIndexListInput{OmitArchived: true}, &idx); idxErr == nil {
				a.agentRunMain(func() {
					a.recordLocalAgentIndex(idx)
					a.pruneStaleBlockSessions()
					a.invalidateAllWindows()
				})
			}
		}
	})
}

var agentArchivePolicyFetch = func(ctx context.Context, client *kongrpc.Client) (agentproto.ArchivePolicyConfig, error) {
	var cfg agentproto.ArchivePolicyConfig
	_, err := client.Call(ctx, "agent.archive_policy.status", nil, &cfg)
	return cfg, err
}

func (a *app) refreshAgentArchivePolicyAsync() {
	if a == nil {
		return
	}
	if !a.hasControlBackendFor(localServerID) && !a.server.connected {
		return
	}
	client := a.activeKongdClient()
	seq := a.agent.archivePolicySyncSeq
	gen := a.server.gen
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
			_, err = a.callServerNode(ctx, localServerID, "agent.archive_policy.status", nil, &cfg)
		}
		if err != nil {
			return
		}
		agentExperimentalRunOnMain(func() {
			if a.server.gen != gen || a.agent.archivePolicySyncSeq != seq {
				return
			}
			a.applyAgentArchivePolicy(cfg)
		})
	}()
}

func (a *app) applyAgentArchivePolicy(cfg agentproto.ArchivePolicyConfig) {
	if a == nil {
		return
	}
	a.agent.archivePolicySyncSeq++
	norm := agentproto.NormalizeArchivePolicyConfig(cfg)
	if a.prefs.Archive.AutoArchiveSettledAfter != norm.SettledAfter {
		a.prefs.Archive.AutoArchiveSettledAfter = norm.SettledAfter
		a.preferencesChanged()
	}
}
