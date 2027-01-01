package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// leaf is a pane as it is drawn: one block of the layout in its place.
type leaf struct {
	*tiles
	blk *kit.UIBlock
	at  func() pane
	// tiled tells it from a pane of a floating window.
	tiled bool
	// surface is what is under it, and busy whether its buttons show: while the
	// user is in it, or the pointer is over it.
	surface func() s.Color
	busy    func() bool
}

// alone reports whether the pane has its layer to itself.
func (l *leaf) alone() bool { return l.layer.Layout == nil || !isSplit(l.layer.Layout) }

func (l *leaf) focused() bool { return l.win.FocusedBlockID == l.blk.ID }

// active reports whether the pane is the one in use. A phone shows one pane at a
// time, and none of them waits in the background.
func (l *leaf) active() bool { return l.alone() || l.focused() || l.UsesPhoneSessionRoot() }

func (l *leaf) width() float32 { return l.at().at.W }

func (l *leaf) height() float32 { return l.at().at.H }

// take puts the user in the pane.
func (l *leaf) take() {
	l.win.FocusedBlockID, l.win.EnteredBlockID = l.blk.ID, l.blk.ID
	if !l.tiled {
		l.wl.BringLayerToFront(l.layer.ID)
	}
}

func (t *tiles) renderLeaf(blk *kit.UIBlock, at func() pane) {
	l := &leaf{tiles: t, blk: blk, at: at, tiled: t.layer.Kind == kit.LayerKindTiled}
	kit.PaneStepsBack(func() bool { return !l.active() && !l.talkIsPartOf(l.win) }, func() {
		dim := kit.PaneDim()
		l.surface = live.Of(func() s.Color { return l.PaneSurface(l.t, l.p, dim()) })
		el := ui.Column().Key("leaf-"+blk.ID).Ref(&blk.LeafHandle).Style(filled, s.Overflow(s.Clip))
		if l.tiled {
			// The window's own rounded edge shapes the outer corners. What the
			// surface leaves through is the material of the window, the glass.
			el.Label(l.tx.ContentPaneLabel()).Style(s.Radius(l.m.PaneRadius), s.Background(l.surface))
		}
		l.host.TrackLayoutGuide(func() string { return l.BlockTitle(l.tx, blk) }, el)
		el.OnPressInside(l.take)
		ui.Watch(el.FocusWithin, func(in, _ bool) {
			// Back from a menu, or from words that were drawn anew, the keyboard
			// does not take the use from what opened meanwhile.
			if in && l.win.EnteredBlockID != l.blk.ID {
				l.take()
				live.Changed()
			}
		})
		over, inWindow, noHover := kit.Over(el), ui.Current().WindowActive(), kit.EffectiveNoHover()
		l.busy = live.Of(func() bool {
			return noHover || over() || inWindow.Get() && l.focused() || l.touch && l.active()
		})
		el.Children(l.render)
	})
}

// chatPane tells what kind of chat a pane shows.
type chatPane struct {
	creation  bool // Kong working on itself
	companion bool // a side chat or a helper
}

func (l *leaf) chatPane() chatPane {
	if l.blk.Kind != kit.BlockKindAgentChat {
		return chatPane{}
	}
	proj, _ := l.host.PaneProject(l.blk)
	out := chatPane{creation: proj.IsCreation()}
	if sess, ok := l.session(); ok {
		out.creation = out.creation || sess.IsCreation()
		out.companion = !out.creation && l.IsCompanionBlock(l.blk)
	}
	out.creation = out.creation && l.host.CreationModeEnabled()
	return out
}

func (l *leaf) session() (agentproto.Session, bool) {
	if l.blk.SessionID == "" {
		return agentproto.Session{}, false
	}
	return l.host.FindSession(l.blk.SessionID)
}

// render draws what the block is.
func (l *leaf) render() {
	type what struct {
		kind string
		bot  bool
	}
	live.From(func() what { return what{l.blk.Kind, isBotPane(l.win, l.blk)} }, func(w what) {
		switch {
		case w.bot:
			l.host.RenderBotPane(l.page())
			return
		case w.kind == kit.BlockKindTasks:
			l.host.RenderTasksPane(l.page())
			return
		case w.kind == kit.BlockKindSchedules:
			l.host.RenderSchedulesPane(l.page())
			return
		case w.kind == kit.BlockKindWorkflows:
			l.host.RenderWorkflowsPane(l.page())
			return
		}
		live.Sync(func() {
			if l.chatPane().creation {
				return
			}
			if _, _, _, _, open := l.host.ChatPaneUIState(l.blk.ID); open != nil && *open {
				*open = false
			}
		})
		if w.kind == kit.BlockKindRightPanel {
			l.renderRightPanel()
			return
		}
		live.Show(func() bool { return l.tiled || !l.alone() || l.chatPane().companion }, l.renderHeader)
		switch w.kind {
		case kit.BlockKindTerminal:
			l.host.TerminalRenderBlock(l.p, l.blk)
		case kit.BlockKindWireInspector:
			l.host.WireRenderBlock(l.t, l.p, l.m, l.blk, l.width)
		case kit.BlockKindGitChanges:
			l.host.GitPanelRenderBlock(l.t, l.p, l.blk.ID, l.width)
		default:
			l.host.RenderAgentChatBlock(l.t, l.p, l.m, l.blk, l.width)
		}
	})
}

// PageArgs describe a pane that one of the app's sides draws: a page, or a Bot's
// chat with its own header.
type PageArgs struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Metrics kit.UIMetrics
	Block   *kit.UIBlock
	W, H    func() float32
	// HeaderH is the height of the strip at the top, 0 under a bar that has the
	// title. The window's buttons take Left and Right of it.
	HeaderH, Left, Right func() float32
	// Lead draws the button that opens the drawer of a narrow window, and Tail the
	// one that brings back the Right Panel, each while the pane has it.
	Lead, Tail func()
	// Back is the color under the page.
	Back func() s.Color
}

func (l *leaf) page() PageArgs {
	bar := func(size func() float32) func() float32 {
		return live.Of(func() float32 {
			if l.UsesPhoneSessionRoot() {
				return 0 // the bar above has the title
			}
			return size()
		})
	}
	return PageArgs{
		Theme: l.t, Palette: l.p, Metrics: l.m, Block: l.blk, W: live.Of(l.width), H: live.Of(l.height),
		HeaderH: bar(func() float32 { return max(l.barH(), l.m.PaneHeaderHeight) }), Left: bar(l.headerLeft), Right: bar(l.headerRight),
		Lead: func() {
			live.Show(func() bool { return !l.UsesPhoneSessionRoot() && l.hasSidebarToggle() }, func() { l.renderSidebarToggle(false) })
		},
		Tail: func() {
			live.Show(func() bool {
				return !l.UsesPhoneSessionRoot() && l.HasPanelBesidePage(l.win) && !l.panelShowsBesidePage(l.win)
			}, func() { l.renderPanelButton(l.blk.ID) })
		},
		Back: l.surface,
	}
}

// hasSidebarToggle reports whether the pane has the button that opens the sidebar
// of a narrow window.
func (l *leaf) hasSidebarToggle() bool { return l.blk.ID == l.togglePane() }

// headerLeft and headerRight are what the window's own buttons take of the pane's
// header.
func (l *leaf) headerLeft() float32 {
	switch bar := ui.Current().TitleBar().Get(); {
	case l.hasSidebarToggle() && l.IsDesktopPlatform() && bar.Left > 0:
		return float32(bar.Left) + 8
	case l.hasSidebarToggle():
		return 4
	case l.at().left:
		return l.titleRoom()
	}
	return 0
}

func (l *leaf) headerRight() float32 {
	if at := l.at(); at.right && l.IsDesktopPlatform() {
		return float32(ui.Current().TitleBar().Get().Right)
	}
	return 0
}
