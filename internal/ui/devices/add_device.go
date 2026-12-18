package devices

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// AddDeviceState is the Add device sheet (docs/specs/devices.md 3.3): this
// device's open code and link, and the device that joined with them.
type AddDeviceState struct {
	Open bool
	// ForDevice names the nearby device the code is meant for, or "".
	ForDevice       string
	Code            kongproto.DevicesCode
	QR              *ui.Bitmap
	Loading         bool
	Err             string
	Added           string
	CopiedCodeUntil time.Time
	CopiedLinkUntil time.Time
	tickStop        chan struct{}
}

// OpenAddDevice opens the Add device sheet with a new code of this device.
// forDevice names the nearby device the code is for, or is "".
func (d *Controller) OpenAddDevice(forDevice string) {
	st := &d.AddDevice
	st.Open = true
	st.ForDevice = strings.TrimSpace(forDevice)
	st.Added = ""
	d.requestAddDeviceCode()
}

// requestAddDeviceCode asks this device's server for a new code.
func (d *Controller) requestAddDeviceCode() {
	st := &d.AddDevice
	d.stopAddDeviceTicker()
	st.Loading = true
	st.Err = ""
	st.QR = nil
	st.Code = kongproto.DevicesCode{}
	gen := d.host.LocalServerSnapshot().Gen
	d.host.InvalidateAllWindows()
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		code, err := client.DevicesCode(ctx)
		var bitmap *ui.Bitmap
		if err == nil {
			var qr *qrcode.QRCode
			if qr, err = qrcode.New(code.Link, qrcode.Medium); err == nil {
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
				d.host.InvalidateAllWindows()
				return
			}
			st.Code = code
			st.QR = bitmap
			d.startAddDeviceTicker(code.ExpiresAt)
			d.host.InvalidateAllWindows()
		})
		return nil
	})
}

// startAddDeviceTicker redraws the countdown every second until the code
// expires or the sheet closes.
func (d *Controller) startAddDeviceTicker(exp time.Time) {
	if !d.host.RuntimeReady() {
		return
	}
	stop := make(chan struct{})
	d.AddDevice.tickStop = stop
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				d.host.RunHubUIUpdate(d.host.InvalidateAllWindows)
				if time.Now().After(exp) {
					return
				}
			}
		}
	}()
}

func (d *Controller) stopAddDeviceTicker() {
	if d.AddDevice.tickStop != nil {
		close(d.AddDevice.tickStop)
		d.AddDevice.tickStop = nil
	}
}

// CloseAddDevice closes the sheet and the code with it, unless a device
// joined with it.
func (d *Controller) CloseAddDevice() {
	st := &d.AddDevice
	joined := st.Added != ""
	hadCode := st.Code.Code != ""
	d.stopAddDeviceTicker()
	*st = AddDeviceState{}
	d.host.InvalidateAllWindows()
	if joined || !hadCode {
		return
	}
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		return client.DevicesCodeCancel(ctx)
	})
}

// DropAddDeviceCode closes the sheet without asking the server, when the
// server that made the code went away.
func (d *Controller) DropAddDeviceCode() {
	d.stopAddDeviceTicker()
	d.AddDevice = AddDeviceState{}
}

// NoteDeviceJoined turns an open Add device sheet into "Added {device}"
// once a device joined with its code.
func (d *Controller) NoteDeviceJoined(serverID string, entry kongproto.DeviceEntry) {
	st := &d.AddDevice
	if !st.Open || kit.NormalizeServerID(serverID) != localServerID {
		return
	}
	d.stopAddDeviceTicker()
	st.Added = kit.FirstDisplayHostLabelOr(d.host.Msg().DevicesUnnamed(), entry.Name)
	d.host.InvalidateAllWindows()
}

func formatJoinCode(code string) string {
	code = strings.TrimSpace(code)
	if len(code) == 6 {
		return code[:3] + " " + code[3:]
	}
	return code
}

// RenderAddDeviceSheet renders the Add device sheet when open.
func (d *Controller) RenderAddDeviceSheet(c *ui.Context, p kit.Palette) {
	st := &d.AddDevice
	if !st.Open {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	dismiss := d.CloseAddDevice

	ui.DialogBase(c.Key("add-device-sheet"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 420)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "add-device-sheet", Sheet: sheet, Open: &st.Open, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			if st.Added != "" {
				ui.Column(c).FillWidth().Padding(12, 8).Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(22).Background(p.Success.Alpha(.16)).Center().Children(func() {
						kit.CopiedIcon.StandardView(c, p.Success)
					})
					ui.Text(c, tx.DevicesAddedTitle(st.Added)).FontSize(16).FontWeight(600).TextColor(p.Text).TextAlign(ui.Center)
					ui.Text(c, tx.DevicesAddedBody(st.Added)).FontSize(12.5).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsPrimaryButton(c, "add-device-done", p, tx.DevicesDone()).FillWidth().Height(34).OnClick(dismiss)
				})
				return
			}

			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.DevicesAddDeviceTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DevicesAddDeviceAccountHint()).FontSize(12).TextColor(p.Muted)
			})

			rem := time.Until(st.Code.ExpiresAt)
			valid := st.Code.Code != "" && rem > 0
			switch {
			case st.Loading:
				ui.Column(c).FillWidth().Padding(28, 12).Radius(10).Background(trackColor).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.DevicesAddDeviceLoading()).FontSize(12.5).TextColor(p.Muted)
				})
			case st.Err != "":
				kit.ServerErrorRow(c, "add-device-err", p, tx, st.Err, nil)
				kit.SettingsButton(c, "add-device-new-code", p, tx.DevicesAddDeviceNewCode()).Height(btnH).OnClick(d.requestAddDeviceCode)
			case valid:
				services := c.Services()
				ui.Column(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					ui.Column(c).FillWidth().Padding(10, 14).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.DevicesAddDeviceCodeLabel()).FontSize(11).TextColor(p.Muted)
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, formatJoinCode(st.Code.Code)).FontSize(30).FontWeight(700).Font(d.host.MonoFontFamily()).TextColor(p.Text).Selectable()
							copyLbl := tx.DevicesAddDeviceCopyCode()
							if time.Now().Before(st.CopiedCodeUntil) {
								copyLbl = tx.ServerCopied()
							}
							kit.SettingsButton(c, "add-device-copy-code", p, copyLbl).Height(26).OnClick(func() {
								services.WriteClipboard(st.Code.Code)
								st.CopiedCodeUntil = time.Now().Add(2 * time.Second)
								d.host.InvalidateAllWindows()
							})
						})
						remSec := max(0, int(rem.Seconds()))
						ui.Text(c, tx.DevicesAddDeviceExpiresIn(fmt.Sprintf("%d:%02d", remSec/60, remSec%60))).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted)
					})
					howTo := tx.DevicesAddDeviceHowTo()
					if st.ForDevice != "" {
						howTo = tx.DevicesAddDeviceHowToFor(st.ForDevice)
					}
					ui.Text(c, howTo).FontSize(12).TextColor(p.Muted).TextAlign(ui.Center)
					if st.QR != nil {
						ui.Box(c).Padding(10).Radius(12).Background(ui.Hex("#ffffff")).Border(1, t.Text.Alpha(.08)).Children(func() {
							ui.Image(c, st.QR).Size(176, 176).Radius(6)
						})
						ui.Text(c, tx.DevicesAddDeviceQRHint()).FontSize(11.5).TextColor(p.Muted).TextAlign(ui.Center)
					}
					// The code's own actions sit with the code.
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						linkLbl := tx.DevicesAddDeviceCopyLink()
						if time.Now().Before(st.CopiedLinkUntil) {
							linkLbl = tx.ServerCopied()
						}
						kit.SettingsButton(c, "add-device-copy-link", p, linkLbl).Height(btnH).OnClick(func() {
							services.WriteClipboard(st.Code.Link)
							st.CopiedLinkUntil = time.Now().Add(2 * time.Second)
							d.host.InvalidateAllWindows()
						})
						kit.SettingsButton(c, "add-device-new-code", p, tx.DevicesAddDeviceNewCode()).Height(btnH).OnClick(d.requestAddDeviceCode)
					})
				})
			default:
				ui.Column(c).FillWidth().Padding(18, 12).Radius(10).Background(trackColor).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.DevicesAddDeviceExpired()).FontSize(13).TextColor(p.Muted).TextAlign(ui.Center)
					kit.SettingsPrimaryButton(c, "add-device-new-code", p, tx.DevicesAddDeviceNewCode()).Height(btnH).OnClick(d.requestAddDeviceCode)
				})
			}

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if d.host.TargetSupportsSSHOutbound(localServerID) {
					kit.SettingsButton(c, "add-device-ssh", p, tx.DevicesAddDeviceSSH()).Height(btnH).OnClick(func() {
						d.CloseAddDevice()
						d.OpenAddRemoteHostModal()
					})
				}
				ui.Box(c).Grow(1)
				kit.SettingsButton(c, "add-device-close", p, tx.ServerCancel()).Height(btnH).OnClick(dismiss)
			})
		})
	})
}
