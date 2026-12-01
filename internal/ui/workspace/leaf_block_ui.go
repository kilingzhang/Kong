package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

type leafPaneRenderSpec struct {
	t               *ui.Theme
	p               kit.Palette
	m               kit.UIMetrics
	wl              *kit.WorkspaceLayout
	win             *kit.WorkspaceWindow
	layer           *kit.WindowLayer
	h               float32
	shown           float32
	availW          float32
	isTopLeft       bool
	isTopRight      bool
	isTopRow        bool
	isSingleInLayer bool
}

func (w *Controller) RenderLeafBlock(c *ui.Context, spec leafPaneRenderSpec, blk *kit.UIBlock) {
	t, p, m, wl, win, layer := spec.t, spec.p, spec.m, spec.wl, spec.win, spec.layer
	h, shown, availW := spec.h, spec.shown, spec.availW
	isTopLeft, isTopRight, isTopRow, isSingleInLayer := spec.isTopLeft, spec.isTopRight, spec.isTopRow, spec.isSingleInLayer
	tx := w.host.Tx(c)
	isTiled := layer.Kind == kit.LayerKindTiled

	leaf := ui.Column(c.Key("leaf-" + blk.ID)).Bind(&blk.LeafHandle).Fill()
	w.host.TrackLayoutGuide(w.BlockTitle(tx, blk), &blk.LeafHandle)
	if b := blk.LeafHandle.Bounds(c); b.W > 0 {
		blk.LastBounds = b
	}
	leafW := blk.LeafHandle.Bounds(c).W
	if leafW <= 0 {
		leafW = availW
	}
	focusWithin := leaf.FocusWithin()
	if leaf.PressedInside() || (focusWithin && !blk.LastFocusWithin) {
		win.FocusedBlockID = blk.ID
		if layer.Kind == kit.LayerKindFloating {
			wl.BringLayerToFront(layer.ID)
		}
	}
	blk.LastFocusWithin = focusWithin
	focused := win.FocusedBlockID == blk.ID
	isActivePane := isSingleInLayer || focused

	bg, fadeContent := w.PaneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
	if isTiled {
		// Tiled panes are square and borderless; the window's own rounded
		// clip shapes the outer corners. A transparent surface leaves the
		// shell's native material showing, which is what carries the glass.
		leaf.Label(tx.ContentPaneLabel()).Radius(m.PaneRadius).Clip()
		if bg.A > 0 {
			leaf.Background(bg)
		}
		switch {
		case w.host.InterfacePrefs().HighlightActive && c.WindowActive() && focused:
			leaf.Border(1.5, p.Accent)
		case w.host.InterfacePrefs().HighlightActive:
			leaf.Border(1.5, p.Border)
		}
	} else {
		leaf.Clip()
	}

	hovered := leaf.Hovered()
	noHover := kit.EffectiveNoHover(c)
	if w.host.InterfacePrefs().FocusMouse && hovered && c.WindowActive() && isTiled && win.FocusedBlockID != blk.ID {
		win.FocusedBlockID = blk.ID
		focused = true
		isActivePane = true
		bg, fadeContent = w.PaneSurfaceStyle(t, p, isSingleInLayer, isActivePane)
		if blk.Kind == kit.BlockKindTerminal {
			w.host.TerminalMarkPendingFocus(blk.ID, true)
		}
	}
	showHeaderActions := (c.WindowActive() && focused) || hovered || noHover || (w.UseTouchUI(c) && isActivePane)

	leaf.Children(func() {
		isCreationPane := false
		isSideChatPane := false
		var companionSess agentproto.Session
		if blk.Kind == kit.BlockKindAgentChat {
			proj, _ := w.host.PaneProject(blk)
			isCreationPane = proj.IsCreation()
			if blk.SessionID != "" {
				if sess, ok := w.host.FindSession(blk.SessionID); ok {
					if !isCreationPane {
						isCreationPane = sess.IsCreation()
					}
					if !isCreationPane && sess.IsHiddenChild() {
						isSideChatPane = true
						companionSess = sess
					}
				}
			}
			isCreationPane = isCreationPane && w.host.CreationModeEnabled()
		}
		if !isCreationPane {
			if _, _, _, _, popOpen := w.host.ChatPaneUIState(blk.ID); popOpen != nil && *popOpen {
				*popOpen = false
			}
		}
		if blk.Kind != kit.BlockKindRightPanel && (isTiled || !isSingleInLayer || isSideChatPane) {
			w.RenderLeafHeaderArea(c, &leafHeaderCtx{
				t: t, p: p, m: m, tx: tx,
				wl: wl, win: win, layer: layer, blk: blk,
				companionSess: companionSess,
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
				contentPaneW = w.EstimatedCanvasWidth(c)
			}
		}

		switch blk.Kind {
		case kit.BlockKindFilePreview:
			w.host.RenderFilePreviewBlock(c, t, p, m, blk.ID, fadeContent, contentPaneW)
		case kit.BlockKindExplorer:
			w.host.RenderExplorerBlock(c, t, p, m, blk.ID, fadeContent)
		case kit.BlockKindTerminal:
			w.host.TerminalRenderBlock(c, t, p, m, blk, fadeContent)
		case kit.BlockKindSwarmBoard:
			w.host.RenderSwarmBoardBlock(c, t, p, blk, fadeContent)
		case kit.BlockKindOrchestrator:
			w.host.RenderOrchestratorPaneBlock(c, t, p, blk)
		case kit.BlockKindWireInspector:
			w.host.WireRenderBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		case kit.BlockKindGitChanges:
			w.host.GitPanelRenderBlock(c, t, p, m, blk.ID, fadeContent, contentPaneW)
		case kit.BlockKindRightPanel:
			rpHdrH := w.TouchControlSize(c, m.PaneHeaderHeight)
			if isTiled && isTopRow && (w.NavA.CompactWorkspace || w.host.InterfacePrefs().Layout != 0) {
				rpHdrH = max(rpHdrH, h)
			}
			w.RenderRightPanelBlock(c, blk, RightPanelBlockOpts{
				Theme: t, Pal: p, Met: m, FadeContent: fadeContent,
				ContentPaneW: contentPaneW, HeaderHeight: rpHdrH,
				ReserveTitleBarRgt: isTiled && isTopRow && isTopRight,
			})
		default:
			w.host.RenderAgentChatBlock(c, t, p, m, blk, fadeContent, contentPaneW)
		}
	})
}

func (w *Controller) EstimatedCanvasWidth(c *ui.Context) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return 900
	}
	if w.host.InterfacePrefs().Layout != 0 && !w.host.Collapsed() && w.host.InterfacePrefs().ToolbarBehavior != "Hidden" {
		sideW := max(float32(0), w.EffectiveSidebarWidth(winW))
		return max(320, winW-sideW)
	}
	return winW
}
