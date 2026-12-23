package sidebar

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// deviceName is a device's name in the filter and the picker: this device
// by its own name, never "Local".
func (s *Controller) deviceName(tx locales.Messages, serverID string) string {
	if sum, ok := s.h.DeviceSummary(tx, kit.Palette{}, serverID); ok && sum.Name != "" {
		return sum.Name
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), s.h.ServerLabel(serverID))
}

func (s *Controller) sidebarMachineScopeSummary(tx locales.Messages) (string, bool) {
	count := len(s.search.MachineFilterIDs)
	if count == 0 {
		return tx.SidebarAllDevices(), false
	}
	if count == 1 {
		return s.deviceName(tx, s.h.SingleMachineFilterID()), true
	}
	return tx.SidebarFilterDeviceCount(count), true
}

func (s *Controller) renderSidebarMachineScope(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, m kit.UIMetrics, tx locales.Messages) {
	surf := s.h.AgentSurfaces(t, p)
	value, filtered := s.sidebarMachineScopeSummary(tx)
	tone := tones.Secondary
	if filtered {
		tone = p.Accent
	}
	btn := ui.ButtonBase(c.Key("sidebar-machine-scope")).FillWidth().Height(kit.WorkspaceControlSize(c, 30)).
		Shrink(0).Radius(7).Padding(0, 8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
		Label(tx.SidebarShowChatsFromFmt(value))
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
	case btn.Hovered():
		btn.Background(surf.RowHover)
	default:
		btn.Background(p.Text.Alpha(0.045))
	}
	btn.Children(func() {
		kit.SidebarMachineIcon.StandardView(c, tone).Shrink(0)
		ui.Text(c, tx.SidebarShowChatsFrom()).FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).SingleLine().Shrink(0)
		ui.Text(c, value).FontSize(max(12, m.FontSize-0.5)).TextColor(tone).
			Grow(1).MinWidth(0).TextAlign(ui.End).SingleLine().Ellipsis("…")
		kit.RenderDisclosureChevron(c, 10, 0.75, 0, tones.Tertiary)
	})
	btn.OnClick(func() { s.search.MachineFilterPicking = true })
}

func (s *Controller) renderSidebarMachineChoices(c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, m kit.UIMetrics, tx locales.Messages) {
	surf := s.h.AgentSurfaces(t, p)
	activePill := p.Accent.Mix(surf.PopoverBg, 0.88)
	summary, filtered := s.sidebarMachineScopeSummary(tx)
	returnToProjects := func() {
		s.search.MachineFilterPicking = false
		s.search.ProjectFilterPendingFocus = true
	}
	back := ui.ButtonBase(c.Key("sidebar-machine-back")).FillWidth().Height(kit.WorkspaceControlSize(c, 30)).
		Shrink(0).Radius(7).Padding(0, 8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
		Label(tx.NavBack()).AutoFocus()
	if back.Pressed() {
		back.Background(p.Pressed)
	} else if back.Hovered() {
		back.Background(surf.RowHover)
	}
	back.Children(func() {
		kit.NavBackIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, tx.SidebarDevices()).FontSize(max(12, m.FontSize-0.5)).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
		if filtered {
			ui.Text(c, summary).FontSize(max(11.5, m.FontSize-1)).TextColor(p.Accent).
				Grow(1).MinWidth(0).TextAlign(ui.End).SingleLine().Ellipsis("…")
		}
	})
	back.OnClick(returnToProjects)

	ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder)
	ui.Scroll(c.Key("sidebar-machine-scroll")).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(2).Children(func() {
			option := func(id, name, status string) {
				isAll := id == ""
				selected := len(s.search.MachineFilterIDs) == 0
				if !isAll {
					selected = s.search.MachineFilterIDs[id]
				}
				btn := ui.ButtonBase(c.Key("sidebar-machine-"+id)).FillWidth().Height(kit.WorkspaceControlSize(c, 30)).
					Radius(7).Padding(0, 8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).Label(name).AccessSelected(selected)
				switch {
				case btn.Pressed():
					btn.Background(p.Pressed)
				case selected && isAll:
					btn.Background(surf.RowSelected)
				case selected:
					btn.Background(activePill)
				case btn.Hovered():
					btn.Background(surf.RowHover)
				}
				btn.Children(func() {
					kit.SidebarMachineIcon.StandardView(c, tones.Secondary).Shrink(0)
					lbl := ui.Text(c, name).FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if selected {
						lbl.FontWeight(kit.WeightMedium)
					}
					if status != "" {
						ui.Text(c, status).FontSize(max(11, m.FontSize-2)).TextColor(tones.Tertiary).SingleLine().Shrink(0)
					}
					ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
						if isAll {
							if selected {
								kit.AgentCheckIcon.StandardView(c, p.Accent)
							}
						} else {
							renderFilterMultiSelectBox(c, p, tones, selected)
						}
					})
				})
				btn.OnClick(func() {
					s.h.TouchHapticSelection(c)
					if isAll {
						if !selected {
							s.search.ResetProjectFilterSearch()
						}
						s.h.ClearMachineFilter()
						returnToProjects()
						return
					}
					s.search.ResetProjectFilterSearch()
					s.h.ToggleMachineFilter(id)
				})
			}
			option("", tx.SidebarAllDevices(), "")
			if s.h.IsDesktopPlatform() {
				option(kit.LocalServerID, s.deviceName(tx, kit.LocalServerID), "")
			} else if s.h.HasIngressGatewayTarget() {
				status := ""
				ingressState := s.h.IngressPresenceState()
				if s.h.LocalServerConnecting() {
					status = tx.SidebarConnecting()
				} else if !s.h.LocalServerConnected() && ingressState == kongproto.NodePresenceRestarting {
					status = tx.RemoteStatusRestarting()
				} else if !s.h.LocalServerConnected() {
					status = kit.RemotePresenceShortStatusLabel(tx, ingressState)
				}
				option(kit.LocalServerID, s.deviceName(tx, kit.LocalServerID), status)
			}
			for _, rec := range s.h.RemoteHosts() {
				status := ""
				switch {
				case rec.Disabled:
					status = tx.RemoteStatusDisabled()
				case !rec.Connected && rec.PresenceState == kongproto.NodePresenceRestarting:
					status = tx.RemoteStatusRestarting()
				case rec.Connecting:
					status = tx.SidebarConnecting()
				case !rec.Connected:
					status = kit.RemotePresenceShortStatusLabel(tx, rec.PresenceState)
				}
				option(rec.ID, s.deviceName(tx, rec.ID), status)
			}
		})
	})
}
