package main

import (
	"kong/internal/agentproto"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

const maxCachedInlineArtideckPreviews = 6

type inlineArtideckKey struct {
	serverID, sessionID, projectRoot, kind, slug string
}

type inlineArtideckChoice struct {
	open, dismissed inlineArtideckKey
	revision        inlineArtideckRevision
	latest          inlineArtideckReview
	revealBlockID   string
}

type inlineArtideckRevision struct {
	round         int
	submitted     bool
	receiptID     string
	submittedAtMs int64
}

type inlineArtideckReview struct {
	key      inlineArtideckKey
	revision inlineArtideckRevision
}

type inlineArtideckPreview struct {
	key             inlineArtideckKey
	surface         *rightPanelSurface
	rightPanelID    string
	fullscreen      bool
	lastUsed        uint64
	customHeight    float32
	resizeDragBase  float32
	resizeDragTotal float32
	resizing        bool
}

type inlineArtideckState struct {
	choices  map[string]inlineArtideckChoice
	previews map[inlineArtideckKey]*inlineArtideckPreview
	titles   map[string]string
	sequence uint64
}

func inlineArtideckTitleCacheKey(serverID, projectRoot, kind, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return normalizeServerID(serverID) + "\x00" + strings.TrimSpace(projectRoot) + "\x00" + strings.ToLower(strings.TrimSpace(kind)) + "\x00" + id
}

func isPlaceholderArtifactTitle(card agentproto.ArtifactCardMeta) bool {
	title := strings.TrimSpace(card.Title)
	if title == "" {
		return true
	}
	return title == card.Slug ||
		title == card.OpaqueID ||
		title == card.Kind+" / "+card.Slug ||
		title == card.Kind+"/"+card.Slug ||
		(card.OpaqueID != "" && (title == card.Kind+" / "+card.OpaqueID || title == card.Kind+"/"+card.OpaqueID))
}

func (a *app) rememberInlineArtideckTitle(preview *extensionArtifactPreview, title string) {
	title = strings.TrimSpace(title)
	if preview == nil || title == "" {
		return
	}
	if a.subsystems.extUI.inlineArtideck.titles == nil {
		a.subsystems.extUI.inlineArtideck.titles = make(map[string]string)
	}
	card := preview.card
	if k := inlineArtideckTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.Slug); k != "" {
		a.subsystems.extUI.inlineArtideck.titles[k] = title
	}
	if k := inlineArtideckTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.OpaqueID); k != "" {
		a.subsystems.extUI.inlineArtideck.titles[k] = title
	}
}

func (a *app) resolvedInlineArtideckTitle(preview *extensionArtifactPreview) string {
	if preview == nil {
		return ""
	}
	card := preview.card
	if !isPlaceholderArtifactTitle(card) {
		return strings.TrimSpace(card.Title)
	}
	if titles := a.subsystems.extUI.inlineArtideck.titles; titles != nil {
		if t := titles[inlineArtideckTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.Slug)]; t != "" {
			return t
		}
		if t := titles[inlineArtideckTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.OpaqueID)]; t != "" {
			return t
		}
	}
	return firstNonEmptyString(card.Title, card.Slug)
}

func isInlineArtideckArtifact(card *agentproto.ArtifactCardMeta) bool {
	if card == nil || strings.TrimSpace(card.Slug) == "" {
		return false
	}
	pluginID := strings.TrimSpace(card.PluginID)
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	return (pluginID == "" || agentproto.IsArtideckPluginID(pluginID)) && (kind == "document" || kind == "artboard")
}

func (a *app) inlineArtideckArtifactKey(p *extensionArtifactPreview) inlineArtideckKey {
	sessionID := qualifyServerEntityID(p.serverID, p.card.SessionID)
	if blk := a.ensureLayout().Blocks[p.anchorBlockID]; blk != nil && blk.SessionID != "" {
		sessionID = blk.SessionID
	}
	key := inlineArtideckKey{p.serverID, sessionID, p.card.ProjectRoot, p.card.Kind, p.card.Slug}
	if p.card.OpaqueID != "" && p.card.OpaqueID != p.card.Slug {
		alias := key
		alias.slug = p.card.OpaqueID
		choice := a.subsystems.extUI.inlineArtideck.choices[sessionID]
		if a.subsystems.extUI.inlineArtideck.previews[alias] != nil || choice.open == alias || choice.dismissed == alias {
			return alias
		}
	}
	return key
}

func artideckReviewRevision(card agentproto.ArtifactCardMeta) inlineArtideckRevision {
	revision := inlineArtideckRevision{round: card.Round, submitted: card.Status == "submitted"}
	if card.Feedback != nil {
		revision.receiptID = card.Feedback.EventID
		revision.submittedAtMs = card.Feedback.SubmittedAtMs
	}
	return revision
}

func (a *app) latestInlineArtideckReview(blockID string, sv *agentSessionView) inlineArtideckReview {
	if sv == nil || sv.latestArtideckReview == nil {
		return inlineArtideckReview{}
	}
	preview := a.extensionArtifactPreviewFor(blockID, "", *sv.latestArtideckReview.ArtifactCard)
	return inlineArtideckReview{a.inlineArtideckArtifactKey(preview), artideckReviewRevision(preview.card)}
}

func (a *app) reconcileInlineArtideckChoice(blockID string, sv *agentSessionView) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || sv == nil {
		return
	}
	choice, ok := a.subsystems.extUI.inlineArtideck.choices[blk.SessionID]
	if !ok {
		return
	}
	latest := a.latestInlineArtideckReview(blockID, sv)
	if latest != (inlineArtideckReview{}) && latest != choice.latest {
		delete(a.subsystems.extUI.inlineArtideck.choices, blk.SessionID)
		return
	}
	key := choice.open
	if key == (inlineArtideckKey{}) {
		key = choice.dismissed
	}
	if item := sv.artideckReviewItem(key.kind, key.slug); item != nil && artideckReviewRevision(*item.ArtifactCard) != choice.revision {
		delete(a.subsystems.extUI.inlineArtideck.choices, blk.SessionID)
	}
}

func (a *app) selectInlineArtideckArtifact(preview *extensionArtifactPreview, expand bool) {
	st := &a.subsystems.extUI.inlineArtideck
	if st.choices == nil {
		st.choices = make(map[string]inlineArtideckChoice)
	}
	key := a.inlineArtideckArtifactKey(preview)
	choice := inlineArtideckChoice{
		revision: artideckReviewRevision(preview.card),
		latest:   a.latestInlineArtideckReview(preview.anchorBlockID, a.agent.sessions[key.sessionID]),
	}
	if expand {
		choice.open = key
		if page := st.previews[key]; page != nil && !page.hosted() && !page.surface.BrowserRefreshing {
			page.surface.ExtensionPreview = preview
		}
	} else {
		choice.dismissed = key
	}
	st.choices[key.sessionID] = choice
	a.invalidateAllWindows()
}

// openInlineArtideckArtifact selects an existing transcript card. The transcript
// creates a page only when it actually renders the expanded card.
func (a *app) openInlineArtideckArtifact(blockID, serverID string, card agentproto.ArtifactCardMeta) bool {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || !isInlineArtideckArtifact(&card) {
		return false
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv == nil {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	item := sv.artideckReviewItem(kind, strings.TrimSpace(card.Slug))
	if item == nil {
		item = sv.artideckReviewItem(kind, card.OpaqueID)
	}
	if item == nil {
		return false
	}
	preview := a.extensionArtifactPreviewFor(blockID, serverID, *item.ArtifactCard)
	a.selectInlineArtideckArtifact(preview, true)
	sessionID := a.inlineArtideckArtifactKey(preview).sessionID
	choice := a.subsystems.extUI.inlineArtideck.choices[sessionID]
	choice.revealBlockID = blockID
	a.subsystems.extUI.inlineArtideck.choices[sessionID] = choice
	if pv := a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = false
	}
	return true
}

func (a *app) hasPendingInlineArtideckReveal(blockID, sessionID string) bool {
	if blockID == "" || sessionID == "" {
		return false
	}
	choice, ok := a.subsystems.extUI.inlineArtideck.choices[sessionID]
	return ok && choice.open != (inlineArtideckKey{}) && choice.revealBlockID == blockID
}

func (a *app) ensureInlineArtideckPreview(preview *extensionArtifactPreview, key inlineArtideckKey) *inlineArtideckPreview {
	st := &a.subsystems.extUI.inlineArtideck
	if st.previews == nil {
		st.previews = make(map[inlineArtideckKey]*inlineArtideckPreview)
	}
	page := st.previews[key]
	if page == nil {
		page = &inlineArtideckPreview{key: key}
		page.surface = &rightPanelSurface{
			Kind:             rpKindBrowser,
			Title:            a.resolvedInlineArtideckTitle(preview),
			RelPath:          "ext:" + preview.card.PluginID,
			ExtensionPreview: preview,
			InlineArtideck:   page,
		}
		st.previews[key] = page
		a.trimInlineArtideckPreviews(page)
	}
	st.sequence++
	page.lastUsed = st.sequence
	page.surface.Title = a.resolvedInlineArtideckTitle(preview)
	if !page.hosted() && !page.surface.BrowserRefreshing &&
		(page.surface.ExtensionPreview.anchorBlockID == preview.anchorBlockID || !a.inlineArtideckCanFinish(page, page.surface.ExtensionPreview)) {
		page.surface.ExtensionPreview = preview
	}
	return page
}

func (p *inlineArtideckPreview) hosted() bool {
	return p.rightPanelID != "" || p.fullscreen
}

// Shared pages are mounted in just one native container. Returning from a
// split or fullscreen detaches it without destroying the live page.
func (a *app) detachInlineArtideckSurface(s *rightPanelSurface) bool {
	if s.InlineArtideck == nil {
		return false
	}
	s.InlineArtideck.rightPanelID = ""
	s.InlineArtideck.fullscreen = false
	a.trimInlineArtideckPreviews(s.InlineArtideck)
	return true
}

func (a *app) presentInlineArtideckPreview(blockID string, page *inlineArtideckPreview) {
	if !a.isDesktopPlatform() {
		if a.subsystems.extUI.mobilePreview != page.surface {
			a.closeMobileExtensionPreview()
			a.subsystems.extUI.mobilePreview = page.surface
			page.fullscreen = true
		}
	} else {
		rightPanelID := a.openRightPanelBrowserSurface(blockID, page.surface)
		if rightPanelID == "" {
			return
		}
		page.rightPanelID = rightPanelID
	}
	a.invalidateAllWindows()
}

func (a *app) inlineArtideckCanFinish(page *inlineArtideckPreview, preview *extensionArtifactPreview) bool {
	if a.winLifecycle.windowMinimized || a.backgrounded {
		return false
	}
	if page.fullscreen {
		return true
	}
	if page.rightPanelID != "" {
		return a.inlineArtideckBlockVisible(page.rightPanelID)
	}
	choice := a.subsystems.extUI.inlineArtideck.choices[page.key.sessionID]
	if choice.dismissed == page.key || (choice.open != (inlineArtideckKey{}) && choice.open != page.key) {
		return false
	}
	sv := a.agent.sessions[page.key.sessionID]
	if choice.open == (inlineArtideckKey{}) && sv != nil && len(sv.artideckReviewItems) > 0 &&
		a.latestInlineArtideckReview(preview.anchorBlockID, sv).key != page.key {
		return false
	}
	blk := a.ensureLayout().Blocks[preview.anchorBlockID]
	if blk == nil || (blk.SessionID != "" && blk.SessionID != page.key.sessionID) {
		return false
	}
	anchor := preview.anchorBlockID
	if parent := a.rightPanelOwningSubBlock(anchor); parent != "" {
		rp := a.paneMaps.rightPanels[parent]
		if rp == nil {
			return false
		}
		for _, surf := range rp.surfaces {
			if surf.ID == rp.activeSurfaceID && surf.SubBlockID == anchor {
				return a.inlineArtideckBlockVisible(parent)
			}
		}
		return false
	}
	return a.subsystems.extUI.mobilePreview == nil && a.inlineArtideckBlockVisible(anchor)
}

func (a *app) inlineArtideckBlockVisible(blockID string) bool {
	if a.usesPhoneSessionRoot() && a.compactNavA.phoneOnSessionList {
		return false
	}
	win := a.ensureLayout().activeWindow()
	if win == nil {
		return false
	}
	for _, layer := range win.Layers {
		if layer.Minimized || !splitNodeContainsBlock(layer.Layout, blockID) {
			continue
		}
		if win.ZoomedBlockID != "" && splitNodeContainsBlock(layer.Layout, win.ZoomedBlockID) {
			return win.ZoomedBlockID == blockID
		}
		return !a.compactNavA.phoneWorkspace || layer.Kind != layerKindTiled || win.FocusedBlockID == blockID ||
			!splitNodeContainsBlock(layer.Layout, win.FocusedBlockID)
	}
	return false
}

func (a *app) trimInlineArtideckPreviews(keep *inlineArtideckPreview) {
	st := &a.subsystems.extUI.inlineArtideck
	cached := 0
	var oldest *inlineArtideckPreview
	for _, page := range st.previews {
		if page.hosted() {
			continue
		}
		cached++
		if page != keep && (oldest == nil || page.lastUsed < oldest.lastUsed) {
			oldest = page
		}
	}
	if cached > maxCachedInlineArtideckPreviews && oldest != nil {
		a.removeInlineArtideckPreview(oldest)
	}
}

func (a *app) removeInlineArtideckPreview(page *inlineArtideckPreview) {
	delete(a.subsystems.extUI.inlineArtideck.previews, page.key)
	s := page.surface
	s.InlineArtideck = nil
	switch {
	case page.fullscreen && a.subsystems.extUI.mobilePreview == s:
		a.closeMobileExtensionPreview()
	case page.rightPanelID != "" && a.paneMaps.rightPanels[page.rightPanelID] != nil:
		a.closeRightPanelSurface(page.rightPanelID, a.paneMaps.rightPanels[page.rightPanelID], s.ID)
	default:
		a.destroyRightPanelSurfaceResources("", s)
	}
}

func (a *app) closeInlineArtideckSession(sessionID string) {
	delete(a.subsystems.extUI.inlineArtideck.choices, sessionID)
	for _, page := range a.subsystems.extUI.inlineArtideck.previews {
		if page.key.sessionID == sessionID {
			a.removeInlineArtideckPreview(page)
		}
	}
}

func (a *app) closeAllInlineArtideck() {
	for _, page := range a.subsystems.extUI.inlineArtideck.previews {
		a.removeInlineArtideckPreview(page)
	}
	a.subsystems.extUI.inlineArtideck = inlineArtideckState{}
}

type inlineArtideckRenderOpts struct {
	theme       *ui.Theme
	palette     kit.Palette
	tones       agentTones
	tx          locales.Messages
	blockID     string
	item        *agentRenderItem
	autoOpen    bool
	statusLabel string
}

func (a *app) renderInlineArtideckArtifact(c *ui.Context, opts inlineArtideckRenderOpts) {
	t, p, tones, tx := opts.theme, opts.palette, opts.tones, opts.tx
	blockID, item, autoOpen, statusLabel := opts.blockID, opts.item, opts.autoOpen, opts.statusLabel
	preview := a.extensionArtifactPreviewFor(blockID, "", *item.ArtifactCard)
	key := a.inlineArtideckArtifactKey(preview)
	choice := a.subsystems.extUI.inlineArtideck.choices[key.sessionID]
	if (choice.open == key || choice.dismissed == key) && choice.revision != artideckReviewRevision(preview.card) {
		delete(a.subsystems.extUI.inlineArtideck.choices, key.sessionID)
		choice = inlineArtideckChoice{}
	}
	opened := choice.open == key || (choice.open == (inlineArtideckKey{}) && autoOpen && choice.dismissed != key)
	var page *inlineArtideckPreview
	if opened {
		page = a.ensureInlineArtideckPreview(preview, key)
		if page.surface.ExtensionPreview.anchorBlockID != blockID && !page.hosted() {
			opened, page = false, nil
		}
	}

	touch := !a.isDesktopPlatform() || a.useTouchUI(c)
	headerHeight, actionSize := float32(44), float32(28)
	if touch {
		headerHeight, actionSize = 48, 44
	}
	card := preview.card
	kind := tx.ExtArtifactKindDocument()
	if card.Kind == "artboard" {
		kind = tx.ExtArtifactKindArtboard()
	}
	keyBase := "ext-art-card-" + agentItemKey(item)
	frame := ui.Column(c.Key(keyBase)).FillWidth().MinWidth(0).Radius(13).Clip().
		Background(p.SurfaceSubtle).Border(0.75, tones.CardBorder)
	if choice.open == key && choice.revealBlockID == blockID && !c.WindowHidden() {
		if pv := a.agent.panes[blockID]; pv != nil {
			pv.creating.pinnedBottom = false
		}
		frame.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
		choice.revealBlockID = ""
		a.subsystems.extUI.inlineArtideck.choices[key.sessionID] = choice
	}
	frame.Children(func() {
		ui.Row(c).FillWidth().MinHeight(headerHeight).Padding(2, 5, 2, 8).
			AlignItems(ui.Center).Gap(3).Children(func() {
			disclosureLabel, disclosureIcon := tx.ExtArtifactOpenPreview(), kit.WSChevronRightIcon
			if opened {
				disclosureLabel, disclosureIcon = tx.ExtArtifactCollapsePreview(), kit.WSChevronDownIcon
			}
			btn := ui.ButtonBase(c.Key(keyBase+"-toggle")).MinHeight(headerHeight-4).
				Grow(1).MinWidth(0).Padding(3, 5).Radius(8).Label(disclosureLabel).
				OnClick(func() { a.selectInlineArtideckArtifact(preview, !opened) })
			if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
					disclosureIcon.ActionView(c, tones.Secondary).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, a.resolvedInlineArtideckTitle(preview)).FontSize(13).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…")
						meta := "Artideck · " + kind
						if statusLabel != "" {
							meta += " · " + statusLabel
						}
						ui.Text(c, meta).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					})
				})
			})
			if page != nil {
				if !page.hosted() {
					a.renderArtideckHeaderButton(c, p, artideckHeaderButton{
						key: keyBase + "-refresh", label: tx.RpBrowserReload(), icon: kit.RefreshIcon, size: actionSize,
						disabled: page.surface.BrowserRefreshing, click: func() { a.reloadRightPanelBrowser(page.surface) },
					})
				}
				a.renderArtideckHeaderButton(c, p, artideckHeaderButton{
					key: keyBase + "-larger", label: tx.ExtArtifactOpenLargerPreview(), icon: kit.ZoomIcon, size: actionSize,
					click: func() { a.presentInlineArtideckPreview(blockID, page) },
				})
			}
		})
		if summary := strings.TrimSpace(card.Summary); summary != "" {
			ui.Text(c, summary).FillWidth().Padding(0, 13, 8, 28).
				FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
		}
		if page == nil || page.hosted() || page.surface.ExtensionPreview.anchorBlockID != blockID {
			return
		}
		height, minH, maxH := a.inlineArtideckPreviewHeight(c, blockID, page, headerHeight, touch)
		resizable := !touch && page.surface.BrowserErr == ""
		bodyPadBottom := float32(5)
		if resizable {
			bodyPadBottom = 0
		}
		ui.Column(c.Key(keyBase+"-body")).FillWidth().Height(height).Padding(0, 5, bodyPadBottom).Children(func() {
			a.renderExtensionPage(c, t, p, tx, page.surface, true)
		})
		if resizable {
			grip := ui.Row(c.Key(keyBase + "-resize")).FillWidth().Height(10).Center().
				Cursor(ui.CursorResizeNS).Role(ui.RoleSplitter).Label(tx.ExtArtifactResizePreview())
			hovered := kit.TouchHover(c, grip)
			_, dy, held := grip.Dragged()
			if grip.DoubleClicked() {
				page.customHeight = 0
				page.resizing = false
				page.resizeDragTotal = 0
				c.Invalidate()
			} else if held {
				if !page.resizing {
					page.resizing = true
					page.resizeDragBase = height
					page.resizeDragTotal = 0
				}
				if dy != 0 {
					page.resizeDragTotal += dy
					page.customHeight = min(maxH, max(minH, page.resizeDragBase+page.resizeDragTotal))
					c.Invalidate()
				}
			} else {
				page.resizing = false
				page.resizeDragTotal = 0
			}
			if _, _, ended := grip.DragEnded(); ended {
				page.resizing = false
				page.resizeDragTotal = 0
			}
			pillColor := tones.CardBorder
			if hovered || page.resizing {
				pillColor = p.Muted
			}
			grip.Children(func() {
				ui.Box(c).Size(36, 3).Radius(1.5).Background(pillColor)
			})
		}
	})
}

func (a *app) inlineArtideckPreviewHeight(
	c *ui.Context, blockID string, page *inlineArtideckPreview, headerHeight float32, touch bool,
) (height, minH, maxH float32) {
	if page != nil && page.surface != nil && page.surface.BrowserErr != "" {
		return 102, 102, 102
	}
	_, windowH := c.Size()
	availH := float32(0)
	if pv := a.agent.panes[blockID]; pv != nil {
		if pv.mdLayout.chatViewportBounds.H > 0 {
			availH = pv.mdLayout.chatViewportBounds.H
		} else if pv.scrollAnchor.lastViewportH > 0 {
			availH = pv.scrollAnchor.lastViewportH
		}
		if availH > 0 && !a.viewport.DockedComposer && pv.composerH > 0 {
			availH = max(float32(0), availH-pv.composerH-24)
		}
	}
	if availH <= 0 {
		if touch {
			availH = windowH * 0.64
		} else {
			availH = windowH * 0.72
		}
	}
	if touch {
		minH = 220
		maxFit := max(minH, availH-headerHeight-24)
		maxH = min(maxFit, 560)
		return min(maxH, max(float32(240), availH*0.72)), minH, maxH
	}
	minH = 240
	maxFit := max(minH, availH-headerHeight-32)
	autoCap := min(maxFit, 760)
	autoH := min(autoCap, max(float32(300), availH*0.76))
	maxH = max(autoCap, min(float32(960), max(minH, availH-headerHeight-12)))
	if page != nil && page.customHeight > 0 {
		return min(maxH, max(minH, page.customHeight)), minH, maxH
	}
	return autoH, minH, maxH
}

type artideckHeaderButton struct {
	key, label string
	icon       kit.IconRef
	size       float32
	disabled   bool
	click      func()
}

func (a *app) renderArtideckHeaderButton(c *ui.Context, p kit.Palette, btn artideckHeaderButton) {
	b := ui.ButtonBase(c.Key(btn.key)).Size(btn.size, btn.size).Shrink(0).Radius(8).Center().
		Label(btn.label).Tooltip(btn.label).Disabled(btn.disabled)
	if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { btn.icon.ActionView(c, p.Muted) })
	b.OnClick(btn.click)
}

func (a *app) renderExtensionPage(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, s *rightPanelSurface, rounded bool) {
	needsLoad := s.BrowserURL == "" || (a.winLifecycle.runtimeReady && (s.BrowserView == nil || s.BrowserView.IsDestroyed()))
	if page := s.InlineArtideck; page != nil && !c.WindowHidden() && needsLoad && s.BrowserErr == "" &&
		!s.BrowserRefreshing && a.inlineArtideckCanFinish(page, s.ExtensionPreview) {
		a.loadExtensionArtifactPreview(s.ExtensionPreview, s)
	}
	switch {
	case s.BrowserErr != "":
		ui.Column(c.Key("artideck-page-error")).Grow(1).FillWidth().Center().Padding(7, 12).Gap(6).Children(func() {
			ui.Text(c, s.BrowserErr).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retry := tx.UpdatesActionRetry()
			ht := float32(25)
			if !a.isDesktopPlatform() || a.useTouchUI(c) {
				ht = 44
			}
			b := ui.ButtonBase(c.Key("artideck-page-retry")).MinHeight(ht).Padding(0, 12).
				Radius(8).Center().Background(p.Canvas).Border(0.5, p.Border).Label(retry).
				OnClick(func() { a.reloadRightPanelBrowser(s) })
			b.Children(func() { ui.Text(c, retry).FontSize(12).TextColor(p.Text) })
		})
	case s.BrowserView != nil && !s.BrowserView.IsDestroyed():
		web := ui.WebView(c.Key("artideck-page-view"), s.BrowserView).Grow(1).FillWidth().MinHeight(0)
		if rounded {
			web.Radius(8).Clip()
		}
	case s.BrowserRefreshing:
		ui.Column(c.Key("artideck-page-loading")).Grow(1).FillWidth().Center().Gap(8).Children(func() {
			kit.RenderPixelOrbitSpinner(c, 18, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.ExtArtifactLoadingPreview()).FontSize(12).TextColor(p.Muted)
		})
	}
}
