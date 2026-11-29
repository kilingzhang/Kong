package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	companionui "kong/internal/ui/chat/companion"
	"kong/internal/ui/kit"
)

func (a *app) renderRightPanelBlock(c *ui.Context, blk *UIBlock, opts rightPanelBlockOpts) {
	t, p, m, fadeContent, contentPaneW, reserveTitleBarRight :=
		opts.t, opts.p, opts.m, opts.fadeContent, opts.contentPaneW, opts.reserveTitleBarRgt
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blk.ID)
	if win == nil {
		win = wl.activeWindow()
	}
	ownerChat := a.resolveRightPanelOwnerChat(wl, blk)
	sid, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(ownerChat)
	if !hasProj && blk.ProjectID != "" {
		sid, root, _, hasProj = a.agentBlockEffectiveServerAndRoot(blk)
	}
	var sum kongrpc.FSGitSummaryOutput
	if root != "" {
		sum, _, _ = a.agentGitSummaryForServer(sid, root, "HEAD", false)
		if sum.IsRepo && sum.HasGH {
			rp := a.ensureRightPanelPane(blk.ID)
			a.ensureRightPanelPRs(blk.ID, rp, sid, root, false)
		}
	}

	rp := a.ensureRightPanelPane(blk.ID)
	if rp.activeSurfaceID != "" {
		found := false
		for _, s := range rp.surfaces {
			if s.ID == rp.activeSurfaceID {
				found = true
				break
			}
		}
		if !found {
			if len(rp.surfaces) > 0 {
				rp.activeSurfaceID = rp.surfaces[len(rp.surfaces)-1].ID
			} else {
				rp.activeSurfaceID = ""
			}
		}
	}

	options := a.buildRightPanelLauncherOptions(tx, blk.ID, rp, ownerChat, sum, hasProj, root)
	touch := a.useTouchUI(c)
	if !a.isDesktopPlatform() {
		filtered := make([]rpLauncherOption, 0, len(options))
		for _, opt := range options {
			if !opt.available && (opt.kind == rpKindBrowser || opt.kind == rpKindDevice) {
				continue
			}
			filtered = append(filtered, opt)
		}
		options = filtered
	}

	headerActionTone := p.Muted
	if a.material == 0 && a.prefs.Interface.GlassPanes {
		headerActionTone = p.Text.Alpha(kit.ChromeFaintAlpha)
	}
	hdrHeight := a.touchControlSize(c, m.PaneHeaderHeight)
	showBackBtn, backPrimaryID := a.resolveRightPanelPhoneBack(win, blk.ID)
	rc := &rightPanelRenderCtx{
		t: t, p: p, m: m, tx: tx, tones: tones, surf: surf,
		wl: wl, win: win, blk: blk, ownerChat: ownerChat, rp: rp,
		options: options, sid: sid, root: root, backPrimaryID: backPrimaryID,
		headerActionTone: headerActionTone, hdrHeight: hdrHeight, contentPaneW: contentPaneW,
		flags: rightPanelRenderFlags{
			fadeContent: fadeContent, reserveTitleBarRight: reserveTitleBarRight,
			touch: touch, showBackBtn: showBackBtn,
		},
	}
	a.bindRightPanelWindowShortcuts(c, rc)

	rootCol := ui.Column(c.Key("right-panel-" + blk.ID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		rootCol.Opacity(0.75)
	}
	rootCol.Children(func() {
		a.renderRightPanelTopBar(c, rc)
		if (len(rp.surfaces) > 0 || showBackBtn) && surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}
		if rp.activeSurfaceID == "" {
			a.renderRightPanelEmptyLauncher(c, rc)
			return
		}
		a.renderRightPanelActiveSurface(c, rc)
	})
}

func (a *app) resolveRightPanelPhoneBack(win *WorkspaceWindow, blkID string) (bool, string) {
	if win == nil || (!a.compactNavA.phoneWorkspace && !a.viewport.SlideOverInspector) {
		return false, ""
	}
	for _, layer := range win.Layers {
		if layer.Kind == layerKindTiled && layer.Layout != nil {
			if pid := a.phonePrimaryBlockID(win, layer); pid != "" && pid != blkID {
				return true, pid
			}
			break
		}
	}
	return false, ""
}

func (a *app) renderRightPanelSideChatSurface(c *ui.Context, rc *rightPanelRenderCtx, subBlk *UIBlock) {
	t, p, tones, surf, tx, m, headerActionTone, fadeContent, contentPaneW :=
		rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.m, rc.headerActionTone, rc.flags.fadeContent, rc.contentPaneW
	if subBlk == nil {
		return
	}
	var sideSess agentproto.Session
	hasSideSess := false
	if subBlk.SessionID != "" {
		if sess, ok := a.agentFindSession(subBlk.SessionID); ok && sess.IsSideChat() {
			sideSess, hasSideSess = sess, true
		}
	} else if sess, ok := a.companion().DraftSideChatPreviewSession(subBlk.ID); ok {
		sideSess, hasSideSess = sess, true
	}
	if hasSideSess {
		barH := a.touchControlSize(c, 32)
		ui.Row(c.Key("rp-sidechat-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).
			Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			a.companion().RenderSideChatHeader(c, companionui.HeaderArgs{
				Palette: p, Tones: kit.AgentTones(tones), Tx: tx,
				BlockID: subBlk.ID, Session: sideSess, LeafW: contentPaneW, HeaderActionTone: headerActionTone,
			})
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}
	}
	ui.Column(c.Key("rp-sidechat-body-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		a.renderAgentChatBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
	})
}
