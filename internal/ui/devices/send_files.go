package devices

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Files that another app of the phone shares with Kong go to the desktop of one
// of the user's computers. The sheet asks for which one.

const (
	// sendConnectWithin is how long a computer that Kong is connecting to, or
	// that is being woken, may take before the files count as not sent.
	sendConnectWithin = 90 * time.Second
	sendLookEvery     = 250 * time.Millisecond
	// sharedInbox is the folder that iOS puts copies of shared files in.
	sharedInbox = "Inbox"
)

// SendFilesState is the sheet that asks where shared files go.
type SendFilesState struct {
	Open  bool
	paths []string
	size  int64
	// to is the computer picked, by server ID.
	to string
	// moving is set once the files are on their way.
	moving  bool
	problem string
	offer   int
}

// OfferFile asks which computer a file goes to. Files that come while the sheet
// still asks go together.
func (d *Controller) OfferFile(path string) {
	st := &d.SendFiles
	if !st.Open || st.to != "" {
		*st = SendFilesState{Open: true, offer: st.offer + 1}
	}
	if !slices.Contains(st.paths, path) {
		st.paths = append(st.paths, path)
		if info, err := os.Stat(path); err == nil {
			st.size += info.Size()
		}
	}
	st.problem = ""
	d.host.InvalidateAllWindows()
}

// closeSendFiles puts the sheet away. What is on its way still arrives.
func (d *Controller) closeSendFiles() {
	st := &d.SendFiles
	if st.to == "" {
		forgetShared(st.paths)
	}
	st.Open = false
	d.host.InvalidateAllWindows()
}

// sendFilesTo sends the files to a computer, which may have to wake first.
func (d *Controller) sendFilesTo(server, name string) {
	st := &d.SendFiles
	if st.to != "" {
		return
	}
	st.to, st.moving, st.problem = server, false, ""
	offer, paths := st.offer, slices.Clone(st.paths)
	if d.host.CanWake(server) {
		d.host.WakeDevice(server)
	}
	d.host.InvalidateAllWindows()
	go func() {
		sent := 0
		if client := d.clientOnceUp(server); client != nil {
			d.host.RunHubUIUpdate(func() {
				if st.offer == offer {
					st.moving = true
					d.host.InvalidateAllWindows()
				}
			})
			saved, _ := client.SendToDesktop(context.Background(), paths, kongrpc.DesktopSend{})
			sent = len(saved)
		}
		d.host.RunHubUIUpdate(func() { d.filesSent(offer, paths, sent, name) })
	}()
}

// filesSent tells how it went. Nothing sent leaves the sheet open to pick again.
func (d *Controller) filesSent(offer int, paths []string, sent int, name string) {
	st := &d.SendFiles
	here := st.offer == offer
	tx := d.host.Msg()
	if sent == 0 && here && st.Open {
		st.problem = tx.RemoteDesktopFilesFailed()
		if d.host.WakeState(st.to) == gateway.WakeFailed {
			st.problem = tx.DevicesWakeFailedSentence()
		}
		st.to, st.moving = "", false
		d.host.InvalidateAllWindows()
		return
	}
	forgetShared(paths)
	if here {
		st.Open = false
	}
	kind, words := "success", tx.RemoteDesktopFilesOnDesktop(sent, name)
	switch {
	case sent == 0:
		kind, words = "error", tx.RemoteDesktopFilesFailed()
	case sent < len(paths):
		kind, words = "error", tx.RemoteDesktopFilesSome(sent, len(paths), name)
	}
	d.host.QueueToast(kind, words, "")
	d.host.InvalidateAllWindows()
}

// clientOnceUp waits for the connection to a computer, and gives up when it does
// not wake.
func (d *Controller) clientOnceUp(server string) *kongrpc.Client {
	type look struct {
		client *kongrpc.Client
		failed bool
	}
	for start := time.Now(); time.Since(start) < sendConnectWithin; time.Sleep(sendLookEvery) {
		seen := make(chan look, 1)
		d.host.RunHubUIUpdate(func() {
			seen <- look{d.host.ServerClient(server), d.host.WakeState(server) == gateway.WakeFailed}
		})
		if now := <-seen; now.client != nil || now.failed {
			return now.client
		}
	}
	return nil
}

// forgetShared deletes the copies that iOS made of shared files.
func forgetShared(paths []string) {
	for _, path := range paths {
		if filepath.Base(filepath.Dir(path)) == sharedInbox {
			_ = os.Remove(path)
		}
	}
}

// RenderSendFilesSheet renders the sheet when it is open.
func (d *Controller) RenderSendFilesSheet(c *ui.Context, p kit.Palette) {
	st := &d.SendFiles
	if !st.Open {
		return
	}
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	kit.DialogBase(c.Key("send-files-sheet"), &st.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := kit.AdaptiveDialogScrimAlpha(t.Dark)
		borderAlpha := float32(.12)
		if t.Dark {
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 400)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(.4)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "send-files-sheet", Sheet: sheet, Open: &st.Open, OnDismiss: d.closeSendFiles, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, d.closeSendFiles)
			tx := d.host.Tx(c)
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, tx.SendFilesTitle()).Role(ui.RoleHeading).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, filesLine(tx, st.paths, st.size)).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
			})
			d.renderSendTargets(c, p, tx)
			if st.problem != "" {
				ui.Text(c, st.problem).FontSize(kit.FontLabel).TextColor(p.Danger)
			}
		})
	})
}

func (d *Controller) renderSendTargets(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &d.SendFiles
	some := false
	// The list is wider than the words over it by what a row has beside its own.
	ui.Scroll(c.Key("send-files-computers")).AlignSelf(ui.Stretch).Margin(0, -10).Shrink(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			for _, item := range d.yourDeviceItems(tx) {
				if item.self || item.server == "" {
					continue
				}
				some = true
				d.renderSendTarget(c, p, tx, item)
			}
		})
	})
	if !some && st.to == "" {
		ui.Text(c, tx.SendFilesNoComputer()).FontSize(kit.FontBody).TextColor(p.Muted)
	}
}

// renderSendTarget is one computer. One that is off can be picked when another
// can wake it.
func (d *Controller) renderSendTarget(c *ui.Context, p kit.Palette, tx locales.Messages, item deviceItem) {
	st := &d.SendFiles
	status := d.deviceItemStatus(tx, p, item)
	picked := st.to == item.server
	can := st.to == "" && (status.online || status.pulsing || d.host.CanWake(item.server))
	word := status.word
	if picked && st.moving {
		word = tx.RemoteDesktopFilesSending(len(st.paths))
	}
	row := ui.ButtonBase(c.Key("send-files-to-"+item.id)).Label(item.name+", "+word).AlignSelf(ui.Stretch).
		MinHeight(d.host.TouchControlSize(c, 40)).Padding(8, 10).Radius(10).Gap(12).AlignItems(ui.Center).Justify(ui.Start).
		Disabled(!can && !picked)
	if row.Pressed() && can {
		row.Background(p.Pressed)
	} else if can && kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	if !can && !picked {
		row.Opacity(0.45)
	}
	row.Children(func() {
		kit.PlatformDeviceIcon(item.kind).DrawView(c, 20, p.Muted, 0, true)
		ui.Text(c, item.name).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			busy := status.pulsing || picked
			dot := status.dot
			if picked {
				dot = p.Accent
			}
			kit.RenderPixelStateDot(c, 7, dot, dot.Mix(ui.Hex("#ffffff"), 0.28), busy, d.host.MotionDisabled(c))
			ui.Text(c, word).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		})
	})
	row.OnClick(func() {
		d.host.TouchHapticSelection(c)
		d.sendFilesTo(item.server, item.name)
	})
}

// filesLine names what is sent: a file, or how many there are, and the size.
func filesLine(tx locales.Messages, paths []string, size int64) string {
	what := tx.SendFilesCount(len(paths))
	if len(paths) == 1 {
		what = filepath.Base(paths[0])
	}
	return what + " · " + kit.FormatBytesIEC(uint64(max(size, 0)))
}
