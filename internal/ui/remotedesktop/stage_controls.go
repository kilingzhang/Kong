package remotedesktop

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The bar above the picture on a computer: which computer it is, what of it
// shows, and what can be done with it.

// rdBar is what every part of the bar is given.
type rdBar struct {
	rdDesktopStageArgs
	ch  rdChromePalette
	fit func() rdBarFit
}

// rdBarFit is how much of itself the bar can afford to show.
type rdBarFit struct {
	// compact drops the codec readout, so that the computer's name stays whole.
	compact bool
	// tight shrinks the choice of the display and the zoom to their icons.
	tight bool
	// nameless drops the name that the tab around it already shows.
	nameless bool
	// dockWords has room for what the way back into the panel is called.
	dockWords bool
	left, gap float32
}

func (r *Controller) barFit(a rdDesktopStageArgs, window float32) rdBarFit {
	if a.embedded {
		w, f := a.paneW(), rdBarFit{left: 8, gap: 5}
		f.compact = w < 640 // also while the width is not known yet
		if w > 0 {
			f.nameless = w < 500
			if w < 560 {
				f.gap = 3
			}
		}
		f.tight = f.nameless
		return f
	}
	f := rdBarFit{left: 12, gap: 7}
	if !a.nativeWindow {
		return f
	}
	if a.st.zoom > 1.01 {
		window -= 80 // what the steps of the zoom take
	}
	f.compact, f.tight, f.dockWords = window < 1060, window < 900, window >= 1140
	if f.tight {
		f.gap = 3
	}
	if runtime.GOOS == "darwin" && !r.host.IsDedicatedFullScreen() {
		f.left = 78 // clear of the window's own buttons
	}
	return f
}

// inControl reports whether what the user does reaches the computer.
func (st *remoteDesktopState) inControl() bool {
	return st.phase == remoteDesktopStreaming && st.leaseID != "" && st.hasVisualFrameReady()
}

// toggleMenu opens a menu of the bar, which closes the others, or closes it.
func (st *remoteDesktopState) toggleMenu(open *bool) {
	next := !*open
	st.closeMenus()
	*open = next
}

func rdPill(ch rdChromePalette, pad float32) s.Attr {
	return s.Of(s.Height(26), s.Padding(0, pad), s.Radius(13), s.Gap(5), rdCenter(), s.Background(ch.pillBg), rdRim(ch.pillBorder))
}

// rdIconBtn is a button of the bar without words.
type rdIconBtn struct {
	key  string
	icon kit.IconRef
	tip  string
	on   func() bool
	// ends is set for one that ends something.
	ends  bool
	press func()
}

func (o rdIconBtn) render(ch rdChromePalette) ui.Element {
	live.Else(&o.on, false)
	on := live.Of(o.on)
	over := s.Of(s.Background(ch.pillBg), s.TextColor(ch.fgPrimary))
	if o.ends {
		over = s.Of(s.Background(ch.dangerBg), s.TextColor(ch.danger))
	}
	return ui.ButtonBase().Key(o.key).Label(o.tip).Tooltip(o.tip).AccessSelected(on).Style(rdSize(28, 28), s.Radius(7), rdCenter(), s.NoShrink(true), s.TextColor(ch.fgMuted),
		s.BorderWidth(.5), s.BorderColor(s.Transparent), kit.Hovered(over), s.Pressed(s.Background(ch.pillHover), s.TextColor(ch.fgPrimary)),
		kit.Holds(on, s.Background(ch.pillHover), s.BorderColor(ch.pillBorder), s.TextColor(ch.fgPrimary))).
		OnClick(o.press).Children(func() { o.icon.StandardView(s.Color{}) })
}

// renderRDInfoPill names the computer and how its picture comes, and opens the
// menu with the rest.
func (r *Controller) renderRDInfoPill(b rdBar) {
	ch, tx, st, open := b.ch, b.tx, b.st, &b.st.menusA.infoMenuOpen
	dot := func() s.Color {
		switch {
		case st.inControl():
			return ch.emerald
		case st.phase == remoteDesktopStreaming && st.hasVisualFrameReady():
			return ch.info
		case st.phase == remoteDesktopStreaming || st.phase == remoteDesktopConnecting:
			return ch.amber
		case st.phase == remoteDesktopError || st.phase == remoteDesktopPermissionNeeded || st.phase == remoteDesktopRemoteDisabled:
			return ch.danger
		}
		return ch.fgFaint
	}
	about := func() string {
		if st.phase == remoteDesktopConnecting {
			return tx.RemoteDesktopConnecting()
		}
		return st.streamText()
	}
	pill := ui.ButtonBase().Key("rd-info-btn").Label(tx.RemoteDesktopConnectionInfo()).Tooltip(tx.RemoteDesktopConnectionInfo()).AccessSelected(live.Of(func() bool { return *open })).
		Style(rdPill(ch, 9), s.Gap(6), s.MinWidth(0), s.NoShrink(func() bool { return b.fit().nameless }), kit.Hovered(s.Background(ch.pillHover)),
			kit.Holds(func() bool { return *open }, s.Background(ch.pillHover))).
		OnClick(func() { st.toggleMenu(open) }).Children(func() {
		kit.RenderStatusDot(7, live.Of(dot))
		ui.Show(func() bool { return !b.fit().nameless }, func() {
			ui.Text(live.Of(func() string { return kit.FirstNonEmptyString(st.label, tx.RemoteDesktopTitle()) })).Style(rdWords(kit.FontBody, kit.WeightStrong, ch.fgPrimary), s.Ellipsis("…"),
				s.MaxWidth(func() float32 {
					if b.fit().compact {
						return 104
					}
					return 180
				}))
		})
		live.Show(func() bool { return !b.fit().compact && about() != "" }, func() {
			ui.Text(live.Of(func() string { return "· " + about() })).Style(s.FontSize(kit.FontCaption), s.FontFeatures("tnum"), s.SingleLine(true), s.MaxWidth(150), s.Ellipsis("…"),
				s.TextColor(live.Of(func() s.Color {
					if st.phase == remoteDesktopConnecting {
						return ch.amber
					}
					return ch.fgMuted
				})))
		})
		kit.WSChevronDownIcon.StandardView(ch.fgMuted).Style(s.NoShrink(true))
	})
	r.renderDesktopInfoMenu(ch, tx, st, pill)
}

// streamText says in short how the picture comes, as "H264 60fps".
func (st *remoteDesktopState) streamText() string {
	if st.phase != remoteDesktopStreaming {
		return ""
	}
	codec, fps := strings.ToUpper(string(st.codec)), st.decoder.measuredFPS
	if codec == "" && st.isAppleShare() {
		codec = "RFB"
	}
	if fps <= 0 && (st.decoder.hasDecodedFrame || st.stream == nil && !st.isAppleShare()) {
		fps = st.decoder.streamFPS
	}
	if fps <= 0 {
		return codec
	}
	return strings.TrimSpace(fmt.Sprintf("%s %dfps", codec, fps))
}

// renderRDTargetPill says which display or window shows, and opens the choice.
func (r *Controller) renderRDTargetPill(b rdBar) {
	ch, tx, st, open := b.ch, b.tx, b.st, &b.st.menusA.targetMenuOpen
	name := live.Of(func() string { return r.remoteDesktopActiveTargetLabel(tx) })
	tight := func() bool { return b.fit().tight }
	pill := ui.ButtonBase().Key("rd-target-btn").Label(tx.RemoteDesktopSwitchTarget()).Tooltip(func() string {
		if tight() {
			return tx.RemoteDesktopSwitchTarget() + " · " + name()
		}
		return tx.RemoteDesktopSwitchTarget()
	}).AccessSelected(live.Of(func() bool { return *open })).
		Style(rdPill(ch, 9), s.MinWidth(0), s.NoShrink(tight), kit.Hovered(s.Background(ch.pillHover)), kit.Holds(func() bool { return *open }, s.Background(ch.pillHover)),
			s.MaxWidth(func() float32 {
				if b.fit().compact {
					return 116
				}
				return 210
			})).
		OnClick(func() { st.toggleMenu(open) }).Children(func() {
		kit.RDTargetIcon.StandardView(ch.fgMuted).Style(s.NoShrink(true))
		ui.Show(func() bool { return !tight() }, func() {
			ui.Text(name).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary), s.Shrink(1), s.MinWidth(0), s.Ellipsis("…"))
		})
		kit.WSChevronDownIcon.StandardView(ch.fgMuted).Style(s.NoShrink(true))
	})
	r.renderDesktopTargetMenu(ch, tx, st, pill)
}

// rdGrip is who has the computer's keyboard and mouse.
type rdGrip uint8

const (
	rdMayTake  rdGrip = iota // offered to this device
	rdOnlyLook               // a single window can only be looked at
	rdTaking                 // control is there, the picture not yet
	rdHolds
)

func (st *remoteDesktopState) grip() rdGrip {
	switch {
	case st.target.Kind == "window":
		return rdOnlyLook
	case st.inControl():
		return rdHolds
	case st.leaseID != "":
		return rdTaking
	}
	return rdMayTake
}

func (r *Controller) renderRDGrip(b rdBar) {
	ch, tx, st := b.ch, b.tx, b.st
	live.From(st.grip, func(grip rdGrip) {
		switch grip {
		case rdOnlyLook:
			ui.Row().Style(rdPill(ch, 10), s.NoShrink(true)).Children(func() {
				kit.RDEyeIcon.StandardView(ch.fgMuted)
				ui.Text(tx.RemoteDesktopViewOnly()).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgMuted))
			})
		case rdTaking:
			ui.Row().Key("rd-starting-pill").Style(rdPill(ch, 10), s.NoShrink(true)).Children(func() {
				kit.RenderStatusDot(6, ch.amber)
				ui.Text(tx.RemoteDesktopConnecting()).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgMuted))
			})
		case rdHolds:
			// Under the pointer it says what a press does.
			release := ui.ButtonBase().Key("remote-desktop-release").Label(tx.RemoteDesktopRelease()).Tooltip(tx.RemoteDesktopRelease()).OnClick(r.remoteDesktopReleaseControl)
			over := kit.Over(release)
			fg := func() s.Color {
				if over() {
					return ch.danger
				}
				return ch.emerald
			}
			release.Style(rdPill(ch, 10), s.NoShrink(true), s.Background(ch.emeraldBg), s.BorderColor(ch.emeraldRim), rdInk(kit.FontLabel, kit.WeightStrong, fg),
				kit.Hovered(s.Background(ch.dangerBg), s.BorderColor(ch.dangerBorder))).Children(func() {
				kit.RenderStatusDot(6, fg)
				rdLabel(func() string {
					if over() {
						return tx.RemoteDesktopRelease()
					}
					return tx.RemoteDesktopControlling()
				})
			})
		default:
			ui.ButtonBase().Key("remote-desktop-acquire").Label(tx.RemoteDesktopAcquire()).Tooltip(tx.RemoteDesktopAcquire()).Disabled(live.Of(func() bool { return st.busy || st.sessionID == "" })).
				Style(s.Height(26), s.Padding(0, 11), s.Radius(13), rdCenter(), s.NoShrink(true), s.Background(ch.accent), rdInk(kit.FontLabel, kit.WeightStrong, rdWhite)).
				OnClick(func() { r.remoteDesktopAcquireControl() }).Children(func() { rdLabel(tx.RemoteDesktopAcquire()) })
		}
	})
}

// renderRDZoom steps the size of a picture larger than its room, or offers its
// actual size.
func (r *Controller) renderRDZoom(b rdBar) {
	ch, tx, st := b.ch, b.tx, b.st
	live.Show(func() bool { return st.zoom <= 1.01 }, func() {
		rdIconBtn{key: "rd-scale-btn", icon: kit.RDScaleActualIcon, tip: tx.RemoteDesktopActualSize(), press: r.remoteDesktopToggleScale}.render(ch)
	}, func() {
		step := func(key, tip string, icon kit.IconRef, by float64, most bool) {
			ui.Show(func() bool { return !b.fit().tight }, func() {
				ui.ButtonBase().Key(key).Label(tip).Tooltip(tip).Disabled(live.Of(func() bool { return most && st.zoom >= 3.99 })).Style(rdSize(24, 26), rdCenter(), kit.Hovered(s.Background(ch.pillHover))).
					OnClick(func() { r.remoteDesktopStepZoom(by) }).Children(func() { icon.StandardView(ch.fgPrimary) })
			})
		}
		percent := live.Of(func() string { return strconv.Itoa(int(st.zoom*100 + 0.5)) })
		ui.Row().Style(rdPill(ch, 0), s.Gap(0), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
			step("rd-zoom-out", tx.RemoteDesktopZoomOut(), kit.RDZoomOutIcon, -0.25, false)
			ui.ButtonBase().Key("remote-desktop-reset-zoom").Label(func() string { return tx.RemoteDesktopResetZoom(percent()) }).Tooltip(tx.RemoteDesktopFitWindow()).
				Style(s.Height(26), s.Padding(0, 7), s.Gap(4), rdCenter(), kit.Hovered(s.Background(ch.pillHover))).
				OnClick(r.remoteDesktopToggleScale).Children(func() {
				kit.RDScaleFitIcon.StandardView(ch.fgMuted)
				ui.Text(func() string { return percent() + "%" }).Style(rdWords(kit.FontCaption, kit.WeightStrong, ch.fgPrimary), s.FontFeatures("tnum"))
			})
			step("rd-zoom-in", tx.RemoteDesktopZoomIn(), kit.RDZoomInIcon, 0.25, true)
		})
	})
}

// renderRDActions are the bar's buttons for a computer that shows. The user
// chooses which of them the bar keeps.
func (r *Controller) renderRDActions(b rdBar) {
	ch, tx, st := b.ch, b.tx, b.st
	r.renderRDGrip(b)
	part := func(id string, also func() bool, content func()) {
		live.Else(&also, true)
		live.Show(func() bool { return !r.host.IsToolbarItemHidden(id) && also() }, content)
	}
	screen := func() bool { return st.target.Kind == "display" }
	menu := func(key, tip string, icon kit.IconRef, open *bool) ui.Element {
		return rdIconBtn{key: key, icon: icon, tip: tip, on: func() bool { return *open }, press: func() { st.toggleMenu(open) }}.render(ch)
	}

	part("scale", nil, func() { r.renderRDZoom(b) })
	part("zoom_mode", nil, func() {
		rdIconBtn{key: "rd-zoom-mode-btn", icon: kit.RDZoomInIcon, tip: tx.RemoteDesktopZoomMode(), on: func() bool { return st.viewportHUD.zoomMode }, press: func() { r.toggleZoomMode(st) }}.render(ch)
	})
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		part("pointer_lock", func() bool { return st.inControl() && screen() }, func() {
			rdIconBtn{key: "rd-pointer-lock-btn", icon: kit.RDPointerLockIcon, tip: tx.RemoteDesktopPointerLock(), on: func() bool { return st.viewportHUD.pointerLockDesired }, press: func() {
				st.viewportHUD.pointerLockDesired = !st.viewportHUD.pointerLockDesired
				if st.viewportHUD.pointerLockDesired {
					st.viewportHUD.zoomMode = false
				}
				r.syncRemoteDesktopNativeInteraction()
			}}.render(ch)
		})
	}
	part("audio", func() bool { return screen() && (!st.isAppleShare() || st.appleShareSupportsAudio()) }, func() {
		live.From(func() bool { return st.avDisplay.audioEnabled }, func(on bool) {
			o := rdIconBtn{key: "rd-audio-btn", icon: kit.RDAudioOffIcon, tip: tx.RemoteDesktopAudioOff(), on: live.Just(on), press: r.remoteDesktopToggleAudio}
			if on {
				o.icon, o.tip = kit.RDAudioOnIcon, tx.RemoteDesktopAudioOn()
			}
			o.render(ch)
		})
	})
	part("privacy", func() bool { return screen() && !st.isAppleShare() }, func() { r.renderRDPrivacy(ch, tx, st) })
	part("clipboard", nil, func() {
		r.renderDesktopClipboardPopover(ch, tx, st, menu("rd-clip-btn", tx.RemoteDesktopClipboard(), kit.RDClipboardIcon, &st.menusA.clipMenuOpen))
	})
	part("commands", nil, func() {
		r.renderDesktopCommandsPopover(ch, tx, st, menu("rd-cmd-btn", tx.RemoteDesktopCommands(), kit.RDCommandIcon, &st.menusA.cmdMenuOpen))
	})
	part("mini_monitor", nil, func() {
		rdIconBtn{key: "rd-mini-monitor-btn", icon: kit.RDPiPIcon, tip: tx.RemoteDesktopMiniMonitor(), press: r.remoteDesktopToggleMiniMonitor}.render(ch)
	})
	part("debug", nil, func() {
		rdIconBtn{key: "rd-debug-hud-btn", icon: kit.RDGaugeIcon, tip: tx.RemoteDesktopDebugPanel(), on: func() bool { return st.unlockUI.showDebugHUD }, press: func() { toggleFigures(st) }}.render(ch)
	})
}

// toggleZoomMode has the pointer zoom into the picture in place of clicking on
// it.
func (r *Controller) toggleZoomMode(st *remoteDesktopState) {
	st.viewportHUD.zoomMode = !st.viewportHUD.zoomMode
	r.syncRemoteDesktopNativeInteraction()
}

// toggleFigures shows the connection's figures over the picture, which the
// computer measures only while they are seen.
func toggleFigures(st *remoteDesktopState) {
	on := !st.unlockUI.showDebugHUD
	st.unlockUI.showDebugHUD = on
	st.syncTelemetryFlags()
	if stream := st.stream; stream != nil {
		stream.SetTelemetryEnabled(on)
		if on {
			go func() { _ = stream.Ping(time.Now().UnixMicro()) }()
		}
	}
}

// renderRDWindowButtons move the screen elsewhere, and end it.
func (r *Controller) renderRDWindowButtons(b rdBar) {
	ch, tx, st := b.ch, b.tx, b.st
	if b.nativeWindow {
		live.Show(func() bool { return r.dockAction() != nil }, func() {
			label, icon, dock := tx.RemoteDesktopDockInSidebar(), kit.WSChangesPanelIcon, func() {
				if dock := r.dockAction(); dock != nil {
					dock()
				}
			}
			ui.Show(func() bool { return b.fit().dockWords }, func() {
				ui.ButtonBase().Key("rd-dock-sidebar-btn").Label(label).Style(rdPill(ch, 10), s.Gap(6), s.NoShrink(true), kit.Hovered(s.Background(ch.pillHover)), s.Pressed(s.Background(ch.pillHover))).
					OnClick(dock).Children(func() {
					icon.StandardView(ch.fgMuted)
					ui.Text(label).Style(rdWords(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
				})
			}, func() { rdIconBtn{key: "rd-dock-sidebar-btn", icon: icon, tip: label, press: dock}.render(ch) })
		})
		live.From(r.host.IsDedicatedFullScreen, func(full bool) {
			o := rdIconBtn{key: "rd-fullscreen-btn", icon: kit.RDFullScreenIcon, tip: tx.RemoteDesktopFullScreen(), press: r.host.ToggleDedicatedFullScreen}
			if full {
				o.icon, o.tip = kit.RDExitFullIcon, tx.RemoteDesktopExitFullScreen()
			}
			o.render(ch)
		})
	}
	if b.embedded && b.popOut != nil && r.host.IsDesktopPlatform() {
		rdIconBtn{key: "rd-popout-btn", icon: kit.ExternalOpenIcon, tip: tx.RemoteDesktopPopOutWindow(), press: b.popOut}.render(ch)
	}
	end := rdIconBtn{key: "rd-disconnect-btn", icon: kit.CloseIcon, tip: tx.RemoteDesktopDisconnect(), ends: true, press: func() { r.DisconnectSession(st.connMeta.sessionKey, true) }}
	if !b.nativeWindow && !b.embedded {
		end.key, end.tip, end.press = "remote-desktop-close", tx.RemoteDesktopClose(), b.closePanel
	}
	end.render(ch)
}

// dockAction moves the screen in this window back to the main window's side
// panel; nil where there is none to take it.
func (r *Controller) dockAction() func() {
	if dock := r.host.MainAppDock(); dock != nil {
		return dock
	}
	if r.host.WorkspaceAnchorBlockID() != "" {
		return r.dockRemoteDesktopToRightPanel
	}
	return nil
}

type rdPrivacyUIState struct {
	mu               sync.Mutex
	menuOpen         bool
	loading          bool
	mode             kongproto.RemoteHostPrivacyMode
	hostMuted        bool
	supportedModes   []kongproto.RemoteHostPrivacyMode
	ends             kongproto.RemoteHostCoverEnd
	fetchedForClient *kongrpc.Client
	fetchedSessionID string
	// asked numbers the questions to the computer, and answered is the newest
	// one whose answer shows: answers may overtake each other.
	asked, answered uint64
}

func (r *Controller) privacyUIState() *rdPrivacyUIState {
	return r.remoteDesktopState().ensurePrivacyUIState()
}

// rdPrivacyLook is what the menu of the cover shows.
type rdPrivacyLook struct {
	mode         kongproto.RemoteHostPrivacyMode
	modes        []kongproto.RemoteHostPrivacyMode
	ends         kongproto.RemoteHostCoverEnd
	muted, fixed bool // fixed while the computer can not be asked
}

func (st *remoteDesktopState) privacyLook() rdPrivacyLook {
	ps := st.ensurePrivacyUIState()
	ps.mu.Lock()
	defer ps.mu.Unlock()
	look := rdPrivacyLook{mode: ps.mode, modes: slices.Clone(ps.supportedModes), ends: ps.ends, muted: ps.hostMuted, fixed: st.client == nil || ps.loading}
	if look.mode == "" {
		look.mode = kongproto.RemoteHostPrivacyOff
	}
	if len(look.modes) == 0 {
		look.modes = []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyOff, kongproto.RemoteHostPrivacyCurtain, kongproto.RemoteHostPrivacyScreenOff}
	}
	return look
}

// renderRDPrivacy is the button and the menu of the cover over the computer's
// own screen and of its sound.
func (r *Controller) renderRDPrivacy(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	ps := st.ensurePrivacyUIState()
	live.Sync(func() {
		ps.mu.Lock()
		ask := st.phase == remoteDesktopStreaming && st.client != nil && (ps.fetchedForClient != st.client || ps.fetchedSessionID != st.sessionID)
		if ask {
			ps.fetchedForClient, ps.fetchedSessionID = st.client, st.sessionID
		}
		ps.mu.Unlock()
		if ask {
			r.remoteDesktopRefreshPrivacyStatus()
		}
	})
	title := tx.RemoteDesktopPrivacyTitle()
	btn := rdIconBtn{key: "rd-privacy-btn", icon: kit.RDEyeIcon, tip: title, on: func() bool {
		look := st.privacyLook()
		return ps.menuOpen || rdCovers(look.mode) || look.muted
	}, press: func() {
		st.toggleMenu(&ps.menuOpen)
		if ps.menuOpen {
			r.remoteDesktopRefreshPrivacyStatus()
		}
	}}.render(ch)
	r.rdBarMenu(ch, btn, rdBarMenu{key: "rd-privacy-sheet", title: title, open: &ps.menuOpen, width: 220, pad: 10, gap: 6}, func(bool) {
		rdSmallHeading(ch, title)
		live.From(st.privacyLook, func(look rdPrivacyLook) {
			line := func(key, label string, icon *kit.IconRef, on bool, press func()) {
				b := ui.ButtonBase().Key(key).Label(label).AccessSelected(on).Disabled(look.fixed).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(6), s.Gap(6),
					rdCenter(), rdInk(kit.FontLabel, kit.WeightMedium, ch.fgPrimary))
				if icon != nil {
					b.Style(s.Justify(s.Start))
				}
				if on {
					b.Style(s.Background(ch.accent), s.TextColor(rdWhite))
				} else {
					b.Style(s.Background(ch.pillBg), kit.Hovered(s.Background(ch.pillHover)))
				}
				b.OnClick(press).Children(func() {
					if icon != nil {
						icon.StandardView(s.Color{})
					}
					rdLabel(label)
				})
			}
			for _, mode := range look.modes {
				line("rd-privacy-mode-"+string(mode), rdPrivacyModeLabel(tx, mode), nil, look.mode == mode, func() {
					ps.menuOpen = false
					r.chooseCover(st, mode)
				})
			}
			if words := coverEndText(tx, look.ends); words != "" && rdCovers(look.mode) {
				ui.Text(words).Style(s.Padding(0, 4), s.FontSize(kit.FontCaption), s.TextColor(ch.fgMuted))
			}
			label, icon := tx.RemoteDesktopHostAudioMute(), &kit.RDAudioOnIcon
			if look.muted {
				label, icon = tx.RemoteDesktopHostAudioUnmute(), &kit.RDAudioOffIcon
			}
			line("rd-privacy-host-mute", label, icon, look.muted, func() { r.remoteDesktopSetHostAudioMute(!look.muted) })
		})
	})
}

func rdPrivacyModeLabel(tx locales.Messages, mode kongproto.RemoteHostPrivacyMode) string {
	switch mode {
	case kongproto.RemoteHostPrivacyCurtain:
		return tx.RemoteDesktopPrivacyCurtain()
	case kongproto.RemoteHostPrivacyScreenOff:
		return tx.RemoteDesktopPrivacyScreenOff()
	default:
		return tx.RemoteDesktopPrivacyOff()
	}
}

func (r *Controller) remoteDesktopRefreshPrivacyStatus() {
	r.askPrivacy(r.remoteDesktopState(), "remotehost.privacy.status", map[string]any{}, nil)
}

// endsHow is what becomes of the cover after the user left.
func (ps *rdPrivacyUIState) endsHow() kongproto.RemoteHostCoverEnd {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.ends
}

// chooseCover covers or uncovers the computer's screen for the user, whose
// choice stands from then on.
func (r *Controller) chooseCover(st *remoteDesktopState, mode kongproto.RemoteHostPrivacyMode) {
	st.phone.cover.byHand = mode
	r.remoteDesktopSetPrivacyMode(mode)
}

// coversOnUnlock reports whether the computer hides its own screen before it
// opens for this device. Nobody sits at a locked computer, so a phone wants it
// covered unless the user decided otherwise.
func (r *Controller) coversOnUnlock(st *remoteDesktopState) bool {
	if choice := st.phone.cover.byHand; choice != "" {
		return rdCovers(choice)
	}
	return r.host.AutoCover() && !r.host.IsDesktopPlatform()
}

// coverEndText says what becomes of the cover after the user left. A computer
// with an earlier version does not tell.
func coverEndText(tx locales.Messages, end kongproto.RemoteHostCoverEnd) string {
	switch end {
	case kongproto.RemoteHostCoverLocks:
		return tx.RemoteDesktopCoverLocks()
	case kongproto.RemoteHostCoverStays:
		return tx.RemoteDesktopCoverStays()
	}
	return ""
}

func (r *Controller) remoteDesktopSetPrivacyMode(mode kongproto.RemoteHostPrivacyMode) {
	r.callPrivacyRPC("remotehost.privacy.set", map[string]any{"mode": mode})
}

func (r *Controller) remoteDesktopSetHostAudioMute(muted bool) {
	r.callPrivacyRPC("remotehost.audio.host_mute", map[string]any{"muted": muted})
}

func (r *Controller) callPrivacyRPC(method string, payload map[string]any) {
	st := r.remoteDesktopState()
	if st.client == nil {
		return
	}
	setLoading := func(st *remoteDesktopState, on bool) {
		ps := st.ensurePrivacyUIState()
		ps.mu.Lock()
		ps.loading = on
		ps.mu.Unlock()
	}
	setLoading(st, true)
	r.host.InvalidateAllWindows()
	r.askPrivacy(st, method, payload, func(cur *remoteDesktopState, _ error) bool {
		setLoading(cur, false)
		return true
	})
}

// askPrivacy asks the computer about its cover and sound, or changes them, and
// shows the answer unless a later question was answered already. Before that,
// then sees how it went and may refuse the answer.
func (r *Controller) askPrivacy(st *remoteDesktopState, method string, payload map[string]any, then func(cur *remoteDesktopState, err error) bool) {
	client := st.client
	if client == nil {
		return
	}
	gen := st.gen
	ps := st.ensurePrivacyUIState()
	ps.mu.Lock()
	ps.asked++
	number := ps.asked
	ps.mu.Unlock()
	go func() {
		var res kongproto.RemoteHostPrivacyState
		err := client.Call(context.Background(), method, payload, &res)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if then != nil && !then(cur, err) || err != nil {
				return
			}
			applyPrivacyResultToState(cur.ensurePrivacyUIState(), number, res)
		})
	}()
}

func applyPrivacyResultToState(ps *rdPrivacyUIState, number uint64, res kongproto.RemoteHostPrivacyState) {
	mode := res.Mode
	if mode == "" {
		mode = kongproto.RemoteHostPrivacyOff
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if number < ps.answered {
		return
	}
	ps.answered = number
	ps.mode = mode
	ps.hostMuted = res.HostMuted
	ps.ends = res.Ends
	if len(res.SupportedModes) > 0 {
		ps.supportedModes = append([]kongproto.RemoteHostPrivacyMode(nil), res.SupportedModes...)
	}
}
