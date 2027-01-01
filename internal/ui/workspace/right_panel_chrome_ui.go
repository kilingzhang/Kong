package workspace

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// panel is the Right Panel as it is drawn: a bar with its tabs, and what the one
// in front has.
type panel struct {
	*pen
	blk *kit.UIBlock
	rp  *RightPanelPane
	// width is the room of what a tab shows, and barH the height of the bar.
	width, barH func() float32
	// ends are what the bar keeps free at its left and its right, and lead the
	// button it begins with.
	ends func() (left, right float32)
	lead func() panelLead
	// page has the panel fill a page of a phone, nil for a pane.
	page *panelPage

	tones kit.AgentTones
	surf  kit.AgentSurfaceSpec
	// tone is the color of the bar's buttons.
	tone    s.Color
	options func() []rpLauncherOption
}

// panelPage is what a phone's page keeps free at its edges.
type panelPage struct{ top, left, right, bottom func() float32 }

type panelLead uint8

const (
	leadNothing panelLead = iota
	leadSidebar           // the button that opens the drawer
	leadBack              // the arrow back to the first pane
)

func (d *pen) renderPanel(g panel) {
	g.pen = d
	g.tones, g.surf, g.tone = d.host.AgentChatTones(d.t, d.p), d.host.AgentSurfaces(d.t, d.p), d.p.Muted
	if d.host.Material() == 0 {
		g.tone = d.p.Text.Alpha(kit.ChromeFaintAlpha)
	}
	g.rp = d.EnsureRightPanelPane(g.blk.ID)
	live.View(func() {
		g := g
		// A panel that has been closed shows what it had until it is out of sight.
		g.rp = live.Which(func() *RightPanelPane {
			if d.EnsureLayout().Blocks[g.blk.ID] == nil {
				return g.rp
			}
			return d.EnsureRightPanelPane(g.blk.ID)
		})
		g.render()
	})
}

// renderRightPanel draws the panel as a pane beside a chat or a page.
func (l *leaf) renderRightPanel() {
	l.renderPanel(panel{
		blk: l.blk, width: l.width,
		barH: live.Of(func() float32 {
			h := kit.WorkspaceControlSize(l.m.PaneHeaderHeight)
			if l.tiled && l.at().top {
				h = max(h, l.barH())
			}
			return h
		}),
		lead: func() panelLead {
			vp := l.host.Viewport()
			switch {
			case (l.NavA.PhoneWorkspace || vp.SlideOverInspector) && l.primaryBeside(l.blk.ID) != "":
				return leadBack
			case l.hasSidebarToggle():
				return leadSidebar
			}
			return leadNothing
		},
		ends: func() (left, right float32) {
			left, right = 8, 7
			switch {
			case l.hasSidebarToggle():
				left = l.headerLeft()
			case l.tiled && l.at().left:
				left = 16 + l.titleRoom()
			}
			if buttons := l.headerRight(); l.tiled && l.at().top && buttons > 0 {
				right = max(right, buttons+8)
			}
			return left, right
		},
	})
}

// primaryBeside is the first pane of the window that the block is in, "" when
// that is the block itself.
func (w *Controller) primaryBeside(blockID string) string {
	win := w.EnsureLayout().WindowContainingBlock(blockID)
	if win == nil {
		return ""
	}
	for _, layer := range win.Layers {
		if layer.Kind == kit.LayerKindTiled && layer.Layout != nil {
			if id := w.PhonePrimaryBlockID(win, layer); id != blockID {
				return id
			}
			break
		}
	}
	return ""
}

// win is the window the panel is in.
func (g *panel) win() *kit.WorkspaceWindow {
	wl := g.EnsureLayout()
	if win := wl.WindowContainingBlock(g.blk.ID); win != nil {
		return win
	}
	return wl.ActiveWindow()
}

// owner is the chat the panel belongs to, nil beside a page, and anchor what
// something new in the panel is opened from.
func (g *panel) owner() *kit.UIBlock { return g.ResolveRightPanelOwnerChat(g.EnsureLayout(), g.blk) }

func (g *panel) anchor() string {
	if owner := g.owner(); owner != nil {
		return owner.ID
	}
	return g.blk.ID
}

// folder is what the panel is about.
func (g *panel) folder() (serverID, root string, known bool) {
	serverID, root, _, known = g.resolveRightPanelContext(g.EnsureLayout(), g.blk, g.owner())
	return serverID, root, known
}

func (g *panel) tab(id string) *RightPanelSurface {
	if i := slices.IndexFunc(g.rp.Surfaces, func(it *RightPanelSurface) bool { return it.ID == id }); i >= 0 {
		return g.rp.Surfaces[i]
	}
	return nil
}

// low reports whether the bar stands at the bottom, where a thumb reaches it. In
// a narrow window of a computer it stays beside the window's buttons.
func (g *panel) low() bool { return g.page != nil && !g.IsDesktopPlatform() }

// follow keeps a tab in front that is there, and knows the state of the folder.
func (g *panel) follow() {
	if rp := g.rp; rp.ActiveSurfaceID != "" && g.tab(rp.ActiveSurfaceID) == nil {
		rp.ActiveSurfaceID = ""
		if n := len(rp.Surfaces); n > 0 {
			rp.ActiveSurfaceID = rp.Surfaces[n-1].ID
		}
	}
	if sid, root, _ := g.folder(); root != "" {
		if sum, _, _ := g.host.GitSummary(sid, root, "HEAD", false); sum.IsRepo && sum.CodeHost != "" {
			g.ensureRightPanelPRs(g.blk.ID, g.rp, sid, root, false)
		}
	}
}

// choices are what the panel can open.
func (g *panel) choices() []rpLauncherOption {
	sid, root, known := g.folder()
	var sum kongrpc.FSGitSummaryOutput
	if root != "" {
		sum = g.host.LastGitSummary(sid, root, "HEAD")
	}
	options := g.buildRightPanelLauncherOptions(rpLauncherArgs{
		tx: g.tx, rpID: g.blk.ID, rp: g.rp, ownerChat: g.owner(), sum: sum, hasProj: known, sid: sid, root: root,
	})
	if !g.IsDesktopPlatform() {
		options = slices.DeleteFunc(options, func(o rpLauncherOption) bool { return !o.available && o.kind == RPKindDevice })
	}
	return options
}

func (g *panel) render() {
	live.Sync(g.follow)
	g.options = live.Memo(g.choices)
	g.bindKeys()
	id := g.blk.ID
	root := ui.Column().Key("right-panel-" + id).Style(filled)
	kit.DimPane(root, 0.75)
	root.Children(func() {
		if !g.low() {
			g.renderBar()
		}
		body := ui.Column().Key("rp-body-"+id).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0))
		if page := g.page; page != nil {
			body.Style(live.Style(func() s.Attr {
				top, bottom := float32(0), page.bottom()
				if g.low() {
					top, bottom = page.top(), 0
				}
				return s.Padding(top, page.right(), bottom, page.left())
			}))
		}
		body.Children(func() {
			ui.DynamicOn(live.Of(func() string { return g.rp.ActiveSurfaceID }), func(front string) {
				if it := g.tab(front); it != nil {
					g.renderTab(it)
				} else {
					g.renderLauncher()
				}
			})
		})
		if g.low() {
			// What is typed needs the room over the keyboard more than the tabs.
			live.Show(func() bool { return !g.host.Viewport().KeyboardOpen }, func() {
				g.renderBar()
				ui.Box().Key("rp-phone-foot-"+id).Style(s.Height(live.Of(g.page.bottom)), s.NoShrink(true))
			})
		}
	})
}

// renderChat draws the chat of a tab, a side chat with its bar.
func (g *panel) renderChat(sub *kit.UIBlock) {
	side := func() (agentproto.Session, bool) {
		if sub.SessionID == "" {
			return g.host.DraftSideChatPreviewSession(sub.ID)
		}
		sess, ok := g.host.FindSession(sub.SessionID)
		return sess, ok && sess.IsSideChat()
	}
	live.Show(func() bool { _, ok := side(); return ok }, func() {
		ui.Row().Key("rp-sidechat-bar-"+sub.ID).Style(s.Height(kit.WorkspaceControlSize(32)), s.NoShrink(true), s.Padding(0, 10), s.Gap(6)).Children(func() {
			live.From(func() agentproto.Session { sess, _ := side(); return sess }, func(sess agentproto.Session) {
				g.host.RenderSideChatHeader(SideChatHeaderOpts{Theme: g.t, Pal: g.p, Tx: g.tx, Blk: sub, Sess: sess, LeafW: g.width, ActionTone: g.tone, ShowUnzoom: live.Just(false)})
			})
		})
		if g.surf.HeaderHairline.A > 0 {
			ui.Box().Style(s.Height(0.5), s.NoShrink(true), s.Background(g.surf.HeaderHairline))
		}
	})
	ui.Column().Key("rp-sidechat-body-"+sub.ID).Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.MinHeight(0)).Children(func() {
		g.host.RenderAgentChatBlock(g.t, g.p, g.m, sub, g.width)
	})
}
