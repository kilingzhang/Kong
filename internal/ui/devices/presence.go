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
		bannerText = tx.ChatHostSleepingBannerFmt(hostLabel)
	default:
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	}
	if seen := formatPresenceLastSeen(tx, time.Now(), pres.LastSeenMs); seen != "" && pres.State != kongproto.NodePresenceRestarting && !connecting {
		bannerText += " · " + seen
	}

	altGW, hasAlt := d.host.FindAlternativeOnlineMobileGateway()
	if !isIngress {
		hasAlt = false
	}

	key := "chat-host-offline-strip-" + opts.BlockID
	hasActions := hasAlt || (!connecting && pres.State != kongproto.NodePresenceRestarting)
	disableMotion := d.host.MotionDisabled(c)
	noticeTone := kit.NoticeToneNeutral
	if authFailed {
		noticeTone = kit.NoticeToneDanger
	} else if pres.State != kongproto.NodePresenceRestarting && !connecting {
		noticeTone = kit.NoticeToneWarning
	}
	renderActions := func() {
		if hasAlt {
			var cardLabel, cardHostname string
			if altGW.Card != nil {
				cardLabel = altGW.Card.Label
				cardHostname = altGW.Card.Capabilities.Hostname
			}
			switchLabel := tx.MobileSwitchOnlineGatewayFmt(kit.FirstDisplayHostLabelOr(tx.DevicesPairedUnnamed(), altGW.Label, cardLabel, cardHostname))
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    opts.CardBorder,
				Key:           key + "-switch",
				Label:         switchLabel,
				Variant:       kit.NoticeActionAccentSolid,
				DisableMotion: disableMotion,
				OnClick: func() {
					d.host.SwitchIngressGatewayAsync(altGW.ID)
				},
			})
		}
		if !connecting && pres.State != kongproto.NodePresenceRestarting {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    opts.CardBorder,
				Key:           key + "-check",
				Label:         tx.RemoteCheckOnline(),
				Variant:       kit.NoticeActionNeutral,
				DisableMotion: disableMotion,
				OnClick: func() {
					if isIngress {
						d.host.StartOrUpdateMobileHostConnector(true)
					} else {
						d.host.RetryRemoteHostAsync(ownerSID)
					}
				},
			})
		}
	}

	compactStrip := !d.host.IsDesktopPlatform() || kit.NoticeCompactStack(c, opts.ColMaxW)
	rowH := kit.NoticeRowHeight(c)
	ui.Row(c.Key(key)).FillWidth().Justify(ui.Center).
		Padding(8, opts.SidePad+opts.InsetEnd, 2, opts.SidePad+opts.InsetStart).Children(func() {
		if compactStrip {
			box := ui.Column(c.Key(key+"-box")).Grow(1).MaxWidth(opts.ColMaxW).MinWidth(0).
				Padding(7, 10, 7, 12).Gap(6)
			style := kit.ApplyNoticeSurface(box, c, kit.NoticeSurfaceOpts{
				Palette:    p,
				CardBorder: opts.CardBorder,
				BaseBg:     p.SurfaceRaised,
				Tone:       noticeTone,
				Radius:     16,
			})
			box.Children(func() {
				ui.Row(c.Key(key + "-top")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					remoteStatusDot(c, remoteStatusDotOpts{
						key: key + "-dot", p: p, color: dotColor, size: 7,
						pulsing: pulsing, disableMotion: disableMotion,
					})
					ui.Text(c, bannerText).FontSize(12).FontWeight(500).TextColor(style.Text).
						Grow(1).MinWidth(0)
				})
				if hasActions {
					ui.Row(c.Key(key + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Justify(ui.End).Children(renderActions)
				}
			})
			return
		}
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
			ui.Text(c, bannerText).FontSize(12).FontWeight(500).TextColor(style.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			renderActions()
		})
	})
}
