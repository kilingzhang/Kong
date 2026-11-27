package main

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/locales"
)

const maxCachedInlineRyugiPreviews = 6

type inlineRyugiKey struct {
	serverID, sessionID, projectRoot, kind, slug string
}

type inlineRyugiChoice struct {
	open, dismissed inlineRyugiKey
	revision        inlineRyugiRevision
	latest          inlineRyugiReview
	revealBlockID   string
}

type inlineRyugiRevision struct {
	round         int
	submitted     bool
	receiptID     string
	submittedAtMs int64
}

type inlineRyugiReview struct {
	key      inlineRyugiKey
	revision inlineRyugiRevision
}

type inlineRyugiPreview struct {
	key             inlineRyugiKey
	surface         *rightPanelSurface
	rightPanelID    string
	fullscreen      bool
	lastUsed        uint64
	customHeight    float32
	resizeDragBase  float32
	resizeDragTotal float32
	resizing        bool
}

type inlineRyugiState struct {
	choices  map[string]inlineRyugiChoice
	previews map[inlineRyugiKey]*inlineRyugiPreview
	titles   map[string]string
	sequence uint64
}

func inlineRyugiTitleCacheKey(serverID, projectRoot, kind, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return normalizeServerID(serverID) + "\x00" + strings.TrimSpace(projectRoot) + "\x00" + strings.ToLower(strings.TrimSpace(kind)) + "\x00" + id
}

func isPlaceholderArtifactTitle(card agentsvc.ArtifactCardMeta) bool {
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

func (a *app) rememberInlineRyugiTitle(preview *extensionArtifactPreview, title string) {
	title = strings.TrimSpace(title)
	if preview == nil || title == "" {
		return
	}
	if a.subsystems.extUI.inlineRyugi.titles == nil {
		a.subsystems.extUI.inlineRyugi.titles = make(map[string]string)
	}
	card := preview.card
	if k := inlineRyugiTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.Slug); k != "" {
		a.subsystems.extUI.inlineRyugi.titles[k] = title
	}
	if k := inlineRyugiTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.OpaqueID); k != "" {
		a.subsystems.extUI.inlineRyugi.titles[k] = title
	}
}

func (a *app) resolvedInlineRyugiTitle(preview *extensionArtifactPreview) string {
	if preview == nil {
		return ""
	}
	card := preview.card
	if !isPlaceholderArtifactTitle(card) {
		return strings.TrimSpace(card.Title)
	}
	if titles := a.subsystems.extUI.inlineRyugi.titles; titles != nil {
		if t := titles[inlineRyugiTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.Slug)]; t != "" {
			return t
		}
		if t := titles[inlineRyugiTitleCacheKey(preview.serverID, card.ProjectRoot, card.Kind, card.OpaqueID)]; t != "" {
			return t
		}
	}
	return firstNonEmptyString(card.Title, card.Slug)
}

func isInlineRyugiArtifact(card *agentsvc.ArtifactCardMeta) bool {
	if card == nil || strings.TrimSpace(card.Slug) == "" {
		return false
	}
	pluginID := strings.TrimSpace(card.PluginID)
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	return (pluginID == "" || pluginID == "ryugi") && (kind == "document" || kind == "artboard")
}

func (a *app) inlineRyugiArtifactKey(p *extensionArtifactPreview) inlineRyugiKey {
	sessionID := qualifyServerEntityID(p.serverID, p.card.SessionID)
	if blk := a.ensureLayout().Blocks[p.anchorBlockID]; blk != nil && blk.SessionID != "" {
		sessionID = blk.SessionID
	}
	key := inlineRyugiKey{p.serverID, sessionID, p.card.ProjectRoot, p.card.Kind, p.card.Slug}
	if p.card.OpaqueID != "" && p.card.OpaqueID != p.card.Slug {
		alias := key
		alias.slug = p.card.OpaqueID
		choice := a.subsystems.extUI.inlineRyugi.choices[sessionID]
		if a.subsystems.extUI.inlineRyugi.previews[alias] != nil || choice.open == alias || choice.dismissed == alias {
			return alias
		}
	}
	return key
}

func ryugiReviewRevision(card agentsvc.ArtifactCardMeta) inlineRyugiRevision {
	revision := inlineRyugiRevision{round: card.Round, submitted: card.Status == "submitted"}
	if card.Feedback != nil {
		revision.receiptID = card.Feedback.EventID
		revision.submittedAtMs = card.Feedback.SubmittedAtMs
	}
	return revision
}

func (a *app) latestInlineRyugiReview(blockID string, sv *agentSessionView) inlineRyugiReview {
	if sv == nil || sv.latestRyugiReview == nil {
		return inlineRyugiReview{}
	}
	preview := a.extensionArtifactPreviewFor(blockID, "", *sv.latestRyugiReview.ArtifactCard)
	return inlineRyugiReview{a.inlineRyugiArtifactKey(preview), ryugiReviewRevision(preview.card)}
}

func (a *app) reconcileInlineRyugiChoice(blockID string, sv *agentSessionView) {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || sv == nil {
		return
	}
	choice, ok := a.subsystems.extUI.inlineRyugi.choices[blk.SessionID]
	if !ok {
		return
	}
	latest := a.latestInlineRyugiReview(blockID, sv)
	if latest != (inlineRyugiReview{}) && latest != choice.latest {
		delete(a.subsystems.extUI.inlineRyugi.choices, blk.SessionID)
		return
	}
	key := choice.open
	if key == (inlineRyugiKey{}) {
		key = choice.dismissed
	}
	if item := sv.ryugiReviewItem(key.kind, key.slug); item != nil && ryugiReviewRevision(*item.ArtifactCard) != choice.revision {
		delete(a.subsystems.extUI.inlineRyugi.choices, blk.SessionID)
	}
}

func (a *app) selectInlineRyugiArtifact(preview *extensionArtifactPreview, expand bool) {
	st := &a.subsystems.extUI.inlineRyugi
	if st.choices == nil {
		st.choices = make(map[string]inlineRyugiChoice)
	}
	key := a.inlineRyugiArtifactKey(preview)
	choice := inlineRyugiChoice{
		revision: ryugiReviewRevision(preview.card),
		latest:   a.latestInlineRyugiReview(preview.anchorBlockID, a.agent.sessions[key.sessionID]),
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

// openInlineRyugiArtifact selects an existing transcript card. The transcript
// creates a page only when it actually renders the expanded card.
func (a *app) openInlineRyugiArtifact(blockID, serverID string, card agentsvc.ArtifactCardMeta) bool {
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || !isInlineRyugiArtifact(&card) {
		return false
	}
	sv := a.agent.sessions[blk.SessionID]
	if sv == nil {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	item := sv.ryugiReviewItem(kind, strings.TrimSpace(card.Slug))
	if item == nil {
		item = sv.ryugiReviewItem(kind, card.OpaqueID)
	}
	if item == nil {
		return false
	}
	preview := a.extensionArtifactPreviewFor(blockID, serverID, *item.ArtifactCard)
	a.selectInlineRyugiArtifact(preview, true)
	sessionID := a.inlineRyugiArtifactKey(preview).sessionID
	choice := a.subsystems.extUI.inlineRyugi.choices[sessionID]
	choice.revealBlockID = blockID
	a.subsystems.extUI.inlineRyugi.choices[sessionID] = choice
	if pv := a.agent.panes[blockID]; pv != nil {
		pv.creating.pinnedBottom = false
	}
	return true
}

func (a *app) hasPendingInlineRyugiReveal(blockID, sessionID string) bool {
	if blockID == "" || sessionID == "" {
		return false
	}
	choice, ok := a.subsystems.extUI.inlineRyugi.choices[sessionID]
	return ok && choice.open != (inlineRyugiKey{}) && choice.revealBlockID == blockID
}

func (a *app) ensureInlineRyugiPreview(preview *extensionArtifactPreview, key inlineRyugiKey) *inlineRyugiPreview {
	st := &a.subsystems.extUI.inlineRyugi
	if st.previews == nil {
		st.previews = make(map[inlineRyugiKey]*inlineRyugiPreview)
	}
	page := st.previews[key]
	if page == nil {
		page = &inlineRyugiPreview{key: key}
		page.surface = &rightPanelSurface{
			Kind:             rpKindBrowser,
			Title:            a.resolvedInlineRyugiTitle(preview),
			RelPath:          "ext:" + preview.card.PluginID,
			ExtensionPreview: preview,
			InlineRyugi:      page,
		}
		st.previews[key] = page
		a.trimInlineRyugiPreviews(page)
	}
	st.sequence++
	page.lastUsed = st.sequence
	page.surface.Title = a.resolvedInlineRyugiTitle(preview)
	if !page.hosted() && !page.surface.BrowserRefreshing &&
		(page.surface.ExtensionPreview.anchorBlockID == preview.anchorBlockID || !a.inlineRyugiCanFinish(page, page.surface.ExtensionPreview)) {
		page.surface.ExtensionPreview = preview
	}
	return page
}

func (p *inlineRyugiPreview) hosted() bool {
	return p.rightPanelID != "" || p.fullscreen
}

// Shared pages are mounted in just one native container. Returning from a
// split or fullscreen detaches it without destroying the live page.
func (a *app) detachInlineRyugiSurface(s *rightPanelSurface) bool {
	if s.InlineRyugi == nil {
		return false
	}
	s.InlineRyugi.rightPanelID = ""
	s.InlineRyugi.fullscreen = false
	a.trimInlineRyugiPreviews(s.InlineRyugi)
	return true
}

func (a *app) presentInlineRyugiPreview(blockID string, page *inlineRyugiPreview) {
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

func (a *app) inlineRyugiCanFinish(page *inlineRyugiPreview, preview *extensionArtifactPreview) bool {
	if a.winLifecycle.windowMinimized || a.backgrounded {
		return false
	}
	if page.fullscreen {
		return true
	}
	if page.rightPanelID != "" {
		return a.inlineRyugiBlockVisible(page.rightPanelID)
	}
	choice := a.subsystems.extUI.inlineRyugi.choices[page.key.sessionID]
	if choice.dismissed == page.key || (choice.open != (inlineRyugiKey{}) && choice.open != page.key) {
		return false
	}
	sv := a.agent.sessions[page.key.sessionID]
	if choice.open == (inlineRyugiKey{}) && sv != nil && len(sv.ryugiReviewItems) > 0 &&
		a.latestInlineRyugiReview(preview.anchorBlockID, sv).key != page.key {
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
				return a.inlineRyugiBlockVisible(parent)
			}
		}
		return false
	}
	return a.subsystems.extUI.mobilePreview == nil && a.inlineRyugiBlockVisible(anchor)
}

func (a *app) inlineRyugiBlockVisible(blockID string) bool {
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

func (a *app) trimInlineRyugiPreviews(keep *inlineRyugiPreview) {
	st := &a.subsystems.extUI.inlineRyugi
	cached := 0
	var oldest *inlineRyugiPreview
	for _, page := range st.previews {
		if page.hosted() {
			continue
		}
		cached++
		if page != keep && (oldest == nil || page.lastUsed < oldest.lastUsed) {
			oldest = page
		}
	}
	if cached > maxCachedInlineRyugiPreviews && oldest != nil {
		a.removeInlineRyugiPreview(oldest)
	}
}

func (a *app) removeInlineRyugiPreview(page *inlineRyugiPreview) {
	delete(a.subsystems.extUI.inlineRyugi.previews, page.key)
	s := page.surface
	s.InlineRyugi = nil
	switch {
	case page.fullscreen && a.subsystems.extUI.mobilePreview == s:
		a.closeMobileExtensionPreview()
	case page.rightPanelID != "" && a.paneMaps.rightPanels[page.rightPanelID] != nil:
		a.closeRightPanelSurface(page.rightPanelID, a.paneMaps.rightPanels[page.rightPanelID], s.ID)
	default:
		a.destroyRightPanelSurfaceResources("", s)
	}
}

func (a *app) closeInlineRyugiSession(sessionID string) {
	delete(a.subsystems.extUI.inlineRyugi.choices, sessionID)
	for _, page := range a.subsystems.extUI.inlineRyugi.previews {
		if page.key.sessionID == sessionID {
			a.removeInlineRyugiPreview(page)
		}
	}
}

func (a *app) closeAllInlineRyugi() {
	for _, page := range a.subsystems.extUI.inlineRyugi.previews {
		a.removeInlineRyugiPreview(page)
	}
	a.subsystems.extUI.inlineRyugi = inlineRyugiState{}
}

func (a *app) renderInlineRyugiArtifact(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	blockID string, item *agentRenderItem, autoOpen bool, statusLabel string,
) {
	preview := a.extensionArtifactPreviewFor(blockID, "", *item.ArtifactCard)
	key := a.inlineRyugiArtifactKey(preview)
	choice := a.subsystems.extUI.inlineRyugi.choices[key.sessionID]
	if (choice.open == key || choice.dismissed == key) && choice.revision != ryugiReviewRevision(preview.card) {
		delete(a.subsystems.extUI.inlineRyugi.choices, key.sessionID)
		choice = inlineRyugiChoice{}
	}
	opened := choice.open == key || (choice.open == (inlineRyugiKey{}) && autoOpen && choice.dismissed != key)
	var page *inlineRyugiPreview
	if opened {
		page = a.ensureInlineRyugiPreview(preview, key)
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
		a.subsystems.extUI.inlineRyugi.choices[key.sessionID] = choice
	}
	frame.Children(func() {
		ui.Row(c).FillWidth().MinHeight(headerHeight).Padding(2, 5, 2, 8).
			AlignItems(ui.Center).Gap(3).Children(func() {
			disclosureLabel, disclosureIcon := tx.ExtArtifactOpenPreview(), wsChevronRightIcon
			if opened {
				disclosureLabel, disclosureIcon = tx.ExtArtifactCollapsePreview(), wsChevronDownIcon
			}
			btn := ui.ButtonBase(c.Key(keyBase+"-toggle")).MinHeight(headerHeight-4).
				Grow(1).MinWidth(0).Padding(3, 5).Radius(8).Label(disclosureLabel).
				OnClick(func() { a.selectInlineRyugiArtifact(preview, !opened) })
			if touchHover(c, btn) {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
					disclosureIcon.actionView(c, tones.Secondary).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, a.resolvedInlineRyugiTitle(preview)).FontSize(13).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…")
						meta := "Ryugi · " + kind
						if statusLabel != "" {
							meta += " · " + statusLabel
						}
						ui.Text(c, meta).FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					})
				})
			})
			if page != nil {
				if !page.hosted() {
					a.renderRyugiHeaderButton(c, p, keyBase+"-refresh", tx.RpBrowserReload(), refreshIcon, actionSize,
						page.surface.BrowserRefreshing, func() { a.reloadRightPanelBrowser(page.surface) })
				}
				a.renderRyugiHeaderButton(c, p, keyBase+"-larger", tx.ExtArtifactOpenLargerPreview(), zoomIcon, actionSize,
					false, func() { a.presentInlineRyugiPreview(blockID, page) })
			}
		})
		if summary := strings.TrimSpace(card.Summary); summary != "" {
			ui.Text(c, summary).FillWidth().Padding(0, 13, 8, 28).
				FontSize(11.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
		}
		if page == nil || page.hosted() || page.surface.ExtensionPreview.anchorBlockID != blockID {
			return
		}
		height, minH, maxH := a.inlineRyugiPreviewHeight(c, blockID, page, headerHeight, touch)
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
			hovered := touchHover(c, grip)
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

func (a *app) inlineRyugiPreviewHeight(
	c *ui.Context, blockID string, page *inlineRyugiPreview, headerHeight float32, touch bool,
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

func (a *app) renderRyugiHeaderButton(c *ui.Context, p uiPalette, key, label string, icon iconRef, size float32, disabled bool, click func()) {
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).Radius(8).Center().
		Label(label).Tooltip(label).Disabled(disabled)
	if touchHover(c, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { icon.actionView(c, p.Muted) })
	b.OnClick(click)
}

func (a *app) renderExtensionPage(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages, s *rightPanelSurface, rounded bool) {
	needsLoad := s.BrowserURL == "" || (a.winLifecycle.runtimeReady && (s.BrowserView == nil || s.BrowserView.IsDestroyed()))
	if page := s.InlineRyugi; page != nil && !c.WindowHidden() && needsLoad && s.BrowserErr == "" &&
		!s.BrowserRefreshing && a.inlineRyugiCanFinish(page, s.ExtensionPreview) {
		a.loadExtensionArtifactPreview(s.ExtensionPreview, s)
	}
	switch {
	case s.BrowserErr != "":
		ui.Column(c.Key("ryugi-page-error")).Grow(1).FillWidth().Center().Padding(7, 12).Gap(6).Children(func() {
			ui.Text(c, s.BrowserErr).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retry := tx.UpdatesActionRetry()
			ht := float32(25)
			if !a.isDesktopPlatform() || a.useTouchUI(c) {
				ht = 44
			}
			b := ui.ButtonBase(c.Key("ryugi-page-retry")).MinHeight(ht).Padding(0, 12).
				Radius(8).Center().Background(p.Canvas).Border(0.5, p.Border).Label(retry).
				OnClick(func() { a.reloadRightPanelBrowser(s) })
			b.Children(func() { ui.Text(c, retry).FontSize(12).TextColor(p.Text) })
		})
	case s.BrowserView != nil && !s.BrowserView.IsDestroyed():
		web := ui.WebView(c.Key("ryugi-page-view"), s.BrowserView).Grow(1).FillWidth().MinHeight(0)
		if rounded {
			web.Radius(8).Clip()
		}
	case s.BrowserRefreshing:
		ui.Column(c.Key("ryugi-page-loading")).Grow(1).FillWidth().Center().Gap(8).Children(func() {
			renderPixelOrbitSpinner(c, 18, t.Dark, p, a.agentMotionDisabled(c))
			ui.Text(c, tx.ExtArtifactLoadingPreview()).FontSize(12).TextColor(p.Muted)
		})
	}
}
