package chat

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// noChat is a pane that has no project to begin a chat in.
type noChat struct {
	look
	Blk *kit.UIBlock
	Pv  *PaneView
}

func (n noChat) render() {
	live.Show(func() bool { return len(n.AgentUserProjects()) == 0 }, n.firstProject, n.noneOpen)
}

// needsComputer reports whether a phone has no computer yet to take a project
// from.
func (n noChat) needsComputer() bool {
	return !n.Host.IsDesktopPlatform() && n.connectedProjectPickerServer(n.Blk.ID) == ""
}

// firstProject asks for the user's first project, before pixels that flow.
func (n noChat) firstProject() {
	dragged := ui.NewSignal(false)
	page := ui.Column().Key("chat-empty-"+n.Blk.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.Overflow(s.Clip), s.Align(s.Center), s.Padding(12, 32, 16, 32))
	n.pixels(page)
	if n.Host.IsDesktopPlatform() {
		page.OnFileDrop(func(files []string) { n.agentAddDroppedProjectPaths(n.Blk.ID, files) })
		page.OnFileDragOver(func(over bool) { dragged.Set(over) })
	}
	page.Children(func() {
		ui.Box().Style(s.Grow(kit.GoldenMinor))
		live.From(n.needsComputer, func(computer bool) { n.hero(computer, dragged) })
		ui.Box().Style(s.Grow(kit.GoldenInv))
	})
}

func (n noChat) hero(computer bool, dragged *ui.Signal[bool]) {
	title, detail, action := n.Tx.AgentEmptyNoProjectTitle(), n.Tx.AgentEmptyNoProjectBody(), n.Tx.AgentAddProject()
	if computer {
		title, detail, action = n.Tx.RemoteHostsTitle(), "", n.Tx.RemoteManageHosts()
	}
	ground := float32(.42)
	if n.T.Dark {
		ground = .32
	}
	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(480), s.MinWidth(0), s.PaddingY(13), s.PaddingX(21), s.Radius(13), s.Gap(8), s.Align(s.Center),
		s.When(dragged.Get, s.Background(n.P.AccentContainer.Alpha(ground)), s.BorderWidth(1.5), s.BorderColor(n.P.Accent))).Children(func() {
		ui.Row().Style(s.Justify(s.Center), s.Gap(8), s.Wrap(true)).Children(func() {
			kit.RenderPixelPlanetBadge(20, n.T.Dark, n.P)
			ui.Text(title).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightStrong), s.TextColor(n.P.Text)).Role(ui.RoleHeading).Level(1)
		})
		if detail != "" {
			ui.Text(detail).Style(s.FontSize(kit.FontBody), s.TextColor(n.Tones.Secondary), s.TextAlign(s.Center))
		}
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.PaddingTop(6), s.Justify(s.Center)).Children(func() {
			n.add(action, dragged)
			if computer {
				other := func(key, label string, run func()) {
					kit.SettingsButton(key+n.Blk.ID, n.P, label).
						Style(s.Height(kit.WorkspaceControlSize(36)), s.PaddingY(0), s.PaddingX(14), s.Radius(10), n.wide()).OnClick(run)
				}
				other("empty-scan-qr-", n.Tx.RemoteScanQR(), n.Host.OpenMobileQRScanner)
				other("empty-paste-link-", n.Tx.DevicesJoinPasteLink(), func() { n.Host.JoinWithLink(ui.Current().Clipboard().Text()) })
			}
		})
	})
}

// wide has a button fill the line of a narrow window.
func (n noChat) wide() s.Attr {
	return s.When(live.Of(func() bool { return n.Host.Viewport().IsCompactOrShort() }), s.Width(s.Fill))
}

// add is the button that adds a project, which says what happens to a folder
// dragged over the page.
func (n noChat) add(action string, dragged *ui.Signal[bool]) {
	p, dark, glass := n.P, n.T.Dark, n.Host.Material() == 0
	ground, lit := p.SurfaceRaised, s.RGB(255, 255, 255)
	switch {
	case !dark && glass:
		ground, lit = s.RGBA(255, 255, 255, .88), s.RGBA(255, 255, 255, .97)
	case dark && glass:
		ground, lit = s.RGBA(36, 35, 34, .86), s.RGBA(46, 44, 42, .92)
	case dark:
		lit = p.SurfaceRaised.Mix(s.RGB(255, 255, 255), .06)
	}
	shadow, raised := s.BoxShadow{Y: 3, Blur: 10, Spread: -2, Color: s.RGBA(18, 16, 14, .07)}, s.BoxShadow{Y: 5, Blur: 16, Spread: -2, Color: s.RGBA(18, 16, 14, .11)}
	if dark {
		shadow, raised = s.BoxShadow{Y: 4, Blur: 12, Spread: -2, Color: s.RGBA(0, 0, 0, .28)}, s.BoxShadow{Y: 6, Blur: 18, Spread: -2, Color: s.RGBA(0, 0, 0, .36)}
	}
	pressed := s.Of(s.Background(p.Pressed.Mix(ground, .55)), s.BorderColor(p.Accent.Alpha(.65)), s.Shadow(shadow))
	if !kit.MotionContextDisabled() && !kit.UsesTouchControls() {
		pressed = s.Of(pressed, s.Scale(.985))
	}
	label := func() string {
		if dragged.Get() {
			return n.Tx.AgentEmptyDropFolderHint()
		}
		return action
	}
	tip := action
	if keys := n.Host.ShortcutDisplayFor("session.new"); keys != "" {
		tip += "  " + keys
	}
	over := []s.Attr{s.Background(lit), s.BorderColor(p.Accent.Alpha(.58)), s.Shadow(raised)}
	ui.ButtonBase().Key("empty-add-project-"+n.Blk.ID).Label(label).Tooltip(tip).Style(
		s.Height(kit.WorkspaceControlSize(36)), s.PaddingX(16), s.Radius(10), s.Gap(8), s.Align(s.Center), s.Justify(s.Center),
		s.Background(ground), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.Shadow(shadow), n.wide(),
		s.When(dragged.Get, over...), s.Hover(over...), s.Pressed(pressed)).
		OnClick(func() { n.AgentOpenProjectPicker(n.Blk.ID) }).Children(func() {
		kit.AgentFolderPlusIcon.StandardView(p.Accent)
		ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
	})
}

// pixels draws the pixels behind the page, which make waves where it is pressed.
func (n noChat) pixels(page ui.Element) {
	c, pixels := ui.Current(), &n.Pv.EmptyFluid
	still := kit.MotionContextDisabled()
	rests := live.Of(func() bool {
		return n.Host.IsMainSurfaceHidden() || kit.PageBehindSheet() || kit.WorkspaceResizeMoving()
	})
	env := live.Of(func() kit.PixelFluidEnv { return n.Host.PixelFluidEnv(still) })
	page.Draw(func(pt *ui.Painter, box ui.Rect) {
		kit.DrawEmptyProjectFluid(pt, box, n.T.Dark, n.P, pixels, ui.Untrack(env), ui.Untrack(rests))
	})
	type seen struct {
		env   kit.PixelFluidEnv
		rests bool
	}
	ui.Watch(func() seen { return seen{env(), rests()} }, func(_, _ seen) { page.Repaint() })
	if still {
		return
	}
	page.OnPointerMove(func(x, y float32) {
		live.Quiet()
		pixels.SyncPointer(c.Now(), x, y, true)
	}).OnHover(func(in bool) {
		live.Quiet()
		if !in {
			pixels.SyncPointer(c.Now(), 0, 0, false)
		}
	}).ObserveInput(func(ev ui.InputEvent) {
		live.Quiet()
		if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
			pixels.EmitWave(c.Now(), ev.X, ev.Y, 220, .28, .78)
		}
	})
}

// noneOpen offers a new chat in the project that is picked in the sidebar.
func (n noChat) noneOpen() {
	proj := live.Of(func() agentproto.Project {
		proj, ok := n.AgentFindProject(n.State.SidebarSearch.SelectedProjectID)
		if !ok {
			proj, _ = n.AgentDefaultProject()
		}
		return proj
	})
	// It stays small, so that the rest of the pane is bare.
	ui.Column().Key("chat-empty-"+n.Blk.ID).Style(s.PaddingY(14), s.PaddingX(18), s.Gap(6), s.MaxWidth(520), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Gap(8)).Children(func() {
			kit.RenderPixelPlanetBadge(18, n.T.Dark, n.P)
			ui.Text(n.Tx.AgentEmptyNoSessionTitle()).Style(s.FontSize(kit.FontTitle), s.FontWeight(kit.WeightStrong), s.TextColor(n.P.Text))
		})
		ui.Text(func() string { return n.Tx.AgentEmptyNoSessionBody(kit.ProjectDisplayName(n.Tx, proj())) }).
			Style(s.FontSize(kit.FontLabel), s.TextColor(n.Tones.Secondary))
		ui.Row().Style(s.PaddingTop(4)).Children(func() {
			btn := ui.ButtonBase().Key("empty-new-session-"+n.Blk.ID).Label(n.Tx.AgentNewSession()).
				Style(s.Height(32), s.Padding(0, 14, 0, 12), s.Gap(7), s.Align(s.Center), s.Justify(s.Center))
			kit.ApplyPillButtonSurface(btn, n.P, 16, .94)
			warp := kit.AttachPillStarshipWarp(btn, n.P, 16)
			btn.OnClick(func() { n.AgentCreateSession(proj().ID, n.Blk.ID) }).Children(func() {
				kit.RenderPillPixelKongIcon(14, 14, n.P, warp)
				ui.Text(n.Tx.AgentNewSession()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(n.P.Text), s.SingleLine(true))
			})
		})
	})
}
