package devices

import (
	"runtime"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// Your devices, each device's page, and the status popover
// (docs/specs/devices.md 3.2, 3.3, and 3.7).

const (
	devicePagePrefix   = "device:"
	deviceSharingPage  = "/sharing"
	deviceKeyPagePrefx = "key-"
)

// DevicePageSubpage is the Settings › Devices subpage of one device.
func DevicePageSubpage(id string) string { return devicePagePrefix + id }

// parseDeviceSubpage splits a device subpage into the device's page ID and
// what follows it: "" for the page itself, "/sharing" for its Sharing page.
func parseDeviceSubpage(sub string) (id, rest string, ok bool) {
	if !strings.HasPrefix(sub, devicePagePrefix) {
		return "", "", false
	}
	id = strings.TrimPrefix(sub, devicePagePrefix)
	if i := strings.Index(id, "/"); i >= 0 {
		id, rest = id[:i], id[i:]
	}
	return id, rest, id != ""
}

// DeviceChat is one chat whose project is on a device.
type DeviceChat struct {
	ID          string
	Title       string
	Running     bool
	UpdatedAtMs int64
}

// DevicePageState holds the device page's rename field.
type DevicePageState struct {
	RenameID    string
	RenameDraft string
	Renaming    bool
	RenameErr   string
}

// deviceItem is one of the user's devices as the Devices page shows it.
type deviceItem struct {
	// id names its page: localServerID for this device, a saved
	// computer's ID, or "key-" and the device key for a device nothing here
	// dials, such as a phone.
	id string
	// server is the server ID requests go to, empty for a device nothing
	// here dials.
	server string
	key    string
	name   string
	kind   string
	self   bool
	rec    *kongproto.HostRecord
	entry  *kongproto.DeviceEntry
}

// yourDeviceItems lists the user's devices, this device first: the saved
// computers that are in the list or have no device key yet (reached over
// SSH before Kong runs there), then the devices only in the list.
func (d *Controller) yourDeviceItems(tx locales.Messages) []deviceItem {
	list := d.host.Devices()
	entries := d.deviceEntries()
	var out []deviceItem
	if self, ok := d.selfDeviceItem(tx, list, entries); ok {
		out = append(out, self)
	}
	records := d.host.RemoteHostsSnapshot()
	for _, rec := range d.memberHostRecords() {
		key := kongproto.NodeCardFromHostRecord(rec).DeviceKey()
		if key != "" && key == list.Self {
			continue
		}
		item := deviceItem{id: rec.ID, server: rec.ID, key: key, rec: &rec}
		if e, ok := entries[key]; ok && key != "" {
			item.entry = &e
			item.kind = e.Kind
		}
		if item.kind == "" && rec.Card != nil {
			item.kind = kit.FirstNonEmptyString(rec.Card.Capabilities.OS, rec.Card.Platform)
		}
		item.name = kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), kit.HostRecordDisplayLabel(rec), entryName(item.entry))
		out = append(out, item)
	}
	for _, e := range d.listOnlyDevices(records) {
		item := deviceItem{id: deviceKeyPagePrefx + e.Key, key: e.Key, kind: e.Kind, entry: &e}
		item.name = kit.FirstDisplayHostLabelOr(deviceKindText(tx, e.Kind), e.Name)
		out = append(out, item)
	}
	return out
}

func entryName(e *kongproto.DeviceEntry) string {
	if e == nil {
		return ""
	}
	return e.Name
}

// selfDeviceItem is this device on a computer. A phone without a server of
// its own goes through one of the user's computers instead; that computer
// is listed like the others, by its name.
func (d *Controller) selfDeviceItem(tx locales.Messages, list kongproto.DevicesListOutput, entries map[string]kongproto.DeviceEntry) (deviceItem, bool) {
	if !d.host.IsDesktopPlatform() {
		if !d.host.HasIngressGatewayTarget() && !d.host.HasControlBackendFor(localServerID) {
			return deviceItem{}, false
		}
		return deviceItem{
			id: localServerID, server: localServerID,
			name: kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), d.host.IngressGatewayDisplayLabel(), d.host.ServerLabel(localServerID)),
		}, true
	}
	item := deviceItem{id: localServerID, server: localServerID, key: list.Self, self: true, kind: runtime.GOOS}
	if e, ok := entries[list.Self]; ok && list.Self != "" {
		item.entry = &e
	}
	item.name = kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), entryName(item.entry), d.host.LocalDeviceName())
	return item, true
}

func (d *Controller) deviceItemByID(tx locales.Messages, id string) (deviceItem, bool) {
	for _, item := range d.yourDeviceItems(tx) {
		if item.id == id {
			return item, true
		}
	}
	return deviceItem{}, false
}

// Summary is a device as a chat or a picker says it, by the server ID
// requests go to; false when it is not one of the user's devices.
func (d *Controller) Summary(tx locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool) {
	sid := kit.NormalizeServerID(serverID)
	for _, item := range d.yourDeviceItems(tx) {
		if item.server == "" || item.server != sid {
			continue
		}
		out := d.itemSummary(tx, p, item)
		view := deviceNodeView{serverID: sid, isIngress: sid == localServerID}
		if view.isIngress {
			view.status = d.host.LocalServerSnapshot().Status
		}
		if card := d.deviceNodeCard(view); card != nil {
			out.Hardware = kit.DeviceHardwareSummary(card)
		}
		return out, true
	}
	return kit.DeviceSummary{}, false
}

// Reachable lists the user's devices that requests can go to, this device
// first, as the Devices page orders and names them.
func (d *Controller) Reachable(tx locales.Messages, p kit.Palette) []kit.DeviceSummary {
	var out []kit.DeviceSummary
	for _, item := range d.yourDeviceItems(tx) {
		if item.server == "" {
			continue
		}
		summary := d.itemSummary(tx, p, item)
		if item.self {
			summary.Badge = d.thisDeviceBadge(tx)
		}
		out = append(out, summary)
	}
	return out
}

func (d *Controller) itemSummary(tx locales.Messages, p kit.Palette, item deviceItem) kit.DeviceSummary {
	st := d.deviceItemStatus(tx, p, item)
	return kit.DeviceSummary{ServerID: item.server, Name: item.name, Status: st.word, Dot: st.dot, Online: st.online}
}

// thisDeviceBadge is the small badge after this device's own name. No
// iPhone is as wide as an iPad, either way up.
func (d *Controller) thisDeviceBadge(tx locales.Messages) string {
	c := ui.Current()
	switch {
	case d.host.IsDesktopPlatform() && runtime.GOOS == "darwin":
		return tx.DevicesThisBadgeMac()
	case d.host.IsDesktopPlatform():
		return tx.DevicesThisBadgePC()
	case runtime.GOOS == "android":
		return tx.DevicesThisBadgePhone()
	}
	if size := c.Size().Get(); min(size.Width, size.Height) >= 700 {
		return tx.DeviceThisIpad()
	}
	return tx.DeviceThisIphone()
}

// deviceStatus is a device's plain status (docs/specs/devices.md 3.1).
type deviceStatus struct {
	dot     s.Color
	pulsing bool
	word    string
	// known is false for a device nothing here dials, such as a phone:
	// this device cannot tell whether it is online.
	known bool
	// problem names what is wrong, for the device page's sentence:
	// "offline", "slow", "files", "update", "stopped", "refused", or "paused".
	problem string
	online  bool
	slow    bool
}

func (d *Controller) deviceItemStatus(tx locales.Messages, p kit.Palette, item deviceItem) deviceStatus {
	st := d.deviceLinkStatus(tx, p, item)
	if st.online && d.openFilesLow(item) {
		// It matters more than a slow link: soon nothing starts there.
		st.dot, st.problem = p.Warning, "files"
		st.word = tx.DevicesStatusOnline() + " · " + tx.DevicesStatusOpenFiles()
	}
	return st
}

// openFilesLow reports whether Kong on the device says that it has nearly used
// up the files it may have open.
func (d *Controller) openFilesLow(item deviceItem) bool {
	view := deviceNodeView{serverID: item.server, isIngress: item.server == localServerID}
	if view.isIngress {
		view.status = d.host.LocalServerSnapshot().Status
	}
	card := d.deviceNodeCard(view)
	return card != nil && card.Capabilities.OpenFilesLow
}

// deviceLinkStatus is the status of a device by the link to it.
func (d *Controller) deviceLinkStatus(tx locales.Messages, p kit.Palette, item deviceItem) deviceStatus {
	now := time.Now()
	switch {
	case item.self:
		snap := d.host.LocalServerSnapshot()
		switch {
		case snap.Ops.Connected:
			return deviceStatus{dot: p.Success, word: tx.DevicesStatusOnline(), known: true, online: true}
		case snap.Ops.Connecting:
			return deviceStatus{dot: p.Warning, pulsing: true, word: tx.DevicesStatusStarting(), known: true}
		}
		return deviceStatus{dot: p.Danger, word: tx.DevicesStatusNotRunning(), known: true, problem: "stopped"}
	case item.server == localServerID:
		// A phone's computer.
		snap := d.host.LocalServerSnapshot()
		switch {
		case snap.Ops.Connected:
			st := deviceStatus{dot: p.Success, word: tx.DevicesStatusOnline(), known: true, online: true}
			if _, _, route, _, _ := d.host.ActiveGatewaySummary(); kit.IsRelayPath(route) {
				st.dot, st.slow, st.problem = p.Warning, true, "slow"
				st.word += " · " + tx.DevicesStatusSlowLink()
			}
			return st
		case snap.Ops.Connecting:
			return deviceStatus{dot: p.Warning, pulsing: true, word: tx.SidebarConnecting(), known: true}
		}
		return deviceStatus{dot: p.Muted, word: offlineWord(tx, now, d.host.IngressPresence()), known: true, problem: "offline"}
	case item.rec == nil:
		// Nothing here dials it, so its status is unknown; say what it is
		// unless its name already does.
		word := deviceKindText(tx, item.kind)
		if strings.EqualFold(word, item.name) {
			word = ""
		}
		return deviceStatus{dot: p.Muted.Alpha(.5), word: word}
	}
	rec := *item.rec
	conn, _ := d.host.RemoteConnSnapshot(rec.ID)
	switch {
	case rec.Disabled:
		return deviceStatus{dot: p.Muted.Alpha(.55), word: tx.RemoteStatusDisabled(), known: true, problem: "paused"}
	case conn.Installing:
		return deviceStatus{dot: p.Warning, pulsing: true, word: tx.RemoteStatusInstalling(), known: true}
	case conn.Refused:
		return deviceStatus{dot: p.Danger, word: tx.DevicesStatusNotYours(), known: true, problem: "refused"}
	case conn.LinkState == "update_required":
		return deviceStatus{dot: p.Warning, word: tx.RemoteStatusNeedsUpdate(), known: true, problem: "update"}
	case conn.Presence.State == kongproto.NodePresenceRestarting || conn.LinkState == "restarting":
		return deviceStatus{dot: p.Warning, pulsing: true, word: tx.RemoteStatusRestarting(), known: true}
	case conn.Connected:
		st := deviceStatus{dot: p.Success, word: tx.DevicesStatusOnline(), known: true, online: true}
		if kit.IsRelayPath(conn.LinkPath) {
			st.dot, st.slow, st.problem = p.Warning, true, "slow"
			st.word += " · " + tx.DevicesStatusSlowLink()
		}
		return st
	case d.host.WakeState(rec.ID) == gateway.WakeTrying:
		return deviceStatus{dot: p.Warning, pulsing: true, word: tx.DevicesStatusWaking(), known: true}
	case conn.Connecting:
		return deviceStatus{dot: p.Warning, pulsing: true, word: tx.SidebarConnecting(), known: true}
	}
	return deviceStatus{dot: p.Muted, word: offlineWord(tx, now, conn.Presence), known: true, problem: "offline"}
}

// offlineWord is "Offline", with the time the device was last seen when
// it is known.
func offlineWord(tx locales.Messages, now time.Time, pres PresenceView) string {
	if pres.LastSeenMs <= 0 {
		return tx.DevicesStatusOffline()
	}
	return tx.DevicesStatusOfflineSeen(kit.LastSeenStamp(tx, now, pres.LastSeenMs))
}

// OpenDevicePage opens Settings › Devices › {device}.
func (d *Controller) OpenDevicePage(id string) {
	d.host.ShowDevicesSettings()
	if id != "" {
		d.host.NavigateSettingsSubpage(DevicePageSubpage(id))
	}
	d.host.InvalidateAllWindows()
}

// DevicePageTitle names a device subpage for the Settings header: the
// device's name, or Sharing on its Sharing page.
func (d *Controller) DevicePageTitle(tx locales.Messages, subpage string) string {
	id, rest, ok := parseDeviceSubpage(subpage)
	if !ok {
		return ""
	}
	if rest == deviceSharingPage {
		return tx.DevicesSharing()
	}
	if item, ok := d.deviceItemByID(tx, id); ok {
		return item.name
	}
	return tx.DevicesUnnamed()
}

// renderDeviceList is Your devices: one row per device, this device first,
// and what every device in the list may do.
func (d *Controller) renderDeviceList(p kit.Palette, card s.Color, tx locales.Messages, items []deviceItem) {
	running := live.Of(func() map[string]int { return d.host.RunningChatsByDevice() })
	kit.SettingsHeadingRow(p, tx.DevicesYourDevicesHeading(), func() {
		ui.Box().Style(s.Grow(1))
		live.Show(func() bool { return d.host.CanAddDevice() }, func() {
			kit.SettingsButton("devices-add-device", p, tx.DevicesAddDevice()).
				Style(s.MinHeight(kit.WorkspaceControlSize(28))).
				OnClick(func() { d.OpenAddDevice("") })
		})
	}, true)
	kit.SettingsCard(card, func() {
		for i, item := range items {
			if i > 0 {
				kit.SettingsRule(p)
			}
			live.View(func() {
				d.renderDeviceListRow(p, tx, item, live.Read(func() int { return running()[item.server] }))
			})
		}
	})
	kit.SettingsFootnote(p, tx.DevicesListFootnote())
}

// renderDeviceListRow is one device: its icon, name, status, and how many
// chats run there. Clicking it opens its page.
func (d *Controller) renderDeviceListRow(p kit.Palette, tx locales.Messages, item deviceItem, running int) {
	live.View(func() {
		st := live.Read(func() deviceStatus { return d.deviceItemStatus(tx, p, item) })
		touch := kit.UsesTouchControls() || kit.IsPhoneWorkspace()
		minH := float32(44)
		nameSize := kit.FontBody
		if touch {
			minH, nameSize = 54, kit.FontHeading
		}
		row := ui.ButtonBase().Key("device-row-"+item.id).Label(item.name).Style(s.AlignSelf(s.Stretch), s.MinHeight(minH-6), s.Margin(3, -10), s.Padding(6, 10), s.Radius(8), s.Gap(10), s.Align(s.Center), s.Justify(s.Start))
		row.Style(s.Hover(s.Background(p.Hover)))
		row.Style(s.Pressed(s.Background(p.Pressed)))
		kit.ApplyHoverColorTransition(row)
		kit.ApplyTouchPressScale(row, 0.985, kit.MotionContextDisabled())
		row.Children(func() {
			kit.PlatformDeviceIcon(item.kind).DrawView(18, p.Muted, 0, true)
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(item.name).Style(s.FontSize(nameSize), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
				if item.self {
					live.View(func() {
						deviceBadge(p, live.Read(func() string { return d.thisDeviceBadge(tx) }))
					})
				}
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(func() {
				if st.known {
					kit.RenderPixelStateDot(7, st.dot, st.dot.Mix(s.Hex("#ffffff"), 0.28), st.pulsing, kit.MotionContextDisabled())
				}
				statusCol := p.Muted
				if st.problem == "refused" || st.problem == "stopped" {
					statusCol = p.Danger
				}
				ui.Text(st.word).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(statusCol), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			})
			if running > 0 && !kit.IsPhoneWorkspace() {
				ui.Text(tx.DevicesChatsRunning(running)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true), s.Width(104), s.TextAlign(s.End))
			}
			kit.ForwardIcon.StandardView(p.Muted)
		})
		row.OnClick(func() {
			kit.PlayTouchHapticSelection()
			d.host.NavigateSettingsSubpage(DevicePageSubpage(item.id))
		})
	})
}

func deviceBadge(p kit.Palette, label string) {
	ui.Box().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Background(p.Accent.Alpha(.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
	})
}

// renderDeviceSubpage is a device's page, or its Sharing page.
func (d *Controller) renderDeviceSubpage(p kit.Palette, card s.Color, id, rest string) {
	tx := d.host.Tx()
	item, ok := live.Two(func() (deviceItem, bool) { return d.deviceItemByID(tx, id) })
	live.Show(func() bool { return !ok() }, func() {
		// It was removed, or a phone went through another computer: the
		// page has nothing to show any more.
		kit.SettingsCard(card, func() {
			kit.SettingsRow(p, tx.DevicesUnnamed(), tx.RemoteStatusOffline(), nil)
		})
	}, func() {
		if rest == deviceSharingPage {
			live.Show(func() bool { return item().self || (!d.host.IsDesktopPlatform() && item().server == localServerID) }, func() {
				d.RenderRemoteHostSettingsSection(p, card, true)
			}, func() {
				live.Show(func() bool { return item().server != "" }, func() {
					live.View(func() {
						d.host.RenderRemoteNodeSharedDesktopSubpage(p, card, live.Read(func() string { return item().server }))
					})
				})
			})
			return
		}
		st := live.Read(func() deviceStatus { return d.deviceItemStatus(tx, p, item()) })
		d.renderDevicePageHeader(p, card, tx, item, st)
		if live.Read(func() bool { return item().server != "" }) {
			view := live.Read(func() deviceNodeView { return d.buildDeviceNodeView(tx, item().server) })
			d.renderDeviceAttributes(p, card, tx, view)
			live.View(func() {
				d.renderDeviceChats(p, card, tx, live.Read(item))
				d.renderDeviceSettingsLinks(p, card, tx, live.Read(item), live.Read(func() bool { return item().self || st.online }))
			})
		}
		d.renderDevicePageFooter(p, card, tx, live.Read(item))
	})
}

// renderDevicePageHeader is the device's icon, name (renamed in place),
// status, what to do when something is wrong, and what to do with it.
func (d *Controller) renderDevicePageHeader(p kit.Palette, card s.Color, tx locales.Messages, item func() deviceItem, st deviceStatus) {
	kit.SettingsCard(card, func() {
		live.View(func() {
			ui.Row().Key("device-page-header-"+item().id).Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(12), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Width(40), s.Height(40), s.Radius(10), s.Background(p.Text.Alpha(.05)), s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.08)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					live.View(func() {
						kit.PlatformDeviceIcon(live.Read(func() string { return item().kind })).DrawView(22, p.Text, 0, true)
					})
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
					d.renderDeviceName(p, tx, item)
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						if st.known {
							kit.RenderPixelStateDot(8, st.dot, st.dot.Mix(s.Hex("#ffffff"), 0.28), st.pulsing, kit.MotionContextDisabled())
						}
						ui.Text(st.word).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
					})
				})
			})
			live.View(func() {
				if sentence := live.Read(func() string { return d.deviceProblem(tx, item(), st) }); sentence != "" {
					kit.SettingsRule(p)
					kit.SettingsRow(p, sentence, "", func() {
						live.View(func() {
							d.renderDeviceProblemButton(p, tx, live.Read(item), st)
						})
					})
				}
				d.renderLocalUpdateRow(p, live.Read(item))
			})
			live.Show(func() bool { return item().server != "" }, func() {
				kit.SettingsRule(p)
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8), s.Wrap(true), s.Align(s.Center)).Children(func() {
					usable := st.online || st.slow
					live.View(func() {
						kit.SettingsButton(live.Read(func() string { return "device-new-chat-" + item().id }), p, tx.DevicesNewChatHere()).
							Disabled(!usable).
							OnClick(func() { d.host.NewChatOnDevice(item().server) })
					})
					live.Show(func() bool { return d.deviceCanOpenDesktop(item()) }, func() {
						live.View(func() {
							kit.SettingsButton(live.Read(func() string { return "device-open-desktop-" + item().id }), p, tx.DevicesOpenDesktop()).
								Disabled(!usable).
								OnClick(func() {
									if item().rec == nil {
										d.host.OpenIngressRemoteDesktop()
										return
									}
									d.host.OpenRemoteDesktopForHost(*item().rec)
								})
						})
					})
					live.View(func() {
						kit.SettingsButton(live.Read(func() string { return "device-browse-files-" + item().id }), p, tx.DevicesBrowseFiles()).
							Disabled(!usable).
							OnClick(func() { d.host.OpenDeviceFiles(item().server) })
					})
				})
			})
		})
	})
}

// deviceCanOpenDesktop reports whether the page offers the device's screen:
// never this device's own, and the computer a phone goes through, which has no
// saved record, like any other.
func (d *Controller) deviceCanOpenDesktop(item deviceItem) bool {
	if item.rec == nil {
		return !item.self && item.server == localServerID && d.host.TargetSupportsRemoteDesktop(localServerID)
	}
	rec := *item.rec
	conn, _ := d.host.RemoteConnSnapshot(rec.ID)
	return (!conn.StatusFlags.HasCapabilities && rec.Card == nil) || d.host.TargetSupportsRemoteDesktop(rec.ID)
}
