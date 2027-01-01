package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderTab draws what a tab has.
func (g *panel) renderTab(it *RightPanelSurface) {
	body := ui.Column().Key("rp-body-" + it.ID).Style(filled)
	body.Children(func() {
		// Only the device in front sends its picture. The others wait, with their
		// connections open.
		live.Sync(func() { g.host.SimDevPauseOtherViews(g.rp.Surfaces, it.ID) })
		sub := func(draw func(sub *kit.UIBlock)) {
			live.View(func() {
				if blk := live.Which(func() *kit.UIBlock { return g.EnsureLayout().Blocks[it.SubBlockID] }); blk != nil {
					draw(blk)
				}
			})
		}
		selects := true
		switch it.Kind {
		case RPKindBrowser:
			g.renderBrowser(it)
		case RPKindTerminal:
			sub(func(blk *kit.UIBlock) { g.host.TerminalRenderBlock(g.p, blk) })
		case RPKindFiles:
			sub(func(blk *kit.UIBlock) { g.host.RenderExplorerBlock(g.t, g.p, g.m, blk.ID, g.width) })
		case RPKindFile:
			sub(func(blk *kit.UIBlock) { g.host.RenderFilePreviewBlock(g.t, g.p, g.m, blk.ID, g.width) })
		case RPKindDiff:
			sub(func(blk *kit.UIBlock) { g.host.GitPanelRenderBlock(g.t, g.p, blk.ID, g.width) })
		case RPKindPR:
			g.renderRequest(it)
		case RPKindPRs:
			g.renderRequests()
		case RPKindDevice:
			g.renderDevice(it)
		case RPKindRemoteDesktop:
			g.renderRemoteDesktop(it)
		case RPKindSideChat, RPKindChat:
			sub(g.renderChat)
			selects = false
		case RPKindTask, RPKindLinkTasks:
			g.renderTasks(it)
			selects = false
		case RPKindWire:
			sub(func(blk *kit.UIBlock) {
				live.Sync(func() {
					if owner := g.owner(); owner != nil && owner.SessionID != "" && blk.OwnerSessionID != owner.SessionID {
						blk.SessionID, blk.OwnerSessionID = owner.SessionID, owner.SessionID
					}
				})
				g.host.WireRenderBlock(g.t, g.p, g.m, blk, g.width)
			})
		}
		if selects {
			live.View(func() {
				g.host.RenderPanelSelectionOverlay(body, PanelSelectionOverlayOpts{
					Theme: g.t, Pal: g.p, Tones: g.tones, Tx: g.tx, Blk: g.blk, OwnerChat: live.Which(g.owner), SurfaceKey: it.ID,
				})
			})
		}
	})
}

// about is the computer a tab works on, and what new tabs of it open from.
type about struct{ serverID, anchor, thread string }

func (g *panel) about() about {
	sid, _, _ := g.folder()
	out := about{serverID: sid, anchor: g.anchor()}
	if owner := g.owner(); owner != nil {
		out.thread = strings.TrimSpace(owner.SessionID)
	}
	return out
}

func (g *panel) renderBrowser(it *RightPanelSurface) {
	live.From(func() about { a := g.about(); a.thread = ""; return a }, func(a about) {
		g.host.BrowserRenderPanel(&it.Page, BrowserRenderOpts{
			Theme: g.t, Pal: g.p, Tones: g.tones, Surf: g.surf, Tx: g.tx, SurfID: it.ID, ServerID: a.serverID, AnchorBlockID: a.anchor,
			HostLabel: live.Of(func() string {
				if a.serverID == "" || a.serverID == kit.LocalServerID {
					return ""
				}
				return kit.FirstDisplayHostLabelOr(g.tx.DevicesUnnamed(), g.host.MobileServerLabel(a.serverID))
			}),
			DevPorts: live.Of(func() []int {
				if owner := g.owner(); owner != nil {
					return g.host.CachedLocalDevServerPorts(owner.ID)
				}
				return nil
			}),
			MonoFont: live.Of(g.host.MonoFontFamily), PaneWidth: g.width, OnSync: func() { g.syncBrowserTitle(it) },
		})
	})
}

func (g *panel) renderDevice(it *RightPanelSurface) {
	live.From(g.about, func(a about) {
		g.host.SimDevRenderPanelSurface(SimDevPanelSurfaceOpts{
			Theme: g.t, Pal: g.p, Tones: g.tones, Surf: g.surf, Tx: g.tx, RPID: g.blk.ID, SurfID: it.ID, Title: &it.Title,
			DevView: &it.DevView, DevMenus: &it.DevMenus, ThreadID: a.thread, AnchorID: a.anchor, ServerID: a.serverID,
		})
	})
}

func (g *panel) renderRemoteDesktop(it *RightPanelSurface) {
	id := g.blk.ID
	live.View(func() {
		if g.host.RDRenderEmbeddedSurface(RDEmbeddedSurfaceOpts{
			Pal: g.p, Tx: g.tx, RPID: id, SurfID: it.ID, ContentPaneW: g.width,
			SetTitle: func(title string) { it.Title = title },
			OnClose:  func() { g.CloseRightPanelSurface(id, g.rp, it.ID) },
		}) {
			return
		}
		// It was disconnected, or shows somewhere else.
		kit.RenderFilePreviewEmptyCard(g.p, kit.WSRemoteDesktopIcon, g.tx.RpSurfaceRemoteDesktop(), g.tx.RemoteDesktopSessionTooltip(), func() {
			kit.SettingsPrimaryButton("rp-rd-reopen-"+id, g.p, g.tx.RemoteRetry()).OnClick(func() { g.OpenRightPanelSurface(g.anchor(), RPKindRemoteDesktop, "") })
		})
	})
}

func (g *panel) renderTasks(it *RightPanelSurface) {
	_, back, _, _ := g.host.MainSurfaces(g.t, g.p)
	ui.Box().Style(filled).Children(func() {
		space := kit.Space()
		args := TaskTabArgs{
			Place: g.blk.ID + "/" + it.ID, IssueID: it.IssueID, W: g.width, Back: live.Just(back),
			H: func() float32 {
				if h := space().Height; h > 0 {
					return h
				}
				return live.Of(func() float32 { return g.host.Viewport().UsableH })()
			},
			ChatSessionID: live.Of(func() string {
				if owner := g.owner(); owner != nil {
					return owner.SessionID
				}
				return ""
			}),
		}
		if it.Kind == RPKindTask {
			g.host.RenderTaskTab(g.t, g.p, args)
		} else {
			g.host.RenderLinkTasks(g.t, g.p, args)
		}
	})
}
