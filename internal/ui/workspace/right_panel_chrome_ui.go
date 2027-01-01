package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// gitSummary returns the git state of a folder. While a phone page slides it is
// the one known already: a look at the folder that ends on the way would change
// the page as it moves.
func (w *Controller) gitSummary(sid, root string) kongrpc.FSGitSummaryOutput {
	if w.PhoneShell.NavAnimating {
		return w.host.LastGitSummary(sid, root, "HEAD")
	}
	sum, _, _ := w.host.GitSummary(sid, root, "HEAD", false)
	return sum
}

func (w *Controller) RenderRightPanelBlock(c *ui.Context, blk *kit.UIBlock, opts RightPanelBlockOpts) {
	t, p, m, fadeContent, contentPaneW, reserveTitleBarRight :=
		opts.Theme, opts.Pal, opts.Met, opts.FadeContent, opts.ContentPaneW, opts.ReserveTitleBarRgt
	tx := w.host.Tx(c)
	tones := w.host.AgentChatTones(t, p)
	surf := w.host.AgentSurfaces(t, p)
	wl := w.EnsureLayout()
	win := wl.WindowContainingBlock(blk.ID)
	if win == nil {
		win = wl.ActiveWindow()
	}
	ownerChat := w.ResolveRightPanelOwnerChat(wl, blk)
	sid, root, _, hasProj := w.resolveRightPanelContext(wl, blk, ownerChat)
	var sum kongrpc.FSGitSummaryOutput
	if root != "" {
		sum = w.gitSummary(sid, root)
		if sum.IsRepo && sum.CodeHost != "" && !w.PhoneShell.NavAnimating {
			rp := w.EnsureRightPanelPane(blk.ID)
			w.ensureRightPanelPRs(blk.ID, rp, sid, root, false)
		}
	}

	rp := w.EnsureRightPanelPane(blk.ID)
	if rp.ActiveSurfaceID != "" {
		found := false
		for _, s := range rp.Surfaces {
			if s.ID == rp.ActiveSurfaceID {
				found = true
				break
			}
		}
		if !found {
			if len(rp.Surfaces) > 0 {
				rp.ActiveSurfaceID = rp.Surfaces[len(rp.Surfaces)-1].ID
			} else {
				rp.ActiveSurfaceID = ""
			}
		}
	}

	var options []rpLauncherOption
	if rp.ActiveSurfaceID == "" || rp.AddMenuOpen || kit.PhoneSheetShown(c, "rp-add-pop-"+blk.ID) {
		options = w.buildRightPanelLauncherOptions(rpLauncherArgs{
			tx:        tx,
			rpID:      blk.ID,
			rp:        rp,
			ownerChat: ownerChat,
			sum:       sum,
			hasProj:   hasProj,
			sid:       sid,
			root:      root,
		})
		if !w.IsDesktopPlatform() {
			filtered := make([]rpLauncherOption, 0, len(options))
			for _, opt := range options {
				if !opt.available && opt.kind == RPKindDevice {
					continue
				}
				filtered = append(filtered, opt)
			}
			options = filtered
		}
	}
	touch := w.UseTouchUI(c)

	headerActionTone := p.Muted
	if w.host.Material() == 0 {
		headerActionTone = p.Text.Alpha(kit.ChromeFaintAlpha)
	}
	hdrHeight := opts.HeaderHeight
	if hdrHeight <= 0 {
		hdrHeight = w.TouchControlSize(c, m.PaneHeaderHeight)
	}
	showBackBtn, backPrimaryID := w.resolveRightPanelPhoneBack(win, blk.ID, opts.FullScreenPhonePage)
	rc := &rightPanelRenderCtx{
		t: t, p: p, m: m, tx: tx, tones: tones, surf: surf,
		wl: wl, win: win, blk: blk, ownerChat: ownerChat, rp: rp,
		options: options, sid: sid, root: root, backPrimaryID: backPrimaryID,
		headerActionTone: headerActionTone, hdrHeight: hdrHeight, contentPaneW: contentPaneW,
		topSafeInset: opts.TopSafeInset, safeLeft: opts.SafeLeft,
		safeRight: opts.SafeRight, bottomPad: opts.BottomPad,
		titleBar: rpTitleBarChrome{
			reserveLeft:       opts.ReserveTitleBarLft,
			reserveRight:      reserveTitleBarRight,
			showSidebarToggle: opts.ShowSidebarToggle,
			titleRoom:         opts.TitleRoom,
		},
		flags: rightPanelRenderFlags{
			fadeContent:         fadeContent,
			touch:               touch,
			showBackBtn:         showBackBtn,
			fullScreenPhonePage: opts.FullScreenPhonePage,
			barLow:              w.rightPanelBarLow(opts.FullScreenPhonePage),
		},
	}
	w.bindRightPanelWindowShortcuts(c, rc)

	rootCol := ui.Column(c.Key("right-panel-" + blk.ID)).Fill().MinWidth(0).MinHeight(0)
	if fadeContent {
		kit.DimPane(c, rootCol, 0.75)
	}
	rootCol.Children(func() {
		if !rc.flags.barLow {
			w.renderRightPanelTopBar(c, rc)
		}
		if opts.FullScreenPhonePage {
			top, bottom := float32(0), opts.BottomPad
			if rc.flags.barLow {
				top, bottom = opts.TopSafeInset, 0
			}
			ui.Column(c.Key("rp-phone-body-"+blk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).
				Padding(top, opts.SafeRight, bottom, opts.SafeLeft).Children(func() {
				if rp.ActiveSurfaceID == "" {
					w.renderRightPanelEmptyLauncher(c, rc)
					return
				}
				w.renderRightPanelActiveSurface(c, rc)
			})
			// What is typed needs the room over the keyboard more than the tabs.
			if rc.flags.barLow && !w.host.Viewport().KeyboardOpen {
				w.renderRightPanelTopBar(c, rc)
				ui.Box(c.Key("rp-phone-foot-" + blk.ID)).FillWidth().Height(opts.BottomPad).Shrink(0)
			}
			return
		}
		if rp.ActiveSurfaceID == "" {
			w.renderRightPanelEmptyLauncher(c, rc)
			return
		}
		w.renderRightPanelActiveSurface(c, rc)
	})
}

// rightPanelBarLow reports whether the panel's tabs stand at the bottom, where a
// thumb reaches them. In a narrow window of a Mac they stay beside its buttons.
func (w *Controller) rightPanelBarLow(fullScreenPhonePage bool) bool {
	return fullScreenPhonePage && !w.IsDesktopPlatform()
}

func (w *Controller) resolveRightPanelPhoneBack(win *kit.WorkspaceWindow, blkID string, fullScreenPhonePage bool) (bool, string) {
	if win == nil || (!fullScreenPhonePage && !w.NavA.PhoneWorkspace && !w.host.Viewport().SlideOverInspector) {
		return false, ""
	}
	for _, layer := range win.Layers {
		if layer.Kind == kit.LayerKindTiled && layer.Layout != nil {
			if pid := w.PhonePrimaryBlockID(win, layer); pid != "" && pid != blkID {
				return true, pid
			}
			break
		}
	}
	return false, ""
}

func (w *Controller) renderRightPanelSideChatSurface(c *ui.Context, rc *rightPanelRenderCtx, subBlk *kit.UIBlock) {
	t, p, _, surf, tx, m, headerActionTone, fadeContent, contentPaneW :=
		rc.t, rc.p, rc.tones, rc.surf, rc.tx, rc.m, rc.headerActionTone, rc.flags.fadeContent, rc.contentPaneW
	if subBlk == nil {
		return
	}
	var sideSess agentproto.Session
	hasSideSess := false
	if subBlk.SessionID != "" {
		if sess, ok := w.host.FindSession(subBlk.SessionID); ok && sess.IsSideChat() {
			sideSess, hasSideSess = sess, true
		}
	} else if sess, ok := w.host.DraftSideChatPreviewSession(subBlk.ID); ok {
		sideSess, hasSideSess = sess, true
	}
	if hasSideSess {
		barH := w.TouchControlSize(c, 32)
		ui.Row(c.Key("rp-sidechat-bar-"+subBlk.ID)).FillWidth().Height(barH).Shrink(0).
			Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			w.host.RenderSideChatHeader(c, SideChatHeaderOpts{
				Theme: t, Pal: p, Tx: tx, Blk: subBlk, Sess: sideSess, LeafW: contentPaneW, ActionTone: headerActionTone,
			})
		})
		if surf.HeaderHairline.A > 0 {
			ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(surf.HeaderHairline)
		}
	}
	ui.Column(c.Key("rp-sidechat-body-" + subBlk.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Children(func() {
		w.host.RenderAgentChatBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
	})
}
