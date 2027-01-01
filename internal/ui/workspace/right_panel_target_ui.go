package workspace

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// rpTarget is a computer that a surface of the Right Panel can open on.
type rpTarget struct {
	serverID string
	name     string
	role     string
	ready    bool
}

// rpTargetNameMaxW is the widest a computer's name gets in a row.
const rpTargetNameMaxW = float32(120)

// setLauncherTargets names the computer that Terminal, Files and Remote Desktop
// open on, for a chat whose agent runs on another one than its project's. The
// first target is the default.
func (w *Controller) setLauncherTargets(tx locales.Messages, ownerChat *kit.UIBlock, filesSID, anchorID string, options []rpLauncherOption) {
	if ownerChat == nil {
		return
	}
	sess, ok := w.host.FindSession(ownerChat.SessionID)
	if !ok {
		return
	}
	devices := w.host.SessionDevices(tx, sess)
	agentSID := kit.NormalizeServerID(kit.AgentSessionServerID(sess))
	if !devices.Sent() || agentSID == kit.NormalizeServerID(filesSID) {
		return
	}
	files := rpTarget{serverID: filesSID, name: devices.Files, role: tx.ChatWhereFiles(), ready: true}
	agent := rpTarget{serverID: agentSID, name: devices.Agent, role: tx.ChatWhereAgent()}
	for i := range options {
		opt := &options[i]
		if !opt.available {
			continue
		}
		switch opt.kind {
		case RPKindFiles:
			opt.targets = []rpTarget{files}
		case RPKindTerminal:
			agent.ready = w.host.HasControlBackendFor(agentSID)
			opt.targets = []rpTarget{files, agent}
		case RPKindRemoteDesktop:
			// Without a screen to open on the project's computer, the surface
			// asks which one to open.
			if !w.host.RDCanOpenHost(filesSID) {
				continue
			}
			opt.targets = []rpTarget{files}
			if w.host.RDCanOpenHost(agentSID) {
				agent.ready = true
				opt.targets = append(opt.targets, agent)
			}
		}
		kind := opt.kind
		opt.openOn = func(serverID string) { w.OpenRightPanelSurface(anchorID, kind, serverID) }
	}
}

// renderTarget names the computer a row opens on, and where there is a choice has
// a menu with the others. Picking another one opens the row there once.
func (g *panel) renderTarget(o rpLauncherOption, now func() rpLauncherOption, picked func()) {
	if len(o.targets) == 0 {
		return
	}
	p, first := g.p, o.targets[0]
	name := func(tone s.Color) {
		ui.Text(first.name).Style(s.FontSize(kit.FontLabel), s.TextColor(tone), s.SingleLine(true), s.MaxWidth(rpTargetNameMaxW+1), s.MinWidth(0))
	}
	if len(o.targets) == 1 {
		ui.Row().Style(s.Height(24), s.Padding(0, 20, 0, 6), s.NoShrink(true)).Children(func() { name(g.tones.Tertiary) })
		return
	}
	id := "rp-target-" + g.blk.ID + "-" + o.kind
	open := kit.SheetOpen(id)
	chip := ui.ButtonBase().Key(id).Style(s.Height(kit.WorkspaceControlSize(24)), s.Padding(0, 6), s.Radius(6), s.Gap(4), s.NoShrink(true),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)), kit.Holds(open.Get, s.Background(g.surf.RowSelected))).
		Role(ui.RolePopUpButton).Label(o.label + ", " + first.name)
	chip.Children(func() {
		name(g.tones.Secondary)
		kit.WSChevronDownIcon.DrawView(9, g.tones.Tertiary, 0, true).Style(s.NoShrink(true))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Update(func(on bool) bool { return !on })
	})
	kit.PhonePopoverOrSheet(chip, kit.PhonePopoverSheetOpts{
		Key: id, Open: open, Title: o.label, SheetBg: g.surf.PopoverBg, BorderCol: g.surf.PopoverBorder, Place: ui.Placement{Align: s.End, Offset: 4},
	}, func(panel ui.Element, sheet bool) {
		rows := func() {
			for i, target := range now().targets {
				g.renderTargetRow(id, target, i == 0, func() {
					open.Set(false)
					if picked != nil {
						picked()
					}
					now().openOn(target.serverID)
				})
			}
		}
		if sheet {
			ui.Column().Style(s.Gap(4), s.Padding(4, 0, 10, 0)).Children(rows)
			return
		}
		g.styleMenu(panel, 212).Children(rows)
	})
}

func (g *panel) renderTargetRow(key string, target rpTarget, chosen bool, pick func()) {
	row := ui.ButtonBase().Key(key+"-"+target.serverID).Style(s.Width(s.Fill), s.Height(kit.WorkspaceControlSize(44)), s.Padding(0, 10), s.Radius(8), s.Gap(10), s.NoShrink(true),
		kit.Hovered(s.Background(g.surf.RowHover)), s.Pressed(s.Background(g.p.Pressed)), s.Disabled(s.Opacity(0.24))).
		Label(target.name + ", " + target.role).Disabled(!target.ready)
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(target.name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(g.p.Text), s.SingleLine(true))
			ui.Text(target.role).Style(s.FontSize(kit.FontCaption), s.TextColor(g.tones.Secondary), s.SingleLine(true))
		})
		if chosen {
			kit.AgentCheckIcon.StandardView(g.p.Accent).Style(s.NoShrink(true))
		}
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		pick()
	})
}

// terminalElsewhere returns the computer of a Right Panel terminal that is not
// the one with the folder, or "".
func (w *Controller) terminalElsewhere(wl *kit.WorkspaceLayout, s *RightPanelSurface, filesSID string) string {
	sub := wl.Blocks[s.SubBlockID]
	if s.Kind != RPKindTerminal || sub == nil || sub.ProjectID != "" || sub.WorkbenchKey != "" {
		return ""
	}
	if sid := kit.ServerIDForBlock(sub); sid != kit.NormalizeServerID(filesSID) {
		return sid
	}
	return ""
}

// terminalTitle adds the computer to the title of a terminal that is not beside
// the project's folder.
func (g *panel) terminalTitle(it *RightPanelSurface) string {
	folder, _, _ := g.folder()
	sid := g.terminalElsewhere(g.EnsureLayout(), it, folder)
	if sid == "" {
		return it.Title
	}
	name := strings.TrimSpace(g.host.MobileServerLabel(sid))
	if name == "" && sid == kit.LocalServerID {
		name = g.tx.DevicePlacementThisDevice()
	}
	return it.Title + " · " + kit.FirstDisplayHostLabelOr(g.tx.DevicesUnnamed(), name)
}
