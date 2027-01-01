package sidebar

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// deviceName is a device's name in the filter and the picker: this device
// by its own name, never "Local".
func (ctl *Controller) deviceName(tx locales.Messages, serverID string) string {
	if sum, ok := ctl.h.DeviceSummary(tx, kit.Palette{}, serverID); ok && sum.Name != "" {
		return sum.Name
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), ctl.h.ServerLabel(serverID))
}

// computersShown names the computers whose chats the list shows, and tells whether
// that leaves any out.
func (ctl *Controller) computersShown(tx locales.Messages) (string, bool) {
	switch n := len(ctl.search.MachineFilterIDs); n {
	case 0:
		return tx.SidebarAllDevices(), false
	case 1:
		return ctl.deviceName(tx, ctl.h.SingleMachineFilterID()), true
	default:
		return tx.SidebarFilterDeviceCount(n), true
	}
}

// wideButton is a button across the panel of the filter.
func (v *filterView) wideButton(label string) ui.Element {
	return ui.ButtonBase().Label(label).Style(wide, s.Height(kit.WorkspaceControlSize(30)), stays, s.Radius(7), s.Padding(0, 8), s.Gap(8), s.Justify(s.Start), s.MinWidth(0),
		kit.Hovered(s.Background(v.surf.RowHover)), s.Pressed(s.Background(v.p.Pressed)))
}

// computerChoice names the computers whose chats the list shows, and leads to the
// choice of others.
func (v *filterView) computerChoice() {
	type shown struct {
		names string
		some  bool
	}
	live.From(func() shown {
		names, some := v.ctl.computersShown(v.tx)
		return shown{names, some}
	}, func(at shown) {
		tone := v.tones.Secondary
		if at.some {
			tone = v.p.Accent
		}
		btn := v.wideButton(v.tx.SidebarShowChatsFromFmt(at.names)).OnClick(func() { v.ctl.search.MachineFilterPicking = true })
		btn.Style(s.Background(v.p.Text.Alpha(.045))).Children(func() {
			kit.SidebarMachineIcon.StandardView(tone).Style(stays)
			v.line(v.tx.SidebarShowChatsFrom(), kit.FontBody, kit.WeightRegular, v.p.Text).Style(stays)
			v.line(at.names, kit.FontBody, kit.WeightRegular, tone).Style(takes, s.TextAlign(s.End))
			kit.RenderDisclosureChevron(10, .75, 0, v.tones.Tertiary)
		})
	})
}

// computers chooses the computers whose chats the list shows.
func (v *filterView) computers() {
	ctl := v.ctl
	v.wideButton(v.tx.NavBack()).AutoFocus().OnClick(ctl.leaveMachineChoices).Children(func() {
		kit.NavBackIcon.StandardView(v.tones.Secondary).Style(stays)
		v.line(v.tx.SidebarDevices(), kit.FontBody, kit.WeightMedium, v.p.Text).Style(stays)
		live.Show(func() bool { return len(ctl.search.MachineFilterIDs) > 0 }, func() {
			v.line(live.Of(func() string { names, _ := ctl.computersShown(v.tx); return names }), kit.FontLabel, kit.WeightRegular, v.p.Accent).Style(takes, s.TextAlign(s.End))
		})
	})
	v.rule()
	ui.ScrollView().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(wide, stays, s.Gap(2)).Children(func() {
			v.computer("", nil)
			switch {
			case ctl.h.IsDesktopPlatform():
				v.computer(kit.LocalServerID, nil)
			case ctl.h.HasIngressGatewayTarget():
				v.computer(kit.LocalServerID, func() string {
					state := ctl.h.IngressPresenceState()
					switch {
					case ctl.h.LocalServerConnecting():
						return v.tx.SidebarConnecting()
					case ctl.h.LocalServerConnected():
						return ""
					case state == kongproto.NodePresenceRestarting:
						return v.tx.RemoteStatusRestarting()
					}
					return kit.RemotePresenceShortStatusLabel(v.tx, state)
				})
			}
			live.Each(ctl.h.RemoteHosts, func(host RemoteHostInfo) string { return host.ID }, func(id string, now func() RemoteHostInfo) {
				v.computer(id, func() string {
					switch host := now(); {
					case host.Disabled:
						return v.tx.RemoteStatusDisabled()
					case !host.Connected && host.PresenceState == kongproto.NodePresenceRestarting:
						return v.tx.RemoteStatusRestarting()
					case host.Connecting:
						return v.tx.SidebarConnecting()
					case !host.Connected:
						return kit.RemotePresenceShortStatusLabel(v.tx, host.PresenceState)
					}
					return ""
				})
			})
		})
	})
}

// computer is a computer to choose, or all of them with no id. status tells how it
// is, nil for one that is always there.
func (v *filterView) computer(id string, status func() string) {
	ctl, all := v.ctl, id == ""
	name := v.tx.SidebarAllDevices()
	if !all {
		name = live.Read(func() string { return ctl.deviceName(v.tx, id) })
	}
	chosen := live.Of(func() bool {
		if all {
			return len(ctl.search.MachineFilterIDs) == 0
		}
		return ctl.search.MachineFilterIDs[id]
	})
	ground := v.p.Accent.Mix(v.surf.PopoverBg, .88)
	if all {
		ground = v.surf.RowSelected
	}
	btn := v.wideButton(name).AccessSelected(chosen).OnClick(tapped(func() {
		if !all {
			ctl.search.ResetProjectFilterSearch()
			ctl.h.ToggleMachineFilter(id)
			return
		}
		if len(ctl.search.MachineFilterIDs) > 0 {
			ctl.search.ResetProjectFilterSearch()
		}
		ctl.h.ClearMachineFilter()
		ctl.leaveMachineChoices()
	}))
	down := kit.Down(btn)
	btn.Style(kit.Holds(func() bool { return chosen() && !down() }, s.Background(ground))).Children(func() {
		kit.SidebarMachineIcon.StandardView(v.tones.Secondary).Style(stays)
		v.line(name, kit.FontBody, kit.WeightRegular, v.p.Text).Style(takes, s.When(chosen, s.FontWeight(kit.WeightMedium)))
		if status != nil {
			says := live.Of(status)
			live.Show(func() bool { return says() != "" }, func() { v.line(says, kit.FontCaption, kit.WeightRegular, v.tones.Tertiary).Style(stays) })
		}
		ui.Box().Style(s.Width(16), s.Height(16), centre, stays).Children(func() {
			if !all {
				v.box(chosen)
				return
			}
			live.Show(chosen, func() { kit.AgentCheckIcon.StandardView(v.p.Accent) })
		})
	})
}
