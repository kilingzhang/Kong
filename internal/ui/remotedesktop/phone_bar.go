package remotedesktop

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	for _, app := range st.phone.dock {
		slot := rdPhoneSlot{id: app.key, name: app.name, app: app, icon: st.appLib.appIconCache[app.key]}
		if i := slices.IndexFunc(open, func(g rdRunningAppGroup) bool { return g.key == app.key }); i >= 0 {
			slot.group = open[i]
			if slot.icon == nil {
				slot.icon = r.remoteDesktopAppIconBitmap(st, app.key, slot.group.iconPNG)
			}
		}
		slots = append(slots, slot)
	}
	if !st.appLib.appsLoaded {
		for i := len(st.phone.dock); i < st.phone.size(); i++ {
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

func (r *Controller) tapPhoneSlot(st *remoteDesktopState, slot rdPhoneSlot) {
	r.closePhonePanel(st)
	switch {
	case slot.id == rdSlotComputer:
		r.remoteDesktopShowComputer()
	case slot.id == rdSlotAllApps:
		r.remoteDesktopShowAllApps(st)
	case len(slot.group.windows) > 0:
		r.remoteDesktopShowApp(rdDockWindow(slot.app, slot.group))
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

func rdPhoneSlotIcon(a rdPhoneArgs, slot rdPhoneSlot, size float32) {
	if slot.icon != nil {
		ui.Image(slot.icon).Fit(ui.Contain).Style(rdSize(size, size))
		return
	}
	ui.Box().Style(rdSize(size, size), rdCenter()).Children(func() {
		if slot.id != rdSlotComputer && slot.id != rdSlotAllApps && !slot.waiting {
			renderSnugAppIcon(rdAppModeColors(a.p, true), slot.name, func() *ui.Bitmap { return nil }, size-4)
			return
		}
		tile := ui.Box().Style(rdSize(size-4, size-4), s.Radius(9), rdCenter(), s.Background(a.ch.pillBg))
		if slot.waiting {
			return
		}
		tile.Style(s.Background(a.ch.pillHover), rdRim(a.ch.popBorder)).Children(func() {
			icon := kit.WSRemoteDesktopIcon
			if slot.id == rdSlotAllApps {
				icon = kit.AppsIcon
			}
			icon.DrawView(18, a.ch.fgPrimary, icon.Weight, true)
		})
	})
}

func (r *Controller) renderPhoneSlots(st *remoteDesktopState, a rdPhoneArgs) {
	live.Sync(func() { r.followPhoneHold(st) })
	live.Each(func() []rdPhoneSlot { return r.phoneSlots(st, a) }, func(slot rdPhoneSlot) string { return slot.id }, func(id string, slot func() rdPhoneSlot) {
		size, room := float32(40), rdSize(43, 56)
		if a.sideways {
			size, room = 35, s.Of(s.Width(s.Fill), s.Height(40))
		}
		// Only the icon and the name of one change.
		look := func() rdPhoneSlot {
			now := slot()
			return rdPhoneSlot{id: now.id, name: now.name, icon: now.icon, waiting: now.waiting}
		}
		if live.Read(look).waiting {
			box := ui.Box().Key("rd-slot-"+id).AccessHidden(true).Style(s.NoShrink(true), rdCenter(), room)
			if !a.sideways {
				box.Style(s.Padding(0, 0, 6, 0))
			}
			box.Children(func() { rdPhoneSlotIcon(a, rdPhoneSlot{id: id, waiting: true}, size) })
			return
		}
		on := live.Of(func() bool { return r.phoneActiveSlot(st) == id })
		asking := live.Of(func() bool {
			_, asking := rdAskingWindow(st)
			return asking && id == rdSlotComputer
		})
		mark := func(w, h float32) {
			ui.Box().Style(rdSize(w, h), s.Radius(1.5), s.NoShrink(true), s.When(on, s.Background(a.ch.accent)))
		}
		icon := func() {
			ui.Box().Style(rdSize(size, size), s.NoShrink(true)).Children(func() {
				live.From(look, func(slot rdPhoneSlot) { rdPhoneSlotIcon(a, slot, size) })
				live.Show(asking, func() {
					ui.Box().Key("rd-slot-asking").Style(s.Position(s.Absolute), s.Right(-2), s.Top(-2), rdSize(13, 13), s.Radius(6.5),
						s.Background(a.ch.danger), s.BorderWidth(2), s.BorderColor(a.ch.barBg))
				})
			})
		}
		b := ui.ButtonBase().Key("rd-slot-" + id).KeepFocus().AccessSelected(on).Label(live.Of(func() string {
			if asking() {
				return slot().name + ", " + a.tx.RemoteDesktopPhoneAsking()
			}
			return slot().name
		}))
		b.Style(s.NoShrink(true), rdCenter(), s.Radius(13), room, s.Pressed(s.Background(a.ch.pillHover)),
			kit.Holds(func() bool { return st.phone.hold.open == id }, s.Background(a.ch.pillHover)))
		r.bindPhoneHold(st, b, id)
		b.OnClick(func() {
			if st.phone.hold.taken {
				st.phone.hold.taken = false
				return
			}
			kit.PlayTouchHapticSelection()
			r.tapPhoneSlot(st, slot())
		}).Children(func() {
			if a.sideways {
				b.Style(s.Gap(4))
				mark(3, 14)
				icon()
				ui.Box().Style(rdSize(3, 1))
				return
			}
			b.Style(s.Direction(s.Vertical), s.Gap(3))
			icon()
			mark(14, 3)
		})
	})
}

func (r *Controller) renderPhoneNamed(st *remoteDesktopState, a rdPhoneArgs) {
	btn := func(key, label string, icon kit.IconRef, on, disabled func() bool, press func()) {
		on = live.Of(on)
		b := ui.ButtonBase().Key(key).Label(label).AccessSelected(on).Disabled(live.Of(disabled)).Style(s.Radius(13), s.Direction(s.Vertical), rdCenter(),
			s.Pressed(s.Background(a.ch.pillHover)), kit.Holds(on, s.Background(a.ch.pillHover)),
			rdInk(kit.FontLabel, kit.WeightMedium, a.ch.fgPrimary), s.Disabled(s.TextColor(a.ch.fgFaint)))
		if a.sideways {
			b.Style(rdSize(56, 42), s.NoShrink(true), s.Gap(2))
		} else {
			b.Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(54), s.Gap(5))
		}
		b.OnClick(func() {
			kit.PlayTouchHapticSelection()
			press()
		}).Children(func() {
			icon.DrawView(21, s.Color{}, icon.Weight, true)
			rdLabel(label)
		})
	}
	shows := func(panel rdPhonePanel) func() bool { return func() bool { return st.phone.panel == panel } }
	// What is typed or said needs a picture to go to.
	idle := func() bool { return !a.room().controlling || r.remoteDesktopShouldShowAppLibrary(st) }
	btn("rd-mobile-keyboard", a.tx.RemoteDesktopPhoneType(), kit.RDKeyboardIcon, func() bool { return st.softKB.keyboardOpen }, idle, func() {
		r.closePhonePanel(st)
		r.toggleMobileSoftKeyboard(st)
	})
	live.Show(r.host.DictationAvailable, func() {
		btn("rd-phone-voice", a.tx.RemoteDesktopPhoneVoice(), kit.MicIcon, shows(rdPhoneTalk), idle, func() { r.startPhoneTalk(st) })
	})
	btn("rd-mobile-more", a.tx.RemoteDesktopPhoneMore(), kit.RDMoreIcon, shows(rdPhoneMore), live.Just(false), func() {
		if st.phone.panel == rdPhoneMore {
			r.closePhonePanel(st)
			return
		}
		r.openPhonePanel(st, rdPhoneMore)
	})
}

func (r *Controller) renderPhoneBar(st *remoteDesktopState, a rdPhoneArgs) {
	home := func() float32 { return a.room().home }
	ui.Row().Key("rd-phone-bar").Style(s.Width(s.Fill), s.Height(func() float32 { return rdPhoneBarH + home() }), s.NoShrink(true),
		s.PaddingX(7), s.PaddingBottom(home), rdCenter(), s.Background(a.ch.barBg), s.BorderColor(a.ch.pillBorder), s.BorderWidth(0.5, 0, 0, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MaxWidth(440), s.Align(s.Center)).Children(func() {
			r.renderPhoneSlots(st, a)
			ui.Box().Style(rdSize(0.5, 30), s.NoShrink(true), s.Margin(0, 3), s.Background(a.ch.popBorder))
			r.renderPhoneNamed(st, a)
		})
	})
}

func (r *Controller) renderPhoneSideBar(st *remoteDesktopState, a rdPhoneArgs) {
	a.sideways = true
	ui.Column().Key("rd-phone-bar").Style(s.Grow(1), s.MinWidth(rdPhoneSideBarW), s.Height(s.Fill), s.PaddingY(14), s.PaddingRight(func() float32 { return a.room().right }),
		s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
		r.renderPhoneSlots(st, a)
		ui.Box().Style(rdSize(30, 0.5), s.NoShrink(true), s.Background(a.ch.popBorder))
		r.renderPhoneNamed(st, a)
	})
}

// openPhonePanel shows one of the panels over the picture, in place of any
// other.
func (r *Controller) openPhonePanel(st *remoteDesktopState, panel rdPhonePanel) {
	st.closeMenus()
	if st.softKB.keyboardOpen {
		r.closeMobileSoftKeyboard(st)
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
