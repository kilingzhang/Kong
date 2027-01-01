package devices

import (
	"context"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// AddDeviceState is the Add Device sheet, or the Connect panel on a device
// with nothing yet (docs/specs/devices.md 3.4): this device's open link and
// its QR code.
type AddDeviceState struct {
	Open bool
	// Connect shows the Connect panel instead of Add Device: this device
	// has no devices yet, or was removed.
	Connect     bool
	Link        kongproto.DevicesLink
	QR          *ui.Bitmap
	ShowQR      bool
	Loading     bool
	Err         string
	CopiedUntil time.Time
	// copyWhenReady copies the link once the server made it.
	copyWhenReady func(string)
}

// OpenAddDevice opens the Add Device sheet, or the Connect panel on a device
// with nothing yet.
func (d *Controller) OpenAddDevice(string) {
	st := &d.AddDevice
	*st = AddDeviceState{Open: true, Connect: !d.connected()}
	d.moveOnFromAsks()
	d.Ask.lookedAt = time.Now()
	d.DiscoverRemoteHostsAsync()
	d.host.InvalidateAllWindows()
}

// connected reports whether this device is one of the user's devices with
// at least one other.
func (d *Controller) connected() bool {
	return d.hasOtherDevices() && !d.selfRemoved()
}

// linkValid reports whether the sheet holds a link that still works.
func (st *AddDeviceState) linkValid() bool {
	return st.Link.Link != "" && time.Now().Before(st.Link.ExpiresAt)
}

// requestAddDeviceLink asks this device's server for a new link.
func (d *Controller) requestAddDeviceLink() {
	st := &d.AddDevice
	if st.Loading {
		return
	}
	st.Loading = true
	st.Err = ""
	gen := d.host.LocalServerSnapshot().Gen
	d.host.InvalidateAllWindows()
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		link, err := client.DevicesLink(ctx)
		var bitmap *ui.Bitmap
		if err == nil {
			var qr *qrcode.QRCode
			if qr, err = qrcode.New(link.Link, qrcode.Medium); err == nil {
				bitmap = ui.NewBitmap(qr.Image(448))
			}
		}
		mygo.RunOnMain(func() {
			if d.host.LocalServerSnapshot().Gen != gen || !st.Open {
				return
			}
			st.Loading = false
			if err != nil {
				st.Err = d.host.FormatAppError(err)
				st.copyWhenReady = nil
				d.host.InvalidateAllWindows()
				return
			}
			st.Link, st.QR = link, bitmap
			if copyTo := st.copyWhenReady; copyTo != nil {
				st.copyWhenReady = nil
				copyTo(link.Link)
				st.CopiedUntil = time.Now().Add(2 * time.Second)
			}
			d.host.InvalidateAllWindows()
		})
		return nil
	})
}

// copyAddDeviceLink copies the link, making one first when needed.
func (d *Controller) copyAddDeviceLink(services ui.Services) {
	st := &d.AddDevice
	if !st.linkValid() {
		st.copyWhenReady = services.WriteClipboard
		d.requestAddDeviceLink()
		return
	}
	services.WriteClipboard(st.Link.Link)
	st.CopiedUntil = time.Now().Add(2 * time.Second)
	d.host.InvalidateAllWindows()
}

// toggleAddDeviceQR shows or hides the QR code, making a link first when
// needed.
func (d *Controller) toggleAddDeviceQR() {
	st := &d.AddDevice
	st.ShowQR = !st.ShowQR
	if st.ShowQR && !st.linkValid() {
		d.requestAddDeviceLink()
	}
	d.host.InvalidateAllWindows()
}

// CloseAddDevice closes the sheet, its link, and the asks it left waiting.
func (d *Controller) CloseAddDevice() {
	st := &d.AddDevice
	hadLink := st.Link.Link != ""
	*st = AddDeviceState{}
	d.cancelWaitingAsks()
	d.moveOnFromAsks()
	d.host.InvalidateAllWindows()
	if !hadLink {
		return
	}
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		return client.DevicesLinkCancel(ctx)
	})
}

// DropAddDeviceCode closes the sheet without asking the server, when the
// server that made the link went away.
func (d *Controller) DropAddDeviceCode() {
	d.AddDevice = AddDeviceState{}
}

// NoteDeviceJoined redraws once a device joined by asking this device or
// with its link; the rows and the list show it.
func (d *Controller) NoteDeviceJoined(serverID string, entry kongproto.DeviceEntry) {
	if kit.NormalizeServerID(serverID) != localServerID {
		return
	}
	if d.AddDevice.Open && d.AddDevice.Link.Link != "" && entry.AddedVia == kongproto.DeviceAddedLink {
		// The link is used up.
		d.AddDevice.Link, d.AddDevice.QR, d.AddDevice.ShowQR = kongproto.DevicesLink{}, nil, false
	}
	d.host.InvalidateAllWindows()
}

// accountLine says how devices of the same account come in.
func accountLine(tx locales.Messages) string {
	if runtime.GOOS == "darwin" || !kit.PlatformDesktop {
		return tx.DevicesAccountLineICloud()
	}
	return tx.DevicesAccountLineTailscale()
}

// RenderAddDeviceSheet renders the Add Device sheet when open.
func (d *Controller) RenderAddDeviceSheet(c *ui.Context, p kit.Palette) {
	st := &d.AddDevice
	if !st.Open {
		return
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	dismiss := d.CloseAddDevice
	kit.DialogBase(c.Key("add-device-sheet"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha, shadowAlpha, borderAlpha := float32(.30), float32(.26), float32(.13)
		if t.Dark {
			scrimAlpha, shadowAlpha, borderAlpha = .58, .54, .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 440)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "add-device-sheet", Sheet: sheet, Open: &st.Open, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)
			if st.Connect {
				d.renderConnectBody(c, p, connectOpts{onDone: dismiss})
				return
			}
			d.renderAddBody(c, p)
			btnH := d.host.TouchControlSize(c, 30)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, "add-device-done", p, d.host.Tx(c).DevicesDone()).Height(btnH).OnClick(dismiss)
			})
		})
	})
}

// renderAddBody is the Add Device sheet: the account line, the devices on
// this network, and the ways for a device somewhere else.
func (d *Controller) renderAddBody(c *ui.Context, p kit.Palette) {
	tx := d.host.Tx(c)
	st := &d.AddDevice
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	btnH := d.host.TouchControlSize(c, 30)
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, tx.DevicesAddDeviceTitle()).Role(ui.RoleHeading).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		ui.Text(c, accountLine(tx)).FontSize(kit.FontLabel).TextColor(p.Muted)
	})
	d.renderNearbyAskList(c, p, tx.DevicesOnThisNetwork(), false)

	ui.Column(c).FillWidth().Gap(8).Children(func() {
		renderSheetSectionLabel(c, p, tx.DevicesSomewhereElse())
		services := c.Services()
		ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
			linkLbl := tx.DevicesAddDeviceCopyLink()
			if time.Now().Before(st.CopiedUntil) {
				linkLbl = tx.ServerCopied()
			}
			kit.SettingsButton(c, "add-device-copy-link", p, linkLbl).Height(btnH).
				Disabled(st.Loading && st.copyWhenReady != nil).
				OnClick(func() { d.copyAddDeviceLink(services) })
			qrLbl := tx.DevicesShowQRCode()
			if st.ShowQR {
				qrLbl = tx.DevicesHideQRCode()
			}
			kit.SettingsButton(c, "add-device-show-qr", p, qrLbl).Height(btnH).OnClick(d.toggleAddDeviceQR)
			if d.host.TargetSupportsSSHOutbound(localServerID) {
				kit.SettingsButton(c, "add-device-ssh", p, tx.DevicesAddDeviceSSH()).Height(btnH).OnClick(func() {
					d.CloseAddDevice()
					d.OpenAddRemoteHostModal()
				})
			}
		})
		if st.Err != "" {
			kit.ServerErrorRow(c, "add-device-err", p, tx, st.Err, func() {
				st.Err = ""
				d.host.InvalidateAllWindows()
			})
		}
		if st.ShowQR {
			ui.Column(c.Key("add-device-qr")).FillWidth().Padding(12).Radius(10).Background(trackColor).Gap(10).AlignItems(ui.Center).Children(func() {
				switch {
				case st.QR != nil && st.linkValid():
					ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
						ui.Image(c, st.QR).Size(168, 168).Radius(6)
					})
				case st.Loading:
					ui.Text(c, tx.DevicesAddDeviceLoading()).FontSize(kit.FontLabel).TextColor(p.Muted)
				}
				ui.Text(c, tx.DevicesAddDeviceQRHint()).FontSize(kit.FontLabel).TextColor(p.Muted).TextAlign(ui.Center)
			})
		} else if st.linkValid() || st.copyWhenReady != nil {
			ui.Text(c, tx.DevicesAddDeviceQRHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
	})
}

// connectOpts shapes the Connect panel for where it shows.
type connectOpts struct {
	// onSkip adds Skip for Now (onboarding).
	onSkip func()
	// onDone closes the panel once this device is connected.
	onDone func()
	// inline drops the title, for a page that has its own.
	inline bool
}

// renderConnectBody is the Connect panel: a device with nothing yet picks a
// nearby device and clicks Connect, or pastes or scans a link; once it is
// connected it lists the devices it reaches.
func (d *Controller) renderConnectBody(c *ui.Context, p kit.Palette, o connectOpts) {
	tx := d.host.Tx(c)
	btnH := d.host.TouchControlSize(c, 32)
	if d.connected() {
		d.renderConnected(c, p, o, btnH)
		return
	}
	if !o.inline {
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Text(c, tx.DevicesConnectTitle()).Role(ui.RoleHeading).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
			ui.Text(c, accountLine(tx)).FontSize(kit.FontLabel).TextColor(p.Muted)
		})
	} else {
		ui.Text(c, accountLine(tx)).FontSize(kit.FontLabel).TextColor(p.Muted)
	}
	d.renderNearbyAskList(c, p, tx.DevicesNearbyHeading(), true)
	services := c.Services()
	ui.Row(c).FillWidth().Wrap().Gap(8).AlignItems(ui.Center).Children(func() {
		if !d.host.IsDesktopPlatform() {
			kit.SettingsButton(c, "connect-scan-qr", p, tx.RemoteScanQR()).Height(btnH).OnClick(d.host.OpenMobileQRScanner)
		}
		kit.SettingsButton(c, "connect-paste-link", p, tx.DevicesJoinPasteLink()).Height(btnH).
			OnClick(func() { d.JoinWithLink(services.ReadClipboard()) })
		ui.Box(c).Grow(1)
		if o.onSkip != nil {
			kit.SettingsButton(c, "connect-skip", p, tx.DevicesConnectSkip()).Height(btnH).OnClick(o.onSkip)
		} else if o.onDone != nil {
			kit.SettingsButton(c, "connect-close", p, tx.DevicesClose()).Height(btnH).OnClick(o.onDone)
		}
	})
}

// renderConnected is the Connect panel once this device reaches the user's
// devices: their names, and Done.
func (d *Controller) renderConnected(c *ui.Context, p kit.Palette, o connectOpts, btnH float32) {
	tx := d.host.Tx(c)
	list := d.host.Devices()
	ui.Column(c.Key("connect-connected")).FillWidth().Gap(10).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(28, 28).Radius(14).Background(p.Success.Alpha(.16)).Center().Shrink(0).Children(func() {
				kit.CopiedIcon.StandardView(c, p.Success)
			})
			ui.Text(c, tx.DevicesConnectedTitle()).Role(ui.RoleHeading).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
		})
		ui.Text(c, tx.DevicesConnectedBody()).FontSize(kit.FontBody).TextColor(p.Muted)
		ui.Column(c).FillWidth().Gap(4).Padding(0, 0, 0, 38).Children(func() {
			for _, e := range list.Devices {
				if e.Removed || e.Key == list.Self {
					continue
				}
				ui.Text(c, kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), e.Name)).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…")
			}
		})
		done := o.onDone
		if done == nil {
			done = o.onSkip
		}
		if done != nil {
			ui.Row(c).FillWidth().Children(func() {
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, "connect-done", p, tx.DevicesDone()).Height(btnH).OnClick(done)
			})
		}
	})
}

func renderSheetSectionLabel(c *ui.Context, p kit.Palette, label string) {
	ui.Text(c, label).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
}

// renderNearbyAskList lists the devices on this network with Add (or
// Connect) each, and in place of the button what the ask is doing: the
// number to check, the device added, or why it was not.
func (d *Controller) renderNearbyAskList(c *ui.Context, p kit.Palette, heading string, connect bool) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	d.keepLooking()
	nearby := d.nearbyAskItems()
	looking := d.RemoteHosts.Disc.DiscoverLoading
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			renderSheetSectionLabel(c, p, heading)
			if looking && len(nearby) > 0 {
				kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, d.host.MotionDisabled(c))
				ui.Text(c, tx.DevicesNearbyLooking()).FontSize(kit.FontCaption).TextColor(p.Muted)
			}
		})
		if len(nearby) > 0 {
			ui.Column(c.Key("nearby-ask-list")).FillWidth().Radius(10).Background(trackColor).Padding(2, 12).Children(func() {
				for i, item := range nearby {
					if i > 0 {
						kit.SettingsRule(c, p)
					}
					d.renderNearbyAskRow(c, p, tx, item, connect)
				}
			})
		} else if st := d.RemoteHosts.Disc; !looking && (st.DiscoverErr != "" || st.DiscoverTimedOut) {
			d.renderDiscoverError(c, p, tx)
		} else {
			// The list keeps looking while it shows (keepLooking).
			ui.Row(c.Key("nearby-ask-empty")).FillWidth().Radius(10).Background(trackColor).Padding(14, 12).Gap(8).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, d.host.MotionDisabled(c))
				ui.Text(c, tx.DevicesNearbyLooking()).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
		}
		ui.Text(c, tx.DevicesNearbyHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
	})
}

// nearbyAskItems lists the nearby devices in the order they were found,
// once each. A device an ask from here added a moment ago keeps its place,
// so its row says so.
func (d *Controller) nearbyAskItems() []kongproto.DiscoveredHost {
	open := map[string]bool{}
	for _, h := range d.nearbyDevices() {
		open[h.LinkCard().DeviceKey()] = true
	}
	seen := map[string]bool{}
	var out []kongproto.DiscoveredHost
	for _, h := range d.RemoteHosts.Disc.Discovered {
		key := h.LinkCard().DeviceKey()
		if key == "" || seen[key] {
			continue
		}
		if !open[key] {
			if o, ok := d.askFor(key); !ok || o.State != kongproto.AskAdded {
				continue
			}
		}
		seen[key] = true
		out = append(out, h)
	}
	return out
}

// renderNearbyAskRow is one nearby device and its ask.
func (d *Controller) renderNearbyAskRow(c *ui.Context, p kit.Palette, tx locales.Messages, item kongproto.DiscoveredHost, connect bool) {
	t := c.Theme()
	key := item.LinkCard().DeviceKey()
	name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), item.Label)
	o, asked := d.askFor(key)
	btnH := d.host.TouchControlSize(c, 28)
	ui.Column(c.Key("nearby-ask-"+key)).FillWidth().Padding(8, 0).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			switch {
			case asked && o.State == kongproto.AskAdded:
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					kit.CopiedIcon.StandardView(c, p.Success)
					ui.Text(c, tx.DevicesAskAdded()).FontSize(kit.FontLabel).TextColor(p.Success).SingleLine()
				})
			case asked && o.State == kongproto.AskWaiting:
				kit.SettingsButton(c, "nearby-ask-cancel-"+key, p, tx.ServerCancel()).MinHeight(btnH).
					OnClick(func() { d.CancelAsk(key) })
			case asked && o.Done() && o.State != kongproto.AskCanceled:
				kit.SettingsButton(c, "nearby-ask-retry-"+key, p, tx.DevicesAskTryAgain()).MinHeight(btnH).
					OnClick(func() { d.AskNearby(item) })
			case item.Vouched && d.host.IsDesktopPlatform():
				kit.SettingsButton(c, "nearby-add-back-"+key, p, tx.DevicesNearbyAddBack()).MinHeight(btnH).
					OnClick(func() { d.AddBack(item) })
			default:
				label := tx.DevicesNearbyAdd()
				if connect {
					label = tx.DevicesConnect()
				}
				kit.SettingsButton(c, "nearby-ask-"+key, p, label).MinHeight(btnH).
					OnClick(func() { d.AskNearby(item) })
			}
		})
		if !asked {
			return
		}
		switch {
		case o.State == kongproto.AskWaiting && o.Number != "":
			ui.Column(c.Key("nearby-ask-number-" + key)).FillWidth().Gap(2).Children(func() {
				hint := tx.DevicesAskClickAdd(name)
				if o.Joining {
					hint = tx.DevicesAskClickJoin(name)
				}
				ui.Text(c, hint).FontSize(kit.FontLabel).TextColor(p.Muted)
				ui.Text(c, kongproto.FormatAskNumber(o.Number)).FontSize(kit.FontDisplay).FontWeight(kit.WeightStrong).Font(d.host.MonoFontFamily()).TextColor(p.Text).Selectable()
			})
		case o.State == kongproto.AskWaiting:
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				kit.RenderPixelOrbitSpinner(c, 10, t.Dark, p, d.host.MotionDisabled(c))
				ui.Text(c, tx.DevicesAskAsking(name)).FontSize(kit.FontLabel).TextColor(p.Muted)
			})
		case o.Done() && o.State != kongproto.AskAdded && o.State != kongproto.AskCanceled:
			ui.Text(c, askEndedText(tx, o, name)).FontSize(kit.FontLabel).TextColor(p.Warning)
		}
	})
}

// askEndedText says why an ask added nothing.
func askEndedText(tx locales.Messages, o kongproto.DevicesAskOutgoing, name string) string {
	switch o.State {
	case kongproto.AskDeclined:
		return tx.DevicesAskDeclined(name)
	case kongproto.AskExpired:
		return tx.DevicesAskExpired(name)
	}
	switch o.Reason {
	case kongproto.AskReasonNotNearby:
		return tx.DevicesAskNotNearby(name)
	case kongproto.AskReasonBusy:
		return tx.DevicesAskBusy(name)
	case kongproto.AskReasonUnreachable:
		return tx.DevicesAskUnreachable(name)
	case kongproto.AskReasonRefused:
		return tx.DevicesAskRefused(name)
	}
	if o.Error != "" {
		return o.Error
	}
	return tx.DevicesAskUnreachable(name)
}
