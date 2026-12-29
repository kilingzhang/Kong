package workspace

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneThreadNavMeta struct {
	tiledLayer *kit.WindowLayer
	menuLayer  *kit.WindowLayer
	chatBlk    *kit.UIBlock
	menuBlk    *kit.UIBlock
	tiledIDs   []string
	sessTitle  string
	sess       agentproto.Session
	agentTitle bool
	subtitle   string
	// devices are the computers of a session that was sent to another one.
	devices     kit.SessionDevices
	engine      string
	engineLabel string
	wsCount     int
	// rowW is the nav row's inner width, which decides whether the
	// workspace pill keeps its label or folds to an icon.
	rowW float32
}

type phoneNavRenameKey struct{}

type phoneNavRenameState struct {
	open      bool
	sessionID string
	title     string
	origTitle string
	handle    ui.Handle
	needFocus bool
}

// RenderPhoneThreadNavBar renders the iOS 26 phone thread navigation bar with back
// navigation, pending count beacon, a two-line context-menu title, a workspace
// summary pill, and an overflow menu button.
func (w *Controller) RenderPhoneThreadNavBar(c *ui.Context, bar ui.TitleBar, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32) {
	if w == nil || c == nil {
		return
	}
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	var meta phoneThreadNavMeta
	if win.Side() == "" {
		meta = w.resolvePhoneThreadNavMeta(c, tx, wl, win)
	}
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	navRow, rowW := w.phoneNavRow(c, bar, t, p, h, win.IsBots())
	meta.rowW = rowW
	navRow.Children(func() {
		if !win.IsBots() {
			w.phoneNavHairline(c, p)
		}

		w.renderPhoneThreadNavBackButton(c, p, tx, disableMotion)
		if win.IsBots() {
			chat := ""
			if blk := wl.BotChatBlock(); blk != nil {
				chat = blk.SessionID
			}
			w.host.RenderBotPhoneHeader(c, p, chat)
			return
		}
		if win.Side() != "" {
			w.renderPhoneSideTitle(c, t, p, win.Side())
			return
		}
		w.renderPhoneThreadNavTitleButton(c, p, tx, wl, win, meta, disableMotion)
		w.renderPhoneThreadNavRightControls(c, p, tx, wl, win, meta, disableMotion)
	})
	if win.Side() != "" {
		return
	}
	if w.phoneThreadDetailsBlock(meta.menuBlk) {
		w.host.ThreadDetailsRenderPopoverSheet(c, t, p, tx, meta.menuBlk, navRow)
	}
	w.renderPhoneThreadNavRenameSheet(c, t, p, tx, navRow, disableMotion)
}

// phoneNavRow is the bar at the top of a screen of the phone, and how wide it
// is inside. chat gives it the color of a Bot's chat.
func (w *Controller) phoneNavRow(c *ui.Context, bar ui.TitleBar, t *ui.Theme, p kit.Palette, h float32, chat bool) (ui.Element, float32) {
	vp := w.host.Viewport()
	topInset := kit.PhoneTopSafeInset(vp, w.IsDesktopPlatform())
	rowH := max(h, kit.PhoneTopBarRowHeight)
	if vp.IsShort() && vp.KeyboardOpen {
		rowH = min(rowH, float32(36))
	}
	navH := topInset + rowH
	leftPad := max(float32(8), max(vp.SafeLeft, float32(bar.Left))+6)
	rightPad := max(float32(10), max(vp.SafeRight, float32(bar.Right))+8)
	winW, _ := c.Size()
	navRow := ui.Row(c.Key("phone-thread-nav-bar")).FillWidth().Height(navH).Shrink(0).
		Padding(topInset, rightPad, 0, leftPad).Gap(6).AlignItems(ui.Center)
	if chat {
		// The chat's own color, so the name floats over what is said, and above
		// the chat, which would cut off the shadows of the buttons.
		navRow.Background(p.Canvas).ZIndex(1)
	} else {
		kit.ApplyMobileTopBarFrostedGlass(c, navRow, kit.PhonePageCanvas(t.Dark, p), w.IsDesktopPlatform(), kit.MobileGlassContextActive(c))
	}
	if w.IsDesktopPlatform() {
		navRow.DragWindow()
	}
	return navRow, winW - leftPad - rightPad
}

func (w *Controller) phoneNavHairline(c *ui.Context, p kit.Palette) {
	ui.Box(c.Key("phone-thread-nav-hairline")).Absolute().Left(0).Right(0).Bottom(0).Height(0.5).
		Background(p.Border.Alpha(0.45)).IgnoreInput(true)
}

// renderPhoneSideTitle is what the bar says of a side that is not a chat.
func (w *Controller) renderPhoneSideTitle(c *ui.Context, t *ui.Theme, p kit.Palette, side string) {
	tx, title := w.host.Tx(c), ""
	switch side {
	case kit.WindowKindTasks:
		w.host.RenderTaskPhoneBar(c, t, p)
		return
	case kit.WindowKindSchedules:
		title = tx.CatScheduledTasks()
	case kit.WindowKindWorkflows:
		title = tx.FlowTitle()
	}
	ui.Text(c, title).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
}

// phoneThreadDetailsBlock reports whether blk is a regular agent chat pane whose
// ThreadDetails sheet belongs to the thread header. Phone tiled panes skip the
// leaf header, so the thread nav bar renders that sheet instead.
func (w *Controller) phoneThreadDetailsBlock(blk *kit.UIBlock) bool {
	if w == nil || blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return false
	}
	proj, _ := w.host.PaneProject(blk)
	if proj.IsCreation() && w.host.CreationModeEnabled() {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if sess.IsCreation() && w.host.CreationModeEnabled() {
				return false
			}
			if sess.IsHiddenChild() {
				return false
			}
		}
	}
	return true
}

func (w *Controller) resolvePhoneThreadNavMeta(c *ui.Context, tx locales.Messages, wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow) phoneThreadNavMeta {
	var meta phoneThreadNavMeta
	for _, layer := range win.Layers {
		if layer != nil && layer.Kind == kit.LayerKindTiled {
			meta.tiledLayer = layer
			if layer.Layout != nil {
				kit.CollectLeafBlockIDs(layer.Layout, &meta.tiledIDs)
			}
			break
		}
	}
	meta.menuLayer = meta.tiledLayer
	if meta.menuLayer == nil && len(win.Layers) > 0 {
		meta.menuLayer = win.Layers[0]
	}

	meta.chatBlk = w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if meta.chatBlk == nil && meta.tiledLayer != nil {
		if pid := w.PhonePrimaryBlockID(win, meta.tiledLayer); pid != "" {
			meta.chatBlk = wl.Blocks[pid]
		}
	}
	if meta.chatBlk == nil {
		meta.chatBlk = wl.Blocks[win.FocusedBlockID]
	}
	if win.FocusedBlockID != "" {
		meta.menuBlk = wl.Blocks[win.FocusedBlockID]
	}
	if meta.menuBlk == nil {
		meta.menuBlk = meta.chatBlk
	}
	if meta.menuBlk == nil && len(meta.tiledIDs) > 0 {
		meta.menuBlk = wl.Blocks[meta.tiledIDs[0]]
	}

	var sess agentproto.Session
	hasSess := false
	if meta.chatBlk != nil && meta.chatBlk.SessionID != "" {
		sess, hasSess = w.host.FindSession(meta.chatBlk.SessionID)
	}
	meta.sess = sess
	meta.agentTitle = hasSess && strings.TrimSpace(sess.Title) != ""
	meta.sessTitle = w.resolvePhoneThreadNavTitle(tx, wl, win, meta.chatBlk, sess, hasSess)

	sid, rootPath, _, _ := w.AgentBlockEffectiveServerAndRoot(meta.chatBlk)
	if hasSess {
		if s := kit.AgentSessionServerID(sess); s != "" {
			sid = s
		}
	}
	hostLbl := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), w.host.MobileServerLabel(sid))
	if meta.chatBlk != nil && meta.chatBlk.Kind == kit.BlockKindAgentChat && meta.chatBlk.SessionID == "" {
		hostLbl = "" // a new chat's chip under the message box names its device
	}

	var gitSum kongrpc.FSGitSummaryOutput
	type navBranchCacheKey struct{ blockID string }
	type navBranchCache struct {
		root   string
		branch string
	}
	bCacheKey := navBranchCacheKey{}
	if meta.chatBlk != nil {
		bCacheKey.blockID = meta.chatBlk.ID
	}
	bCache := ui.Local(c.Root(), bCacheKey, func() navBranchCache { return navBranchCache{} })
	if rootPath != "" {
		if w.PhoneShell.NavAnimating {
			if bCache.root == rootPath {
				gitSum.Branch = bCache.branch
			}
		} else {
			gitSum, _, _ = w.host.GitSummary(sid, rootPath, "HEAD", false)
			if strings.TrimSpace(gitSum.Branch) != "" {
				bCache.root = rootPath
				bCache.branch = strings.TrimSpace(gitSum.Branch)
			}
		}
	}
	branch := strings.TrimSpace(gitSum.Branch)
	if hasSess {
		checkout := kit.ResolveSessionCheckoutDisplay(sess, branch)
		if checkout.IsWorktree {
			if checkout.Label != "" {
				branch = "wt · " + checkout.Label
			} else {
				branch = "wt"
			}
		} else {
			branch = checkout.Label
		}
	}
	effEngine := ""
	engineLbl := ""
	if hasSess {
		if eng := strings.TrimSpace(sess.EffectiveEngine()); eng != "" {
			effEngine = eng
			engineLbl = strings.TrimSpace(w.host.MobileEngineDisplayLabel(tx, eng))
		}
	}

	if hasSess {
		devices := w.host.SessionDevices(tx, sess)
		if devices.Files == "" && effEngine != "" {
			devices = kit.SessionDevices{Files: hostLbl, Engine: effEngine, EngineLabel: engineLbl}
		}
		if devices.Files != "" {
			meta.devices, hostLbl = devices, "" // the capsule names it
		}
	}

	parts := make([]string, 0, 2)
	for _, part := range []string{hostLbl, branch} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	meta.engine = effEngine
	meta.engineLabel = engineLbl
	meta.subtitle = strings.Join(parts, " · ")
	// A room says how it is where a chat says where it runs.
	if meta.chatBlk != nil && meta.chatBlk.RoomID != "" {
		meta.engine, meta.engineLabel, meta.devices = "", "", kit.SessionDevices{}
		meta.subtitle = w.host.RoomPhoneStatus(tx, meta.chatBlk.RoomID)
	}
	meta.wsCount = w.countPhoneWorkspaceOpenTabs(win, meta.chatBlk)
	return meta
}

func (w *Controller) countPhoneWorkspaceOpenTabs(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) int {
	if w == nil || win == nil {
		return 0
	}
	if rpBlk := w.FindOwnedRightPanelBlock(win, chatBlk); rpBlk != nil {
		if rp := w.RightPanels[rpBlk.ID]; rp != nil {
			return len(rp.Surfaces)
		}
		return 0
	}
	return w.HiddenRightPanelTabCount(win, chatBlk)
}

func (w *Controller) resolvePhoneThreadNavTitle(
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	chatBlk *kit.UIBlock,
	sess agentproto.Session,
	hasSess bool,
) string {
	if hasSess && strings.TrimSpace(sess.Title) != "" {
		return citation.PromptDisplayText(sess.Title)
	}
	if chatBlk != nil && chatBlk.RoomID != "" {
		return w.BlockTitle(tx, chatBlk)
	}
	if hasSess && chatBlk != nil {
		return w.BlockTitle(tx, chatBlk)
	}
	if w.CanPopCompactPane() {
		if focused := wl.Blocks[win.FocusedBlockID]; focused != nil {
			return w.BlockTitle(tx, focused)
		}
	}
	if chatBlk != nil {
		if chatBlk.Kind == kit.BlockKindAgentChat {
			return tx.AgentUntitledSession()
		}
		return w.BlockTitle(tx, chatBlk)
	}
	return tx.AgentPaneTitle()
}

func (w *Controller) phonePaneIcon(blk *kit.UIBlock) kit.IconRef {
	if blk != nil && blk.Kind == kit.BlockKindAgentChat {
		if blk.SessionID != "" {
			if sess, ok := w.host.FindSession(blk.SessionID); ok {
				if sess.IsSubagent() {
					return w.host.SubagentProviderIcon(sess)
				}
				if sess.IsSideChat() {
					return kit.AgentSideChatIcon
				}
			}
		}
		return kit.MobileSessionsIcon
	}
	return w.BlockIcon(blk)
}

func (w *Controller) renderPhoneThreadNavBackButton(c *ui.Context, p kit.Palette, tx locales.Messages, disableMotion bool) {
	backSize := w.TouchControlSize(c, 32)
	backBtn := ui.ButtonBase(c.Key("phone-thread-nav-back")).
		Size(backSize, backSize).Shrink(0).Radius(backSize / 2).Center().
		Role(ui.RoleButton).Label(tx.NavBack()).Tooltip(tx.NavBack())
	backCol := p.Text.Alpha(0.90)
	if backBtn.Pressed() || kit.TouchHover(c, backBtn) {
		backCol = p.Text
	}
	pending := w.host.MobileTotalPendingCount() > 0
	backBtn.Children(func() {
		visSize := max(float32(36), backSize-6)
		vis := ui.Box(c).Size(visSize, visSize).Radius(visSize / 2).Center()
		if !kit.ApplyMobileControlGlass(c, vis, p, kit.MobileControlGlassOpts{Radius: visSize / 2, Interactive: true, Pressed: backBtn.Pressed(), IsDesktop: w.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
			if backBtn.Pressed() {
				vis.Background(p.Pressed)
			} else if kit.TouchHover(c, backBtn) {
				vis.Background(p.Hover)
			}
		}
		kit.ApplyTouchPressScaleTarget(c, backBtn, vis, 0.88, disableMotion)
		vis.Children(func() {
			kit.NavBackIcon.StandardView(c, backCol)
		})
		if pending {
			ring := kit.PhonePageCanvas(c.Theme().Dark, p)
			ui.Box(c.Key("phone-thread-nav-back-dot")).Absolute().Top(4).Right(4).
				Size(9, 9).Radius(4.5).Background(p.Accent).Border(1.5, ring).IgnoreInput(true)
		}
	})
	kit.BindTouchClick(c, backBtn, func() {
		w.TouchHapticLight(c)
		if w.CanPopCompactPane() {
			w.PopToPrimaryPane()
			c.Services().Invalidate()
			return
		}
		w.NavA.PhoneRootSkipAnim = false
		w.PopPhoneScreen(c)
	})
}

func (w *Controller) renderPhoneThreadNavTitleButton(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	meta phoneThreadNavMeta,
	disableMotion bool,
) {
	blkKey := win.ID
	if meta.menuBlk != nil {
		blkKey = meta.menuBlk.ID
	}
	titleLabel := cleanAgentLabel(meta.sessTitle)
	titleBtn := ui.ButtonBase(c.Key("phone-thread-nav-title-"+blkKey)).
		Grow(1).Shrink(1).MinWidth(0).MinHeight(38).Padding(2, 6).Radius(10).
		AlignItems(ui.Center).Justify(ui.Start).Role(ui.RoleButton).Label(titleLabel)
	if titleBtn.Pressed() {
		titleBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, titleBtn) {
		titleBtn.Background(p.Hover)
	}
	canOpenDetails := w.phoneThreadDetailsBlock(meta.menuBlk) && (meta.menuBlk.SessionID != "" || meta.subtitle != "" || meta.engine != "")
	titleBtn.Children(func() {
		vis := ui.Column(c).FillWidth().MinWidth(0).Gap(1).AlignItems(ui.Start).Clip()
		kit.ApplyTouchPressScaleTarget(c, titleBtn, vis, 0.96, disableMotion)
		vis.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				if meta.agentTitle {
					blockID := ""
					if meta.chatBlk != nil {
						blockID = meta.chatBlk.ID
					}
					if md, ok := w.renderAgentMarkdown(c, AgentMarkdownOpts{
						BlockID: blockID, Source: meta.sessTitle, Title: true,
						FontSize: kit.FontHeading, FontWeight: kit.WeightStrong, MaxLines: 1,
						Tone: p.Text, ToneOverride: true,
					}); ok {
						md.Shrink(1).MinWidth(0)
					} else {
						ui.Text(c, titleLabel).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
							SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					}
				} else {
					ui.Text(c, meta.sessTitle).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
						SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				}
				if canOpenDetails {
					kit.WSChevronDownIcon.DrawView(c, 10, p.Muted, 0, true).Shrink(0).Translate(0, 0.75)
				}
			})
			if meta.engine != "" || meta.subtitle != "" {
				ui.Row(c).FillWidth().Height(16).MinWidth(0).Gap(5).AlignItems(ui.Center).Children(func() {
					if meta.devices.Files != "" {
						kit.RenderSessionDevices(c, tx, kit.SessionDevicesOpts{
							Devices: meta.devices, Dark: c.Theme().Dark, FontSize: kit.FontCaption, Color: p.Muted, NameMaxWidth: 80, TextOffsetY: -0.5,
						}).Shrink(0)
					} else if meta.engine != "" {
						ui.Box(c).Size(12, 16).Center().Shrink(0).Children(func() {
							icon := kit.EngineBrandIcon(meta.engine).DrawView(
								c,
								kit.EngineBrandOpticalSize(meta.engine, 9.5),
								kit.EngineBrandColor(meta.engine, c.Theme().Dark, p.Muted, false, false),
								0,
								false,
							).Translate(0, 0.5)
							if meta.engineLabel != "" {
								icon.Label(meta.engineLabel)
							}
						})
					}
					if meta.subtitle != "" {
						ui.Text(c, meta.subtitle).FontSize(kit.FontCaption).TextColor(p.Muted).
							SingleLine().Ellipsis("…").Grow(1).MinWidth(0).Translate(0, -0.5)
					}
				})
			}
		})
	})
	titleBtn.OnClick(func() {
		w.TouchHapticSelection(c)
		if blk := meta.menuBlk; blk != nil && blk.RoomID != "" {
			w.BlurFocusedInputs(c)
			w.host.RoomShowDetails(blk.ID, blk.RoomID)
		} else if canOpenDetails {
			w.BlurFocusedInputs(c)
			w.host.ThreadDetailsOpenWorkspacePopover(c, meta.menuBlk.ID, "")
		} else {
			w.host.OpenQuickPalette(false)
		}
		c.Services().Invalidate()
	})
}

func (w *Controller) renderPhoneThreadNavRightControls(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	meta phoneThreadNavMeta,
	disableMotion bool,
) {
	wsLabel := tx.MobileWorkspacePill()
	if meta.wsCount > 0 {
		wsLabel = tx.MobileWorkspacePillCount(meta.wsCount)
	}
	wsOpen := win != nil && wl.Blocks[win.FocusedBlockID] != nil && wl.Blocks[win.FocusedBlockID].Kind == kit.BlockKindRightPanel
	anchorID := ""
	if meta.chatBlk != nil {
		anchorID = meta.chatBlk.ID
	} else if meta.menuBlk != nil {
		anchorID = meta.menuBlk.ID
	} else if len(meta.tiledIDs) > 0 {
		anchorID = meta.tiledIDs[0]
	}
	// The labeled pill folds to an icon only when the title would need the
	// room: a short title keeps the label, and a long one keeps at least
	// phoneNavMinTitleW so a narrow phone still shows a readable title.
	const phoneNavMinTitleW float32 = 190
	labelW, _ := c.MeasureText(0, ui.Span{Text: wsLabel, Size: kit.FontBody, Weight: kit.WeightStrong})
	titleW, _ := c.MeasureText(0, ui.Span{Text: cleanAgentLabel(meta.sessTitle), Size: kit.FontHeading, Weight: kit.WeightStrong})
	subW, _ := c.MeasureText(0, ui.Span{Text: meta.subtitle, Size: kit.FontCaption})
	if d := meta.devices; d.Files != "" {
		names, extra := d.Files, float32(31) // one icon, the padding of one part, the gap
		if d.Sent() {
			names, extra = d.Agent+d.Files, 54 // both icons, both paddings, the gap
		}
		namesW, _ := c.MeasureText(0, ui.Span{Text: names, Size: kit.FontCaption})
		subW += namesW + extra
	}
	titleNeed := max(titleW+14, subW) + 12 // chevron + gap, button padding
	sideW := w.TouchControlSize(c, 32) + w.TouchControlSize(c, 30) + 3*4
	iconOnly := meta.rowW > 0 && meta.rowW-sideW-(labelW+22) < min(titleNeed, phoneNavMinTitleW)
	pill := ui.ButtonBase(c.Key("phone-thread-nav-ws")).
		Height(36).Radius(18).Center().Shrink(0).
		Role(ui.RoleButton).Label(wsLabel).AccessSelected(wsOpen)
	if iconOnly {
		pill.MinWidth(38).Tooltip(wsLabel)
	}
	pill.Children(func() {
		vis := ui.Row(c).FillHeight().Radius(18).Gap(4).Center()
		if iconOnly {
			vis.MinWidth(38).Padding(0, 9)
		} else {
			vis.Padding(0, 12)
		}
		if kit.ApplyMobileControlGlass(c, vis, p, kit.MobileControlGlassOpts{Radius: 18, Interactive: true, Pressed: pill.Pressed(), IsDesktop: w.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
			if wsOpen || meta.wsCount > 0 {
				vis.Border(0.75, p.Accent.Alpha(0.45))
			}
		} else {
			bg := p.AccentContainer
			if pill.Pressed() {
				bg = p.AccentContainer.Mix(p.Text, 0.08)
			}
			vis.Background(bg)
		}
		kit.ApplyTouchPressScaleTarget(c, pill, vis, 0.92, disableMotion)
		vis.Children(func() {
			if iconOnly {
				kit.WorkspaceIcon.DrawView(c, 15, p.AccentOnContainer, 0, true)
				if meta.wsCount > 0 {
					ui.Text(c, strconv.Itoa(meta.wsCount)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
						TextColor(p.AccentOnContainer).FontFeatures("tnum").SingleLine()
				}
				return
			}
			ui.Text(c, wsLabel).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).
				FontFeatures("tnum").SingleLine()
		})
	})
	kit.BindTouchClick(c, pill, func() {
		w.TouchHapticSelection(c)
		w.BlurFocusedInputs(c)
		if anchorID != "" {
			w.EnsureWorkspaceRightPanelOpen(anchorID)
		}
		c.Services().Invalidate()
	})

	blkKey := win.ID
	if meta.menuBlk != nil {
		blkKey = meta.menuBlk.ID
	}
	moreSize := w.TouchControlSize(c, 30)
	moreBtn := ui.ButtonBase(c.Key("phone-thread-nav-more-"+blkKey)).
		Size(moreSize, moreSize).Radius(moreSize / 2).Center().Shrink(0).
		Role(ui.RoleButton).Label(tx.LayoutPaneActions()).Tooltip(tx.LayoutPaneActions())
	moreTone := p.Muted
	if moreBtn.Pressed() || kit.TouchHover(c, moreBtn) {
		moreTone = p.Text
	}
	moreBtn.Children(func() {
		visSize := max(float32(36), moreSize-6)
		vis := ui.Box(c).Size(visSize, visSize).Radius(visSize / 2).Center()
		if !kit.ApplyMobileControlGlass(c, vis, p, kit.MobileControlGlassOpts{Radius: visSize / 2, Interactive: true, Pressed: moreBtn.Pressed(), IsDesktop: w.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
			if moreBtn.Pressed() {
				vis.Background(p.Pressed)
			} else if kit.TouchHover(c, moreBtn) {
				vis.Background(p.Hover)
			}
		}
		kit.ApplyTouchPressScaleTarget(c, moreBtn, vis, 0.88, disableMotion)
		vis.Children(func() {
			(kit.IconRef{Symbol: "ellipsis"}).StandardView(c, moreTone)
		})
	})
	menuLayer := meta.menuLayer
	menuBlk := meta.menuBlk
	w.AttachAdaptiveMenuButtonLazy(c, p, moreBtn, "phone-thread-more-"+blkKey, tx.LayoutPaneActions(), func() []kit.ActionSheetItem {
		return w.buildPhoneNavOverflowActions(c, tx, wl, win, menuLayer, menuBlk)
	})
}

func (w *Controller) buildPhoneNavOverflowActions(
	c *ui.Context,
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	layer *kit.WindowLayer,
	blk *kit.UIBlock,
) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	appendSep := func() {
		if len(items) > 0 && !items[len(items)-1].Separator {
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
	}
	if w.NavA.PhoneWorkspace && layer != nil && layer.Layout != nil && wl != nil && win != nil {
		var paneIDs []string
		kit.CollectLeafBlockIDs(layer.Layout, &paneIDs)
		var nonRP []*kit.UIBlock
		for _, pid := range paneIDs {
			if targetBlk := wl.Blocks[pid]; targetBlk != nil && targetBlk.Kind != kit.BlockKindRightPanel {
				nonRP = append(nonRP, targetBlk)
			}
		}
		if len(nonRP) > 1 {
			focusedID := win.FocusedBlockID
			for i, targetBlk := range nonRP {
				targetID := targetBlk.ID
				ic := w.phonePaneIcon(targetBlk)
				items = append(items, kit.ActionSheetItem{
					Label:    w.BlockTitle(tx, targetBlk),
					Subtitle: tx.LayoutPaneNumberFmt(strconv.Itoa(i + 1)),
					Icon:     &ic,
					Checked:  targetID == focusedID,
					Run: func() {
						win.FocusedBlockID = targetID
						if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
							win.ZoomedBlockID = ""
						}
						w.host.SyncAgentAttachments()
						w.host.RecordWorkspaceNav()
						w.host.InvalidateAllWindows()
					},
				})
			}
		}
	}
	var roomLast []kit.ActionSheetItem
	if blk != nil && blk.RoomID != "" {
		roomItems, last := w.host.RoomPhoneActions(tx, blk.ID, blk.RoomID)
		if roomLast = last; len(roomItems) > 0 {
			appendSep()
			items = append(items, roomItems...)
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil {
		if ctxItems := w.buildPhoneFocusedPaneOverflowActions(tx, blk); len(ctxItems) > 0 {
			appendSep()
			items = append(items, ctxItems...)
		}
		if w.phoneThreadDetailsBlock(blk) && (blk.SessionID != "" || blk.ProjectID != "") {
			appendSep()
			tdIc := kit.InfoIcon
			targetBlkID := blk.ID
			items = append(items, kit.ActionSheetItem{
				Label: tx.WorkspaceMenuTooltip(),
				Icon:  &tdIc,
				Run:   func() { w.host.ThreadDetailsOpenWorkspacePopover(c, targetBlkID, "") },
			})
		}
		if blk.SessionID != "" {
			var threadItems []kit.ActionSheetItem
			sess, hasSess := w.host.FindSession(blk.SessionID)
			turnRunning := hasSess && sess.HasActiveWork()
			if w.host.SideChatDisabledReason(tx, blk.ID) == "" {
				scIc := kit.AgentSideChatIcon
				threadItems = append(threadItems, kit.ActionSheetItem{
					Label: tx.AgentSideChatNew(),
					Icon:  &scIc,
					Run:   func() { w.host.StartSideChat(blk.ID, "") },
				})
			}
			pinLbl := tx.AgentPinSession()
			pinIc := kit.AgentPinIcon
			if w.host.SessionPinned(blk.SessionID) {
				pinLbl = tx.AgentUnpinSession()
				pinIc = kit.AgentPinSlashIcon
			}
			sid := blk.SessionID
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: pinLbl,
				Icon:  &pinIc,
				Run:   func() { w.host.ToggleSessionPin(sid) },
			})
			renameIc := kit.WSEditIcon
			curTitle := sess.Title
			renameTitle := strings.TrimSpace(citation.PromptDisplayText(curTitle))
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: tx.AgentRenameSession(),
				Icon:  &renameIc,
				Run: func() {
					rn := ui.Local(c.Root(), phoneNavRenameKey{}, func() phoneNavRenameState { return phoneNavRenameState{} })
					rn.open = true
					rn.sessionID = sid
					// The sheet edits the title the user reads and keeps the
					// stored value as the unchanged baseline.
					rn.title = renameTitle
					rn.origTitle = curTitle
					rn.needFocus = true
				},
			})
			regenLbl := tx.AgentRegenerateTitle()
			if hasSess && sess.TitlePending {
				regenLbl = tx.AgentRegeneratingTitle()
			}
			regenIc := kit.AgentSparkIcon
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label:    regenLbl,
				Icon:     &regenIc,
				Disabled: turnRunning || (hasSess && sess.TitlePending),
				Run:      func() { w.host.RegenerateSessionTitle(sid) },
			})
			refIc := kit.RefreshIcon
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: tx.WorkspaceForceRefreshTooltip(),
				Icon:  &refIc,
				Run:   func() { w.host.ForceRefreshSession(sid) },
			})
			if copyID := w.host.SessionCopyID(sid); copyID != "" {
				copyIc := kit.CopyIcon
				svcs := c.Services()
				threadItems = append(threadItems, kit.ActionSheetItem{
					Label: tx.AgentCopySessionID(),
					Icon:  &copyIc,
					Run: func() {
						svcs.WriteClipboard(copyID)
						w.host.QueueToast("success", tx.ServerCopied(), "")
					},
				})
			}
			if len(threadItems) > 0 {
				appendSep()
				items = append(items, threadItems...)
			}
		}
	}
	appendSep()
	searchIc := kit.SearchIcon
	items = append(items, kit.ActionSheetItem{
		Label: tx.PaletteTitle(),
		Icon:  &searchIc,
		Run:   func() { w.host.OpenQuickPalette(false) },
	})
	if len(roomLast) > 0 {
		appendSep()
		items = append(items, roomLast...)
	}
	items = append(items, w.buildPhoneNavSessionFooterActions(tx, wl, win, layer, blk, len(items) > 0)...)
	return items
}

func (w *Controller) buildPhoneNavSessionFooterActions(
	tx locales.Messages, wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow,
	layer *kit.WindowLayer, blk *kit.UIBlock, hasItems bool,
) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	appendSep := func() {
		if (hasItems || len(items) > 0) && (len(items) == 0 || !items[len(items)-1].Separator) {
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil && blk.SessionID != "" {
		if sess, hasSess := w.host.FindSession(blk.SessionID); hasSess && !sess.HasActiveWork() && !sess.IsBotChat() {
			appendSep()
			archIc := kit.AgentArchiveIcon
			sid := blk.SessionID
			items = append(items, kit.ActionSheetItem{
				Label:       tx.AgentArchiveSession(),
				Icon:        &archIc,
				Destructive: true,
				Run:         func() { w.host.RequestArchiveWithCheck(sid) },
			})
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil {
		primaryID := w.PhonePrimaryBlockID(win, layer)
		if primaryID != "" && blk.ID != primaryID {
			appendSep()
			closeIc := kit.CloseIcon
			targetID := blk.ID
			items = append(items, kit.ActionSheetItem{
				Label:       tx.LayoutClosePane(),
				Icon:        &closeIc,
				Destructive: true,
				Run: func() {
					wl.CloseBlock(targetID)
					if wl.Blocks[win.FocusedBlockID] == nil && wl.Blocks[primaryID] != nil {
						win.FocusedBlockID = primaryID
					}
					w.host.SyncAgentAttachments()
					w.host.RecordWorkspaceNav()
					w.host.InvalidateAllWindows()
				},
			})
		}
	}
	return items
}

func (w *Controller) buildPhoneFocusedPaneOverflowActions(tx locales.Messages, blk *kit.UIBlock) []kit.ActionSheetItem {
	if w == nil || blk == nil {
		return nil
	}
	switch blk.Kind {
	case kit.BlockKindTerminal:
		findIc := kit.SearchIcon
		clearIc := w.host.TerminalClearIcon()
		return []kit.ActionSheetItem{
			{
				Label: tx.TerminalActionFind(),
				Icon:  &findIc,
				Run:   func() { w.host.TerminalOpenFind(blk.ID) },
			},
			{
				Label: tx.TerminalActionClear(),
				Icon:  &clearIc,
				Run:   func() { w.host.TerminalClearBlock(blk.ID, blk.TerminalID) },
			},
		}
	case kit.BlockKindGitChanges:
		wrapIc := kit.WrapLinesIcon
		refIc := kit.RefreshIcon
		return []kit.ActionSheetItem{
			{
				Label:   tx.FilePreviewToggleWrap(),
				Icon:    &wrapIc,
				Checked: w.host.GitPanelSoftWrap(blk.ID),
				Run:     func() { w.host.GitPanelToggleSoftWrap(blk.ID) },
			},
			{
				Label: tx.ExplorerRefresh(),
				Icon:  &refIc,
				Run:   func() { w.host.GitPanelRefreshPane(blk.ID, true) },
			},
		}
	default:
		return nil
	}
}

func (w *Controller) renderPhoneThreadNavRenameSheet(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	anchor ui.Element,
	disableMotion bool,
) {
	rn := ui.Local(c.Root(), phoneNavRenameKey{}, func() phoneNavRenameState { return phoneNavRenameState{} })
	if !rn.open && !kit.PhoneSheetShown(c, "phone-nav-rename-sheet") {
		return
	}
	surf := w.host.AgentSurfaces(t, p)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              "phone-nav-rename-sheet",
		Open:             &rn.open,
		Title:            tx.AgentRenameSession(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 56,
	}, func(_ ui.Element, _ bool) {
		ui.Text(c, tx.AgentRenameSession()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		commit := func() {
			trimmed := strings.TrimSpace(rn.title)
			sid := rn.sessionID
			orig := rn.origTitle
			rn.open = false
			rn.needFocus = false
			if trimmed != "" && trimmed != orig && sid != "" {
				w.host.RenameSession(sid, trimmed)
			}
			w.BlurFocusedInputs(c)
		}
		box := ui.Row(c.Key("phone-nav-rename-box")).FillWidth().Height(42).Padding(0, 12).Radius(10).
			AlignItems(ui.Center).Background(p.SurfaceSubtle).Border(0.5, p.Border)
		box.Children(func() {
			in := ui.TextInputBase(c.Key("phone-nav-rename-in"), &rn.title).Bind(&rn.handle).
				Grow(1).FillHeight().MinWidth(0).FontSize(kit.FontHeading).TextColor(p.Text).
				Placeholder(tx.AgentRenamePlaceholder()).PlaceholderColor(p.Muted).
				Label(tx.AgentRenamePlaceholder())
			if in.Focused() {
				box.Border(1.25, p.Accent.Alpha(0.75))
			}
			if rn.needFocus {
				rn.needFocus = false
				rn.handle.Focus(c)
			}
			in.OnSubmit(commit)
		})
		ui.Row(c).FillWidth().Gap(8).Padding(4, 0, 0, 0).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("phone-nav-rename-cancel")).Grow(1).Height(42).Radius(12).
				Center().Label(tx.AgentRenameCancel())
			cancelBtn.Children(func() {
				vis := ui.Box(c).Fill().Radius(12).Center().Background(p.Text.Alpha(0.06))
				if cancelBtn.Pressed() {
					vis.Background(p.Pressed)
				}
				kit.ApplyTouchPressScaleTarget(c, cancelBtn, vis, 0.95, disableMotion)
				vis.Children(func() {
					ui.Text(c, tx.AgentRenameCancel()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				})
			})
			cancelBtn.OnClick(func() {
				w.TouchHapticLight(c)
				rn.open = false
				rn.needFocus = false
				w.BlurFocusedInputs(c)
			})
			saveBtn := ui.ButtonBase(c.Key("phone-nav-rename-save")).Grow(1).Height(42).Radius(12).
				Center().Label(tx.AgentRenameSave())
			saveBtn.Children(func() {
				vis := ui.Box(c).Fill().Radius(12).Center().Background(p.Accent)
				kit.ApplyTouchPressScaleTarget(c, saveBtn, vis, 0.95, disableMotion)
				vis.Children(func() {
					ui.Text(c, tx.AgentRenameSave()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.AccentOnSolid).SingleLine()
				})
			})
			saveBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				commit()
			})
		})
	})
}
