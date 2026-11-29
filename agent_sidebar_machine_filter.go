package main

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

var sidebarMachineIcon = kit.IconRef{
	Symbol: "desktopcomputer",
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round">` +
			`<rect x="1.5" y="2" width="13" height="9" rx="1.5"/><path d="M8 11v3m-3 0h6"/>` +
			`</svg>`,
	)),
}

func (a *app) sidebarMachineScopeSummary(tx locales.Messages) (string, bool) {
	count := len(a.agent.sidebarSearch.machineFilterIDs)
	if count == 0 {
		return tx.SidebarAllMachines(), false
	}
	if count == 1 {
		sid := a.agentSingleMachineFilterID()
		if sid == localServerID && a.isDesktopPlatform() {
			return tx.HostLocalLabel(), true
		}
		return a.serverLabel(sid), true
	}
	return tx.SidebarFilterMachineCount(count), true
}

func (a *app) renderSidebarMachineScope(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, m kit.UIMetrics, tx locales.Messages) {
	surf := a.agentSurfaces(t, p)
	value, filtered := a.sidebarMachineScopeSummary(tx)
	tone := tones.Secondary
	if filtered {
		tone = p.Accent
	}
	btn := ui.ButtonBase(c.Key("sidebar-machine-scope")).FillWidth().Height(kit.WorkspaceControlSize(c, 30)).
		Shrink(0).Radius(7).Padding(0, 8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
		Label(tx.SidebarMachineScope(value))
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
	case btn.Hovered():
		btn.Background(surf.RowHover)
	default:
		btn.Background(p.Text.Alpha(0.045))
	}
	btn.Children(func() {
		sidebarMachineIcon.StandardView(c, tone).Shrink(0)
		ui.Text(c, tx.SidebarMachine()).FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).SingleLine().Shrink(0)
		ui.Text(c, value).FontSize(max(12, m.FontSize-0.5)).TextColor(tone).
			Grow(1).MinWidth(0).TextAlign(ui.End).SingleLine().Ellipsis("…")
		kit.RenderDisclosureChevron(c, 10, 0.75, 0, tones.Tertiary)
	})
	btn.OnClick(func() { a.agent.sidebarSearch.machineFilterPicking = true })
}

func (a *app) renderSidebarMachineChoices(c *ui.Context, t *ui.Theme, p kit.Palette, tones agentTones, m kit.UIMetrics, tx locales.Messages) {
	surf := a.agentSurfaces(t, p)
	activePill := p.Accent.Mix(surf.PopoverBg, 0.88)
	summary, filtered := a.sidebarMachineScopeSummary(tx)
	returnToProjects := func() {
		a.agent.sidebarSearch.machineFilterPicking = false
		a.agent.sidebarSearch.projectFilterPendingFocus = true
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
		ui.Text(c, tx.SidebarMachines()).FontSize(max(12, m.FontSize-0.5)).FontWeight(500).TextColor(p.Text).SingleLine().Shrink(0)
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
				selected := len(a.agent.sidebarSearch.machineFilterIDs) == 0
				if !isAll {
					selected = a.agent.sidebarSearch.machineFilterIDs[id]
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
					sidebarMachineIcon.StandardView(c, tones.Secondary).Shrink(0)
					lbl := ui.Text(c, name).FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).
						Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
					if selected {
						lbl.FontWeight(500)
					}
					if status != "" {
						ui.Text(c, status).FontSize(max(11, m.FontSize-2)).TextColor(tones.Tertiary).SingleLine().Shrink(0)
					}
					ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
						if isAll {
							if selected {
								agentCheckIcon.StandardView(c, p.Accent)
							}
						} else {
							renderFilterMultiSelectBox(c, p, tones, selected)
						}
					})
				})
				btn.OnClick(func() {
					a.touchHapticSelection(c)
					if isAll {
						if !selected {
							a.agent.resetProjectFilterSearch()
						}
						a.agentClearMachineFilter()
						returnToProjects()
						return
					}
					a.agent.resetProjectFilterSearch()
					a.agentToggleMachineFilter(id)
				})
			}
			option("", tx.SidebarAllMachines(), "")
			if a.isDesktopPlatform() {
				option(localServerID, tx.HostLocalLabel(), "")
			} else if a.hasIngressGatewayTarget() {
				status := ""
				a.gw.mu.RLock()
				ingressState := a.gw.ingressPresence.state
				a.gw.mu.RUnlock()
				if a.server.connecting {
					status = tx.SidebarConnecting()
				} else if !a.server.connected && ingressState == kongproto.NodePresenceRestarting {
					status = tx.RemoteStatusRestarting()
				} else if !a.server.connected {
					status = kit.RemotePresenceShortStatusLabel(tx, ingressState)
				}
				option(localServerID, a.serverLabel(localServerID), status)
			}
			for _, rec := range a.remoteHostsSnapshot() {
				conn, _ := a.remoteConnSnapshot(rec.ID)
				status := ""
				switch {
				case rec.Disabled:
					status = tx.RemoteStatusDisabled()
				case !conn.connected && conn.presence.state == kongproto.NodePresenceRestarting:
					status = tx.RemoteStatusRestarting()
				case conn.connecting:
					status = tx.SidebarConnecting()
				case !conn.connected:
					status = kit.RemotePresenceShortStatusLabel(tx, conn.presence.state)
				}
				option(rec.ID, a.serverLabel(rec.ID), status)
			}
		})
	})
}
