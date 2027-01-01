package devices

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// deviceProblem is the one sentence a device's page shows when something
// is wrong with it (docs/specs/devices.md 3.3).
func (d *Controller) deviceProblem(tx locales.Messages, item deviceItem, st deviceStatus) string {
	switch st.problem {
	case "offline":
		if d.host.WakeState(item.server) == gateway.WakeFailed {
			return tx.DevicesWakeFailedSentence()
		}
		return tx.DevicesOfflineSentence()
	case "slow":
		return tx.DevicesSlowSentence()
	case "files":
		return tx.DevicesOpenFilesSentence()
	case "update":
		return tx.DevicesUpdateSentence()
	case "stopped":
		return tx.DevicesNotRunningSentence()
	case "refused":
		return tx.DevicesRefusedSentence()
	case "paused":
		return tx.DevicesPausedSentence()
	}
	return ""
}

// renderDeviceProblemButton is the one thing to do about the problem, when
// there is one.
func (d *Controller) renderDeviceProblemButton(c *ui.Context, p kit.Palette, tx locales.Messages, item deviceItem, st deviceStatus) {
	switch st.problem {
	case "offline":
		if d.host.CanWake(item.server) {
			kit.SettingsButton(c, "device-wake-"+item.id, p, tx.DevicesWake()).
				OnClick(func() { d.host.WakeDevice(item.server) })
		}
	case "slow":
		kit.SettingsButton(c, "device-check-network-"+item.id, p, tx.DevicesCheckNetwork()).
			OnClick(d.OpenNetworkCheck)
	case "stopped":
		snap := d.host.LocalServerSnapshot()
		kit.SettingsPrimaryButton(c, "device-start-"+item.id, p, tx.ServerStart()).
			Disabled(snap.Ops.Connecting || snap.Ops.Stopping).
			OnClick(d.host.ConnectServerAsync)
	case "files":
		if item.self {
			snap := d.host.LocalServerSnapshot()
			kit.SettingsButton(c, "device-restart-"+item.id, p, tx.ServerRestart()).
				Disabled(snap.Ops.Busy || snap.Ops.Stopping).
				OnClick(d.host.ConfirmRestartServer)
		}
	case "paused":
		if item.rec != nil {
			rec := *item.rec
			kit.SettingsButton(c, "device-connect-"+item.id, p, tx.DevicesConnect()).
				OnClick(func() { d.host.ToggleRemoteHostDisabled(rec, false) })
		}
	case "refused":
		if d.host.CanAddDevice() {
			kit.SettingsButton(c, "device-add-back-"+item.id, p, tx.DevicesAddDevice()).
				OnClick(func() { d.OpenAddDevice(item.name) })
		}
	}
}

// renderLocalUpdateRow offers the update this device's server waits for,
// on this device's page.
func (d *Controller) renderLocalUpdateRow(c *ui.Context, p kit.Palette, item deviceItem) {
	if !item.self || !d.host.CanOpenInLocalHostShell(localServerID) {
		return
	}
	text := func(key string) string {
		return locales.Catalog.Format(d.host.EffectiveLocale(c), "server"+key, nil)
	}
	s := d.host.LocalServerSnapshot()
	disabled := !s.Ops.Connected || s.Ops.Busy || s.Ops.Stopping
	switch {
	case s.Ops.UpdatePending:
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
			kit.SettingsPrimaryButton(c, "server-update-pending", p, text("Update")).Disabled(disabled).OnClick(d.host.OpenServerUpdatePrompt)
		})
	case s.Ops.Connected && s.Status.Version != "" && s.Status.Version != kongproto.Version:
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, text("UpdateAvailable"), text("UpdateDetail"), func() {
			kit.SettingsPrimaryButton(c, "server-update", p, text("Update")).Disabled(disabled).OnClick(d.host.ConfirmRestartServer)
		})
	}
}

// renderDeviceName is the device's name, renamed in place for a device in
// the list.
func (d *Controller) renderDeviceName(c *ui.Context, p kit.Palette, tx locales.Messages, item deviceItem) {
	st := &d.DevicePage
	if st.RenameID == item.id && item.key != "" {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			in := kit.SettingsTextField(c, "device-rename-"+item.id, &st.RenameDraft, tx.DevicesRename(), item.name, 220).AutoFocus()
			in.OnSubmit(func() { d.submitDeviceRename(item) })
			kit.SettingsButton(c, "device-rename-save-"+item.id, p, tx.DevicesRename()).
				Disabled(st.Renaming || strings.TrimSpace(st.RenameDraft) == "").
				OnClick(func() { d.submitDeviceRename(item) })
			kit.SettingsButton(c, "device-rename-cancel-"+item.id, p, tx.DevicesQuestionNotNow()).
				OnClick(func() {
					st.RenameID = ""
					st.RenameErr = ""
					d.host.InvalidateAllWindows()
				})
		})
		if st.RenameErr != "" {
			ui.Text(c, st.RenameErr).FontSize(kit.FontLabel).TextColor(p.Danger)
		}
		return
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
		ui.Text(c, item.name).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if item.self {
			deviceBadge(c, p, d.thisDeviceBadge(c, tx))
		}
		if item.key == "" {
			return
		}
		kit.SettingsIconButton(c, "device-rename-btn-"+item.id, p, tx.DevicesRename(), kit.WSEditIcon).
			Tooltip(tx.DevicesRename()).
			OnClick(func() {
				st.RenameID = item.id
				st.RenameDraft = item.name
				st.RenameErr = ""
				d.host.InvalidateAllWindows()
			})
	})
}

func (d *Controller) submitDeviceRename(item deviceItem) {
	st := &d.DevicePage
	name := strings.TrimSpace(st.RenameDraft)
	if name == "" || st.Renaming {
		return
	}
	if name == item.name {
		st.RenameID = ""
		d.host.InvalidateAllWindows()
		return
	}
	st.Renaming = true
	st.RenameErr = ""
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		_, err := client.DevicesRename(ctx, item.key, name)
		mygo.RunOnMain(func() {
			st.Renaming = false
			if err != nil {
				st.RenameErr = d.host.FormatAppError(err)
			} else {
				st.RenameID = ""
				d.host.RefreshDevicesAsync()
				d.host.SyncRemoteHostsFromLocalServer()
			}
			d.host.InvalidateAllWindows()
		})
		return nil
	})
}

// renderDeviceChats is the latest chats whose project is on the device,
// and Show All, which filters the sidebar to it.
func (d *Controller) renderDeviceChats(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, item deviceItem) {
	latest, total := d.host.DeviceChats(item.server, 3)
	kit.SettingsHeadingRow(c, p, tx.DevicesChatsOn(item.name), func() {
		ui.Box(c).Grow(1)
		if total > 0 {
			kit.SettingsButton(c, "device-chats-all-"+item.id, p, tx.DevicesShowAll()).
				MinHeight(kit.WorkspaceControlSize(c, 26)).
				OnClick(func() { d.host.ShowDeviceChats(item.server) })
		}
	})
	kit.SettingsCard(c, card, func() {
		if len(latest) == 0 {
			kit.SettingsRow(c, p, tx.DevicesNoChats(), "", nil)
			return
		}
		now := time.Now()
		for i, chat := range latest {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			title := strings.TrimSpace(chat.Title)
			if title == "" {
				title = tx.AgentUntitledSession()
			}
			when := ""
			if chat.UpdatedAtMs > 0 {
				when = kit.LastSeenStamp(tx, now, chat.UpdatedAtMs)
			}
			id, running := chat.ID, chat.Running
			kit.SettingsDisclosureCustomRow(c, "device-chat-"+id, p, title, func() { d.host.OpenChat(id) }, func() {
				if running {
					kit.RenderPixelStateDot(c, 7, p.Success, p.Success.Mix(ui.Hex("#ffffff"), 0.28), true, d.host.MotionDisabled(c))
				}
				ui.Text(c, title).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if when != "" {
					ui.Text(c, when).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
				}
			})
		}
	})
}

// renderDeviceSettingsLinks opens the device's own settings pages; they
// open only while the device is online, since they are read from it.
func (d *Controller) renderDeviceSettingsLinks(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, item deviceItem, online bool) {
	kit.SettingsHeading(c, p, tx.DevicesSettingsOf(item.name))
	kit.SettingsCard(c, card, func() {
		link := func(key, title, detail string, open func()) {
			if online {
				kit.SettingsDrillRow(c, key, p, title, detail, "", open)
				return
			}
			muted := p
			muted.Text = p.Muted
			kit.SettingsRow(c, muted, title, detail, nil)
		}
		links := []struct{ cat, title string }{
			{"agents", tx.CatAgents()},
			{"tools", tx.CatTools()},
			{"scheduled_tasks", tx.CatScheduledTasks()},
		}
		for i, l := range links {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			cat := l.cat
			link("device-settings-"+cat+"-"+item.id, l.title, "", func() {
				if cat == "scheduled_tasks" {
					d.host.OpenScheduledTasks(item.server)
					return
				}
				d.host.OpenDeviceSettingsForHost(item.server, cat)
			})
		}
		if !item.self && d.host.TargetSupportsRemoteDesktop(item.server) {
			kit.SettingsRule(c, p)
			link("device-settings-sharing-"+item.id, tx.DevicesSharing(), tx.DevicesSharedDesktopDesc(), func() {
				d.host.NavigateSettingsSubpage(DevicePageSubpage(item.id) + deviceSharingPage)
			})
		}
	})
	if !online {
		kit.SettingsFootnote(c, p, tx.DevicesSettingsWhenOnline(item.name))
	}
}

// renderDevicePageFooter is how the device came in, its Connection
// Details, and Remove; this device's own page offers its Sharing instead.
func (d *Controller) renderDevicePageFooter(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, item deviceItem) {
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		first := true
		rule := func() {
			if !first {
				kit.SettingsRule(c, p)
			}
			first = false
		}
		if item.entry != nil && !item.self {
			if how := addedViaText(tx, *item.entry); how != "" {
				rule()
				kit.SettingsRow(c, p, tx.DevicesYourDevice(), how, nil)
			}
		}
		if addr := sshAddress(item.rec); addr != "" && !item.rec.RegistryManaged {
			rec := *item.rec
			rule()
			kit.SettingsRow(c, p, tx.DevicesEditAddress(), addr, func() {
				kit.SettingsButton(c, "device-edit-address-"+item.id, p, tx.DevicesEditAddressEdit()).
					OnClick(func() { d.OpenEditRemoteHostModal(rec) })
			})
		}
		if item.server != "" {
			rule()
			focus := item.server
			if item.self {
				focus = ""
			}
			kit.SettingsDrillRow(c, "device-connection-"+item.id, p, tx.DevicesConnectionDetails(), "", "", func() {
				d.OpenConnectionsMonitorInSettings(focus)
			})
		}
		if item.self {
			if d.host.TargetSupportsRemoteDesktop(localServerID) {
				rule()
				kit.SettingsDrillRow(c, "device-settings-sharing-"+item.id, p, tx.DevicesSharingTitle(item.name), tx.DevicesSharedDesktopDesc(), "", func() {
					d.host.NavigateSettingsSubpage(DevicePageSubpage(item.id) + deviceSharingPage)
				})
			}
			return
		}
		if item.server == localServerID {
			// The computer a phone goes through is removed on one of the
			// computers, not from the phone.
			return
		}
		rule()
		ui.Row(c).FillWidth().Padding(10, 0).AlignItems(ui.Center).Children(func() {
			kit.SettingsDangerButton(c, "device-remove-"+item.id, p, tx.DevicesRemoveNamed(item.name)).
				OnClick(func() { d.confirmRemoveItem(item) })
		})
	})
}

// sshAddress is the SSH address of a saved computer reached over SSH.
func sshAddress(rec *kongproto.HostRecord) string {
	if rec == nil {
		return ""
	}
	for _, ep := range rec.Endpoints {
		if ep = strings.TrimSpace(ep); strings.HasPrefix(ep, "ssh://") {
			return ep
		}
	}
	return ""
}

// confirmRemoveItem removes a device from the user's devices, or a saved
// computer that has no device key yet only from here.
func (d *Controller) confirmRemoveItem(item deviceItem) {
	if item.key != "" {
		d.ConfirmRemoveDevice(item.name, item.key)
		return
	}
	if item.rec != nil {
		d.confirmRemoveRecord(*item.rec, item.name)
	}
}

// RenderStatusPopover is the sidebar status button's popover: every device
// with its dot and what it does, Details, and Add Device
// (docs/specs/devices.md 3.7).
func (d *Controller) RenderStatusPopover(c *ui.Context, p kit.Palette, anchor ui.Element, open *bool) {
	if open == nil || !*open {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              "devices-status-popover",
		Open:             open,
		Title:            tx.DevicesYourDevicesHeading(),
		SheetBg:          popupColor,
		BorderCol:        t.Text.Alpha(.12),
		DragHeaderHeight: 52,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Label(tx.DevicesYourDevicesHeading()).Width(280).Padding(6).Radius(10).Background(popupColor).
				Border(1, t.Text.Alpha(.12)).Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.22)).
				AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorBottomStart).AttachEdgeMargin(6).Margin(0, 0, 0, 8)
		} else {
			ui.Text(c, tx.DevicesYourDevicesHeading()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).Padding(2, 4, 6, 4).SingleLine()
		}
		items := d.yourDeviceItems(tx)
		running := d.host.RunningChatsByDevice()
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			if !sheet {
				ui.Text(c, tx.DevicesYourDevicesHeading()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Muted).Padding(4, 8, 4, 8).SingleLine()
			}
			for _, item := range items {
				d.renderStatusPopoverRow(c, p, tx, item, running[item.server], open)
			}
			ui.Box(c).Height(1).FillWidth().Margin(4, 0).Background(t.Text.Alpha(.08))
			ui.Row(c).FillWidth().Gap(6).Padding(2, 4).Children(func() {
				kit.SettingsButton(c, "devices-status-details", p, tx.DevicesDetails()).
					OnClick(func() {
						*open = false
						d.OpenConnectionsMonitor("")
					})
				ui.Box(c).Grow(1)
				if d.host.CanAddDevice() {
					kit.SettingsButton(c, "devices-status-add", p, tx.DevicesAddDevice()).
						OnClick(func() {
							*open = false
							d.OpenAddDevice("")
						})
				}
			})
		})
	})
}

func (d *Controller) renderStatusPopoverRow(c *ui.Context, p kit.Palette, tx locales.Messages, item deviceItem, running int, open *bool) {
	st := d.deviceItemStatus(tx, p, item)
	word := st.word
	switch {
	case st.problem == "files":
		word = tx.DevicesStatusOpenFiles()
	case st.online && running > 0:
		word = tx.DevicesRunningShort(running)
	case st.online && st.slow:
		word = tx.DevicesStatusSlowLink()
	case st.online:
		word = tx.DevicesIdle()
	case st.problem == "offline":
		word = tx.DevicesStatusOffline()
	}
	rowH := d.host.TouchControlSize(c, 30)
	row := ui.ButtonBase(c.Key("devices-status-row-"+item.id)).FillWidth().MinHeight(rowH).Padding(5, 8).Radius(7).Gap(8).
		AlignItems(ui.Center).Justify(ui.Start).Label(item.name + " · " + word)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	row.Children(func() {
		if st.known {
			kit.RenderPixelStateDot(c, 7, st.dot, st.dot.Mix(ui.Hex("#ffffff"), 0.28), st.pulsing, d.host.MotionDisabled(c))
		} else {
			ui.Box(c).Size(7, 7).Shrink(0)
		}
		ui.Text(c, item.name).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if item.self {
			deviceBadge(c, p, d.thisDeviceBadge(c, tx))
		}
		ui.Box(c).Grow(1)
		ui.Text(c, word).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Shrink(0)
	})
	row.OnClick(func() {
		d.host.TouchHapticSelection(c)
		*open = false
		d.OpenDevicePage(item.id)
	})
}

// SortDeviceChats puts the latest chats first.
func SortDeviceChats(chats []DeviceChat) {
	sort.SliceStable(chats, func(i, j int) bool { return chats[i].UpdatedAtMs > chats[j].UpdatedAtMs })
}
