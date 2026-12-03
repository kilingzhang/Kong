package extensions

import (
	"math"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// MaxCachedInlineArtideckPreviews bounds how many unhosted inline Artideck WebViews stay alive.
const MaxCachedInlineArtideckPreviews = 6

func inlineArtideckTitleCacheKey(serverID, projectRoot, kind, id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return kit.NormalizeServerID(serverID) + "\x00" + strings.TrimSpace(projectRoot) + "\x00" + strings.ToLower(strings.TrimSpace(kind)) + "\x00" + id
}

// IsPlaceholderArtifactTitle reports whether card.Title is still an auto-generated slug fallback.
func IsPlaceholderArtifactTitle(card agentproto.ArtifactCardMeta) bool {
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

// RememberInlineArtideckTitle caches a resolved WebView page title for preview's slug and opaque ID.
func (c *Controller) RememberInlineArtideckTitle(preview *ArtifactPreview, title string) {
	title = strings.TrimSpace(title)
	if preview == nil || title == "" {
		return
	}
	if c.InlineArtideck.titles == nil {
		c.InlineArtideck.titles = make(map[string]string)
	}
	card := preview.Card
	if k := inlineArtideckTitleCacheKey(preview.ServerID, card.ProjectRoot, card.Kind, card.Slug); k != "" {
		c.InlineArtideck.titles[k] = title
	}
	if k := inlineArtideckTitleCacheKey(preview.ServerID, card.ProjectRoot, card.Kind, card.OpaqueID); k != "" {
		c.InlineArtideck.titles[k] = title
	}
}

// ResolvedInlineArtideckTitle returns the best human-readable title available for preview.
func (c *Controller) ResolvedInlineArtideckTitle(preview *ArtifactPreview) string {
	if preview == nil {
		return ""
	}
	card := preview.Card
	if !IsPlaceholderArtifactTitle(card) {
		return strings.TrimSpace(card.Title)
	}
	if titles := c.InlineArtideck.titles; titles != nil {
		if t := titles[inlineArtideckTitleCacheKey(preview.ServerID, card.ProjectRoot, card.Kind, card.Slug)]; t != "" {
			return t
		}
		if t := titles[inlineArtideckTitleCacheKey(preview.ServerID, card.ProjectRoot, card.Kind, card.OpaqueID)]; t != "" {
			return t
		}
	}
	return kit.FirstNonEmptyString(card.Title, card.Slug)
}

// IsInlineArtideckArtifact reports whether card should render as an inline WebView review card.
func IsInlineArtideckArtifact(card *agentproto.ArtifactCardMeta) bool {
	return kit.IsInlineArtideckArtifact(card)
}

// InlineArtideckArtifactKey computes the cache and choice key for preview, honoring opaque ID aliases.
func (c *Controller) InlineArtideckArtifactKey(p *ArtifactPreview) InlineArtideckKey {
	sessionID := kit.QualifyServerEntityID(p.ServerID, p.Card.SessionID)
	if exists, blkSessionID, _ := c.host.BlockInfo(p.AnchorBlockID); exists && blkSessionID != "" {
		sessionID = blkSessionID
	}
	key := InlineArtideckKey{p.ServerID, sessionID, p.Card.ProjectRoot, p.Card.Kind, p.Card.Slug}
	if p.Card.OpaqueID != "" && p.Card.OpaqueID != p.Card.Slug {
		alias := key
		alias.Slug = p.Card.OpaqueID
		choice := c.InlineArtideck.Choices[sessionID]
		if c.InlineArtideck.Previews[alias] != nil || choice.Open == alias || choice.Dismissed == alias {
			return alias
		}
	}
	return key
}

// ArtideckReviewRevision snapshots the submission state of card for disclosure invalidation.
func ArtideckReviewRevision(card agentproto.ArtifactCardMeta) InlineArtideckRevision {
	revision := InlineArtideckRevision{Round: card.Round, Submitted: card.Status == "submitted"}
	if card.Feedback != nil {
		revision.ReceiptID = card.Feedback.EventID
		revision.SubmittedAtMs = card.Feedback.SubmittedAtMs
	}
	return revision
}

func (c *Controller) latestInlineArtideckReview(blockID, sessionID string) InlineArtideckReview {
	latestCard := c.host.SessionLatestArtideckCard(sessionID)
	if latestCard == nil {
		return InlineArtideckReview{}
	}
	preview := c.ArtifactPreviewFor(blockID, "", *latestCard)
	return InlineArtideckReview{
		Key:      c.InlineArtideckArtifactKey(preview),
		Revision: ArtideckReviewRevision(preview.Card),
	}
}

// ReconcileInlineArtideckChoice drops manual disclosure state when a newer review round arrives.
func (c *Controller) ReconcileInlineArtideckChoice(blockID string) {
	exists, sessionID, _ := c.host.BlockInfo(blockID)
	if !exists || sessionID == "" {
		return
	}
	choice, ok := c.InlineArtideck.Choices[sessionID]
	if !ok {
		return
	}
	latest := c.latestInlineArtideckReview(blockID, sessionID)
	if latest != (InlineArtideckReview{}) && latest != choice.Latest {
		delete(c.InlineArtideck.Choices, sessionID)
		return
	}
	key := choice.Open
	if key == (InlineArtideckKey{}) {
		key = choice.Dismissed
	}
	if card := c.host.SessionArtideckReviewCard(sessionID, key.Kind, key.Slug); card != nil &&
		ArtideckReviewRevision(*card) != choice.Revision {
		delete(c.InlineArtideck.Choices, sessionID)
	}
}

// SelectInlineArtideckArtifact records whether the user expanded or collapsed preview's inline card.
func (c *Controller) SelectInlineArtideckArtifact(preview *ArtifactPreview, expand bool) {
	st := &c.InlineArtideck
	if st.Choices == nil {
		st.Choices = make(map[string]InlineArtideckChoice)
	}
	key := c.InlineArtideckArtifactKey(preview)
	choice := InlineArtideckChoice{
		Revision: ArtideckReviewRevision(preview.Card),
		Latest:   c.latestInlineArtideckReview(preview.AnchorBlockID, key.SessionID),
	}
	if expand {
		choice.Open = key
		if page := st.Previews[key]; page != nil && !page.Hosted() && !page.Surface.BrowserRefreshing {
			page.Surface.ExtensionPreview = preview
		}
	} else {
		choice.Dismissed = key
	}
	st.Choices[key.SessionID] = choice
	c.host.InvalidateAllWindows()
}

// OpenInlineArtideckArtifact selects an existing transcript card. The transcript
// creates a page only when it actually renders the expanded card.
func (c *Controller) OpenInlineArtideckArtifact(blockID, serverID string, card agentproto.ArtifactCardMeta) bool {
	exists, sessionID, _ := c.host.BlockInfo(blockID)
	if !exists || sessionID == "" || !IsInlineArtideckArtifact(&card) {
		return false
	}
	kind := strings.ToLower(strings.TrimSpace(card.Kind))
	found := c.host.SessionArtideckReviewCard(sessionID, kind, strings.TrimSpace(card.Slug))
	if found == nil {
		found = c.host.SessionArtideckReviewCard(sessionID, kind, card.OpaqueID)
	}
	if found == nil {
		return false
	}
	preview := c.ArtifactPreviewFor(blockID, serverID, *found)
	c.SelectInlineArtideckArtifact(preview, true)
	keySessionID := c.InlineArtideckArtifactKey(preview).SessionID
	choice := c.InlineArtideck.Choices[keySessionID]
	choice.RevealBlockID = blockID
	c.InlineArtideck.Choices[keySessionID] = choice
	c.host.UnpinChatBottom(blockID)
	return true
}

// HasPendingInlineArtideckReveal reports whether blockID/sessionID is waiting to scroll to an expanded card.
func (c *Controller) HasPendingInlineArtideckReveal(blockID, sessionID string) bool {
	if blockID == "" || sessionID == "" {
		return false
	}
	choice, ok := c.InlineArtideck.Choices[sessionID]
	return ok && choice.Open != (InlineArtideckKey{}) && choice.RevealBlockID == blockID
}

// EnsureInlineArtideckPreview returns or allocates the cached preview page for key.
func (c *Controller) EnsureInlineArtideckPreview(preview *ArtifactPreview, key InlineArtideckKey) *InlineArtideckPreview {
	st := &c.InlineArtideck
	if st.Previews == nil {
		st.Previews = make(map[InlineArtideckKey]*InlineArtideckPreview)
	}
	page := st.Previews[key]
	if page == nil {
		page = &InlineArtideckPreview{Key: key}
		page.Surface = &PageSurface{
			Title:            c.ResolvedInlineArtideckTitle(preview),
			RelPath:          "ext:" + preview.Card.PluginID,
			ExtensionPreview: preview,
			InlineArtideck:   page,
		}
		st.Previews[key] = page
		c.trimInlineArtideckPreviews(page)
	}
	st.sequence++
	page.LastUsed = st.sequence
	page.Surface.Title = c.ResolvedInlineArtideckTitle(preview)
	if !page.Hosted() && !page.Surface.BrowserRefreshing &&
		(page.Surface.ExtensionPreview.AnchorBlockID == preview.AnchorBlockID || !c.InlineArtideckCanFinish(page, page.Surface.ExtensionPreview)) {
		page.Surface.ExtensionPreview = preview
	}
	return page
}

// Hosted reports whether the preview page is currently shown in a right panel or mobile overlay.
func (p *InlineArtideckPreview) Hosted() bool {
	return p.RightPanelID != "" || p.Fullscreen
}

// DetachInlineArtideckSurface detaches a shared inline page from its larger host without destroying it.
func (c *Controller) DetachInlineArtideckSurface(s *PageSurface) bool {
	if s == nil || s.InlineArtideck == nil {
		return false
	}
	s.InlineArtideck.RightPanelID = ""
	s.InlineArtideck.Fullscreen = false
	c.trimInlineArtideckPreviews(s.InlineArtideck)
	return true
}

// PresentInlineArtideckPreview pops out an inline preview into the right panel or mobile overlay.
func (c *Controller) PresentInlineArtideckPreview(blockID string, page *InlineArtideckPreview) {
	if !c.host.IsDesktopPlatform() {
		if c.MobilePreview != page.Surface {
			c.CloseMobilePreview()
			c.MobilePreview = page.Surface
			page.Fullscreen = true
		}
	} else {
		rightPanelID := c.host.OpenRightPanelBrowserPage(blockID, page.Surface)
		if rightPanelID == "" {
			return
		}
		page.RightPanelID = rightPanelID
	}
	c.host.InvalidateAllWindows()
}

// InlineArtideckBlockVisible reports whether blockID is visible enough to finish inline loading.
func (c *Controller) InlineArtideckBlockVisible(blockID string) bool {
	return c.host.BlockVisibleForInlineArtideck(blockID)
}

// InlineArtideckCanFinish reports whether page is still visible and eligible to finish loading.
func (c *Controller) InlineArtideckCanFinish(page *InlineArtideckPreview, preview *ArtifactPreview) bool {
	if c.host.WindowMinimizedOrBackgrounded() {
		return false
	}
	if page.Fullscreen {
		return true
	}
	if page.RightPanelID != "" {
		return c.host.BlockVisibleForInlineArtideck(page.RightPanelID)
	}
	choice := c.InlineArtideck.Choices[page.Key.SessionID]
	if choice.Dismissed == page.Key || (choice.Open != (InlineArtideckKey{}) && choice.Open != page.Key) {
		return false
	}
	if choice.Open == (InlineArtideckKey{}) && c.host.SessionHasArtideckReviews(page.Key.SessionID) &&
		c.latestInlineArtideckReview(preview.AnchorBlockID, page.Key.SessionID).Key != page.Key {
		return false
	}
	exists, blkSessionID, _ := c.host.BlockInfo(preview.AnchorBlockID)
	if !exists || (blkSessionID != "" && blkSessionID != page.Key.SessionID) {
		return false
	}
	anchor := preview.AnchorBlockID
	if parent, activeMatches := c.host.RightPanelOwningSubBlock(anchor); parent != "" {
		if !activeMatches {
			return false
		}
		return c.host.BlockVisibleForInlineArtideck(parent)
	}
	return c.MobilePreview == nil && c.host.BlockVisibleForInlineArtideck(anchor)
}

func (c *Controller) trimInlineArtideckPreviews(keep *InlineArtideckPreview) {
	st := &c.InlineArtideck
	cached := 0
	var oldest *InlineArtideckPreview
	for _, page := range st.Previews {
		if page.Hosted() {
			continue
		}
		cached++
		if page != keep && (oldest == nil || page.LastUsed < oldest.LastUsed) {
			oldest = page
		}
	}
	if cached > MaxCachedInlineArtideckPreviews && oldest != nil {
		c.RemoveInlineArtideckPreview(oldest)
	}
}

// RemoveInlineArtideckPreview removes page from the cache and tears down its surface resources.
func (c *Controller) RemoveInlineArtideckPreview(page *InlineArtideckPreview) {
	delete(c.InlineArtideck.Previews, page.Key)
	s := page.Surface
	s.InlineArtideck = nil
	switch {
	case page.Fullscreen:
		c.removeMobilePreviewSurface(s)
	case page.RightPanelID != "":
		c.host.CloseRightPanelPage(page.RightPanelID, s)
	default:
		c.host.DestroyPageResources(s)
	}
}

// CloseInlineArtideckSession clears disclosure choices and cached previews belonging to sessionID.
func (c *Controller) CloseInlineArtideckSession(sessionID string) {
	delete(c.InlineArtideck.Choices, sessionID)
	for _, page := range c.InlineArtideck.Previews {
		if page.Key.SessionID == sessionID {
			c.RemoveInlineArtideckPreview(page)
		}
	}
}

// CloseAllInlineArtideck removes all cached inline Artideck previews and resets state.
func (c *Controller) CloseAllInlineArtideck() {
	for _, page := range c.InlineArtideck.Previews {
		c.RemoveInlineArtideckPreview(page)
	}
	c.InlineArtideck = InlineArtideckState{}
}

// InlineArtideckRenderOpts configures rendering of an expandable inline Artideck card.
type InlineArtideckRenderOpts struct {
	Theme       *ui.Theme
	Palette     kit.Palette
	CardBorder  ui.Color
	Secondary   ui.Color
	Tx          locales.Messages
	BlockID     string
	ItemKey     string
	Card        agentproto.ArtifactCardMeta
	AutoOpen    bool
	StatusLabel string
}

// RenderInlineArtideckArtifact draws the collapsible inline Artideck review card and its WebView body.
func (c *Controller) RenderInlineArtideckArtifact(uc *ui.Context, opts InlineArtideckRenderOpts) {
	t, p, tx := opts.Theme, opts.Palette, opts.Tx
	blockID, autoOpen, statusLabel := opts.BlockID, opts.AutoOpen, opts.StatusLabel
	preview := c.ArtifactPreviewFor(blockID, "", opts.Card)
	key := c.InlineArtideckArtifactKey(preview)
	choice := c.InlineArtideck.Choices[key.SessionID]
	if (choice.Open == key || choice.Dismissed == key) && choice.Revision != ArtideckReviewRevision(preview.Card) {
		delete(c.InlineArtideck.Choices, key.SessionID)
		choice = InlineArtideckChoice{}
	}
	opened := choice.Open == key || (choice.Open == (InlineArtideckKey{}) && autoOpen && choice.Dismissed != key)
	var page *InlineArtideckPreview
	if opened {
		page = c.EnsureInlineArtideckPreview(preview, key)
		if page.Surface.ExtensionPreview.AnchorBlockID != blockID && !page.Hosted() {
			opened, page = false, nil
		}
	}

	touch := !c.host.IsDesktopPlatform() || c.host.UseTouchUI(uc)
	headerHeight, actionSize := float32(44), float32(28)
	if touch {
		headerHeight, actionSize = 48, 44
	}
	card := preview.Card
	kind := tx.ExtArtifactKindDocument()
	if card.Kind == "artboard" {
		kind = tx.ExtArtifactKindArtboard()
	}
	keyBase := "ext-art-card-" + opts.ItemKey
	frame := ui.Column(uc.Key(keyBase)).FillWidth().MinWidth(0).Radius(13).Clip().
		Background(p.SurfaceSubtle).Border(0.75, opts.CardBorder)
	if choice.Open == key && choice.RevealBlockID == blockID && !uc.WindowHidden() {
		c.host.UnpinChatBottom(blockID)
		frame.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
		choice.RevealBlockID = ""
		c.InlineArtideck.Choices[key.SessionID] = choice
	}
	frame.Children(func() {
		ui.Row(uc).FillWidth().MinHeight(headerHeight).Padding(2, 5, 2, 8).
			AlignItems(ui.Center).Gap(3).Children(func() {
			disclosureLabel, disclosureIcon := tx.ExtArtifactOpenPreview(), kit.WSChevronRightIcon
			if opened {
				disclosureLabel, disclosureIcon = tx.ExtArtifactCollapsePreview(), kit.WSChevronDownIcon
			}
			btn := ui.ButtonBase(uc.Key(keyBase+"-toggle")).MinHeight(headerHeight-4).
				Grow(1).MinWidth(0).Padding(3, 5).Radius(8).Label(disclosureLabel).
				OnClick(func() { c.SelectInlineArtideckArtifact(preview, !opened) })
			if kit.TouchHover(uc, btn) {
				btn.Background(p.Hover)
			}
			btn.Children(func() {
				ui.Row(uc).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
					disclosureIcon.ActionView(uc, opts.Secondary).Shrink(0)
					ui.Column(uc).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(uc, c.ResolvedInlineArtideckTitle(preview)).FontSize(13).FontWeight(600).
							TextColor(p.Text).SingleLine().Ellipsis("…")
						meta := "Artideck · " + kind
						if statusLabel != "" {
							meta += " · " + statusLabel
						}
						ui.Text(uc, meta).FontSize(11.5).TextColor(opts.Secondary).SingleLine().Ellipsis("…")
					})
				})
			})
			if page != nil {
				if !page.Hosted() {
					renderArtideckHeaderButton(uc, p, artideckHeaderButton{
						key: keyBase + "-refresh", label: tx.RpBrowserReload(), icon: kit.RefreshIcon, size: actionSize,
						disabled: page.Surface.BrowserRefreshing, click: func() { c.host.ReloadBrowserPage(page.Surface) },
					})
					services := uc.Services()
					renderArtideckHeaderButton(uc, p, artideckHeaderButton{
						key: keyBase + "-external", label: tx.RpBrowserOpenExternal(), icon: kit.ExternalOpenIcon, size: actionSize,
						disabled: page.Surface.BrowserURL == "",
						click:    func() { c.openRightPanelInExternalBrowser(page.Surface, services) },
					})
				}
				renderArtideckHeaderButton(uc, p, artideckHeaderButton{
					key: keyBase + "-larger", label: tx.ExtArtifactOpenLargerPreview(), icon: kit.ZoomIcon, size: actionSize,
					click: func() { c.PresentInlineArtideckPreview(blockID, page) },
				})
			}
		})
		if summary := strings.TrimSpace(card.Summary); summary != "" {
			ui.Text(uc, summary).FillWidth().Padding(0, 13, 8, 28).
				FontSize(11.5).TextColor(opts.Secondary).SingleLine().Ellipsis("…")
		}
		if page == nil || page.Hosted() || page.Surface.ExtensionPreview.AnchorBlockID != blockID {
			return
		}
		height, minH, maxH := c.InlineArtideckPreviewHeight(uc, blockID, page, headerHeight, touch)
		resizable := !touch && page.Surface.BrowserErr == ""
		bodyPadBottom := float32(5)
		bodyH := height
		var grip ui.Element
		var hovered bool
		if resizable {
			bodyPadBottom = 10
			bodyH = height + 10
			grip = ui.Row(uc.Key(keyBase + "-resize")).Absolute().Left(0).Right(0).Bottom(0).Height(10).Center().
				Cursor(ui.CursorResizeNS).Role(ui.RoleSplitter).Label(tx.ExtArtifactResizePreview())
			hovered = kit.TouchHover(uc, grip)
			btn, ok := grip.PressedButton()
			pressed := ok && btn == 0
			if grip.DoubleClicked() {
				page.CustomHeight = 0
				page.resizing = false
				page.resizeMoving = false
				height, minH, maxH = c.InlineArtideckPreviewHeight(uc, blockID, page, headerHeight, touch)
				bodyH = height + 10
				kit.ClearWorkspaceResizePhase(uc)
				uc.Invalidate()
			} else if pressed {
				grip.PressedPointer()
				_, ptrY, _ := uc.Root().PointerPosition()
				now := uc.Now()
				if !page.resizing {
					page.resizing = true
					page.resizeDragBase = height
					page.resizeStartY = ptrY
					page.resizeLastY = ptrY
					page.resizeLastMoveAt = now
					page.resizeMoving = false
				} else if math.Abs(float64(ptrY-page.resizeLastY)) >= 0.5 {
					page.resizeLastY = ptrY
					page.resizeLastMoveAt = now
					page.resizeMoving = true
					page.CustomHeight = min(maxH, max(minH, page.resizeDragBase+(ptrY-page.resizeStartY)))
					height = page.CustomHeight
					bodyH = height + 10
				} else if page.resizeMoving && now.Sub(page.resizeLastMoveAt) >= kit.ResizePauseSettleDelay {
					page.resizeMoving = false
				}
				kit.SetWorkspaceResizePhase(uc, kit.ResizeAxisVertical, page.resizeMoving, page.resizeLastMoveAt)
			} else if page.resizing {
				page.resizing = false
				page.resizeMoving = false
				kit.ClearWorkspaceResizePhase(uc)
			}
		}
		ui.Column(uc.Key(keyBase+"-body")).FillWidth().Height(bodyH).Padding(0, 5, bodyPadBottom).Children(func() {
			c.RenderPage(uc, t, p, tx, page.Surface, true)
		})
		if resizable {
			pillColor := opts.CardBorder
			if hovered || page.resizing {
				pillColor = p.Muted
			}
			grip.Children(func() {
				ui.Box(uc).Size(36, 3).Radius(1.5).Background(pillColor)
			})
		}
	})
}

// InlineArtideckPreviewHeight computes the height bounds for an expanded inline Artideck card.
func (c *Controller) InlineArtideckPreviewHeight(
	uc *ui.Context, blockID string, page *InlineArtideckPreview, headerHeight float32, touch bool,
) (height, minH, maxH float32) {
	if page != nil && page.Surface != nil && page.Surface.BrowserErr != "" {
		return 102, 102, 102
	}
	_, windowH := uc.Size()
	availH, dockedComposer, composerH := c.host.ChatViewportInfo(blockID)
	if availH > 0 && !dockedComposer && composerH > 0 {
		availH = max(float32(0), availH-composerH-24)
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
	if page != nil && page.CustomHeight > 0 {
		return min(maxH, max(minH, page.CustomHeight)), minH, maxH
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

func renderArtideckHeaderButton(uc *ui.Context, p kit.Palette, btn artideckHeaderButton) {
	b := ui.ButtonBase(uc.Key(btn.key)).Size(btn.size, btn.size).Shrink(0).Radius(8).Center().
		Label(btn.label).Tooltip(btn.label).Disabled(btn.disabled)
	if kit.TouchHover(uc, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { btn.icon.ActionView(uc, p.Muted) })
	b.OnClick(btn.click)
}

// RenderPage renders the WebView, loading spinner, or retry error surface for s.
func (c *Controller) RenderPage(uc *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, s *PageSurface, rounded bool) {
	needsLoad := s.BrowserURL == "" || (c.host.RuntimeReady() && (s.BrowserView == nil || s.BrowserView.IsDestroyed()))
	if page := s.InlineArtideck; page != nil && !uc.WindowHidden() && needsLoad && s.BrowserErr == "" &&
		!s.BrowserRefreshing && c.InlineArtideckCanFinish(page, s.ExtensionPreview) {
		c.LoadArtifactPreview(s.ExtensionPreview, s)
	}
	switch {
	case s.BrowserErr != "":
		ui.Column(uc.Key("artideck-page-error")).Grow(1).FillWidth().Center().Padding(7, 12).Gap(6).Children(func() {
			ui.Text(uc, s.BrowserErr).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			retry := tx.UpdatesActionRetry()
			ht := float32(25)
			if !c.host.IsDesktopPlatform() || c.host.UseTouchUI(uc) {
				ht = 44
			}
			b := ui.ButtonBase(uc.Key("artideck-page-retry")).MinHeight(ht).Padding(0, 12).
				Radius(8).Center().Background(p.Canvas).Border(0.5, p.Border).Label(retry).
				OnClick(func() { c.host.ReloadBrowserPage(s) })
			b.Children(func() { ui.Text(uc, retry).FontSize(12).TextColor(p.Text) })
		})
	case s.BrowserView != nil && !s.BrowserView.IsDestroyed():
		rad := float32(0)
		if rounded {
			rad = 8
		}
		bg := ui.Hex("#ffffff")
		if t.Dark {
			bg = ui.Hex("#141414")
		}
		kit.RenderResizeSmoothWebView(uc, "artideck-page-view", s.BrowserView, kit.ResizeSmoothWebViewOpts{
			Radius:     rad,
			Background: bg,
		})
	case s.BrowserRefreshing:
		ui.Column(uc.Key("artideck-page-loading")).Grow(1).FillWidth().Center().Gap(8).Children(func() {
			kit.RenderPixelOrbitSpinner(uc, 18, t.Dark, p, c.host.MotionDisabled(uc))
			ui.Text(uc, tx.ExtArtifactLoadingPreview()).FontSize(12).TextColor(p.Muted)
		})
	}
}
