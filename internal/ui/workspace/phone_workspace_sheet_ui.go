package workspace

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneModalSyncKey struct{ Key string }

type phoneModalSheetSync struct {
	open     bool
	prevWant bool
}

func (w *Controller) beginPhoneModalSheet(c *ui.Context, key string, modalKind kit.PhoneModalKind) (*phoneModalSheetSync, bool) {
	sync := ui.Local(c.Root(), phoneModalSyncKey{Key: key}, func() phoneModalSheetSync {
		return phoneModalSheetSync{}
	})
	want := w.PhoneShell.ActiveModal == modalKind
	if want != sync.prevWant {
		sync.open = want
		sync.prevWant = want
	} else if want && !sync.open {
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		sync.prevWant = false
	}
	if !sync.open && !kit.PhoneSheetShown(c, key) {
		kit.ClearPhoneModalUnderlayProgress(c, key)
		return sync, false
	}
	return sync, true
}

func (w *Controller) endPhoneModalSheet(c *ui.Context, key string, sync *phoneModalSheetSync, modalKind kit.PhoneModalKind) {
	if sync == nil {
		return
	}
	if !sync.open && w.PhoneShell.ActiveModal == modalKind {
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		sync.prevWant = false
	}
	if !sync.open && !kit.PhoneSheetShown(c, key) {
		kit.ClearPhoneModalUnderlayProgress(c, key)
	}
}

// RenderPhoneWorkspaceSheet presents the Cupertino 4-segment workspace sheet
// (Diff, Terminal, Files, Sidechat) and lets the user pin the active tool
// into the top vertical companion split.
func (w *Controller) RenderPhoneWorkspaceSheet(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics) {
	if w == nil || c == nil {
		return
	}
	const sheetKey = "phone-workspace-sheet"
	sync, active := w.beginPhoneModalSheet(c, sheetKey, kit.PhoneModalWorkspace)
	if !active {
		return
	}
	tx := w.host.Tx(c)
	surf := w.host.AgentSurfaces(t, p)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	closeSheet := func() {
		w.PhoneShell.ActiveModal = kit.PhoneModalNone
		sync.open = false
		sync.prevWant = false
		kit.ClearPhoneModalUnderlayProgress(c, sheetKey)
	}

	kit.PhonePopoverOrSheet(c, ui.Element{}, kit.PhonePopoverSheetOpts{
		Key:              sheetKey,
		Open:             &sync.open,
		Title:            tx.MobileWorkspacePill(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 112,
	}, func(panel ui.Element, _ bool) {
		wl := w.EnsureLayout()
		win := wl.ActiveWindow()
		chatBlk := w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
		if chatBlk == nil && win != nil {
			chatBlk = w.host.PrimaryChatBlockInWindow(win)
		}

		bodyTab := w.PhoneShell.WorkspaceSheetTab
		w.renderPhoneWorkspaceSheetHeader(c, p, tx, disableMotion, closeSheet)

		winW, winH := c.Size()
		top, _, bottom, _ := c.SafeArea()
		paneW := max(float32(280), winW-28)
		if panel.Valid() {
			if b := panel.LayoutBounds(); b.W > 56 {
				paneW = b.W - 28
			}
		}
		maxSheetBodyH := winH - max(float32(20), top+4) - bottom - 148
		var bodyH float32
		if bottom >= kit.KeyboardIMEThreshold {
			bodyH = max(float32(150), min(winH*0.54, maxSheetBodyH))
		} else {
			bodyH = min(max(float32(300), winH*0.54), max(float32(240), maxSheetBodyH))
		}

		body := ui.Column(c.Key("phone-ws-body")).FillWidth().Height(bodyH).MinWidth(0).MinHeight(0).Clip()
		if bodyTab != kit.PhoneWSSideChat {
			body.Radius(12).Border(0.5, p.Border).Background(p.Pane)
		}
		body.Children(func() {
			switch bodyTab {
			case kit.PhoneWSTerminal:
				if !sync.open && w.PhoneShell.SplitTopKind == kit.MobileVSplitTerminal {
					ui.Box(c.Key("phone-ws-term-handoff")).Fill()
				} else if termBlk := w.ensurePhoneTerminalBlock(win, chatBlk); termBlk != nil {
					if win != nil && chatBlk != nil && win.FocusedBlockID == termBlk.ID {
						win.FocusedBlockID = chatBlk.ID
					}
					w.host.TerminalRenderBlock(c, t, p, m, termBlk, false)
				}
			case kit.PhoneWSFiles:
				w.renderPhoneWorkspaceFilesTab(c, t, p, m, win, chatBlk)
			case kit.PhoneWSSideChat:
				w.renderPhoneWorkspaceSideChatTab(c, p, tx, chatBlk, bodyH, closeSheet)
			default:
				if !sync.open && w.PhoneShell.SplitTopKind == kit.MobileVSplitDiff {
					ui.Box(c.Key("phone-ws-diff-handoff")).Fill()
				} else if diffBlk := w.ensurePhoneDiffBlock(win, chatBlk); diffBlk != nil {
					if win != nil && chatBlk != nil && win.FocusedBlockID == diffBlk.ID {
						win.FocusedBlockID = chatBlk.ID
					}
					w.host.GitPanelRenderBlock(c, t, p, m, diffBlk.ID, false, max(float32(260), paneW-2))
				}
			}
		})
	})

	w.endPhoneModalSheet(c, sheetKey, sync, kit.PhoneModalWorkspace)
}

func (w *Controller) renderPhoneWorkspaceSheetHeader(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	disableMotion bool,
	closeSheet func(),
) {
	ui.Row(c.Key("phone-ws-hdr")).FillWidth().Height(34).Shrink(0).Padding(0, 2).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tx.MobileWorkspacePill()).FontSize(15).FontWeight(600).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		pinTarget, alreadyPinned := w.phoneWorkspacePinAction()
		pinLabel := tx.MobileVSplitPinTop()
		pinBg := p.SurfaceSubtle
		pinBorder := p.Border
		pinFg := p.Text
		if alreadyPinned {
			pinLabel = tx.MobileVSplitCloseTop()
			pinBg = p.AccentContainer
			pinBorder = p.Accent.Alpha(0.32)
			pinFg = p.AccentOnContainer
		}
		pinBtn := ui.ButtonBase(c.Key("phone-ws-pin-btn")).
			Height(30).Padding(0, 10).Radius(15).Gap(5).Center().Shrink(0).
			Background(pinBg).Border(0.5, pinBorder).
			Role(ui.RoleButton).Label(pinLabel)
		if pinBtn.Pressed() {
			pinBtn.Background(p.Pressed)
		}
		kit.ApplyTouchPressScale(c, pinBtn, 0.94, disableMotion)
		pinBtn.Children(func() {
			kit.MobileSplitVerticalIcon.StandardView(c, pinFg)
			ui.Text(c, pinLabel).FontSize(12).FontWeight(500).TextColor(pinFg).SingleLine()
		})
		kit.BindTouchClick(c, pinBtn, func() {
			w.TouchHapticSelection(c)
			if alreadyPinned {
				w.PhoneShell.SplitTopKind = kit.MobileVSplitNone
			} else {
				if w.PhoneShell.SplitTopPct <= 0 {
					w.PhoneShell.SplitTopPct = 0.42
				}
				w.PhoneShell.SplitTopKind = pinTarget
			}
			closeSheet()
			c.Services().Invalidate()
		})

		closeBtn := ui.ButtonBase(c.Key("phone-ws-close-btn")).Size(32, 32).Radius(16).
			Center().Shrink(0).Role(ui.RoleButton).Label(tx.UsageClose()).Tooltip(tx.UsageClose())
		closeBg := p.Text.Alpha(0.07)
		if closeBtn.Pressed() {
			closeBg = p.Pressed
		} else if kit.TouchHover(c, closeBtn) {
			closeBg = p.Hover
		}
		closeBtn.Background(closeBg)
		kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
		closeBtn.Children(func() {
			kit.CloseIcon.StandardView(c, p.Muted)
		})
		kit.BindTouchClick(c, closeBtn, func() {
			w.TouchHapticLight(c)
			w.BlurFocusedInputs(c)
			closeSheet()
			c.Services().Invalidate()
		})
	})

	segIdx := int(w.PhoneShell.WorkspaceSheetTab)
	if segIdx < 0 || segIdx > 3 {
		segIdx = 0
	}
	kit.SegmentedControlBase(
		c,
		"phone-ws-tabs",
		w.GestureDragAnim(c),
		8,
		true,
		&segIdx,
		tx.MobileWSTabDiff(),
		tx.MobileWSTabTerminal(),
		tx.MobileWSTabFiles(),
		tx.MobileWSTabSideChat(),
	)
	if segIdx >= 0 && segIdx <= 3 {
		if nextTab := kit.PhoneWorkspaceSheetTab(segIdx); nextTab != w.PhoneShell.WorkspaceSheetTab {
			w.PhoneShell.WorkspaceSheetTab = nextTab
			c.Services().Invalidate()
		}
	}
}

func (w *Controller) phoneSheetOwnsCompanionKind(kind kit.MobileVerticalSplitKind) bool {
	if w == nil || w.PhoneShell.ActiveModal != kit.PhoneModalWorkspace {
		return false
	}
	return (kind == kit.MobileVSplitTerminal && w.PhoneShell.WorkspaceSheetTab == kit.PhoneWSTerminal) ||
		(kind == kit.MobileVSplitDiff && w.PhoneShell.WorkspaceSheetTab == kit.PhoneWSDiff)
}

func (w *Controller) phoneWorkspacePinAction() (target kit.MobileVerticalSplitKind, alreadyPinned bool) {
	switch w.PhoneShell.WorkspaceSheetTab {
	case kit.PhoneWSTerminal:
		return kit.MobileVSplitTerminal, w.PhoneShell.SplitTopKind == kit.MobileVSplitTerminal
	case kit.PhoneWSDiff:
		return kit.MobileVSplitDiff, w.PhoneShell.SplitTopKind == kit.MobileVSplitDiff
	default:
		if w.PhoneShell.SplitTopKind != kit.MobileVSplitNone {
			return kit.MobileVSplitNone, true
		}
		return kit.MobileVSplitDiff, false
	}
}

func (w *Controller) findOwnedLeafOrRPSurfaceBlock(
	win *kit.WorkspaceWindow,
	chatBlk *kit.UIBlock,
	wantKind string,
	wantRPKind string,
) *kit.UIBlock {
	if w == nil || win == nil {
		return nil
	}
	wl := w.EnsureLayout()
	singleChat := w.CountPrimaryChatBlocksInWindow(win) <= 1
	var chatSessID string
	if chatBlk != nil {
		chatSessID = chatBlk.SessionID
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Layout == nil {
			continue
		}
		var ids []string
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			cand := wl.Blocks[id]
			if cand == nil || cand.Kind != wantKind {
				continue
			}
			if chatBlk == nil || singleChat {
				return cand
			}
			if owned, _ := w.BlockBelongsToChatSlot(win, cand, chatBlk, chatSessID, singleChat); owned {
				return cand
			}
		}
	}
	if rpBlk := w.FindOwnedRightPanelBlock(win, chatBlk); rpBlk != nil {
		if rp := w.RightPanels[rpBlk.ID]; rp != nil {
			for _, s := range rp.Surfaces {
				if s != nil && s.Kind == wantRPKind && s.SubBlockID != "" {
					if sub := wl.Blocks[s.SubBlockID]; sub != nil && sub.Kind == wantKind {
						return sub
					}
				}
			}
		}
	}
	return nil
}

func (w *Controller) ensurePhoneDiffBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil {
		return nil
	}
	wl := w.EnsureLayout()
	if owned := w.findOwnedLeafOrRPSurfaceBlock(win, chatBlk, kit.BlockKindGitChanges, RPKindDiff); owned != nil {
		return owned
	}
	created := false
	blk := wl.Blocks[w.PhoneShell.AuxDiffBlockID]
	if blk == nil || blk.Kind != kit.BlockKindGitChanges {
		blk = wl.CreateBlock(kit.BlockKindGitChanges)
		w.PhoneShell.AuxDiffBlockID = blk.ID
		created = true
	}
	sid, root, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(chatBlk)
	wantProjID := ""
	if hasProj {
		wantProjID = proj.ID
	}
	wantSessID := ""
	if chatBlk != nil {
		wantSessID = chatBlk.SessionID
	}
	changed := created || blk.ServerID != sid || blk.ProjectID != wantProjID || blk.SessionID != wantSessID
	blk.ServerID = sid
	blk.ProjectID = wantProjID
	blk.SessionID = wantSessID
	if strings.TrimSpace(blk.GitChangesBaseRef) == "" {
		blk.GitChangesBaseRef = "HEAD"
	}
	if chatBlk != nil {
		w.RebindAuxiliaryBlockOwnerFromAnchor(blk, chatBlk)
	}
	if changed {
		w.host.GitPanelInitDiff(blk.ID, sid, root, blk.GitChangesBaseRef)
		w.host.GitPanelRefreshPane(blk.ID, true)
	}
	return blk
}

func (w *Controller) ensurePhoneTerminalBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil {
		return nil
	}
	wl := w.EnsureLayout()
	if existing := w.FindOwnedTerminalBlock(win, chatBlk); existing != nil {
		return existing
	}
	if rpBlk := w.FindOwnedRightPanelBlock(win, chatBlk); rpBlk != nil {
		if rp := w.RightPanels[rpBlk.ID]; rp != nil {
			for _, s := range rp.Surfaces {
				if s != nil && s.Kind == RPKindTerminal && s.SubBlockID != "" {
					if sub := wl.Blocks[s.SubBlockID]; sub != nil && sub.Kind == kit.BlockKindTerminal {
						return sub
					}
				}
			}
		}
	}
	singleChat := win == nil || w.CountPrimaryChatBlocksInWindow(win) <= 1
	var chatSessID string
	if chatBlk != nil {
		chatSessID = chatBlk.SessionID
	}
	candIDs := make([]string, 0, len(wl.Blocks))
	for id, blk := range wl.Blocks {
		if blk != nil && blk.Kind == kit.BlockKindTerminal {
			candIDs = append(candIDs, id)
		}
	}
	sort.Strings(candIDs)
	for _, id := range candIDs {
		cand := wl.Blocks[id]
		if ownerWin := wl.WindowContainingBlock(id); ownerWin != nil && ownerWin != win {
			continue
		}
		if chatBlk == nil {
			if cand.OwnerSessionID == "" && cand.OwnerChatBlockID == "" {
				return cand
			}
			continue
		}
		if owned, _ := w.BlockBelongsToChatSlot(win, cand, chatBlk, chatSessID, singleChat); owned {
			return cand
		}
	}

	termBlk := wl.CreateBlock(kit.BlockKindTerminal)
	sid, _, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(chatBlk)
	termBlk.ServerID = sid
	if hasProj {
		termBlk.ProjectID = proj.ID
	}
	w.host.InitTerminalBlockDefaults(termBlk, chatBlk)
	if chatBlk != nil {
		w.BindAuxiliaryBlockOwnerFromAnchor(termBlk, chatBlk)
	}
	w.host.TerminalMarkPendingFocus(termBlk.ID, true)
	return termBlk
}

func (w *Controller) ensurePhoneFilesBlock(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) *kit.UIBlock {
	if w == nil {
		return nil
	}
	wl := w.EnsureLayout()
	if owned := w.findOwnedLeafOrRPSurfaceBlock(win, chatBlk, kit.BlockKindExplorer, RPKindFiles); owned != nil {
		return owned
	}
	created := false
	blk := wl.Blocks[w.PhoneShell.AuxFilesBlockID]
	if blk == nil || blk.Kind != kit.BlockKindExplorer {
		blk = wl.CreateBlock(kit.BlockKindExplorer)
		w.PhoneShell.AuxFilesBlockID = blk.ID
		created = true
	}
	sid, root, proj, hasProj := w.AgentBlockEffectiveServerAndRoot(chatBlk)
	wantProjID := ""
	if hasProj {
		wantProjID = proj.ID
	}
	changed := created || blk.ServerID != sid || blk.ProjectID != wantProjID || blk.ExplorerRoot != root
	blk.ServerID = sid
	blk.ProjectID = wantProjID
	blk.ExplorerRoot = root
	if chatBlk != nil {
		w.RebindAuxiliaryBlockOwnerFromAnchor(blk, chatBlk)
	}
	if changed {
		blk.ExplorerExpanded = map[string]bool{}
		if root != "" {
			blk.ExplorerExpanded[root] = true
		}
		w.host.RefreshExplorerPane(blk.ID)
	}
	return blk
}

func (w *Controller) renderPhoneWorkspaceFilesTab(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	win *kit.WorkspaceWindow,
	chatBlk *kit.UIBlock,
) {
	filesBlk := w.ensurePhoneFilesBlock(win, chatBlk)
	if filesBlk == nil {
		return
	}
	tx := w.host.Tx(c)
	tones := w.host.AgentChatTones(t, p)
	root := w.host.ExplorerRoot(filesBlk.ID)
	rootLabel := pathfmt.ShortenHome(root)
	if proj, ok := w.host.PaneProject(filesBlk); ok && strings.TrimSpace(proj.Name) != "" {
		rootLabel = proj.Name
	} else if base := filepath.Base(root); base != "" && base != "." && base != "/" {
		rootLabel = base
	}
	if rootLabel == "" {
		rootLabel = tx.RpSurfaceFiles()
	}

	ui.Row(c.Key("phone-ws-files-bar-"+filesBlk.ID)).FillWidth().Height(38).Shrink(0).
		Padding(0, 8, 0, 12).Gap(6).AlignItems(ui.Center).Background(p.SurfaceSubtle).Children(func() {
		kit.ExplorerIcon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, rootLabel).FontSize(12.5).FontWeight(500).TextColor(tones.Secondary).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		hidIcon := kit.EyeIcon
		hidTip := tx.ExplorerShowHidden()
		hidTone := tones.Secondary
		if filesBlk.ExplorerShowHidden {
			hidIcon = kit.EyeSlashIcon
			hidTip = tx.ExplorerHideHidden()
			hidTone = p.Accent
		}
		hidBtn := ui.ButtonBase(c.Key("phone-ws-files-hid-"+filesBlk.ID)).Size(32, 32).Radius(8).Center().Shrink(0).
			Role(ui.RoleButton).Label(hidTip).Tooltip(hidTip)
		if filesBlk.ExplorerShowHidden {
			hidBtn.Background(p.AccentContainer)
		} else if hidBtn.Pressed() {
			hidBtn.Background(p.Pressed)
		}
		hidBtn.Children(func() { hidIcon.ActionView(c, hidTone) })
		hidBtn.OnClick(func() {
			w.TouchHapticSelection(c)
			filesBlk.ExplorerShowHidden = !filesBlk.ExplorerShowHidden
			c.Services().Invalidate()
		})

		refBtn := ui.ButtonBase(c.Key("phone-ws-files-ref-"+filesBlk.ID)).Size(32, 32).Radius(8).Center().Shrink(0).
			Role(ui.RoleButton).Label(tx.ExplorerRefresh()).Tooltip(tx.ExplorerRefresh())
		if refBtn.Pressed() {
			refBtn.Background(p.Pressed)
		}
		refBtn.Children(func() { kit.RefreshIcon.ActionView(c, tones.Secondary) })
		refBtn.OnClick(func() {
			w.TouchHapticLight(c)
			w.host.RefreshExplorerPane(filesBlk.ID)
		})
	})
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
	ui.Column(c.Key("phone-ws-files-tree-" + filesBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		w.host.RenderExplorerBlock(c, t, p, m, filesBlk.ID, false)
	})
}

func (w *Controller) renderPhoneWorkspaceSideChatTab(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	chatBlk *kit.UIBlock,
	bodyH float32,
	closeSheet func(),
) {
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)
	var sideChats []agentproto.Session
	disabledReason := ""
	if chatBlk != nil {
		if chatBlk.SessionID != "" {
			sideChats = w.host.MobileSideChatsFor(chatBlk.SessionID)
		}
		disabledReason = strings.TrimSpace(w.host.SideChatDisabledReason(tx, chatBlk.ID))
	}

	ui.Scroll(c.Key("phone-ws-sidechat-scroll")).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
		if len(sideChats) == 0 {
			emptyBody := tx.MobileSideChatEmpty()
			if disabledReason != "" {
				emptyBody = disabledReason
			}
			if bodyH < 215 {
				ui.Row(c.Key("phone-ws-sidechat-empty-compact")).FillWidth().Padding(10, 12).Radius(12).Gap(10).
					AlignItems(ui.Center).Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
					kit.AgentSideChatIcon.StandardView(c, p.Accent).Shrink(0)
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, tx.MobileWSTabSideChat()).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
						ui.Text(c, emptyBody).FontSize(11.5).TextColor(p.Muted).LineHeight(1.35)
					})
				})
				return
			}
			kit.RenderFilePreviewEmptyCard(c, p, kit.AgentSideChatIcon, tx.MobileWSTabSideChat(), emptyBody, nil)
			return
		}
		ui.Column(c.Key("phone-ws-sidechat-list")).FillWidth().Padding(4, 0, 8, 0).Gap(8).Children(func() {
			for _, item := range sideChats {
				sc := item
				title := strings.TrimSpace(sc.Title)
				if title == "" {
					title = tx.AgentSideChatFleeting()
				}
				status := strings.TrimSpace(sc.Status)
				showRunning := strings.EqualFold(status, "running")
				card := ui.Row(c.Key("phone-ws-sc-"+sc.ID)).FillWidth().Padding(10, 12).Radius(12).Gap(10).
					AlignItems(ui.Center).Background(p.SurfaceSubtle).Border(0.5, p.Border)
				card.Children(func() {
					openBtn := ui.ButtonBase(c.Key("phone-ws-sc-open-"+sc.ID)).Grow(1).Shrink(1).MinWidth(0).
						MinHeight(34).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
						Role(ui.RoleButton).Label(title)
					openBtn.Children(func() {
						kit.AgentSideChatIcon.StandardView(c, p.Accent).Shrink(0)
						ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(c, title).FontSize(13.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
							if showRunning {
								ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
									ui.Box(c).Size(6, 6).Radius(3).Background(p.Accent).Shrink(0)
									ui.Text(c, tx.MobileFilterRunning()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
								})
							}
						})
					})
					kit.BindTouchClick(c, openBtn, func() {
						w.TouchHapticSelection(c)
						closeSheet()
						w.host.MobileOpenSessionInThread(sc.ID)
					})

					promoteBtn := ui.ButtonBase(c.Key("phone-ws-sc-promote-"+sc.ID)).
						Height(32).Padding(0, 11).Radius(16).Center().Shrink(0).
						Background(p.AccentContainer).Border(0.5, p.Accent.Alpha(0.28)).
						Role(ui.RoleButton).Label(tx.MobileSideChatPromote())
					kit.ApplyTouchPressScale(c, promoteBtn, 0.94, disableMotion)
					promoteBtn.Children(func() {
						ui.Text(c, tx.MobileSideChatPromote()).FontSize(11.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
					})
					kit.BindTouchClick(c, promoteBtn, func() {
						w.TouchHapticLight(c)
						w.host.MobilePromoteSideChat(sc.ID)
						c.Services().Invalidate()
					})
				})
			}
		})
	})

	submitSideChat := func() {
		draft := strings.TrimSpace(w.PhoneShell.SideChatDraft)
		if draft == "" || chatBlk == nil || disabledReason != "" {
			return
		}
		w.TouchHapticSelection(c)
		w.PhoneShell.SideChatDraft = ""
		w.host.MobileStartSideChatWithPrompt(chatBlk.ID, draft)
		c.Services().Invalidate()
	}

	canCompose := chatBlk != nil && disabledReason == ""
	ui.Row(c.Key("phone-ws-sidechat-composer")).FillWidth().Shrink(0).Padding(6, 0, 2, 0).Gap(8).AlignItems(ui.Center).Children(func() {
		inBox := ui.Row(c.Key("phone-ws-sidechat-in-box")).Grow(1).MinWidth(0).MinHeight(38).
			Padding(6, 12).Radius(19).AlignItems(ui.Center).
			Background(p.SurfaceSubtle).Border(1, p.Border)
		if !canCompose {
			inBox.Opacity(0.62)
		}
		inBox.Children(func() {
			in := ui.TextInputBase(c.Key("phone-ws-sidechat-input"), &w.PhoneShell.SideChatDraft).
				Grow(1).MinWidth(0).FontSize(13.5).TextColor(p.Text).
				Placeholder(tx.MobileSideChatInputPlaceholder()).PlaceholderColor(p.Tertiary).
				Label(tx.MobileSideChatInputPlaceholder()).Disabled(!canCompose)
			if canCompose && in.Focused() {
				inBox.Border(1, p.Accent)
			}
			in.OnSubmit(submitSideChat)
		})

		canSend := canCompose && strings.TrimSpace(w.PhoneShell.SideChatDraft) != ""
		sendBtn := ui.ButtonBase(c.Key("phone-ws-sidechat-send")).
			Height(38).Padding(0, 15).Radius(19).Center().Shrink(0).
			Background(p.Accent).Role(ui.RoleButton).Label(tx.MobileSideChatSend()).Disabled(!canSend)
		sendFg := p.AccentOnSolid
		if sendFg.A == 0 {
			sendFg = ui.RGB(255, 255, 255)
		}
		if !canSend {
			sendBtn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
			sendFg = p.Muted.Alpha(0.75)
		}
		kit.ApplyTouchPressScale(c, sendBtn, 0.94, disableMotion)
		sendBtn.Children(func() {
			ui.Text(c, tx.MobileSideChatSend()).FontSize(13).FontWeight(600).TextColor(sendFg).SingleLine()
		})
		if canSend {
			kit.BindTouchClick(c, sendBtn, submitSideChat)
		}
	})
}
