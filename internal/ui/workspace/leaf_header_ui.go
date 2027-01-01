package workspace

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// header is the bar at the top of a pane, with its title and its buttons.
type header struct {
	*leaf
	chatPane
	// docked is a chat beside a workbench, and regular any other that is no
	// companion of one and not Kong's own.
	docked, regular bool
	// tone is the color of the buttons.
	tone s.Color
	// creationBar is what of Kong's work on itself fits in.
	creationBar func() kit.CreationHeader
}

// among are the panes of the window, and the first of them, where there are more
// than this one.
func (l *leaf) among() (ids []string, primary string) {
	if l.stack == nil || l.alone() {
		return nil, ""
	}
	a := l.stack.now()
	return a.ids, a.primary
}

// inactive reports whether the pane waits while the user is in another one.
func (l *leaf) inactive() bool { return !l.active() && !l.talkIsPartOf(l.win) }

func (l *leaf) renderHeader() {
	type what struct {
		chatPane
		docked, hidden bool
	}
	live.From(func() what {
		w := what{chatPane: l.chatPane(), docked: kit.IsWorkbenchDockedChatBlock(l.blk)}
		w.hidden = l.UsesPhoneSessionRoot() && l.tiled && !w.creation && !w.companion
		return w
	}, func(w what) {
		if w.hidden {
			return
		}
		h := &header{leaf: l, chatPane: w.chatPane, docked: w.docked, tone: l.p.Muted}
		h.regular = l.blk.Kind == kit.BlockKindAgentChat && !w.companion && !w.creation && !w.docked
		if l.host.Material() == 0 {
			h.tone = l.p.Text.Alpha(kit.ChromeFaintAlpha)
		}
		h.creationBar = live.Of(func() kit.CreationHeader { return l.host.CreationHeaderState(l.width(), l.busy(), l.alone()) })
		h.render()
	})
}

// room is what the header keeps free at its ends.
func (h *header) room() (left, right float32) {
	left, right = 14, 7
	switch {
	case h.hasSidebarToggle():
		left = h.headerLeft()
	case !h.tiled:
		left = 10
	case h.at().left:
		left = 16 + h.titleRoom()
	}
	if h.width() < 180 {
		left, right = min(left, 8), 5
	}
	if buttons := h.headerRight(); h.tiled && h.at().top && buttons > 0 {
		right = max(right, buttons+8)
	}
	return left, right
}

// barHeight is the height of the header, the one of the window's title bar at the
// top of it.
func (h *header) barHeight() float32 {
	if h.tiled && h.at().top {
		return max(h.barH(), h.m.PaneHeaderHeight)
	}
	return h.m.PaneHeaderHeight
}

func (h *header) render() {
	p, blk := h.p, h.blk
	row := ui.Row().Key("leaf-hdr-"+blk.ID).Style(s.NoShrink(true), s.Gap(6), s.Overflow(s.Clip), live.Style(func() s.Attr {
		left, right := h.room()
		return s.Of(s.Height(h.barHeight()), s.Padding(0, right, 0, left))
	}))
	if h.regular {
		h.attachContextMenu(p, row, "agent-header-menu-"+blk.ID, func() string { return h.BlockTitle(h.tx, blk) }, h.menu)
	}
	if h.tiled && h.IsDesktopPlatform() {
		row.DragWindow()
	} else if h.tiled && h.touch && h.NavA.PhoneWorkspace {
		h.swipeBetweenPanes(row)
	}
	kit.DimPane(row, 0.75)
	row.Children(func() {
		h.renderLead()
		h.renderHairline()
		if h.companion {
			h.renderCompanion()
			return
		}
		ui.Row().Key("leaf-hdr-title-"+blk.ID).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(5), s.Overflow(s.Clip)).Children(h.renderTitle)
		h.renderActions(row)
	})
}

// renderCompanion draws the header of a side chat or a helper.
func (h *header) renderCompanion() {
	live.View(func() {
		sess := live.Read(func() SideChatHeaderOpts {
			sess, _ := h.session()
			return SideChatHeaderOpts{Sess: sess, ShowClose: h.tiled || !h.alone()}
		})
		h.host.RenderSideChatHeader(SideChatHeaderOpts{
			Theme: h.t, Pal: h.p, Tx: h.tx, Blk: h.blk, Sess: sess.Sess, LeafW: live.Of(h.width), ActionTone: h.tone,
			ShowUnzoom: live.Of(func() bool { return h.win.ZoomedBlockID == h.blk.ID && h.width() >= 110 }), ShowClose: sess.ShowClose,
		})
	})
}

// renderLead draws the button at the left: back to the first pane or to the list
// of a phone, or the one of the sidebar.
func (h *header) renderLead() {
	const (
		nothing = iota
		toFirstPane
		toList
		sidebar
	)
	live.From(func() int {
		_, primary := h.among()
		other := primary != "" && primary != h.blk.ID
		switch {
		case !h.hasSidebarToggle() && other && h.at().role == paneAside:
			return toFirstPane
		case !h.hasSidebarToggle():
			return nothing
		case h.NavA.PhoneWorkspace && other:
			return toFirstPane
		case h.UsesPhoneSessionRoot():
			return toList
		}
		return sidebar
	}, func(lead int) {
		switch lead {
		case toFirstPane:
			h.renderPaneBack(h.blk.ID)
		case toList:
			h.renderSessionListBack(h.blk.ID)
		case sidebar:
			h.renderSidebarToggle(false)
		}
	})
}

// renderHairline draws the line under the header, which crosses the whole window
// of a computer, also over an empty chat.
func (h *header) renderHairline() {
	line := h.host.AgentSurfaces(h.t, h.p).HeaderHairline
	if h.blk.Kind == kit.BlockKindGitChanges {
		line = h.p.Border.Alpha(0.85)
	}
	live.Show(func() bool {
		switch h.blk.Kind {
		case kit.BlockKindAgentChat:
			_, known := h.host.PaneProject(h.blk)
			tabs := h.companion && len(h.blk.SideChatTabs) > 1
			return !tabs && (h.IsDesktopPlatform() && !h.UsesPhoneSessionRoot() || known || h.blk.SessionID != "")
		case kit.BlockKindTerminal, kit.BlockKindGitChanges:
			return true
		}
		return false
	}, func() {
		ui.Box().Key("leaf-hdr-hairline-"+h.blk.ID).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(0.5), s.Background(line)).IgnoreInput(true)
	})
}

// swipeBetweenPanes lets a finger on the header go to the pane before or after
// this one.
func (h *header) swipeBetweenPanes(row ui.Element) {
	var way int
	var shown ui.Signal[ui.Point]
	row.Draggable(ui.NewSignal(ui.Point{}), ui.DraggableOptions{
		Axis: s.Horizontal, Bounds: &ui.Rect{X: -96, W: 192}, Animation: gestureDragAnim(), Shown: &shown,
		Where: func(_, _ float32) bool { ids, _ := h.among(); return len(ids) > 1 },
		Snap: func(at ui.Point) ui.Point {
			way = 0
			if at.X <= -kit.GestureHeaderSwipeStep {
				way = 1
			} else if at.X >= kit.GestureHeaderSwipeStep {
				way = -1
			}
			return ui.Point{}
		},
		OnDragEnd: func(ui.Point) {
			ids, _ := h.among()
			if way == 0 || len(ids) < 2 {
				return
			}
			h.goToPane(ids[(max(0, slices.Index(ids, h.blk.ID))+way+len(ids))%len(ids)])
			kit.PlayTouchHapticSelection()
		},
	})
	row.Style(s.X(func() float32 { return -shown.Get().X * 0.85 }))
}

// goToPane shows another pane of the window.
func (v *canvas) goToPane(id string) {
	v.win.FocusedBlockID = id
	if v.win.ZoomedBlockID != id {
		v.win.ZoomedBlockID = ""
	}
	v.host.RecordWorkspaceNav()
}

// textColor and iconColor are those of the title.
func (h *header) textColor() s.Color {
	if h.inactive() {
		return h.p.Muted
	}
	return h.p.Text
}

func (h *header) iconColor() s.Color {
	glass := h.host.Material() == 0
	switch {
	case h.inactive():
		return h.p.Tertiary
	case glass:
		return h.p.Text
	case !h.alone() && h.active():
		return h.p.Accent
	}
	return h.p.Muted
}

// title is a line of text in the header that gives way to the buttons.
func (h *header) title(text func() string) ui.Element {
	return ui.Text(live.Of(text)).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(live.Of(h.textColor)), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
}

// slash stands between the parts of a title.
func (h *header) slash() {
	ui.Text("/").Style(s.FontSize(kit.FontBody), s.TextColor(h.p.Tertiary), s.SingleLine(true), s.NoShrink(true))
}

// crumb is a part of the title that is a button.
func (h *header) crumb(key string, open func() bool) ui.Element {
	el := ui.ButtonBase().Key(key).Style(s.Height(kit.WorkspaceControlSize(22)), s.Padding(0, 4), s.Radius(6), s.Gap(5), s.Shrink(1), s.MinWidth(0), s.Justify(s.Start),
		kit.Hovered(s.Background(h.p.Hover)), s.Pressed(s.Background(h.p.Pressed)))
	if open != nil {
		el.Style(s.When(live.Of(open), s.Background(h.p.Hover)))
	}
	kit.ApplyTouchPressScale(el, 0.96, h.still)
	return el
}

func (h *header) renderTitle() {
	type what struct{ project, session bool }
	live.From(func() what {
		_, known := h.host.PaneProject(h.blk)
		return what{known, h.blk.SessionID != ""}
	}, func(w what) {
		switch {
		case h.blk.Kind == kit.BlockKindTerminal:
			h.renderTerminalTitle()
		case h.docked:
			h.renderDockedTitle()
		case h.blk.Kind == kit.BlockKindAgentChat && w.project:
			h.renderProjectCrumb()
			h.renderSessionCrumb()
			h.host.RenderTaskChip(h.t, h.p, h.blk, live.Of(h.width), kit.WorkspaceControlSize(22))
		case h.blk.Kind == kit.BlockKindGitChanges || w.session:
			live.From(func() kit.IconRef { return h.BlockIcon(h.blk) }, func(icon kit.IconRef) {
				icon.StandardView(live.Of(h.iconColor)).Style(s.NoShrink(true))
			})
			h.title(func() string { return h.BlockTitle(h.tx, h.blk) })
		}
	})
	if h.creation {
		_, _, _, _, open := h.host.ChatPaneUIState(h.blk.ID)
		if open != nil {
			h.host.RenderCreationHeaderStatusPill(CreationHeaderStatusPillOpts{Theme: h.t, Pal: h.p, Tx: h.tx, BlockID: h.blk.ID, PopoverOpen: open, Layout: h.creationBar})
		}
	}
}

func (h *header) renderTerminalTitle() {
	blk, p := h.blk, h.p
	title := func() string { return h.host.TerminalBlockTitle(h.tx, blk) }
	ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		kit.TerminalIcon.StandardView(live.Of(h.iconColor))
	})
	h.title(title)
	// The folder it is in, unless the title says so.
	folder := live.Of(func() string {
		cwd := h.host.TerminalLiveCwd(blk)
		short := pathfmt.ShortenHome(cwd)
		if short == "" || pathfmt.TitleShowsCwd(title(), cwd) || h.width() < 240 {
			return ""
		}
		if h.NavA.PhoneWorkspace {
			if base := kit.RemotePathBase(cwd); base != "" && base != "." && base != "/" {
				return base
			}
		}
		return short
	})
	ground := p.SurfaceSubtle
	if h.host.Material() == 0 {
		ground = p.Text.Alpha(0.08)
	}
	ui.Show(func() bool { return folder() != "" }, func() {
		ui.Box().Key("term-cwd-"+blk.ID).Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ground)).Children(func() {
			ui.Text(folder).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true), s.MaxWidth(150))
		})
	})
	live.Show(func() bool { return h.host.TerminalHasUnreadBell(blk.ID) }, func() {
		ui.Box().Key("term-bell-dot-"+blk.ID).Style(s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			kit.RenderPixelPendingBeacon(8, kit.WaitingColor(h.t.Dark))
		})
	})
}

// renderProjectCrumb draws the project of a chat, a button that picks another, or
// the name of Kong's work on itself.
func (h *header) renderProjectCrumb() {
	blk, p, tx := h.blk, h.p, h.tx
	type what struct {
		id, name, label, root string
		badge, named          bool
	}
	live.From(func() what {
		proj, _ := h.host.PaneProject(blk)
		w := h.width()
		return what{
			id: proj.ID, name: proj.Name, label: kit.ProjectDisplayName(tx, proj), root: proj.RootPath, badge: w >= 95,
			named: !h.NavA.PhoneWorkspace && w >= 180 && (w >= 280 || !h.busy()) && (w >= 460 || !h.creation),
		}
	}, func(w what) {
		if !w.badge && !w.named {
			return
		}
		// The project keeps a readable minimum: a long title of the chat gives way
		// first, before a project comes down to a letter.
		least, name := float32(0), w.name
		if h.creation {
			name = tx.CreationSessionTitle()
		} else if w.named {
			least = min(ui.ShapeText(name, s.FontSize(kit.FontBody), 0).Width+1, 84)
		}
		parts := func() {
			if w.badge {
				ground, letters := kit.ProjectBadgeColors(h.t.Dark, p, w.name)
				badge := ui.Box().Key("hdr-proj-badge-"+blk.ID).Style(s.Width(20), s.Height(20), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(ground))
				if h.host.Material() == 0 {
					badge.Style(s.BorderWidth(0.5), s.BorderColor(p.Border))
				}
				badge.Children(func() {
					ui.Text(kit.ProjectMonogram(w.name)).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(letters), s.SingleLine(true))
				})
			}
			if w.named {
				ui.Text(name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.SingleLine(true), s.Shrink(1), s.MinWidth(least))
			}
		}
		if h.creation {
			h.crumb("hdr-mode-crumb-"+blk.ID, nil).Label(tx.CreationSessionTitle()).Tooltip(tx.CreationOpenWorkshop()).Children(parts).OnClick(func() {
				kit.PlayTouchHapticSelection()
				h.host.OpenCreationWorkshop()
			})
		} else {
			room := 8 + least
			if w.badge {
				room += 20
				if least > 0 {
					room += 5
				}
			}
			open := kit.SheetOpen("hdr-project-sheet-" + blk.ID)
			crumb := h.crumb("hdr-proj-crumb-"+blk.ID, open.Get).Style(s.MinWidth(room)).Role(ui.RolePopUpButton).
				Label(tx.AgentHeaderProjectCrumb(w.label)).Tooltip(pathfmt.ShortenHome(w.root)).Children(parts)
			crumb.OnClick(func() {
				kit.PlayTouchHapticSelection()
				open.Update(func(on bool) bool { return !on })
			})
			h.host.RenderProjectPickerPopover(crumb, ProjectPickerPopoverOpts{
				Pal: p, BlockID: blk.ID, Open: open, Pick: func(value string) { h.PickProject(blk, value) },
				CurrentProjID: func() string { proj, _ := h.host.PaneProject(blk); return proj.ID },
			})
		}
		if w.named {
			h.slash()
		}
	})
}

// renderSessionCrumb draws the title of the chat, a button that looks for another.
func (h *header) renderSessionCrumb() {
	blk := h.blk
	// written tells a title an agent or the user wrote, with its Markdown.
	title, written := live.Two(func() (string, bool) {
		if blk.RoomID != "" {
			return h.BlockTitle(h.tx, blk), false
		}
		if sess, ok := h.session(); ok && strings.TrimSpace(sess.Title) != "" {
			return citation.PromptDisplayText(sess.Title), true
		}
		return h.tx.AgentUntitledSession(), false
	})
	btn := h.crumb("hdr-sess-crumb-"+blk.ID, nil).Label(live.Of(func() string { return cleanAgentLabel(title()) }))
	btn.Children(func() {
		live.Show(written, func() {
			h.renderAgentTitle(AgentMarkdownOpts{BlockID: blk.ID, Source: title, FontSize: kit.FontBody, FontWeight: kit.WeightMedium, Tone: live.Of(h.textColor)})
		}, func() { h.title(title) })
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		h.host.OpenQuickPalette(false)
	})
}
