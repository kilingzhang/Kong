package devices

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// JoinState is the Join your devices sheet (docs/specs/devices.md 3.4):
// the nearby device whose code the user enters, or a link.
type JoinState struct {
	Open   bool
	Target kongproto.DiscoveredHost
	Code   string
	Saving bool
	Err    string
}

// joinTimeout covers bringing up a link to a device first seen nearby or in
// a link, and its answer.
const joinTimeout = 40 * time.Second

// OpenJoin opens the join sheet, with target preselected when it names a
// nearby device.
func (d *Controller) OpenJoin(target kongproto.DiscoveredHost) {
	st := &d.Join
	st.Open = true
	st.Target = target
	st.Code = ""
	st.Err = ""
	st.Saving = false
	if len(d.nearbyDevices()) == 0 {
		d.DiscoverRemoteHostsAsync()
	}
	d.host.InvalidateAllWindows()
}

func (d *Controller) closeJoin() {
	d.Join = JoinState{}
	d.host.InvalidateAllWindows()
}

// SubmitJoin joins the devices of the chosen nearby device with its code.
func (d *Controller) SubmitJoin() {
	st := &d.Join
	code := strings.ReplaceAll(strings.TrimSpace(st.Code), " ", "")
	card := st.Target.LinkCard()
	if st.Saving || card.DeviceKey() == "" || !kongproto.ValidJoinCode(code) {
		return
	}
	d.runJoin(kongproto.DevicesJoinInput{Card: &card, Code: code}, "")
}

// JoinWithLink joins the user's devices with a kong://join link, pasted or
// scanned. A phone joins as itself; a computer through its own server.
func (d *Controller) JoinWithLink(raw string) {
	raw = strings.TrimSpace(raw)
	if _, err := kongproto.ParseJoinLink(raw); err != nil {
		msg := d.host.Msg().DevicesJoinNoLink()
		if d.Join.Open {
			d.Join.Err = msg
			d.host.InvalidateAllWindows()
			return
		}
		d.host.ActionBlockedToast(d.host.Msg().DevicesJoinTitle(), msg)
		return
	}
	d.runJoin(kongproto.DevicesJoinInput{Link: raw}, raw)
}

// runJoin sends a join and shows its outcome. rawLink is kept for later when
// a phone has no gateway store yet.
func (d *Controller) runJoin(in kongproto.DevicesJoinInput, rawLink string) {
	st := &d.Join
	desktop := d.host.IsDesktopPlatform()
	store := d.host.BootstrapStore()
	if !desktop && store == nil {
		if rawLink != "" {
			d.host.SetPendingOpenURL(rawLink)
		}
		return
	}
	if desktop && !d.host.HasControlBackendFor(localServerID) {
		d.showJoinError(d.host.Msg().SidebarNotConnected())
		return
	}
	st.Saving = true
	st.Err = ""
	target := st.Target
	d.host.InvalidateAllWindows()
	name := d.host.RemoteClientLabelLookup()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), joinTimeout)
		defer cancel()
		var gwID string
		var err error
		if desktop {
			var out kongproto.DevicesListOutput
			err = d.host.CallServerNode(ctx, localServerID, kongproto.DevicesJoinMethod, in, &out)
		} else {
			var gw gateway.BootstrapGateway
			gw, err = gateway.JoinFromPhone(ctx, store, in, name(ctx))
			gwID = gw.ID
		}
		d.host.RunHubUIUpdate(func() {
			st.Saving = false
			if err != nil {
				d.showJoinError(d.host.FormatAppError(err))
				return
			}
			d.closeJoin()
			if target.HostID != "" {
				d.removeDiscoveredHost(target)
			}
			if desktop {
				d.host.RefreshDevicesAsync()
				d.host.SyncRemoteHostsFromLocalServer()
			} else {
				d.host.SwitchIngressGatewayAsync(gwID)
			}
		})
	}()
}

func (d *Controller) showJoinError(msg string) {
	if d.Join.Open {
		d.Join.Err = msg
		d.host.InvalidateAllWindows()
		return
	}
	d.host.ActionBlockedToast(d.host.Msg().DevicesJoinTitle(), msg)
}

// AddBack adds a removed device the user's account vouches for, without a
// code.
func (d *Controller) AddBack(item kongproto.DiscoveredHost) {
	key := item.LinkCard().DeviceKey()
	if key == "" || !d.host.HasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongproto.DevicesChangeOutput
		err := d.host.CallServerNode(ctx, localServerID, kongproto.DevicesAddMethod, kongproto.DevicesAddInput{Device: key}, &out)
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.SetDiscoverError(err)
				d.host.InvalidateAllWindows()
				return
			}
			d.removeDiscoveredHost(item)
			d.host.RefreshDevicesAsync()
			d.host.SyncRemoteHostsFromLocalServer()
		})
	}()
}

// nearbyDevices returns the devices found nearby that are not yet the
// user's devices.
func (d *Controller) nearbyDevices() []kongproto.DiscoveredHost {
	list := d.host.Devices()
	members := make(map[string]bool, len(list.Devices))
	for _, e := range list.Devices {
		if !e.Removed {
			members[e.Key] = true
		}
	}
	var out []kongproto.DiscoveredHost
	for _, item := range d.RemoteHosts.Disc.Discovered {
		key := item.LinkCard().DeviceKey()
		if key == "" || members[key] || key == list.Self {
			continue
		}
		out = append(out, item)
	}
	return out
}

// hasOtherDevices reports whether this device's list holds another device:
// a device without one joins, a device with one adds.
func (d *Controller) hasOtherDevices() bool {
	list := d.host.Devices()
	for _, e := range list.Devices {
		if !e.Removed && e.Key != list.Self {
			return true
		}
	}
	return false
}

// RenderJoinSheet renders the Join your devices sheet when open.
func (d *Controller) RenderJoinSheet(c *ui.Context, p kit.Palette) {
	st := &d.Join
	if !st.Open {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, selectedColor, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	ui.DialogBase(c.Key("join-devices-sheet"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "join-devices-sheet", Sheet: sheet, Open: &st.Open, OnDismiss: d.closeJoin, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, d.closeJoin)
			targetKey := st.Target.LinkCard().DeviceKey()
			targetName := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), st.Target.Label)
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.DevicesJoinTitle()).FontSize(15).FontWeight(600).TextColor(p.Text)
				prompt := tx.DevicesJoinPrompt()
				if targetKey != "" {
					prompt = tx.DevicesJoinCodeFor(targetName)
				}
				ui.Text(c, prompt).FontSize(12).TextColor(p.Muted)
			})

			nearby := d.nearbyDevices()
			if len(nearby) > 0 {
				ui.Column(c).FillWidth().Radius(10).Background(trackColor).Padding(4).Gap(2).Children(func() {
					for _, item := range nearby {
						cur := item
						key := cur.LinkCard().DeviceKey()
						name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), cur.Label)
						row := ui.ButtonBase(c.Key("join-nearby-"+key)).FillWidth().MinHeight(d.host.TouchControlSize(c, 32)).
							Padding(6, 10).Radius(8).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
							Label(name).AccessSelected(key == targetKey)
						if key == targetKey {
							row.Background(selectedColor)
						} else if kit.TouchHover(c, row) {
							row.Background(p.Hover)
						}
						row.Children(func() {
							ui.Text(c, name).FontSize(13).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Text(c, discoverySourceBadgeText(tx, cur.Source)).FontSize(11).TextColor(p.Muted).SingleLine()
							if key == targetKey {
								kit.CopiedIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
						row.OnClick(func() {
							st.Target = cur
							st.Err = ""
							d.host.InvalidateAllWindows()
						})
					}
				})
			} else if targetKey == "" {
				msg := tx.DevicesJoinNoNearby()
				if d.RemoteHosts.Disc.DiscoverLoading {
					msg = tx.DiscoverScanning()
				}
				ui.Text(c, msg).FontSize(12).TextColor(p.Muted)
			}

			if targetKey != "" {
				kit.SettingsTextField(c, "join-code-input", &st.Code, tx.DevicesAddDeviceCodeLabel(), tx.DevicesJoinCodePlaceholder(), 0).
					FillWidth().AutoFocus().FontSize(20).FontWeight(600).Font(d.host.MonoFontFamily()).
					OnSubmit(d.SubmitJoin)
			}
			if st.Err != "" {
				kit.ServerErrorRow(c, "join-err", p, tx, st.Err, func() {
					st.Err = ""
					d.host.InvalidateAllWindows()
				})
			}
			code := strings.ReplaceAll(strings.TrimSpace(st.Code), " ", "")
			services := c.Services()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "join-paste-link", p, tx.DevicesJoinPasteLink()).Height(btnH).
					Disabled(st.Saving).
					OnClick(func() { d.JoinWithLink(services.ReadClipboard()) })
				if !d.host.IsDesktopPlatform() {
					kit.SettingsButton(c, "join-scan-qr", p, tx.RemoteScanQR()).Height(btnH).
						Disabled(st.Saving).
						OnClick(d.host.OpenMobileQRScanner)
				}
				ui.Box(c).Grow(1)
				kit.SettingsButton(c, "join-cancel", p, tx.ServerCancel()).Height(btnH).OnClick(d.closeJoin)
				if targetKey != "" {
					label := tx.DevicesJoinSubmit()
					if st.Saving {
						label = tx.DevicesJoinJoining()
					}
					kit.SettingsPrimaryButton(c, "join-submit", p, label).Height(btnH).
						Disabled(st.Saving || !kongproto.ValidJoinCode(code)).
						OnClick(d.SubmitJoin)
				}
			})
		})
	})
}
