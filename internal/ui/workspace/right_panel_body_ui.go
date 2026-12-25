package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"strings"
)

func (w *Controller) renderRightPanelActiveSurface(c *ui.Context, rc *rightPanelRenderCtx) {
	t, p, m, tx, tones, surf := rc.t, rc.p, rc.m, rc.tx, rc.tones, rc.surf
	wl, blk, ownerChat, rp := rc.wl, rc.blk, rc.ownerChat, rc.rp
	sid := rc.sid
	contentPaneW := rc.contentPaneW
	fadeContent := rc.flags.fadeContent

	var activeSurf *RightPanelSurface
	for _, s := range rp.Surfaces {
		if s.ID == rp.ActiveSurfaceID {
			activeSurf = s
			break
		}
	}
	if activeSurf == nil {
		return
	}
	// Only the visible Device tab streams video; pause hidden tabs without closing sessions.
	w.host.SimDevPauseOtherViews(rp.Surfaces, activeSurf.ID)
	bodyHost := ui.Column(c.Key("rp-body-" + activeSurf.ID)).Grow(1).FillWidth().MinWidth(0).MinHeight(0)
	bodyHost.Children(func() {
		switch activeSurf.Kind {
		case RPKindBrowser:
			var devPorts []int
			anchorID := blk.ID
			if ownerChat != nil {
				devPorts = w.host.CachedLocalDevServerPorts(ownerChat.ID)
				anchorID = ownerChat.ID
			}
			hostLbl := ""
			if sid != "" && sid != kit.LocalServerID {
				hostLbl = kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), w.host.MobileServerLabel(sid))
			}
			activeSurf.Page = w.host.BrowserRenderPanel(c, activeSurf.Page, BrowserRenderOpts{
				Theme: t, Pal: p, Tones: tones, Surf: surf, Tx: tx,
				SurfID: activeSurf.ID, ServerID: sid, AnchorBlockID: anchorID, HostLabel: hostLbl,
				DevPorts: devPorts, MonoFont: w.host.MonoFontFamily(), PaneWidth: contentPaneW,
				OnSync: func() { w.syncBrowserTitle(activeSurf) },
			})
		case RPKindTerminal:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.TerminalRenderBlock(c, t, p, m, subBlk, fadeContent)
			}
		case RPKindFiles:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.renderRightPanelFilesSurface(c, rc, subBlk)
			}
		case RPKindFile:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.RenderFilePreviewBlock(c, t, p, m, subBlk.ID, fadeContent, contentPaneW)
			}
		case RPKindDiff:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.host.GitPanelRenderBlock(c, t, p, m, subBlk.ID, fadeContent, contentPaneW)
			}
		case RPKindPR:
			w.renderRightPanelSinglePRSurface(c, rc, activeSurf)
		case RPKindPRs:
			w.renderRightPanelLinkedPRsSurface(c, rc)
		case RPKindDevice:
			anchorID := blk.ID
			threadID := ""
			if ownerChat != nil {
				anchorID = ownerChat.ID
				threadID = strings.TrimSpace(ownerChat.SessionID)
			}
			w.host.SimDevRenderPanelSurface(c, SimDevPanelSurfaceOpts{
				Theme: t, Pal: p, Tones: tones, Surf: surf, Tx: tx,
				RPID: blk.ID, SurfID: activeSurf.ID, Title: &activeSurf.Title,
				DevView: &activeSurf.DevView, DevMenus: &activeSurf.DevMenus,
				ThreadID: threadID, AnchorID: anchorID, ServerID: sid,
			})
		case RPKindRemoteDesktop:
			w.renderRightPanelRemoteDesktopSurface(c, rc, activeSurf)
		case RPKindSideChat, RPKindChat:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				w.renderRightPanelSideChatSurface(c, rc, subBlk)
			}
		case RPKindTask, RPKindLinkTasks:
			w.renderTaskTab(c, rc, activeSurf, bodyHost)
		case RPKindWire:
			if subBlk := wl.Blocks[activeSurf.SubBlockID]; subBlk != nil {
				if ownerChat != nil && ownerChat.SessionID != "" && subBlk.OwnerSessionID != ownerChat.SessionID {
					subBlk.SessionID = ownerChat.SessionID
					subBlk.OwnerSessionID = ownerChat.SessionID
				}
				w.host.WireRenderBlock(c, t, p, m, subBlk, fadeContent, contentPaneW)
			}
		}
		if activeSurf.Kind != RPKindSideChat && activeSurf.Kind != RPKindChat && activeSurf.Kind != RPKindTask && activeSurf.Kind != RPKindLinkTasks {
			w.host.RenderPanelSelectionOverlay(c, bodyHost, PanelSelectionOverlayOpts{
				Theme: t, Pal: p, Tones: tones, Tx: tx, Blk: blk, OwnerChat: ownerChat, SurfaceKey: activeSurf.ID,
			})
		}
	})
}
