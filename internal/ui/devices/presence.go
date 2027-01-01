package devices

import (
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func remotePresenceMutedDotColor(p kit.Palette) ui.Color {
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

// RenderChatHostOfflineStrip says above the message box that the chat's
// device is offline and that a message sends once it is back, or that the
// device with its files is, with that device's Device Page
// (docs/specs/devices.md 3.8). Connecting states render in the composer
// connection banner instead so the same state never appears twice.
func (d *Controller) RenderChatHostOfflineStrip(c *ui.Context, opts OfflineStripOpts) bool {
	if d == nil || opts.BlockID == "" {
		return false
	}
	host, offline := d.offlineHost(opts.ServerID)
	filesOnly := !offline && opts.FilesServerID != "" && opts.FilesServerID != opts.ServerID
	if filesOnly {
		host, offline = d.offlineHost(opts.FilesServerID)
	}
	slow := !offline && filesOnly && opts.FilesWait
	if !offline && !slow {
		return false
	}
	hostLabel, pres, refused := kit.DisplayHostLabel(d.host.ServerLabel(host.serverID)), host.pres, host.refused
	if hostLabel == "" {
		hostLabel = opts.Tx.DevicesUnnamed()
	}

	tx, p := opts.Tx, opts.Palette
	glyphKind := "warning"
	if refused {
		glyphKind = "error"
	}
	var bannerText string
	switch {
	case refused:
		bannerText = tx.DevicesNotYoursFmt(hostLabel)
	case slow:
		bannerText = tx.ChatFilesSlowFmt(hostLabel)
	case pres.State == kongproto.NodePresenceRestarting:
		bannerText = tx.ChatHostRestartingBannerFmt(hostLabel)
	case filesOnly && !opts.FilesWait:
		bannerText = tx.ChatFilesOfflineFmt(hostLabel)
	case pres.State == kongproto.NodePresenceStopped:
		bannerText = tx.ChatHostStoppedBannerFmt(hostLabel)
	case pres.State == kongproto.NodePresenceSleeping:
		bannerText = tx.ChatHostSleepingBannerFmt(hostLabel)
	default:
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	}
	actionKey, actionLabel, onAction := "-device-page", tx.ChatDevicePage(), func() { d.OpenDevicePage(host.serverID) }
	if offline && !refused {
		switch d.host.WakeState(host.serverID) {
		case gateway.WakeTrying:
			bannerText = tx.ChatHostWakingBannerFmt(hostLabel)
		case gateway.WakeFailed:
			bannerText = tx.ChatHostWakeFailedBannerFmt(hostLabel)
		}
		if d.host.CanWake(host.serverID) && d.host.WakeState(host.serverID) != gateway.WakeTrying {
			actionKey, actionLabel, onAction = "-wake", tx.DevicesWake(), func() { d.host.WakeDevice(host.serverID) }
		}
	}

	key := "chat-host-offline-strip-" + opts.BlockID
	disableMotion := d.host.MotionDisabled(c)
	noticeTone := kit.NoticeToneWarning
	if refused {
		noticeTone = kit.NoticeToneDanger
	}

	compactStrip := !d.host.IsDesktopPlatform() || kit.NoticeCompactStack(c, opts.ColMaxW)
	ui.Row(c.Key(key)).FillWidth().Justify(ui.Center).
		Padding(6, opts.SidePad+opts.InsetEnd, 2, opts.SidePad+opts.InsetStart).Children(func() {
		if compactStrip {
			d.renderCompactOfflineStrip(c, compactOfflineStripArgs{
				key:           key,
				opts:          opts,
				bannerText:    bannerText,
				glyphKind:     glyphKind,
				refused:       refused,
				noticeTone:    noticeTone,
				actionKey:     actionKey,
				actionLabel:   actionLabel,
				disableMotion: disableMotion,
				onAction:      onAction,
			})
			return
		}
		rowH := kit.NoticeRowHeight(c)
		box := ui.Row(c.Key(key+"-box")).Grow(1).MaxWidth(opts.ColMaxW).MinWidth(0).
			MinHeight(rowH).Padding(4, 6, 4, 12).Gap(8).AlignItems(ui.Center)
		style := kit.ApplyNoticeSurface(box, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: opts.CardBorder,
			BaseBg:     p.SurfaceRaised,
			Tone:       noticeTone,
			Radius:     rowH / 2,
		})
		box.Children(func() {
			glyphTone := kit.ResolvePillTone("warning", p)
			if refused {
				glyphTone = kit.ResolvePillTone("error", p)
			}
			kit.RenderPillStatusGlyph(c, key+"-glyph", glyphKind, glyphTone.IndicatorColor, c.Theme().Dark, p, disableMotion)
			renderOfflineBannerText(c, p, bannerText, style.Text, refused, true)
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    opts.CardBorder,
				Key:           key + actionKey,
				Label:         actionLabel,
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick:       onAction,
			})
		})
	})
	return true
}

type compactOfflineStripArgs struct {
	key           string
	opts          OfflineStripOpts
	bannerText    string
	glyphKind     string
	refused       bool
	noticeTone    kit.NoticeTone
	actionKey     string
	actionLabel   string
	disableMotion bool
	onAction      func()
}

func (d *Controller) renderCompactOfflineStrip(c *ui.Context, a compactOfflineStripArgs) {
	p := a.opts.Palette
	dark := c.Theme().Dark
	glyphTone := kit.ResolvePillTone(a.glyphKind, p)
	radius := float32(19)

	applySurface := func(box ui.Element) ui.Color {
		if !a.refused && kit.ApplyMobileControlGlass(c, box, p, kit.MobileControlGlassOpts{Radius: radius, Interactive: false, Pressed: false, IsDesktop: d.host.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
			return p.Text
		}
		if !a.refused {
			bg, border := kit.PhoneCardSurface(dark, p)
			if !dark {
				border = p.Border.Alpha(0.75)
			}
			box.Background(bg).Border(0.5, border).Radius(radius)
			return p.Text
		}
		style := kit.ApplyNoticeSurface(box, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: a.opts.CardBorder,
			BaseBg:     p.SurfaceRaised,
			Tone:       a.noticeTone,
			Radius:     radius,
		})
		return style.Text
	}

	box := ui.Row(c.Key(a.key+"-box")).Grow(1).MaxWidth(a.opts.ColMaxW).MinWidth(0).
		MinHeight(38).Padding(5, 5, 5, 8).Gap(3).AlignItems(ui.Center)
	textCol := applySurface(box)
	box.Children(func() {
		kit.RenderPillStatusGlyph(c, a.key+"-glyph", a.glyphKind, glyphTone.IndicatorColor, dark, p, a.disableMotion)
		renderOfflineBannerText(c, p, a.bannerText, textCol, a.refused, false)
		renderCompactOfflineAction(c, p, compactOfflineActionOpts{
			key: a.key + a.actionKey, label: a.actionLabel, disableMotion: a.disableMotion, onClick: a.onAction,
		})
	})
}

func renderOfflineBannerText(c *ui.Context, p kit.Palette, text string, primaryCol ui.Color, refused, singleLine bool) {
	head, tail, hasSplit := cutOfflineBannerParts(text)
	if !hasSplit || refused {
		el := ui.Text(c, text).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(primaryCol).Grow(1).MinWidth(0)
		if singleLine {
			el.SingleLine().Ellipsis("…")
		}
		return
	}
	row := ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, head).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(primaryCol.Alpha(0.90)).SingleLine().Shrink(0)
		ui.Text(c, "·").FontSize(kit.FontLabel).TextColor(p.Muted.Alpha(0.75)).SingleLine().Shrink(0)
		sub := ui.Text(c, tail).FontSize(kit.FontLabel).FontWeight(kit.WeightRegular).TextColor(p.Muted).Grow(1).MinWidth(0)
		if singleLine {
			sub.SingleLine().Ellipsis("…")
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
	key           string
	label         string
	disableMotion bool
	onClick       func()
}

// renderCompactOfflineAction is the offline strip's one button.
func renderCompactOfflineAction(c *ui.Context, p kit.Palette, o compactOfflineActionOpts) {
	dark := c.Theme().Dark
	btnH := float32(28)
	btn := ui.ButtonBase(c.Key(o.key)).Height(btnH).Padding(0, 12).Radius(btnH / 2).
		Center().KeepFocus().Label(o.label).Shrink(0)
	bg := p.Text.Alpha(kit.MapBoolFloat(dark, 0.08, 0.045))
	border := p.Border.Alpha(kit.MapBoolFloat(dark, 0.65, 0.55))
	fg := p.Text.Alpha(0.84)
	weight := kit.WeightMedium
	if btn.Pressed() {
		bg = p.Pressed
	} else if kit.TouchHover(c, btn) {
		bg = p.Hover
	}
	btn.Background(bg).Border(0.5, border)
	kit.ApplyTouchPressScale(c, btn, 0.96, o.disableMotion)
	btn.Children(func() {
		ui.Text(c, o.label).FontSize(kit.FontLabel).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…")
	})
	kit.BindTouchClick(c, btn, func() {
		kit.PlayTouchHapticLight(c)
		if o.onClick != nil {
			o.onClick()
		}
	})
}
