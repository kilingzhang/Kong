package devices

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (d *Controller) renderDeviceProblemButton(p kit.Palette, tx locales.Messages, item deviceItem, st deviceStatus) {
	switch st.problem {
	case "offline":
		live.Show(func() bool { return d.host.CanWake(item.server) }, func() {
			kit.SettingsButton("device-wake-"+item.id, p, tx.DevicesWake()).
				OnClick(func() { d.host.WakeDevice(item.server) })
		})
	case "slow":
		kit.SettingsButton("device-check-network-"+item.id, p, tx.DevicesCheckNetwork()).
			OnClick(d.OpenNetworkCheck)
	case "stopped":
		snap := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
		kit.SettingsPrimaryButton("device-start-"+item.id, p, tx.ServerStart()).
			Disabled(live.Of(func() bool { return snap().Ops.Connecting || snap().Ops.Stopping })).
			OnClick(d.host.ConnectServerAsync)
	case "files":
		if item.self {
			snap := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
			kit.SettingsButton("device-restart-"+item.id, p, tx.ServerRestart()).
				Disabled(live.Of(func() bool { return snap().Ops.Busy || snap().Ops.Stopping })).
				OnClick(d.host.ConfirmRestartServer)
		}
	case "paused":
		if item.rec != nil {
			rec := *item.rec
			kit.SettingsButton("device-connect-"+item.id, p, tx.DevicesConnect()).
				OnClick(func() { d.host.ToggleRemoteHostDisabled(rec, false) })
		}
	case "refused":
		live.Show(func() bool { return d.host.CanAddDevice() }, func() {
			kit.SettingsButton("device-add-back-"+item.id, p, tx.DevicesAddDevice()).
				OnClick(func() { d.OpenAddDevice(item.name) })
		})
	}
}

// renderLocalUpdateRow offers the update this device's server waits for,
// on this device's page.
func (d *Controller) renderLocalUpdateRow(p kit.Palette, item deviceItem) {
	live.Show(func() bool { return item.self && d.host.CanOpenInLocalHostShell(localServerID) }, func() {
		text := func(key string) string {
			return locales.Catalog.Format(d.host.EffectiveLocale(), "server"+key, nil)
		}
		s := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
		disabled := live.Of(func() bool { return !s().Ops.Connected || s().Ops.Busy || s().Ops.Stopping })
		switch {
		case live.Read(func() bool { return s().Ops.UpdatePending }):
			kit.SettingsRule(p)
			kit.SettingsRow(p, text("UpdatePending"), text("UpdatePendingDetail"), func() {
				kit.SettingsPrimaryButton("server-update-pending", p, text("Update")).Disabled(disabled).OnClick(d.host.OpenServerUpdatePrompt)
			})
		case live.Read(func() bool {
			return s().Ops.Connected && s().Status.Version != "" && s().Status.Version != kongproto.Version
		}):
			kit.SettingsRule(p)
			kit.SettingsRow(p, text("UpdateAvailable"), text("UpdateDetail"), func() {
				kit.SettingsPrimaryButton("server-update", p, text("Update")).Disabled(disabled).OnClick(d.host.ConfirmRestartServer)
			})
		}
	})
}

// renderDeviceName is the device's name, renamed in place for a device in
// the list.
func (d *Controller) renderDeviceName(p kit.Palette, tx locales.Messages, item func() deviceItem) {
	st := &d.DevicePage
	live.Show(func() bool { return st.RenameID == item().id && item().key != "" }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			in := kit.SettingsTextField(live.Read(func() string { return "device-rename-" + item().id }), live.Field(func() *string { return &st.RenameDraft }), tx.DevicesRename(), live.Read(func() string { return item().name }), 220)
			in.AutoFocus()
			in.OnSubmit(func() { d.submitDeviceRename(item()) })
			live.View(func() {
				kit.SettingsButton(live.Read(func() string { return "device-rename-save-" + item().id }), p, tx.DevicesRename()).
					Disabled(live.Of(func() bool { return st.Renaming || strings.TrimSpace(st.RenameDraft) == "" })).
					OnClick(func() { d.submitDeviceRename(item()) })
				kit.SettingsButton(live.Read(func() string { return "device-rename-cancel-" + item().id }), p, tx.DevicesQuestionNotNow()).
					OnClick(func() {
						st.RenameID = ""
						st.RenameErr = ""
						d.host.InvalidateAllWindows()
					})
			})
		})
		live.Show(func() bool { return st.RenameErr != "" }, func() {
			ui.Text(live.Of(func() string { return st.RenameErr })).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger))
		})
	}, func() {
		ui.Row().Style(style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
			ui.Text(live.Of(func() string { return item().name })).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
			live.Show(func() bool { return item().self }, func() {
				live.View(func() {
					deviceBadge(p, live.Read(func() string { return d.thisDeviceBadge(tx) }))
				})
			})
			live.Show(func() bool { return item().key != "" }, func() {
				kit.SettingsIconButton(live.Read(func() string { return "device-rename-btn-" + item().id }), p, tx.DevicesRename(), kit.WSEditIcon).
					Tooltip(tx.DevicesRename()).
					OnClick(func() {
						st.RenameID = item().id
						st.RenameDraft = item().name
						st.RenameErr = ""
						d.host.InvalidateAllWindows()
					})
			})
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
func (d *Controller) renderDeviceChats(p kit.Palette, card style.Color, tx locales.Messages, item deviceItem) {
	latest, total := live.Two(func() ([]DeviceChat, int) { return d.host.DeviceChats(item.server, 3) })
	kit.SettingsHeadingRow(p, tx.DevicesChatsOn(item.name), func() {
		ui.Box().Style(style.Grow(1))
		live.Show(func() bool { return total() > 0 }, func() {
			kit.SettingsButton("device-chats-all-"+item.id, p, tx.DevicesShowAll()).
				Style(style.MinHeight(kit.WorkspaceControlSize(26))).
				OnClick(func() { d.host.ShowDeviceChats(item.server) })
		})
	})
	kit.SettingsCard(card, func() {
		live.Show(func() bool { return len(latest()) == 0 }, func() {
			kit.SettingsRow(p, tx.DevicesNoChats(), "", nil)
		}, func() {
			now := time.Now()
			for i, chat := range live.Read(latest) {
				if i > 0 {
					kit.SettingsRule(p)
				}
				title := strings.TrimSpace(chat.Title)
				if title == "" {
					title = tx.AgentUntitledSession()
				}
				when := live.Of(func() string {
					if chat.UpdatedAtMs > 0 {
						return kit.LastSeenStamp(tx, now, chat.UpdatedAtMs)
					}
					return ""
				})
				id, running := chat.ID, chat.Running
				kit.SettingsDisclosureCustomRow("device-chat-"+id, p, title, func() { d.host.OpenChat(id) }, func() {
					if running {
						kit.RenderPixelStateDot(7, p.Success, p.Success.Mix(style.Hex("#ffffff"), 0.28), true, kit.MotionContextDisabled())
					}
					ui.Text(title).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
					live.Show(func() bool { return when() != "" }, func() {
						ui.Text(when).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
					})
				})
			}
		})
	})
}

// renderDeviceSettingsLinks opens the device's own settings pages; they
// open only while the device is online, since they are read from it.
func (d *Controller) renderDeviceSettingsLinks(p kit.Palette, card style.Color, tx locales.Messages, item deviceItem, online bool) {
	kit.SettingsHeading(p, tx.DevicesSettingsOf(item.name))
	kit.SettingsCard(card, func() {
		link := func(key, title, detail string, open func()) {
			if online {
				kit.SettingsDrillRow(key, p, title, detail, "", open)
				return
			}
			muted := p
			live.Sync(func() {
				muted.Text = p.Muted
			})
			kit.SettingsRow(muted, title, detail, nil)
		}
		links := []struct{ cat, title string }{
			{"agents", tx.CatAgents()},
			{"tools", tx.CatTools()},
			{"scheduled_tasks", tx.CatScheduledTasks()},
		}
		for i, l := range links {
			if i > 0 {
				kit.SettingsRule(p)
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
		live.Show(func() bool { return !item.self && d.host.TargetSupportsRemoteDesktop(item.server) }, func() {
			kit.SettingsRule(p)
			link("device-settings-sharing-"+item.id, tx.DevicesSharing(), tx.DevicesSharedDesktopDesc(), func() {
				d.host.NavigateSettingsSubpage(DevicePageSubpage(item.id) + deviceSharingPage)
			})
		})
	})
	if !online {
		kit.SettingsFootnote(p, tx.DevicesSettingsWhenOnline(item.name))
	}
}

// renderDevicePageFooter is how the device came in, its Connection
// Details, and Remove; this device's own page offers its Sharing instead.
func (d *Controller) renderDevicePageFooter(p kit.Palette, card style.Color, tx locales.Messages, item deviceItem) {
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		live.View(func() {
			first := true
			rule := func() {
				if !first {
					kit.SettingsRule(p)
				}
				first = false
			}
			if item.entry != nil && !item.self {
				live.View(func() {
					if how := live.Read(func() string { return addedViaText(tx, *item.entry) }); how != "" {
						rule()
						kit.SettingsRow(p, tx.DevicesYourDevice(), how, nil)
					}
				})
			}
			if addr := live.Read(func() string { return sshAddress(item.rec) }); live.Read(func() bool { return addr != "" && !item.rec.RegistryManaged }) {
				rec := *item.rec
				rule()
				kit.SettingsRow(p, tx.DevicesEditAddress(), addr, func() {
					kit.SettingsButton("device-edit-address-"+item.id, p, tx.DevicesEditAddressEdit()).
						OnClick(func() { d.OpenEditRemoteHostModal(rec) })
				})
			}
			if item.server != "" {
				rule()
				focus := item.server
				if item.self {
					focus = ""
				}
				kit.SettingsDrillRow("device-connection-"+item.id, p, tx.DevicesConnectionDetails(), "", "", func() {
					d.OpenConnectionsMonitorInSettings(focus)
				})
			}
			if item.self {
				live.Show(func() bool { return d.host.TargetSupportsRemoteDesktop(localServerID) }, func() {
					rule()
					kit.SettingsDrillRow("device-settings-sharing-"+item.id, p, tx.DevicesSharingTitle(item.name), tx.DevicesSharedDesktopDesc(), "", func() {
						d.host.NavigateSettingsSubpage(DevicePageSubpage(item.id) + deviceSharingPage)
					})
				})
				return
			}
			if item.server == localServerID {
				// The computer a phone goes through is removed on one of the
				// computers, not from the phone.
				return
			}
			rule()
			ui.Row().Style(style.Width(style.Fill), style.Padding(10, 0), style.Align(style.Center)).Children(func() {
				kit.SettingsDangerButton("device-remove-"+item.id, p, tx.DevicesRemoveNamed(item.name)).
					OnClick(func() { d.confirmRemoveItem(item) })
			})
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
func (d *Controller) RenderStatusPopover(p kit.Palette, anchor ui.Element, open *ui.Signal[bool]) {
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key:              "devices-status-popover",
		Open:             open,
		Title:            tx.DevicesYourDevicesHeading(),
		SheetBg:          popupColor,
		BorderCol:        style.Palette.Text.Alpha(.12),
		DragHeaderHeight: 52,
		Place:            ui.Placement{Side: ui.SideRight, Align: style.End, Offset: 8, EdgeMargin: 6},
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.Label(tx.DevicesYourDevicesHeading()).Style(style.Width(280), style.Padding(6), style.Radius(10), style.Background(popupColor), style.BorderWidth(1), style.BorderColor(style.Palette.
				Text.Alpha(.12)), style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: style.RGBA(0, 0, 0, 0.22)}))
		} else {
			ui.Text(tx.DevicesYourDevicesHeading()).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.Padding(2, 4, 6, 4), style.SingleLine(true))
		}
		items := live.Of(func() []deviceItem { return d.yourDeviceItems(tx) })
		running := live.Of(func() map[string]int { return d.host.RunningChatsByDevice() })
		ui.Column().Style(style.Width(style.Fill), style.Gap(1)).Children(func() {
			if !sheet {
				ui.Text(tx.DevicesYourDevicesHeading()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.Muted), style.Padding(4, 8, 4, 8), style.SingleLine(true))
			}
			live.View(func() {
				for _, item := range live.Read(items) {
					live.View(func() {
						d.renderStatusPopoverRow(p, tx, item, live.Read(func() int { return running()[item.server] }), open)
					})
				}
			})
			ui.Box().Style(style.Height(1), style.Width(style.Fill), style.Margin(4, 0), style.Background(style.Palette.Text.Alpha(.08)))
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Padding(2, 4)).Children(func() {
				kit.SettingsButton("devices-status-details", p, tx.DevicesDetails()).
					OnClick(func() {
						open.Set(false)
						d.OpenConnectionsMonitor("")
					})
				ui.Box().Style(style.Grow(1))
				live.Show(func() bool { return d.host.CanAddDevice() }, func() {
					kit.SettingsButton("devices-status-add", p, tx.DevicesAddDevice()).
						OnClick(func() {
							open.Set(false)
							d.OpenAddDevice("")
						})
				})
			})
		})
	})
}

func (d *Controller) renderStatusPopoverRow(p kit.Palette, tx locales.Messages, item deviceItem, running int, open *ui.Signal[bool]) {
	live.View(func() {
		st := live.Read(func() deviceStatus { return d.deviceItemStatus(tx, p, item) })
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
		rowH := kit.WorkspaceControlSize(30)
		row := ui.ButtonBase().Key("devices-status-row-"+item.id).Style(style.Width(style.Fill), style.MinHeight(rowH), style.Padding(5, 8), style.Radius(7), style.Gap(8), style.Align(style.Center), style.Justify(style.Start)).Label(item.name + " · " + word)
		row.Style(style.Hover(style.Background(p.Hover)))
		row.Style(style.Pressed(style.Background(p.Pressed)))
		row.Children(func() {
			if st.known {
				kit.RenderPixelStateDot(7, st.dot, st.dot.Mix(style.Hex("#ffffff"), 0.28), st.pulsing, kit.MotionContextDisabled())
			} else {
				ui.Box().Style(style.Width(7), style.Height(7), style.NoShrink(true))
			}
			ui.Text(item.name).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Shrink(1), style.MinWidth(0))
			if item.self {
				live.View(func() {
					deviceBadge(p, live.Read(func() string { return d.thisDeviceBadge(tx) }))
				})
			}
			ui.Box().Style(style.Grow(1))
			ui.Text(word).Style(style.FontSize(kit.FontLabel), style.FontFeatures("tnum"), style.TextColor(p.Muted), style.SingleLine(true), style.NoShrink(true))
		})
		row.OnClick(func() {
			kit.PlayTouchHapticSelection()
			open.Set(false)
			d.OpenDevicePage(item.id)
		})
	})
}

// SortDeviceChats puts the latest chats first.
func SortDeviceChats(chats []DeviceChat) {
	sort.SliceStable(chats, func(i, j int) bool { return chats[i].UpdatedAtMs > chats[j].UpdatedAtMs })
}
