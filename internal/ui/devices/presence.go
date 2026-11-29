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
		hostLabel = ownerSID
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
	renderActions := func() {
		if hasAlt {
			switchLabel := tx.MobileSwitchOnlineGatewayFmt(kit.DisplayHostLabel(altGW.Label))
			kit.SettingsPrimaryButton(c, key+"-switch", p, switchLabel).
				MinHeight(d.host.TouchControlSize(c, 26)).
				OnClick(func() {
					d.host.TouchHapticSelection(c)
					d.host.SwitchIngressGatewayAsync(altGW.ID)
				})
		}
		if !connecting && pres.State != kongproto.NodePresenceRestarting {
			kit.SettingsButton(c, key+"-check", p, tx.RemoteCheckOnline()).
				MinHeight(d.host.TouchControlSize(c, 26)).
				OnClick(func() {
					d.host.TouchHapticSelection(c)
					if isIngress {
						d.host.StartOrUpdateMobileHostConnector(true)
					} else {
						d.host.RetryRemoteHostAsync(ownerSID)
					}
				})
		}
	}

	compactStrip := !d.host.IsDesktopPlatform() || opts.ColMaxW < 520
	ui.Row(c.Key(key)).FillWidth().Justify(ui.Center).
		Padding(8, opts.SidePad+opts.InsetEnd, 2, opts.SidePad+opts.InsetStart).Children(func() {
		if compactStrip {
			ui.Column(c.Key(key+"-box")).Grow(1).MaxWidth(opts.ColMaxW).MinWidth(0).
				Padding(9, 12).Radius(8).Gap(8).
				Background(p.SurfaceSubtle).Border(1, opts.CardBorder).Children(func() {
				ui.Row(c.Key(key + "-top")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					remoteStatusDot(c, remoteStatusDotOpts{
						key: key + "-dot", p: p, color: dotColor, size: 7,
						pulsing: pulsing, disableMotion: d.host.MotionDisabled(c),
					})
					ui.Text(c, bannerText).FontSize(12).TextColor(opts.TextSecondary).
						Grow(1).MinWidth(0)
				})
				if hasActions {
					ui.Row(c.Key(key + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(renderActions)
				}
			})
			return
		}
		ui.Row(c.Key(key+"-box")).Grow(1).MaxWidth(opts.ColMaxW).MinWidth(0).
			Padding(7, 10).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.SurfaceSubtle).Border(1, opts.CardBorder).Children(func() {
			remoteStatusDot(c, remoteStatusDotOpts{
				key: key + "-dot", p: p, color: dotColor, size: 7,
				pulsing: pulsing, disableMotion: d.host.MotionDisabled(c),
			})
			ui.Text(c, bannerText).FontSize(12).TextColor(opts.TextSecondary).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			renderActions()
		})
	})
}
