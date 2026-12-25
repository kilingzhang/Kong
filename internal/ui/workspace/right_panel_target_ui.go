package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
	"strings"
)

// rpTarget is a computer that a surface of the Right Panel can open on.
type rpTarget struct {
	serverID string
	name     string
	role     string
	ready    bool
}

const (
	rpTargetNameMaxW = float32(120)
	// rpTargetChromeW is the padding, gap and arrow around a name.
	rpTargetChromeW = float32(26)
)

type rpTargetOpenKey struct{ id string }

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

// launcherTargetSlot shows the computer a launcher row opens on. With more than
// one it only keeps the room for renderLauncherTarget's menu, which is a button
// of its own and cannot be inside the row's.
func (w *Controller) launcherTargetSlot(c *ui.Context, rc *rightPanelRenderCtx, item rpLauncherOption) ui.Element {
	if len(item.targets) == 0 {
		return ui.Element{}
	}
	name := item.targets[0].name
	textW, _ := c.MeasureText(0, ui.Span{Text: name, Size: kit.FontLabel})
	slot := ui.Row(c).Width(min(textW, rpTargetNameMaxW)+rpTargetChromeW).Height(24).Padding(0, 6).AlignItems(ui.Center).Shrink(0)
	if len(item.targets) == 1 {
		slot.Children(func() { launcherTargetName(c, name, rc.tones.Tertiary) })
	}
	return slot
}

func launcherTargetName(c *ui.Context, name string, col ui.Color) {
	ui.Text(c, name).FontSize(kit.FontLabel).TextColor(col).SingleLine().Ellipsis("…").MaxWidth(rpTargetNameMaxW + 1).MinWidth(0)
}

// renderLauncherTarget puts the menu of a launcher row's computers over the
// row's slot. Picking the other one opens the surface there once.
func (w *Controller) renderLauncherTarget(c *ui.Context, rc *rightPanelRenderCtx, item rpLauncherOption, slot ui.Element, onPick func()) {
	if len(item.targets) < 2 {
		return
	}
	p, tones, surf := rc.p, rc.tones, rc.surf
	first := item.targets[0]
	id := "rp-target-" + rc.blk.ID + "-" + item.kind
	open := ui.Local(c.Root(), rpTargetOpenKey{id}, func() bool { return false })
	chip := ui.ButtonBase(c.Key(id)).Height(w.TouchControlSize(c, 24)).Padding(0, 6).Radius(6).Gap(4).
		AlignItems(ui.Center).Justify(ui.Center).Shrink(0).AttachTo(slot, ui.AnchorCenter, ui.AnchorCenter).AttachEdgeMargin(0).
		Role(ui.RolePopUpButton).Label(item.label + ", " + first.name)
	switch {
	case *open:
		chip.Background(surf.RowSelected)
	case chip.Pressed():
		chip.Background(p.Pressed)
	case kit.TouchHover(c, chip):
		chip.Background(p.Hover)
	}
	chip.Children(func() {
		launcherTargetName(c, first.name, tones.Secondary)
		kit.WSChevronDownIcon.DrawView(c, 9, tones.Tertiary, 0, true).Shrink(0)
	})
	chip.OnClick(func() {
		w.TouchHapticSelection(c)
		*open = !*open
	})
	if !*open && !kit.PhoneSheetShown(c, id) {
		return
	}
	kit.PhonePopoverOrSheet(c, chip, kit.PhonePopoverSheetOpts{
		Key: id, Open: open, Title: item.label, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		rowH := w.TouchControlSize(c, 44)
		rows := func() {
			for i, target := range item.targets {
				row := ui.ButtonBase(c.Key(id+"-"+target.serverID)).FillWidth().Height(rowH).Padding(0, 10).Radius(8).Gap(10).
					AlignItems(ui.Center).Label(target.name + ", " + target.role).Disabled(!target.ready)
				if !target.ready {
					row.Opacity(0.48)
				} else if row.Pressed() {
					row.Background(p.Pressed)
				} else if kit.TouchHover(c, row) {
					row.Background(surf.RowHover)
				}
				row.Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(c, target.name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, target.role).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					})
					if i == 0 {
						kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
					}
				})
				row.OnClick(func() {
					w.TouchHapticSelection(c)
					*open = false
					if onPick != nil {
						onPick()
					}
					item.openOn(target.serverID)
				})
			}
		}
		if sheet {
			ui.Column(c).FillWidth().Gap(4).Padding(4, 0, 10, 0).Children(rows)
			return
		}
		panel.AttachTo(chip, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(4, 0, 0, 0).Width(212).Padding(5).Gap(2).Radius(11).
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 10, 28, 0, ui.RGBA(0, 0, 0, 0.24)).Children(rows)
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

// terminalTabTitle adds the computer to the title of a terminal that is not
// beside the project's folder.
func (w *Controller) terminalTabTitle(rc *rightPanelRenderCtx, s *RightPanelSurface) string {
	sid := w.terminalElsewhere(rc.wl, s, rc.sid)
	if sid == "" {
		return s.Title
	}
	name := strings.TrimSpace(w.host.MobileServerLabel(sid))
	if name == "" && sid == kit.LocalServerID {
		name = rc.tx.DevicePlacementThisDevice()
	}
	return s.Title + " · " + kit.FirstDisplayHostLabelOr(rc.tx.DevicesUnnamed(), name)
}
