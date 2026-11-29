package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/chat/wireinspector"
	"kong/internal/ui/explorer"
	"kong/internal/ui/kit"
)

type leafPaneRenderSpec struct {
	t               *ui.Theme
	p               kit.Palette
	m               kit.UIMetrics
	wl              *workspaceLayout
	win             *WorkspaceWindow
	layer           *WindowLayer
	h               float32
	shown           float32
	availW          float32
	isTopLeft       bool
	isTopRight      bool
	isTopRow        bool
	isSingleInLayer bool
}

func (a *app) renderLeafBlock(c *ui.Context, spec leafPaneRenderSpec, blk *UIBlock) {
	t, p, m, wl, win, layer := spec.t, spec.p, spec.m, spec.wl, spec.win, spec.layer
	h, shown, availW := spec.h, spec.shown, spec.availW
	isTopLeft, isTopRight, isTopRow, isSingleInLayer := spec.isTopLeft, spec.isTopRight, spec.isTopRow, spec.isSingleInLayer
	tx := a.tx(c)
	isTiled := layer.Kind == layerKindTiled

	leaf := ui.Column(c.Key("leaf-" + blk.ID)).Bind(&blk.leafHandle).Fill()
	a.shell().TrackLayoutGuide(a.blockTitle(tx, blk), &blk.leafHandle)
	if b := blk.leafHandle.Bounds(c); b.W > 0 {
		blk.lastBounds = b
	}
	leafW := blk.leafHandle.Bounds(c).W
	if leafW <= 0 {
		leafW = availW
	}
	focusWithin := leaf.FocusWithin()
	if leaf.PressedInside() || (focusWithin && !blk.lastFocusWithin) {
		win.FocusedBlockID = blk.ID
		if layer.Kind == layerKindFloating {
			wl.bringLayerToFront(layer.ID)
		}
	}
	blk.lastFocusWithin = focusWithin
	focused := win.FocusedBlockID == blk.ID
	isActivePane := isSingleInLayer || focused

	bg, fadeContent := a.paneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
	if isTiled {
		// Tiled panes are square and borderless; the window's own rounded
		// clip shapes the outer corners. A transparent surface leaves the
		// shell's native material showing, which is what carries the glass.
		leaf.Label(tx.ContentPaneLabel()).Radius(m.PaneRadius).Clip()
		if bg.A > 0 {
			leaf.Background(bg)
		}
		switch {
		case a.prefs.Interface.HighlightActive && c.WindowActive() && focused:
			leaf.Border(1.5, p.Accent)
		case a.prefs.Interface.HighlightActive:
			leaf.Border(1.5, p.Border)
		}
	} else {
		leaf.Clip()
	}

	hovered := leaf.Hovered()
	noHover := kit.EffectiveNoHover(c)
	if a.prefs.Interface.FocusMouse && hovered && c.WindowActive() && isTiled && win.FocusedBlockID != blk.ID {
		win.FocusedBlockID = blk.ID
		focused = true
		isActivePane = true
		bg, fadeContent = a.paneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
		if blk.Kind == blockKindTerminal {
			a.term.MarkPendingFocus(blk.ID, true)
		}
	}
	showHeaderActions := (c.WindowActive() && focused) || hovered || noHover || (a.useTouchUI(c) && isActivePane)

	leaf.Children(func() {
		isCreationPane := false
		isSideChatPane := false
		var companionSess agentproto.Session
		var creationPV *agentPaneView
		if blk.Kind == blockKindAgentChat {
			proj, _ := a.agentPaneProject(blk)
			isCreationPane = proj.IsCreation()
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); ok {
					if !isCreationPane {
						isCreationPane = sess.IsCreation()
					}
					if !isCreationPane && sess.IsHiddenChild() {
						isSideChatPane = true
						companionSess = sess
					}
				}
			}
			if isCreationPane {
				creationPV = a.agent.ensurePaneView(blk.ID)
			}
		}
		if !isCreationPane {
			if pv := a.agent.panes[blk.ID]; pv != nil && pv.reqDeck.creationPopoverOpen {
				pv.reqDeck.creationPopoverOpen = false
			}
		}
		if isTiled || !isSingleInLayer || isSideChatPane {
			a.renderLeafHeaderArea(c, &leafHeaderCtx{
				t: t, p: p, m: m, tx: tx,
				wl: wl, win: win, layer: layer, blk: blk,
				companionSess: companionSess, creationPV: creationPV,
				h: h, shown: shown, availW: availW, leafW: leafW,
				geo: leafHeaderGeoFlags{
					isTiled: isTiled, isTopLeft: isTopLeft, isTopRight: isTopRight,
					isTopRow: isTopRow, isSingleInLayer: isSingleInLayer, isActivePane: isActivePane,
				},
				vis: leafHeaderVisFlags{
					fadeContent: fadeContent, hovered: hovered, noHover: noHover,
					showHeaderActions: showHeaderActions, isCreationPane: isCreationPane, isSideChatPane: isSideChatPane,
				},
			})
		}
		contentPaneW := leafW
		if isTiled {
			if availW > 0 {
				contentPaneW = availW
			} else {
				contentPaneW = a.estimatedCanvasWidth(c)
			}
		}

		switch blk.Kind {
		case blockKindFilePreview:
			a.explorer().RenderFilePreviewBlock(c, explorer.RenderPreviewOpts{Theme: t, Palette: p, Metrics: m, BlockID: blk.ID, FadeContent: fadeContent, PaneW: contentPaneW})
		case blockKindExplorer:
			a.explorer().RenderExplorerBlock(c, explorer.RenderExplorerOpts{Theme: t, Palette: p, Metrics: m, BlockID: blk.ID, FadeContent: fadeContent})
		case blockKindTerminal:
			a.term.RenderBlock(c, t, p, m, a.terminalBlockMeta(blk), fadeContent)
		case blockKindSwarmBoard:
			a.orchestrator().RenderSwarmBoardBlock(c, a.swarmBoardArgs(c, t, p, blk, fadeContent))
		case blockKindOrchestrator:
			a.orchestrator().RenderPaneBlock(c, a.orchestratorPaneArgs(c, t, p, blk))
		case blockKindWireInspector:
			a.wireInspector().RenderBlock(c, t, p, m, wireinspector.BlockRef{
				ID:             blk.ID,
				SessionID:      blk.SessionID,
				OwnerSessionID: blk.OwnerSessionID,
			}, fadeContent, contentPaneW)
		case blockKindGitChanges:
			a.gitPanel().RenderBlock(c, t, p, m, blk.ID, fadeContent, contentPaneW)
		case blockKindRightPanel:
			a.renderRightPanelBlock(c, blk, rightPanelBlockOpts{t: t, p: p, m: m, fadeContent: fadeContent, contentPaneW: contentPaneW, reserveTitleBarRgt: isTiled && isTopRow && isTopRight})
		default:
			a.renderAgentChatBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		}
	})
}

func (a *app) estimatedCanvasWidth(c *ui.Context) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return 900
	}
	if a.prefs.Interface.Layout != 0 && !a.collapsed && a.prefs.Interface.ToolbarBehavior != "Hidden" {
		sideW := max(float32(0), a.effectiveSidebarWidth(winW))
		return max(320, winW-sideW)
	}
	return winW
}
