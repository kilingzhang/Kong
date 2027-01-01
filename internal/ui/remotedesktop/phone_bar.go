package remotedesktop

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// The bar: the whole computer, the apps used last, all apps, then keyboard,
// voice and the rest. It is the same for one app, the whole computer and the
// list of apps, and stands on end when the phone lies on its side.

const (
	rdSlotComputer = "computer"
	rdSlotAllApps  = "all"

	rdPhoneHoldAfter = 350 * time.Millisecond
)

type rdPhoneSlot struct {
	id    string // rdSlotComputer, rdSlotAllApps, or the app's key
	name  string
	icon  *ui.Bitmap
	group rdRunningAppGroup
	app   rdDockApp
	// waiting is an app not read from the computer yet.
	waiting bool
}

func (r *Controller) phoneSlots(st *remoteDesktopState, a rdPhoneArgs) []rdPhoneSlot {
	slots := []rdPhoneSlot{{id: rdSlotComputer, name: a.tx.RemoteDesktopPhoneComputer()}}
	if st.isAppleShare() {
		return slots // Screen Sharing knows no apps
	}
	open := rdOpenApps(st)
	st.phone.room = rdDockSize
	if !a.sideways && a.w < 360 {
		st.phone.room = rdDockSize - 1
	}
	st.phone.syncDock(open)
	for _, app := range st.phone.dock {
		s := rdPhoneSlot{id: app.key, name: app.name, app: app, icon: st.appLib.appIconCache[app.key]}
		if i := slices.IndexFunc(open, func(g rdRunningAppGroup) bool { return g.key == app.key }); i >= 0 {
			s.group = open[i]
			if s.icon == nil {
				s.icon = r.remoteDesktopAppIconBitmap(st, app.key, s.group.iconPNG)
			}
		}
		slots = append(slots, s)
	}
	if !st.appLib.appsLoaded {
		for i := len(st.phone.dock); i < st.phone.room; i++ {
			slots = append(slots, rdPhoneSlot{id: "wait-" + itoa(uint64(i)), waiting: true})
		}
	}
	return append(slots, rdPhoneSlot{id: rdSlotAllApps, name: a.tx.RemoteDesktopAppTabAll()})
}

// phoneActiveSlot is the place on the bar the picture belongs to.
func (r *Controller) phoneActiveSlot(st *remoteDesktopState) string {
	switch {
	case st.appStage.appBusyIconKey != "" && st.appStage.appBusyLabel != "":
		return st.appStage.appBusyIconKey
	case !r.remoteDesktopIsAppMode(st):
		return rdSlotComputer
	case st.appLib.appModeHome || st.appLib.activeAppWindow == nil:
		return rdSlotAllApps
	}
	return rdAppKey(st.appLib.activeAppWindow.BundleID, st.appLib.activeAppWindow.PID)
}

func (r *Controller) tapPhoneSlot(st *remoteDesktopState, s rdPhoneSlot) {
	r.closePhonePanel(st)
	switch {
	case s.id == rdSlotComputer:
		r.remoteDesktopShowComputer()
	case s.id == rdSlotAllApps:
		r.remoteDesktopShowAllApps(st)
	case len(s.group.windows) > 0:
		r.remoteDesktopShowApp(rdDockWindow(s.app, s.group))
	}
	r.host.InvalidateAllWindows()
}

// remoteDesktopShowAllApps shows the list of the computer's apps, or goes back
// from it to the app that was open.
func (r *Controller) remoteDesktopShowAllApps(st *remoteDesktopState) {
	switch {
	case !r.remoteDesktopIsAppMode(st):
		r.remoteDesktopSetViewMode(rdViewModeApp)
	case !st.appLib.appModeHome:
		r.remoteDesktopOpenAppLibrary(st)
		r.syncRemoteDesktopNativeInteraction()
	case st.appLib.activeAppWindow != nil:
		r.remoteDesktopReturnToPlaced()
	}
}

func rdPhoneSlotIcon(c *ui.Context, a rdPhoneArgs, s rdPhoneSlot, size float32) {
	if s.icon != nil {
		ui.Image(c, s.icon).Size(size, size).Fit(ui.Contain)
		return
	}
	if s.id != rdSlotComputer && s.id != rdSlotAllApps && !s.waiting {
		ui.Box(c).Size(size, size).Center().Children(func() {
			renderSnugAppIcon(c, rdAppModeColors(a.p, true), s.name, nil, size-4)
		})
		return
	}
	ui.Box(c).Size(size, size).Center().Children(func() {
		tile := ui.Box(c).Size(size-4, size-4).Radius(9).Center()
		if s.waiting {
			tile.Background(a.ch.pillBg)
			return
		}
		tile.Background(a.ch.pillHover).Border(0.5, a.ch.popBorder).Children(func() {
			icon := kit.WSRemoteDesktopIcon
			if s.id == rdSlotAllApps {
				icon = kit.AppsIcon
			}
			icon.DrawView(c, 18, a.ch.fgPrimary, icon.Weight, true)
		})
	})
}

func (r *Controller) renderPhoneSlots(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	active := r.phoneActiveSlot(st)
	_, asking := rdAskingWindow(st)
	for _, s := range r.phoneSlots(st, a) {
		if s.waiting {
			b := ui.Box(c.Key("rd-slot-" + s.id)).Shrink(0).Center().AccessHidden(true)
			size := float32(40)
			if a.sideways {
				size = 35
				b.FillWidth().Height(40)
			} else {
				b.Size(43, 56).Padding(0, 0, 6, 0)
			}
			b.Children(func() { rdPhoneSlotIcon(c, a, s, size) })
			continue
		}
		on := s.id == active
		label := s.name
		if s.id == rdSlotComputer && asking {
			label += ", " + a.tx.RemoteDesktopPhoneAsking()
		}
		b := ui.ButtonBase(c.Key("rd-slot-" + s.id)).Shrink(0).Center().Radius(13).KeepFocus().Label(label).AccessSelected(on)
		size := float32(40)
		if a.sideways {
			size = 35
			b.FillWidth().Height(40)
		} else {
			b.Size(43, 56)
		}
		if b.Pressed() || st.phone.hold.open == s.id {
			b.Background(a.ch.pillHover)
		}
		r.bindPhoneHold(c, st, b, s)
		b.OnClick(func() {
			if st.phone.hold.taken {
				st.phone.hold.taken = false
				return
			}
			kit.PlayTouchHapticSelection(c)
			r.tapPhoneSlot(st, s)
		})
		b.Children(func() {
			mark := func(w, h float32) {
				d := ui.Box(c).Size(w, h).Radius(1.5).Shrink(0)
				if on {
					d.Background(a.ch.accent)
				}
			}
			icon := func() {
				ui.Box(c).Size(size, size).Shrink(0).Children(func() {
					rdPhoneSlotIcon(c, a, s, size)
					if s.id == rdSlotComputer && asking {
						ui.Box(c.Key("rd-slot-asking")).Absolute().Right(-2).Top(-2).Size(13, 13).Radius(6.5).
							Background(a.ch.danger).Border(2, a.ch.barBg)
					}
				})
			}
			if a.sideways {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					mark(3, 14)
					icon()
					ui.Box(c).Size(3, 1)
				})
				return
			}
			ui.Column(c).Gap(3).AlignItems(ui.Center).Children(func() {
				icon()
				mark(14, 3)
			})
		})
	}
}

func (r *Controller) renderPhoneNamed(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	btn := func(key, label string, icon kit.IconRef, on, disabled bool, onClick func()) {
		b := ui.ButtonBase(c.Key(key)).Radius(13).Center().Label(label).AccessSelected(on).Disabled(disabled)
		gap := float32(5)
		if a.sideways {
			b.Width(56).Height(42).Shrink(0)
			gap = 2
		} else {
			b.Grow(1).Basis(0).MinWidth(0).Height(54)
		}
		if on || b.Pressed() {
			b.Background(a.ch.pillHover)
		}
		col := a.ch.fgPrimary
		if disabled {
			col = a.ch.fgFaint
		}
		b.Children(func() {
			ui.Column(c).Gap(gap).AlignItems(ui.Center).Children(func() {
				icon.DrawView(c, 21, col, icon.Weight, true)
				ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(col).SingleLine()
			})
		})
		b.OnClick(func() {
			kit.PlayTouchHapticSelection(c)
			onClick()
		})
	}
	// What is typed or said needs a picture to go to.
	idle := !a.controlling || r.remoteDesktopShouldShowAppLibrary(st)
	btn("rd-mobile-keyboard", a.tx.RemoteDesktopPhoneType(), kit.RDKeyboardIcon, st.softKB.keyboardOpen, idle, func() {
		r.closePhonePanel(st)
		r.toggleMobileSoftKeyboard(c, st)
	})
	if r.host.DictationAvailable() {
		btn("rd-phone-voice", a.tx.RemoteDesktopPhoneVoice(), kit.MicIcon, st.phone.panel == rdPhoneTalk, idle, func() {
			r.startPhoneTalk(c, st)
		})
	}
	btn("rd-mobile-more", a.tx.RemoteDesktopPhoneMore(), kit.RDMoreIcon, st.phone.panel == rdPhoneMore, false, func() {
		if st.phone.panel == rdPhoneMore {
			r.closePhonePanel(st)
			return
		}
		r.openPhonePanel(st, rdPhoneMore)
	})
}

func (r *Controller) renderPhoneBar(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	home := st.phone.homeLine
	ui.Row(c.Key("rd-phone-bar")).FillWidth().Height(rdPhoneBarH+home).Shrink(0).Padding(0, 7, home, 7).
		AlignItems(ui.Center).Justify(ui.Center).
		Background(a.ch.barBg).BorderWidth(0.5, 0, 0, 0).BorderColor(a.ch.pillBorder).Children(func() {
		ui.Row(c).FillWidth().MaxWidth(440).AlignItems(ui.Center).Children(func() {
			r.renderPhoneSlots(c, st, a)
			ui.Box(c).Width(0.5).Height(30).Shrink(0).Margin(0, 3).Background(a.ch.popBorder)
			r.renderPhoneNamed(c, st, a)
		})
	})
}

func (r *Controller) renderPhoneSideBar(c *ui.Context, st *remoteDesktopState, a rdPhoneArgs) {
	ui.Column(c.Key("rd-phone-bar")).Grow(1).MinWidth(rdPhoneSideBarW).FillHeight().Padding(14, a.right, 14, 0).
		AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
		r.renderPhoneSlots(c, st, a)
		ui.Box(c).Width(30).Height(0.5).Shrink(0).Background(a.ch.popBorder)
		r.renderPhoneNamed(c, st, a)
	})
}

// openPhonePanel shows one of the panels over the picture, in place of any
// other.
func (r *Controller) openPhonePanel(st *remoteDesktopState, panel rdPhonePanel) {
	st.closeMenus()
	if st.softKB.keyboardOpen {
		r.closeMobileSoftKeyboard(nil, st)
	}
	st.phone.panel = panel
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) closePhonePanel(st *remoteDesktopState) {
	st.phone.closePanel()
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (p *rdPhoneState) closePanel() {
	p.panel = rdPhoneNoPanel
	p.hold.pressed, p.hold.open, p.hold.picked = "", "", -1
	p.talk.end()
}
