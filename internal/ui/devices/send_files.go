package devices

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	tx := d.host.Tx()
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

// RenderSendFilesSheet is the sheet, for as long as it is open.
func (d *Controller) RenderSendFilesSheet(p kit.Palette) {
	st := &d.SendFiles
	kit.Dialog(live.Field(func() *bool { return &st.Open }), kit.DialogOpts{
		Key: "send-files-sheet", Title: d.host.Tx().SendFilesTitle(),
		Width: 400, Radius: 14, Top: 18, Side: 18, Bottom: 18, Gap: 12,
		Shadow: s.BoxShadow{Y: 18, Blur: 48, Color: s.RGBA(0, 0, 0, .4)},
		Shut:   d.closeSendFiles,
	}, func(ui.Element, kit.DialogRoom) {
		ui.Shortcut(0, ui.KeyEscape, d.closeSendFiles)
		tx := d.host.Tx()
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Text(tx.SendFilesTitle()).Role(ui.RoleHeading).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(live.Of(func() string { return filesLine(tx, st.paths, st.size) })).
				Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
		})
		d.renderSendTargets(p, tx)
		live.Show(func() bool { return st.problem != "" }, func() {
			ui.Text(live.Of(func() string { return st.problem })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger))
		})
	})
}

func (d *Controller) renderSendTargets(p kit.Palette, tx locales.Messages) {
	st := &d.SendFiles
	computers := live.Of(func() []deviceItem {
		return slices.DeleteFunc(d.yourDeviceItems(tx), func(item deviceItem) bool { return item.self || item.server == "" })
	})
	// The list is wider than the words over it by what a row has beside its own.
	ui.ScrollView().Key("send-files-computers").Style(s.AlignSelf(s.Stretch), s.Margin(0, -10), s.Shrink(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			live.Each(computers, func(item deviceItem) string { return item.id }, func(_ string, item func() deviceItem) {
				live.View(func() { d.renderSendTarget(p, tx, live.Read(item)) })
			})
		})
	})
	live.Show(func() bool { return len(computers()) == 0 && st.to == "" }, func() {
		ui.Text(tx.SendFilesNoComputer()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
	})
}

// sendTarget is how a computer stands as the place that files go to.
type sendTarget struct {
	status deviceStatus
	word   string
	// picked says the files go there, and can that they may.
	picked, can bool
}

func (d *Controller) sendTarget(tx locales.Messages, p kit.Palette, item deviceItem) sendTarget {
	st := &d.SendFiles
	status := d.deviceItemStatus(tx, p, item)
	at := sendTarget{
		status: status, word: status.word, picked: st.to == item.server,
		can: st.to == "" && (status.online || status.pulsing || d.host.CanWake(item.server)),
	}
	if at.picked && st.moving {
		at.word = tx.RemoteDesktopFilesSending(len(st.paths))
	}
	return at
}

// renderSendTarget is one computer. One that is off can be picked when another
// can wake it.
func (d *Controller) renderSendTarget(p kit.Palette, tx locales.Messages, item deviceItem) {
	at := live.Read(func() sendTarget { return d.sendTarget(tx, p, item) })
	row := ui.ButtonBase().Key("send-files-to-"+item.id).Label(item.name+", "+at.word).
		Style(s.AlignSelf(s.Stretch), s.MinHeight(kit.WorkspaceControlSize(40)), s.Padding(8, 10), s.Radius(10), s.Gap(12), s.Align(s.Center), s.Justify(s.Start)).
		Disabled(!at.can && !at.picked)
	if at.can {
		row.Style(kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed)))
	}
	row.Style(s.Disabled(s.Opacity(.225)))
	row.Children(func() {
		kit.PlatformDeviceIcon(item.kind).DrawView(20, p.Muted, 0, true)
		ui.Text(item.name).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.Shrink(1), s.MinWidth(0))
		ui.Row().Style(s.Gap(6), s.Align(s.Center), s.Shrink(1), s.MinWidth(0)).Children(func() {
			dot := at.status.dot
			if at.picked {
				dot = p.Accent
			}
			kit.RenderPixelStateDot(7, dot, dot.Mix(s.Hex("#ffffff"), .28), at.status.pulsing || at.picked, kit.MotionContextDisabled())
			ui.Text(at.word).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
		})
	})
	row.OnClick(func() {
		kit.PlayTouchHapticSelection()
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
