package shell

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// trayServerMenuView is the menu of the server, in a window beside the panel.
// The panel keeps the keyboard, and drives it.
func (ctl *Controller) trayServerMenuView() {
	ctl.trayWindow(func(col ui.Element, p kit.Palette) {
		tp := &ctl.TrayPanel
		items := ctl.trayServerItems(ctl.host.Tx())
		live.Sync(func() {
			if at := tp.SubSelected; at < 0 || at >= len(items) || items[at].isOff() {
				tp.SubSelected = trayFirst(items)
			}
		})
		col.OnHover(func(in bool) {
			tp.subInside = in
			if in {
				ctl.staysOpen()
			} else {
				ctl.closesSoon()
			}
		}).OnPointerMove(func(_, _ float32) {
			if !tp.Keyboard && !tp.SubKeyboard && tp.SubOpen {
				live.Quiet()
				return
			}
			tp.Keyboard, tp.SubKeyboard, tp.SubOpen = false, false, true
			trayPointed(items, tp.subOver, &tp.subOver, false, &tp.SubSelected)
		})
		rows := newTrayRows(col, p, items, func() int {
			if tp.SubKeyboard {
				return tp.SubSelected
			}
			return trayItemAt(items, tp.subOver)
		}, func(key string) { trayPointed(items, key, &tp.subOver, tp.SubKeyboard, &tp.SubSelected) })
		col.Children(func() {
			for i := range items {
				rows.row(i)
			}
		})
	})
}

// trayServerItems are what can be done with the server from its menu.
func (ctl *Controller) trayServerItems(tx locales.Messages) []trayItem {
	const local, remote = "tray-sub-local", "tray-sub-remote"
	snap := ctl.host.TrayServerSnapshot
	busy := func() bool { return snap().Transition != "" }
	running := func() bool { return snap().Connected && snap().Running }
	socket := func() string { return serverLocalEndpointFrom(snap()) }
	address := func() string { return snap().NetworkAddress }
	words := func(label string) func(trayRow) {
		return func(row trayRow) { trayWords(row, live.Just(label), "", row.ink) }
	}
	toggle := func() string {
		if running() {
			return tx.ServerStop()
		}
		return tx.ServerStart()
	}
	return []trayItem{
		{
			key: local, label: live.Just(tx.ServerLocalEndpoint()), height: trayActionRowHeight,
			off: func() bool { return socket() == "" },
			do:  func() { ctl.trayCopy(local, socket()) },
			draw: func(row trayRow) {
				ctl.trayAddressRow(row, tx, tx.ServerLocalEndpoint(), local, func() string { return pathfmt.ShortenHome(socket()) })
			},
		},
		{
			key: remote, label: live.Just(tx.ServerRemoteAddress()), height: trayActionRowHeight,
			off:  func() bool { return address() == "" },
			do:   func() { ctl.trayCopy(remote, address()) },
			draw: func(row trayRow) { ctl.trayAddressRow(row, tx, tx.ServerRemoteAddress(), remote, address) },
		},
		{
			key: "tray-sub-add-device", label: live.Just(tx.DevicesAddDevice()), height: trayActionRowHeight, ends: true,
			off: func() bool { return !snap().CanAddDevice },
			do: func() {
				ctl.trayDevices()
				ctl.host.OpenAddDevice()
			},
			draw: words(tx.DevicesAddDevice()),
		},
		{
			key: "tray-sub-toggle", label: toggle, height: trayActionRowHeight,
			off: func() bool { return busy() || !snap().IsLocalUnix },
			do: func() {
				// Starting keeps the panel open, whose first row shows how it goes
				// and why it fails. Stopping asks first, in Settings.
				if !running() {
					ctl.host.ConnectServerAsync()
					return
				}
				ctl.CloseTrayPanel()
				ctl.host.ConfirmStopServer()
			},
			draw: func(row trayRow) {
				stops := live.Of(func() bool { return running() && !busy() })
				trayWords(row, toggle, "", func() s.Color {
					if stops() {
						return row.p.Danger.Mix(row.ink(), row.chosen())
					}
					return row.ink()
				})
			},
		},
		{
			key: "tray-sub-restart", label: live.Just(tx.ServerRestart()), height: trayActionRowHeight,
			off: func() bool { return !running() || busy() || !snap().IsLocalUnix },
			do: func() {
				ctl.CloseTrayPanel()
				ctl.host.ConfirmRestartServer()
			},
			draw: words(tx.ServerRestart()),
		},
		{
			// The panel stays open: its first row shows how it goes.
			key: "tray-sub-reconnect", label: live.Just(tx.ServerReconnect()), height: trayActionRowHeight, ends: true,
			off: busy, do: ctl.host.ConnectServerAsync, draw: words(tx.ServerReconnect()),
		},
		{
			key: "tray-sub-settings", label: live.Just(tx.CatDevices() + "…"), height: trayActionRowHeight,
			do: ctl.trayDevices, draw: words(tx.CatDevices() + "…"),
		},
	}
}

// trayAddressRow is an address, which a press copies.
func (ctl *Controller) trayAddressRow(row trayRow, tx locales.Messages, label, key string, address func() string) {
	const (
		none = iota
		some
		copied
	)
	row.el.Style(s.Gap(8))
	ui.Text(label).Style(s.FontSize(kit.FontBody), s.SingleLine(true), s.NoShrink(true), s.TextColor(row.ink))
	small := s.Of(s.FontSize(kit.FontCaption), s.SingleLine(true))
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Justify(s.End), s.Gap(4)).Children(func() {
		ui.DynamicOn(live.Of(func() int {
			switch {
			case address() == "":
				return none
			case ctl.TrayPanel.copied == key:
				return copied
			}
			return some
		}), func(shows int) {
			switch shows {
			case none:
				ui.Text(tx.ServerNotAvailable()).Style(small, s.TextColor(row.faint))
			case some:
				ui.Text(live.Of(address)).TruncateMiddle().Style(small, s.MinWidth(0), s.TextColor(row.faint))
				kit.CopyIcon.StandardView(row.faint)
			case copied:
				ink := func() s.Color { return row.p.Success.Mix(row.mark.fg, row.chosen()) }
				ui.Row().Style(s.NoShrink(true), s.Height(19), s.Padding(0, 7), s.Radius(9.5), s.Gap(3), s.Background(func() s.Color {
					return row.p.Success.Alpha(0.14).Mix(row.mark.fg.Alpha(0.18), row.chosen())
				})).Children(func() {
					kit.CopiedIcon.StandardView(ink)
					ui.Text(tx.ServerCopied()).Style(small, s.FontWeight(kit.WeightMedium), s.TextColor(ink))
				})
			}
		})
	})
}
