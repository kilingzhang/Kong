package devices

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"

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
	seenAt := time.UnixMilli(lastSeenMs)
	elapsed := now.Sub(seenAt)
	if elapsed < 0 {
		elapsed = 0
	}
	var stamp string
	switch {
	case elapsed < time.Minute:
		stamp = tx.RemoteLastSeenMinsFmt(1)
	case elapsed < time.Hour:
		stamp = tx.RemoteLastSeenMinsFmt(int(elapsed.Minutes()))
	case elapsed < 6*time.Hour:
		stamp = tx.RemoteLastSeenHoursFmt(int(elapsed.Hours()))
	case seenAt.Year() == now.Year() && seenAt.YearDay() == now.YearDay():
		stamp = seenAt.Local().Format("15:04")
	default:
		stamp = seenAt.Local().Format("01/02 15:04")
	}
	return tx.RemoteLastSeenAtFmt(stamp)
}

func remoteOfflineStatusLabel(tx locales.Messages, now time.Time, pres PresenceView) string {
	base := kit.RemotePresenceShortStatusLabel(tx, pres.State)
	if seen := formatPresenceLastSeen(tx, now, pres.LastSeenMs); seen != "" && pres.State != kongproto.NodePresenceRestarting {
		return base + " · " + seen
	}
	return base
}

// RenderChatHostOfflineStrip renders the non-blocking offline/restarting strip above a chat timeline.
func (d *Controller) RenderChatHostOfflineStrip(c *ui.Context, opts OfflineStripOpts) {
	if d == nil || opts.BlockID == "" {
		return
	}
	ownerSID := kit.NormalizeServerID(opts.ServerID)
	var (
		hostLabel  string
		pres       PresenceView
		connecting bool
		authFailed bool
		isIngress  bool
	)
	if ownerSID == "" || ownerSID == localServerID {
		snap := d.host.LocalServerSnapshot()
		if d.host.IsDesktopPlatform() || !d.host.HasIngressGatewayTarget() || snap.Ops.Connected {
			return
		}
		isIngress = true
		hostLabel = kit.DisplayHostLabel(d.host.ServerLabel(localServerID))
		connecting = snap.Ops.Connecting
		pres = d.host.IngressPresence()
	} else {
		conn, ok := d.host.RemoteConnSnapshot(ownerSID)
		if !ok || conn.Connected || conn.Record.Disabled {
			return
		}
		hostLabel = kit.DisplayHostLabel(d.host.ServerLabel(ownerSID))
		connecting = conn.Connecting
		authFailed = conn.AuthFailed || conn.Record.AuthFailed
		pres = conn.Presence
	}
	if hostLabel == "" {
		hostLabel = opts.Tx.DevicesPairedUnnamed()
	}

	tx, p := opts.Tx, opts.Palette
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	var bannerText string
	switch {
	case authFailed:
		dotColor = p.Danger
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	case pres.State == kongproto.NodePresenceRestarting || connecting:
		dotColor = p.Warning
		pulsing = true
		if pres.State == kongproto.NodePresenceRestarting {
			bannerText = tx.ChatHostRestartingBannerFmt(hostLabel)
		} else {
			bannerText = fmt.Sprintf("%s · %s", hostLabel, tx.SidebarConnecting())
		}
	case pres.State == kongproto.NodePresenceStopped:
		bannerText = tx.ChatHostStoppedBannerFmt(hostLabel)
	case pres.State == kongproto.NodePresenceSleeping:
		dotColor = p.Warning
		bannerText = tx.ChatHostSleepingBannerFmt(hostLabel)
	default:
		dotColor = p.Warning
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	}
	if seen := formatPresenceLastSeen(tx, time.Now(), pres.LastSeenMs); seen != "" && pres.State != kongproto.NodePresenceRestarting && !connecting {
		bannerText += " · " + seen
	}

	altGW, hasAlt := d.host.FindAlternativeOnlineMobileGateway()
	if !isIngress {
		hasAlt = false
	}
	canCheck := !connecting && pres.State != kongproto.NodePresenceRestarting
	var switchLabel string
	if hasAlt {
		var cardLabel, cardHostname string
		if altGW.Card != nil {
			cardLabel = altGW.Card.Label
			cardHostname = altGW.Card.Capabilities.Hostname
		}
		switchLabel = tx.MobileSwitchOnlineGatewayFmt(kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), altGW.Label, cardLabel, cardHostname))
	}

	key := "chat-host-offline-strip-" + opts.BlockID
	disableMotion := d.host.MotionDisabled(c)
	noticeTone := kit.NoticeToneNeutral
	if authFailed {
		noticeTone = kit.NoticeToneDanger
	}
	onSwitch := func() {
		if hasAlt {
			d.host.SwitchIngressGatewayAsync(altGW.ID)
		}
	}
	onCheck := func() {
		if isIngress {
			d.host.StartMobileIngress(true)
		} else {
			d.host.RetryRemoteHostAsync(ownerSID)
		}
	}

	compactStrip := !d.host.IsDesktopPlatform() || kit.NoticeCompactStack(c, opts.ColMaxW)
	ui.Row(c.Key(key)).FillWidth().Justify(ui.Center).
		Padding(6, opts.SidePad+opts.InsetEnd, 2, opts.SidePad+opts.InsetStart).Children(func() {
		if compactStrip {
			d.renderCompactOfflineStrip(c, compactOfflineStripArgs{
				key:           key,
				opts:          opts,
				bannerText:    bannerText,
				dotColor:      dotColor,
				pulsing:       pulsing,
				authFailed:    authFailed,
				noticeTone:    noticeTone,
				hasAlt:        hasAlt,
				canCheck:      canCheck,
				switchLabel:   switchLabel,
				checkLabel:    tx.RemoteCheckOnline(),
				disableMotion: disableMotion,
				onSwitch:      onSwitch,
				onCheck:       onCheck,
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
			remoteStatusDot(c, remoteStatusDotOpts{
				key: key + "-dot", p: p, color: dotColor, size: 7,
				pulsing: pulsing, disableMotion: disableMotion,
			})
			renderOfflineBannerText(c, p, bannerText, style.Text, authFailed, true)
			if hasAlt {
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    opts.CardBorder,
					Key:           key + "-switch",
					Label:         switchLabel,
					Variant:       kit.NoticeActionAccentTint,
					DisableMotion: disableMotion,
					OnClick:       onSwitch,
				})
			}
			if canCheck {
				kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
					Palette:       p,
					CardBorder:    opts.CardBorder,
					Key:           key + "-check",
					Label:         tx.RemoteCheckOnline(),
					Variant:       kit.NoticeActionNeutral,
					DisableMotion: disableMotion,
					OnClick:       onCheck,
				})
			}
		})
	})
}

type compactOfflineStripArgs struct {
	key           string
	opts          OfflineStripOpts
	bannerText    string
	dotColor      ui.Color
	pulsing       bool
	authFailed    bool
	noticeTone    kit.NoticeTone
	hasAlt        bool
	canCheck      bool
	switchLabel   string
	checkLabel    string
	disableMotion bool
	onSwitch      func()
	onCheck       func()
}

func (d *Controller) renderCompactOfflineStrip(c *ui.Context, a compactOfflineStripArgs) {
	p := a.opts.Palette
	dark := c.Theme().Dark
	twoActions := a.hasAlt && a.canCheck
	oneAction := (a.hasAlt != a.canCheck)
	radius := float32(18)
	if !twoActions {
		radius = 19
	}

	applySurface := func(box ui.Element) ui.Color {
		if !a.authFailed && kit.ApplyMobileControlGlass(c, box, p, kit.MobileControlGlassOpts{Radius: radius, Interactive: false, Pressed: false, IsDesktop: d.host.IsDesktopPlatform(), GlassMaterial: kit.MobileGlassContextActive(c)}) {
			return p.Text
		}
		if !a.authFailed {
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

	if !twoActions {
		padRight := float32(12)
		if oneAction {
			padRight = 5
		}
		box := ui.Row(c.Key(a.key+"-box")).Grow(1).MaxWidth(a.opts.ColMaxW).MinWidth(0).
			MinHeight(38).Padding(5, padRight, 5, 8).Gap(3).AlignItems(ui.Center)
		textCol := applySurface(box)
		box.Children(func() {
			remoteStatusDot(c, remoteStatusDotOpts{
				key: a.key + "-dot", p: p, color: a.dotColor, size: 7,
				pulsing: a.pulsing, disableMotion: a.disableMotion,
			})
			renderOfflineBannerText(c, p, a.bannerText, textCol, a.authFailed, true)
			if a.hasAlt {
				renderCompactOfflineAction(c, p, compactOfflineActionOpts{
					key: a.key + "-switch", label: a.switchLabel, accent: true, disableMotion: a.disableMotion, onClick: a.onSwitch,
				})
			} else if a.canCheck {
				renderCompactOfflineAction(c, p, compactOfflineActionOpts{
					key: a.key + "-check", label: a.checkLabel, disableMotion: a.disableMotion, onClick: a.onCheck,
				})
			}
		})
		return
	}

	box := ui.Column(c.Key(a.key+"-box")).Grow(1).MaxWidth(a.opts.ColMaxW).MinWidth(0).
		Padding(9, 10, 10, 10).Gap(8)
	textCol := applySurface(box)
	box.Children(func() {
		ui.Row(c.Key(a.key+"-top")).FillWidth().Padding(0, 2, 0, 0).Gap(3).AlignItems(ui.Center).Children(func() {
			remoteStatusDot(c, remoteStatusDotOpts{
				key: a.key + "-dot", p: p, color: a.dotColor, size: 7,
				pulsing: a.pulsing, disableMotion: a.disableMotion,
			})
			renderOfflineBannerText(c, p, a.bannerText, textCol, a.authFailed, true)
		})
		ui.Row(c.Key(a.key + "-actions")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			renderCompactOfflineAction(c, p, compactOfflineActionOpts{
				key: a.key + "-switch", label: a.switchLabel, accent: true, fill: true, disableMotion: a.disableMotion, onClick: a.onSwitch,
			})
			renderCompactOfflineAction(c, p, compactOfflineActionOpts{
				key: a.key + "-check", label: a.checkLabel, fill: true, disableMotion: a.disableMotion, onClick: a.onCheck,
			})
		})
	})
}

func renderOfflineBannerText(c *ui.Context, p kit.Palette, text string, primaryCol ui.Color, authFailed, singleLine bool) {
	head, tail, hasSplit := cutOfflineBannerParts(text)
	if !hasSplit || authFailed {
		el := ui.Text(c, text).FontSize(12.5).FontWeight(500).TextColor(primaryCol).Grow(1).MinWidth(0)
		if singleLine {
			el.SingleLine().Ellipsis("…")
		}
		return
	}
	row := ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center)
	row.Children(func() {
		ui.Text(c, head).FontSize(12.5).FontWeight(600).TextColor(primaryCol.Alpha(0.90)).SingleLine().Shrink(0)
		ui.Text(c, "·").FontSize(12).TextColor(p.Muted.Alpha(0.75)).SingleLine().Shrink(0)
		sub := ui.Text(c, tail).FontSize(12).FontWeight(400).TextColor(p.Muted).Grow(1).MinWidth(0)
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
	accent        bool
	fill          bool
	disableMotion bool
	onClick       func()
}

func renderCompactOfflineAction(c *ui.Context, p kit.Palette, o compactOfflineActionOpts) {
	dark := c.Theme().Dark
	btnH := float32(30)
	btnR := float32(10)
	if !o.fill {
		btnH = 28
		btnR = btnH / 2
	}
	btn := ui.ButtonBase(c.Key(o.key)).Height(btnH).Padding(0, 12).Radius(btnR).
		Center().KeepFocus().Label(o.label)
	if o.fill {
		btn.Grow(1).MinWidth(0)
	} else {
		btn.Shrink(0)
	}
	var bg, border, fg ui.Color
	weight := 500
	if o.accent {
		bg = p.Accent.Alpha(kit.MapBoolFloat(dark, 0.17, 0.10))
		border = p.Accent.Alpha(kit.MapBoolFloat(dark, 0.30, 0.22))
		fg = p.AccentOnContainer
		weight = 600
		if btn.Pressed() {
			bg = p.Accent.Alpha(kit.MapBoolFloat(dark, 0.28, 0.20))
		} else if kit.TouchHover(c, btn) {
			bg = p.Accent.Alpha(kit.MapBoolFloat(dark, 0.22, 0.14))
		}
	} else {
		bg = p.Text.Alpha(kit.MapBoolFloat(dark, 0.08, 0.045))
		border = p.Border.Alpha(kit.MapBoolFloat(dark, 0.65, 0.55))
		fg = p.Text.Alpha(0.84)
		if btn.Pressed() {
			bg = p.Pressed
		} else if kit.TouchHover(c, btn) {
			bg = p.Hover
		}
	}
	btn.Background(bg).Border(0.5, border)
	kit.ApplyTouchPressScale(c, btn, 0.96, o.disableMotion)
	btn.Children(func() {
		ui.Text(c, o.label).FontSize(12).FontWeight(weight).TextColor(fg).SingleLine().Ellipsis("…")
	})
	kit.BindTouchClick(c, btn, func() {
		kit.PlayTouchHapticLight(c)
		if o.onClick != nil {
			o.onClick()
		}
	})
}
