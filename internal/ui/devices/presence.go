package devices

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func remotePresenceMutedDotColor(p kit.Palette) s.Color {
	return p.Muted
}

func formatPresenceLastSeen(tx locales.Messages, now time.Time, lastSeenMs int64) string {
	if lastSeenMs <= 0 {
		return ""
	}
	return tx.RemoteLastSeenAtFmt(kit.LastSeenStamp(tx, now, lastSeenMs))
}

func remoteOfflineStatusLabel(tx locales.Messages, now time.Time, pres PresenceView) string {
	base := kit.RemotePresenceShortStatusLabel(tx, pres.State)
	if seen := formatPresenceLastSeen(tx, now, pres.LastSeenMs); seen != "" && pres.State != kongproto.NodePresenceRestarting {
		return base + " · " + seen
	}
	return base
}

// offlineHost is a device that a chat needs and that does not answer.
type offlineHost struct {
	serverID string
	pres     PresenceView
	refused  bool
}

// offlineHost returns the state of a server that is offline. One that is only
// connecting is not.
func (d *Controller) offlineHost(serverID string) (offlineHost, bool) {
	host := offlineHost{serverID: kit.NormalizeServerID(serverID)}
	connecting := false
	if host.serverID == localServerID {
		snap := d.host.LocalServerSnapshot()
		if d.host.IsDesktopPlatform() || !d.host.HasIngressGatewayTarget() || snap.Ops.Connected {
			return host, false
		}
		connecting, host.pres = snap.Ops.Connecting, d.host.IngressPresence()
	} else {
		conn, ok := d.host.RemoteConnSnapshot(host.serverID)
		if !ok || conn.Connected || conn.Record.Disabled {
			return host, false
		}
		connecting, host.refused, host.pres = conn.Connecting, conn.Refused, conn.Presence
	}
	return host, !connecting || host.refused || host.pres.State == kongproto.NodePresenceRestarting ||
		d.host.WakeState(host.serverID) == gateway.WakeTrying
}

// missingHost is the device a chat goes without.
type missingHost struct {
	offlineHost
	// filesOnly is set where it is the device with the chat's files alone, and
	// slow where that answers, but the files are not there yet.
	filesOnly, slow, missing bool
}

func (d *Controller) missingHost(opts OfflineStripOpts) missingHost {
	chatOn, filesOn := opts.ServerID(), ""
	if opts.FilesServerID != nil {
		filesOn = opts.FilesServerID()
	}
	host, offline := d.offlineHost(chatOn)
	m := missingHost{offlineHost: host, missing: offline}
	if !offline && filesOn != "" && filesOn != chatOn {
		m.offlineHost, offline = d.offlineHost(filesOn)
		m.filesOnly, m.slow = true, !offline && opts.waits()
		m.missing = offline || m.slow
	}
	return m
}

// RenderChatHostOfflineStrip says above the message box that the chat's
// device is offline and that a message sends once it is back, or that the
// device with its files is, with that device's Device Page
// (docs/specs/devices.md 3.8). Connecting states render in the composer
// connection banner instead so the same state never appears twice: told reports
// whether the strip stands.
func (d *Controller) RenderChatHostOfflineStrip(opts OfflineStripOpts) (told func() bool) {
	if d == nil || opts.BlockID == "" {
		return func() bool { return false }
	}
	missing := live.Of(func() missingHost { return d.missingHost(opts) })
	told = func() bool { return missing().missing }
	live.Show(told, func() { d.offlineStrip(opts, missing) })
	return told
}

// waits reports whether a message waits for the device with the files.
func (o OfflineStripOpts) waits() bool { return o.FilesWait != nil && o.FilesWait() }

func (d *Controller) offlineStrip(opts OfflineStripOpts, missing func() missingHost) {
	refused := live.Of(func() bool { return missing().refused })
	tx, p := opts.Tx, opts.Palette
	glyphKind := live.Of(func() string {
		if refused() {
			return "error"
		}
		return "warning"
	})
	bannerText := live.Of(func() string {
		host := missing()
		name := kit.DisplayHostLabel(d.host.ServerLabel(host.serverID))
		if name == "" {
			name = tx.DevicesUnnamed()
		}
		waking := d.host.WakeState(host.serverID)
		switch {
		case host.refused:
			return tx.DevicesNotYoursFmt(name)
		case host.slow:
			return tx.ChatFilesSlowFmt(name)
		case waking == gateway.WakeTrying:
			return tx.ChatHostWakingBannerFmt(name)
		case waking == gateway.WakeFailed:
			return tx.ChatHostWakeFailedBannerFmt(name)
		case host.pres.State == kongproto.NodePresenceRestarting:
			return tx.ChatHostRestartingBannerFmt(name)
		case host.filesOnly && !opts.waits():
			return tx.ChatFilesOfflineFmt(name)
		case host.pres.State == kongproto.NodePresenceStopped:
			return tx.ChatHostStoppedBannerFmt(name)
		case host.pres.State == kongproto.NodePresenceSleeping:
			return tx.ChatHostSleepingBannerFmt(name)
		}
		return tx.ChatHostOfflineBannerFmt(name)
	})

	key := "chat-host-offline-strip-" + opts.BlockID
	glyph := live.Of(func() kit.PillToneSpec { return kit.ResolvePillTone(glyphKind(), p) })
	// One that can be woken is, in place of opening its page.
	wake := live.Of(func() bool {
		host := missing()
		return !host.refused && !host.slow && d.host.CanWake(host.serverID) && d.host.WakeState(host.serverID) != gateway.WakeTrying
	})
	action := func(show func(key, label string, onClick func())) {
		live.Show(wake, func() {
			show(key+"-wake", tx.DevicesWake(), func() { d.host.WakeDevice(missing().serverID) })
		}, func() {
			show(key+"-device-page", tx.ChatDevicePage(), func() { d.OpenDevicePage(missing().serverID) })
		})
	}

	compact := func() bool { return !d.host.IsDesktopPlatform() || kit.NoticeCompactStack(opts.Width()) }
	ui.Row().Key(key).Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(6, 0, 2)).Children(func() {
		live.From(compact, func(compact bool) {
			if compact {
				renderCompactOfflineStrip(compactOfflineStripArgs{
					key: key, opts: opts, bannerText: bannerText, glyph: glyph, refused: refused, action: action,
				})
				return
			}
			live.From(refused, func(refused bool) {
				rowH := kit.NoticeRowHeight()
				box := ui.Row().Key(key+"-box").Style(s.Grow(1), s.MaxWidth(live.Of(opts.Width)), s.MinWidth(0), s.MinHeight(rowH), s.Padding(4, 6, 4, 12), s.Gap(8), s.Align(s.Center))
				look := offlineSurface(box, opts, refused, rowH/2)
				box.Children(func() {
					kit.RenderPillStatusGlyph(glyph, p)
					live.From(bannerText, func(text string) { renderOfflineBannerText(p, text, look.Text, refused, true) })
					action(func(key, label string, onClick func()) {
						kit.NoticeActionButton(kit.NoticeActionButtonOpts{
							Palette:    p,
							CardBorder: opts.CardBorder,
							Key:        key,
							Label:      label,
							Variant:    kit.NoticeActionNeutral,
							OnClick:    onClick,
						})
					})
				})
			})
		})
	})
}

// offlineSurface gives box the look of a notice that a computer is offline, or
// that it refuses this device.
func offlineSurface(box ui.Element, opts OfflineStripOpts, refused bool, radius float32) kit.NoticeSurfaceStyle {
	tone := kit.NoticeToneWarning
	if refused {
		tone = kit.NoticeToneDanger
	}
	return kit.ApplyNoticeSurface(box, kit.NoticeSurfaceOpts{
		Palette:    opts.Palette,
		CardBorder: opts.CardBorder,
		BaseBg:     opts.Palette.SurfaceRaised,
		Tone:       tone,
		Radius:     radius,
	})
}

type compactOfflineStripArgs struct {
	key        string
	opts       OfflineStripOpts
	bannerText func() string
	glyph      func() kit.PillToneSpec
	refused    func() bool
	// action gives the button beside it to show.
	action func(show func(key, label string, onClick func()))
}

func renderCompactOfflineStrip(a compactOfflineStripArgs) {
	p, dark, radius := a.opts.Palette, kit.IsDark(), float32(19)
	live.From(a.refused, func(refused bool) {
		box := ui.Row().Key(a.key+"-box").Style(s.Grow(1), s.MaxWidth(live.Of(a.opts.Width)), s.MinWidth(0), s.MinHeight(38), s.Padding(5, 5, 5, 8), s.Gap(3), s.Align(s.Center))
		text := p.Text
		switch {
		case refused:
			text = offlineSurface(box, a.opts, true, radius).Text
		case !kit.ApplyMobileControlGlass(box, p, radius, ui.Element{}):
			bg, border := kit.PhoneCardSurface(dark, p)
			if !dark {
				border = p.Border.Alpha(0.75)
			}
			box.Style(s.Background(bg), s.BorderWidth(0.5), s.BorderColor(border), s.Radius(radius))
		}
		box.Children(func() {
			kit.RenderPillStatusGlyph(a.glyph, p)
			live.View(func() { renderOfflineBannerText(p, live.Read(a.bannerText), text, refused, false) })
			a.action(func(key, label string, onClick func()) {
				renderCompactOfflineAction(p, compactOfflineActionOpts{key: key, label: label, onClick: onClick})
			})
		})
	})
}

func renderOfflineBannerText(p kit.Palette, text string, primaryCol s.Color, refused, singleLine bool) {
	head, tail, hasSplit := cutOfflineBannerParts(text)
	if !hasSplit || refused {
		el := ui.Text(text).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(primaryCol), s.Grow(1), s.MinWidth(0))
		if singleLine {
			el.Style(s.SingleLine(true), s.Ellipsis("…"))
		}
		return
	}
	row := ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(4), s.Align(s.Center))
	row.Children(func() {
		ui.Text(head).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(primaryCol.Alpha(0.90)), s.SingleLine(true), s.NoShrink(true))
		ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted.Alpha(0.75)), s.SingleLine(true), s.NoShrink(true))
		sub := ui.Text(tail).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightRegular), s.TextColor(p.Muted), s.Grow(1), s.MinWidth(0))
		if singleLine {
			sub.Style(s.SingleLine(true), s.Ellipsis("…"))
		}
	})
}

func cutOfflineBannerParts(text string) (string, string, bool) {
	const sep = " · "
	for i := 0; i+len(sep) <= len(text); i++ {
		if text[i:i+len(sep)] == sep {
			return text[:i], text[i+len(sep):], true
		}
	}
	return text, "", false
}

type compactOfflineActionOpts struct {
	key     string
	label   string
	onClick func()
}

// renderCompactOfflineAction is the offline strip's one button.
func renderCompactOfflineAction(p kit.Palette, o compactOfflineActionOpts) {
	dark := kit.IsDark()
	btnH := float32(28)
	btn := ui.ButtonBase().Key(o.key).Style(s.Height(btnH), s.Padding(0, 12), s.Radius(btnH/2), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(p.Text.Alpha(kit.MapBoolFloat(dark, 0.08, 0.045))), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(kit.MapBoolFloat(dark, 0.65, 0.55))),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).KeepFocus().Label(o.label)
	kit.ApplyTouchPressScale(btn, 0.96, kit.MotionContextDisabled())
	btn.Children(func() {
		ui.Text(o.label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text.Alpha(0.84)), s.SingleLine(true), s.Ellipsis("…"))
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticLight()
		if o.onClick != nil {
			o.onClick()
		}
	})
}
