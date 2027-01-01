package remotedesktop

import (
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What there is to look at on the computer: its displays with their
// resolutions, and its windows. The menu of the bar and the phone's sheet list
// the same lines under headings of their own.

type rdTargetRowOpts struct {
	key             string
	title, subtitle func() string
	selected        func() bool
	press           func()
}

func rdTargetRow(ch rdChromePalette, st *remoteDesktopState, o rdTargetRowOpts) ui.Element {
	title, subtitle, selected := live.Of(o.title), live.Of(o.subtitle), live.Of(o.selected)
	return ui.ButtonBase().Key(o.key).Label(title).AccessSelected(selected).Disabled(live.Of(func() bool { return st.busy })).Style(
		s.Width(s.Fill), s.MinHeight(34), s.Padding(6, 8), s.Radius(8), s.Gap(8), s.Align(s.Center),
		kit.Hovered(s.Background(ch.pillBg)), kit.Holds(selected, s.Background(ch.pillHover))).
		OnClick(o.press).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(title).Style(rdWords(kit.FontBody, kit.WeightMedium, ch.fgPrimary), s.Ellipsis("…"))
			live.Show(func() bool { return subtitle() != "" }, func() {
				ui.Text(subtitle).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.TextColor(ch.fgMuted), s.SingleLine(true), s.Ellipsis("…"))
			})
		})
		live.Show(selected, func() { kit.RenderStatusDot(7, ch.emerald) })
	})
}

// hasVirtualDisplay reports whether the computer can be given a display of
// its own for this device.
func (r *Controller) hasVirtualDisplay(st *remoteDesktopState) bool {
	return st.status.RemoteDesktopControl && st.status.AccessibilityReady && !strings.EqualFold(st.status.Platform, "windows")
}

func rdSizeText(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	return fmt.Sprintf("%d×%d", w, h)
}

func (r *Controller) renderRDDisplayRows(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	live.Show(func() bool { return r.hasVirtualDisplay(st) }, func() {
		own := &st.avDisplay
		rdTargetRow(ch, st, rdTargetRowOpts{
			key: "rd-virtual-display-toggle",
			title: func() string {
				if own.virtualDisplayOn {
					return tx.RemoteDesktopVirtualDisplayOff()
				}
				return tx.RemoteDesktopVirtualDisplay()
			},
			subtitle: func() string {
				if !own.virtualDisplayOn {
					return ""
				}
				return rdSizeText(own.virtualDisplayW, own.virtualDisplayH)
			},
			selected: func() bool { return own.virtualDisplayOn },
			press: func() {
				st.closeMenus()
				r.remoteDesktopToggleVirtualDisplay()
			},
		})
	})
	live.Each(func() []kongproto.RemoteHostDisplay { return st.displays }, func(d kongproto.RemoteHostDisplay) uint32 { return d.ID },
		func(id uint32, display func() kongproto.RemoteHostDisplay) {
			number := strconv.FormatUint(uint64(id), 10)
			rdTargetRow(ch, st, rdTargetRowOpts{
				key:      "remote-desktop-display-" + number,
				title:    func() string { return kit.FirstNonEmptyString(display().Name, tx.RemoteDesktopDisplayFallback(number)) },
				subtitle: func() string { return rdSizeText(display().Width, display().Height) },
				selected: func() bool { return st.target.Kind == "display" && st.target.DisplayID == id },
				press: func() {
					st.closeMenus()
					r.remoteDesktopSelectDisplay(display())
				},
			})
		})
}

// rdPicksMode reports whether the resolution of the display in view can be
// chosen.
func rdPicksMode(st *remoteDesktopState) bool {
	return st.target.Kind == "display" && len(st.displayModes) > 0 && st.leaseID != ""
}

func (r *Controller) renderRDModeRows(ch rdChromePalette, st *remoteDesktopState) {
	live.From(func() []kongproto.RemoteHostDisplayMode { return st.displayModes }, func(modes []kongproto.RemoteHostDisplayMode) {
		for i, mode := range modes {
			var about []string
			if mode.HiDPI {
				about = append(about, "HiDPI")
			}
			if mode.RefreshRate > 0 {
				about = append(about, fmt.Sprintf("%.0fHz", mode.RefreshRate))
			}
			rdTargetRow(ch, st, rdTargetRowOpts{
				key: "rd-res-mode-" + strconv.Itoa(i), title: live.Just(fmt.Sprintf("%d × %d", mode.Width, mode.Height)), subtitle: live.Just(strings.Join(about, " · ")),
				selected: live.Just(mode.Current),
				press: func() {
					st.closeMenus()
					r.remoteDesktopSetDisplayMode(st.target.DisplayID, mode.Width, mode.Height, mode.HiDPI)
				},
			})
		}
	})
}

// renderRDModeReset gives the display its own resolution back.
func (r *Controller) renderRDModeReset(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, size float32) ui.Element {
	return ui.ButtonBase().Key("rd-res-reset").Label(tx.RemoteDesktopResolutionReset()).Style(s.Padding(2, 6), s.Radius(5), kit.Hovered(s.Background(ch.pillHover))).
		OnClick(func() {
			st.closeMenus()
			r.remoteDesktopRestoreDisplayModes()
		}).Children(func() { ui.Text(tx.RemoteDesktopResolutionReset()).Style(rdWords(size, kit.WeightRegular, ch.accent)) })
}

// rdBringsWindows reports whether a window can be brought to the display in
// view. Otherwise it can only be looked at by itself.
func rdBringsWindows(st *remoteDesktopState) bool {
	return st.target.Kind == "display" && st.target.DisplayID != 0 && st.leaseID != "" && st.status.AccessibilityReady
}

func rdWindowsTitle(tx locales.Messages, st *remoteDesktopState) string {
	if rdBringsWindows(st) {
		return tx.RemoteDesktopWindows()
	}
	return tx.RemoteDesktopWindows() + " · " + tx.RemoteDesktopViewOnly()
}

// rdListedWindows are the computer's windows without the system's own parts.
func rdListedWindows(st *remoteDesktopState) []kongproto.RemoteHostWindow {
	var out []kongproto.RemoteHostWindow
	for _, w := range st.windows {
		if !rdIsSystemDaemonWindow(w) && w.Width >= 80 && w.Height >= 60 {
			out = append(out, w)
		}
	}
	return out
}

// renderRDWindowRows lists the windows with where they are. One elsewhere can
// be brought to the display in view, and put back.
func (r *Controller) renderRDWindowRows(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	live.Each(func() []kongproto.RemoteHostWindow { return rdListedWindows(st) }, func(w kongproto.RemoteHostWindow) uint32 { return w.ID },
		func(id uint32, window func() kongproto.RemoteHostWindow) {
			number := strconv.FormatUint(uint64(id), 10)
			key := "remote-desktop-window-" + number
			spot, where := live.Two(func() (rdWindowSpotKind, string) { return rdWindowSpot(window(), st.displays, st.target.DisplayID) })
			brought := live.Of(func() bool { return st.appStage.desktopBroughtWinIDs[id] })
			ui.Row().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
				rdTargetRow(ch, st, rdTargetRowOpts{
					key:      key,
					title:    func() string { return remoteDesktopWindowLabel(window(), tx.RemoteDesktopDisplayFallback(number)) },
					subtitle: func() string { return rdWindowSpotLabel(tx, spot(), where()) },
					selected: func() bool { return st.target.Kind == "window" && st.target.WindowID == id },
					press: func() {
						st.closeMenus()
						r.startRemoteDesktopTarget(kongproto.RemoteHostTarget{Kind: "window", WindowID: id, PID: window().PID}, false)
					},
				}).Style(s.Shrink(1), s.MinWidth(0))
				live.Show(func() bool { return rdBringsWindows(st) && (brought() || spot() != rdSpotOnThisDisplay) }, func() {
					label := live.Of(func() string {
						if brought() {
							return tx.RemoteDesktopAppPutBack()
						}
						return tx.RemoteDesktopWindowBring()
					})
					ui.ButtonBase().Key(key+"-move").Label(label).Disabled(live.Of(func() bool { return st.busy })).Style(s.Height(26), s.Padding(0, 9), s.Radius(7), rdCenter(), s.NoShrink(true),
						s.Background(ch.pillBg), rdRim(ch.pillBorder), kit.Hovered(s.Background(ch.pillHover)), rdInk(kit.FontCaption, kit.WeightStrong, ch.accent),
						s.When(brought, s.TextColor(ch.fgPrimary))).
						OnClick(func() {
							st.closeMenus()
							if brought() {
								r.remoteDesktopPutBackDesktopWindow(window())
							} else {
								r.remoteDesktopBringDesktopWindow(window(), st.target.DisplayID)
							}
						}).Children(func() { rdLabel(label) })
				})
			})
		})
}
