package devices

import (
	"context"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
func (d *Controller) copyAddDeviceLink(services *ui.Context) {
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
func (d *Controller) RenderAddDeviceSheet(p kit.Palette) {
	st := &d.AddDevice
	t := kit.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	dismiss := d.CloseAddDevice
	scrimAlpha, shadowAlpha, borderAlpha := float32(.30), float32(.26), float32(.13)
	if t.Dark {
		scrimAlpha, shadowAlpha, borderAlpha = .58, .54, .18
	}
	kit.Dialog(live.Field(func() *bool { return &st.Open }), kit.DialogOpts{
		Key:   "add-device-room.Sheet",
		Width: 440, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 14,
		Ground: popupColor, Edge: s.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: s.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: s.Hex("#000000").Alpha(shadowAlpha)},
		Shut: dismiss,
	}, func(_ ui.Element, _ kit.DialogRoom) {
		ui.Shortcut(0, ui.KeyEscape, dismiss)
		live.Show(func() bool { return st.Connect }, func() {
			d.renderConnectBody(p, connectOpts{onDone: dismiss})
		}, func() {
			d.renderAddBody(p)
			btnH := kit.WorkspaceControlSize(30)
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Box().Style(s.Grow(1))
				kit.SettingsPrimaryButton("add-device-done", p, d.host.Tx().DevicesDone()).Style(s.Height(btnH)).OnClick(dismiss)
			})
		})
	})

}

// renderAddBody is the Add Device sheet: the account line, the devices on
// this network, and the ways for a device somewhere else.
func (d *Controller) renderAddBody(p kit.Palette) {
	c := ui.Current()
	tx := d.host.Tx()
	st := &d.AddDevice
	t := kit.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	btnH := kit.WorkspaceControlSize(30)
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(tx.DevicesAddDeviceTitle()).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		ui.Text(live.Of(func() string { return accountLine(tx) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
	})
	d.renderNearbyAskList(p, tx.DevicesOnThisNetwork(), false)

	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		renderSheetSectionLabel(p, tx.DevicesSomewhereElse())
		services := c
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			linkLbl := live.Of(func() string {
				if time.Now().Before(st.CopiedUntil) {
					return tx.ServerCopied()
				}
				return tx.DevicesAddDeviceCopyLink()
			})
			live.View(func() {
				kit.SettingsButton("add-device-copy-link", p, live.Read(linkLbl)).Style(s.Height(btnH)).
					Disabled(live.Of(func() bool { return st.Loading && st.copyWhenReady != nil })).
					OnClick(func() { d.copyAddDeviceLink(services) })
			})
			qrLbl := live.Of(func() string {
				if st.ShowQR {
					return tx.DevicesHideQRCode()
				}
				return tx.DevicesShowQRCode()
			})
			live.View(func() {
				kit.SettingsButton("add-device-show-qr", p, live.Read(qrLbl)).Style(s.Height(btnH)).OnClick(d.toggleAddDeviceQR)
			})
			live.Show(func() bool { return d.host.TargetSupportsSSHOutbound(localServerID) }, func() {
				kit.SettingsButton("add-device-ssh", p, tx.DevicesAddDeviceSSH()).Style(s.Height(btnH)).OnClick(func() {
					d.CloseAddDevice()
					d.OpenAddRemoteHostModal()
				})
			})
		})
		live.Show(func() bool { return st.Err != "" }, func() {
			live.View(func() {
				kit.ServerErrorRow("add-device-err", p, tx, live.Read(func() string { return st.Err }), func() {
					st.Err = ""
					d.host.InvalidateAllWindows()
				})
			})
		})
		live.Show(func() bool { return st.ShowQR }, func() {
			ui.Column().Key("add-device-qr").Style(s.Width(s.Fill), s.Padding(12), s.Radius(10), s.Background(trackColor), s.Gap(10), s.Align(s.Center)).Children(func() {
				live.View(func() {
					switch {
					case live.Read(func() bool { return st.QR != nil && st.linkValid() }):
						ui.Box().Style(s.Padding(10), s.Radius(12), s.Background(s.Hex("#ffffff")), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.08))).Children(func() {
							ui.Image(st.QR).Style(s.Width(168), s.Height(168), s.Radius(6))
						})
					case live.Read(func() bool { return st.Loading }):
						ui.Text(tx.DevicesAddDeviceLoading()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
					}
				})
				ui.Text(tx.DevicesAddDeviceQRHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.TextAlign(s.Center))
			})
		}, func() {
			live.Show(func() bool { return st.linkValid() || st.copyWhenReady != nil }, func() {
				ui.Text(tx.DevicesAddDeviceQRHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
		})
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
func (d *Controller) renderConnectBody(p kit.Palette, o connectOpts) {
	c := ui.Current()
	tx := d.host.Tx()
	btnH := kit.WorkspaceControlSize(32)
	live.Show(func() bool { return d.connected() }, func() {
		d.renderConnected(p, o, btnH)
	}, func() {
		if !o.inline {
			ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				ui.Text(tx.DevicesConnectTitle()).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
				ui.Text(live.Of(func() string { return accountLine(tx) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
		} else {
			ui.Text(live.Of(func() string { return accountLine(tx) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		}
		d.renderNearbyAskList(p, tx.DevicesNearbyHeading(), true)
		services := c
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8), s.Align(s.Center)).Children(func() {
			if !d.host.IsDesktopPlatform() {
				kit.SettingsButton("connect-scan-qr", p, tx.RemoteScanQR()).Style(s.Height(btnH)).OnClick(d.host.OpenMobileQRScanner)
			}
			kit.SettingsButton("connect-paste-link", p, tx.DevicesJoinPasteLink()).Style(s.Height(btnH)).
				OnClick(func() { d.JoinWithLink(services.Clipboard().Text()) })
			ui.Box().Style(s.Grow(1))
			if o.onSkip != nil {
				kit.SettingsButton("connect-skip", p, tx.DevicesConnectSkip()).Style(s.Height(btnH)).OnClick(o.onSkip)
			} else if o.onDone != nil {
				kit.SettingsButton("connect-close", p, tx.DevicesClose()).Style(s.Height(btnH)).OnClick(o.onDone)
			}
		})
	})
}

// renderConnected is the Connect panel once this device reaches the user's
// devices: their names, and Done.
func (d *Controller) renderConnected(p kit.Palette, o connectOpts, btnH float32) {
	tx := d.host.Tx()
	list := live.Of(func() kongproto.DevicesListOutput { return d.host.Devices() })
	ui.Column().Key("connect-connected").Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(28), s.Height(28), s.Radius(14), s.Background(p.Success.Alpha(.16)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
				kit.CopiedIcon.StandardView(p.Success)
			})
			ui.Text(tx.DevicesConnectedTitle()).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
		})
		ui.Text(tx.DevicesConnectedBody()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.Padding(0, 0, 0, 38)).Children(func() {
			live.View(func() {
				for _, e := range live.Read(func() []kongproto.DeviceEntry { return list().Devices }) {
					if live.Read(func() bool { return e.Removed || e.Key == list().Self }) {
						return
					}
					ui.Text(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), e.Name)).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
		})
		done := o.onDone
		if done == nil {
			done = o.onSkip
		}
		if done != nil {
			ui.Row().Style(s.Width(s.Fill)).Children(func() {
				ui.Box().Style(s.Grow(1))
				kit.SettingsPrimaryButton("connect-done", p, tx.DevicesDone()).Style(s.Height(btnH)).OnClick(done)
			})
		}
	})
}

func renderSheetSectionLabel(p kit.Palette, label string) {
	ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true))
}

// renderNearbyAskList lists the devices on this network with Add (or
// Connect) each, and in place of the button what the ask is doing: the
// number to check, the device added, or why it was not.
func (d *Controller) renderNearbyAskList(p kit.Palette, heading string, connect bool) {
	live.View(func() {
		tx := d.host.Tx()
		t := kit.Theme()
		_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
		live.Sync(func() {
			d.keepLooking()
		})
		nearby := d.nearbyAskItems()
		looking := live.Of(func() bool { return d.RemoteHosts.Disc.DiscoverLoading })
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				renderSheetSectionLabel(p, heading)
				live.Show(func() bool { return looking() && len(nearby) > 0 }, func() {
					kit.RenderPixelOrbitSpinner(10, t.Dark, p, kit.MotionContextDisabled())
					ui.Text(tx.DevicesNearbyLooking()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
				})
			})
			if len(nearby) > 0 {
				ui.Column().Key("nearby-ask-list").Style(s.Width(s.Fill), s.Radius(10), s.Background(trackColor), s.Padding(2, 12)).Children(func() {
					for i, item := range nearby {
						if i > 0 {
							kit.SettingsRule(p)
						}
						d.renderNearbyAskRow(p, tx, item, connect)
					}
				})
			} else if st := live.Read(func() RemoteDiscoveryScanState { return d.RemoteHosts.Disc }); live.Read(func() bool { return !looking() && (st.DiscoverErr != "" || st.DiscoverTimedOut) }) {
				d.renderDiscoverError(p, tx)
			} else {
				// The list keeps looking while it shows (keepLooking).
				ui.Row().Key("nearby-ask-empty").Style(s.Width(s.Fill), s.Radius(10), s.Background(trackColor), s.Padding(14, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
					kit.RenderPixelOrbitSpinner(10, t.Dark, p, kit.MotionContextDisabled())
					ui.Text(tx.DevicesNearbyLooking()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				})
			}
			ui.Text(tx.DevicesNearbyHint()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		})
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
func (d *Controller) renderNearbyAskRow(p kit.Palette, tx locales.Messages, item kongproto.DiscoveredHost, connect bool) {
	live.View(func() {
		t := kit.Theme()
		key := live.Of(func() string { return item.LinkCard().DeviceKey() })
		name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), item.Label)
		o, asked := live.Two(func() (kongproto.DevicesAskOutgoing, bool) { return d.askFor(key()) })
		btnH := kit.WorkspaceControlSize(28)
		ui.Column().Key("nearby-ask-"+key()).Style(s.Width(s.Fill), s.Padding(8, 0), s.Gap(6)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Text(name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
				live.View(func() {
					switch {
					case live.Read(func() bool { return asked() && o().State == kongproto.AskAdded }):
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							kit.CopiedIcon.StandardView(p.Success)
							ui.Text(tx.DevicesAskAdded()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Success), s.SingleLine(true))
						})
					case live.Read(func() bool { return asked() && o().State == kongproto.AskWaiting }):
						live.View(func() {
							kit.SettingsButton(live.Read(func() string { return "nearby-ask-cancel-" + key() }), p, tx.ServerCancel()).Style(s.MinHeight(btnH)).
								OnClick(func() { d.CancelAsk(key()) })
						})
					case live.Read(func() bool { return asked() && o().Done() && o().State != kongproto.AskCanceled }):
						live.View(func() {
							kit.SettingsButton(live.Read(func() string { return "nearby-ask-retry-" + key() }), p, tx.DevicesAskTryAgain()).Style(s.MinHeight(btnH)).
								OnClick(func() { d.AskNearby(item) })
						})
					case item.Vouched && d.host.IsDesktopPlatform():
						live.View(func() {
							kit.SettingsButton(live.Read(func() string { return "nearby-add-back-" + key() }), p, tx.DevicesNearbyAddBack()).Style(s.MinHeight(btnH)).
								OnClick(func() { d.AddBack(item) })
						})
					default:
						label := tx.DevicesNearbyAdd()
						if connect {
							label = tx.DevicesConnect()
						}
						live.View(func() {
							kit.SettingsButton(live.Read(func() string { return "nearby-ask-" + key() }), p, label).Style(s.MinHeight(btnH)).
								OnClick(func() { d.AskNearby(item) })
						})
					}
				})
			})
			live.Show(asked, func() {
				switch {
				case live.Read(func() bool { return o().State == kongproto.AskWaiting && o().Number != "" }):
					ui.Column().Key("nearby-ask-number-"+key()).Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
						hint := live.Of(func() string {
							if o().Joining {
								return tx.DevicesAskClickJoin(name)
							}
							return tx.DevicesAskClickAdd(name)
						})
						ui.Text(hint).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
						ui.Text(live.Of(func() string { return kongproto.FormatAskNumber(o().Number) })).Style(s.FontSize(kit.FontDisplay), s.FontWeight(kit.WeightStrong), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Text)).Selectable()
					})
				case live.Read(func() bool { return o().State == kongproto.AskWaiting }):
					ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
						kit.RenderPixelOrbitSpinner(10, t.Dark, p, kit.MotionContextDisabled())
						ui.Text(tx.DevicesAskAsking(name)).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
					})
				case live.Read(func() bool {
					return o().Done() && o().State != kongproto.AskAdded && o().State != kongproto.AskCanceled
				}):
					ui.Text(live.Of(func() string { return askEndedText(tx, o(), name) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Warning))
				}
			})
		})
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
