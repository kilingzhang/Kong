package main

import (
	"fmt"
	"strings"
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

func remotePresenceShortStatusLabel(tx locales.Messages, state kongproto.NodePresenceState) string {
	switch state {
	case kongproto.NodePresenceStopped:
		return tx.RemoteStatusStopped()
	case kongproto.NodePresenceSleeping:
		return tx.RemoteStatusSleeping()
	case kongproto.NodePresenceRestarting:
		return tx.RemoteStatusRestarting()
	default:
		return tx.RemoteStatusOffline()
	}
}

func remoteOfflineStatusLabel(tx locales.Messages, now time.Time, pres hostPresenceView) string {
	base := remotePresenceShortStatusLabel(tx, pres.state)
	if seen := formatPresenceLastSeen(tx, now, pres.lastSeenMs); seen != "" && pres.state != kongproto.NodePresenceRestarting {
		return base + " · " + seen
	}
	return base
}

func (a *app) findAlternativeOnlineMobileGateway() (gateway.BootstrapGateway, bool) {
	if a == nil || a.isDesktopPlatform() {
		return gateway.BootstrapGateway{}, false
	}
	now := time.Now()
	a.gw.mu.RLock()
	activeID := strings.TrimSpace(a.gw.activeGatewayID)
	connID := strings.TrimSpace(a.gw.connectorGatewayID)
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()

	isCurrent := func(id, hostID string) bool {
		if activeID != "" && (strings.EqualFold(id, activeID) || (hostID != "" && strings.EqualFold(hostID, activeID))) {
			return true
		}
		if connID != "" && (strings.EqualFold(id, connID) || (hostID != "" && strings.EqualFold(hostID, connID))) {
			return true
		}
		if store != nil {
			sel := strings.TrimSpace(store.SelectedGatewayID())
			if sel != "" && (strings.EqualFold(id, sel) || (hostID != "" && strings.EqualFold(hostID, sel))) {
				return true
			}
		}
		return false
	}

	var candidates []gateway.BootstrapGateway
	for _, h := range a.cloudRegistrySnapshot() {
		if strings.TrimSpace(h.Token) == "" || len(h.Endpoints) == 0 || isCurrent("icloud:"+h.HostID, h.HostID) {
			continue
		}
		effState, _, _ := h.Card.EffectivePresence(now)
		if effState != kongproto.NodePresenceOnline {
			continue
		}
		cardCopy := h.Card
		candidates = append(candidates, gateway.BootstrapGateway{
			ID:              "icloud:" + h.HostID,
			HostID:          h.HostID,
			Label:           h.Label,
			Endpoints:       append([]string(nil), h.Endpoints...),
			TLSFingerprint:  h.TLSFingerprint,
			IrohRelayURL:    h.IrohRelayURL,
			IrohDirectAddrs: append([]string(nil), h.IrohDirectAddrs...),
			RelayURL:        h.RelayURL,
			Card:            &cardCopy,
			Source:          "icloud",
			Token:           h.Token,
		})
	}
	if len(candidates) == 0 && store != nil {
		for _, g := range store.List() {
			if len(g.Endpoints) == 0 || g.Card == nil || isCurrent(g.ID, g.HostID) {
				continue
			}
			effState, _, _ := g.Card.EffectivePresence(now)
			if effState == kongproto.NodePresenceOnline {
				candidates = append(candidates, g)
			}
		}
	}
	if len(candidates) == 0 {
		return gateway.BootstrapGateway{}, false
	}
	return candidates[0], true
}

func (a *app) renderChatPaneHostOfflineStrip(c *ui.Context, rc *chatPaneRenderCtx) {
	if a == nil || rc == nil || rc.blk == nil {
		return
	}
	ownerSID, _ := splitServerEntityID(rc.sess.ID)
	if (ownerSID == "" || ownerSID == localServerID) && strings.TrimSpace(rc.blk.ServerID) != "" {
		ownerSID = normalizeServerID(rc.blk.ServerID)
	}

	var (
		hostLabel  string
		pres       hostPresenceView
		connecting bool
		authFailed bool
		isIngress  bool
	)
	if ownerSID == "" || ownerSID == localServerID {
		if a.isDesktopPlatform() || !a.hasIngressGatewayTarget() || a.server.connected {
			return
		}
		isIngress = true
		hostLabel = displayHostLabel(a.serverLabel(localServerID))
		connecting = a.server.connecting
		a.gw.mu.RLock()
		pres = a.gw.ingressPresence
		a.gw.mu.RUnlock()
	} else {
		conn, ok := a.remoteConnSnapshot(ownerSID)
		if !ok || conn.connected || conn.record.Disabled {
			return
		}
		hostLabel = displayHostLabel(a.serverLabel(ownerSID))
		connecting = conn.connecting
		authFailed = conn.authFailed || conn.record.AuthFailed
		pres = conn.presence
	}
	if hostLabel == "" {
		hostLabel = ownerSID
	}

	tx, p, tones := rc.tx, rc.p, rc.tones
	sidePad, colMaxW, lane := rc.sidePad, rc.colMaxW, rc.lane
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	var bannerText string
	switch {
	case authFailed:
		dotColor = p.Danger
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	case pres.state == kongproto.NodePresenceRestarting || connecting:
		dotColor = p.Warning
		pulsing = true
		if pres.state == kongproto.NodePresenceRestarting {
			bannerText = tx.ChatHostRestartingBannerFmt(hostLabel)
		} else {
			bannerText = fmt.Sprintf("%s · %s", hostLabel, tx.SidebarConnecting())
		}
	case pres.state == kongproto.NodePresenceStopped:
		bannerText = tx.ChatHostStoppedBannerFmt(hostLabel)
	case pres.state == kongproto.NodePresenceSleeping:
		bannerText = tx.ChatHostSleepingBannerFmt(hostLabel)
	default:
		bannerText = tx.ChatHostOfflineBannerFmt(hostLabel)
	}
	if seen := formatPresenceLastSeen(tx, time.Now(), pres.lastSeenMs); seen != "" && pres.state != kongproto.NodePresenceRestarting && !connecting {
		bannerText += " · " + seen
	}

	var altGW gateway.BootstrapGateway
	var hasAlt bool
	if isIngress {
		altGW, hasAlt = a.findAlternativeOnlineMobileGateway()
	}

	key := "chat-host-offline-strip-" + rc.blk.ID
	hasActions := hasAlt || (!connecting && pres.state != kongproto.NodePresenceRestarting)
	renderActions := func() {
		if hasAlt {
			switchLabel := tx.MobileSwitchOnlineGatewayFmt(displayHostLabel(altGW.Label))
			kit.SettingsPrimaryButton(c, key+"-switch", p, switchLabel).
				MinHeight(a.touchControlSize(c, 26)).
				OnClick(func() {
					a.touchHapticSelection(c)
					a.switchIngressGatewayAsync(altGW.ID)
				})
		}
		if !connecting && pres.state != kongproto.NodePresenceRestarting {
			kit.SettingsButton(c, key+"-check", p, tx.RemoteCheckOnline()).
				MinHeight(a.touchControlSize(c, 26)).
				OnClick(func() {
					a.touchHapticSelection(c)
					if isIngress {
						a.startOrUpdateMobileHostConnector(true)
					} else {
						a.retryRemoteHostAsync(ownerSID)
					}
				})
		}
	}

	compactStrip := !a.isDesktopPlatform() || colMaxW < 520
	ui.Row(c.Key(key)).FillWidth().Justify(ui.Center).
		Padding(8, sidePad+lane.InsetEnd, 2, sidePad+lane.InsetStart).Children(func() {
		if compactStrip {
			ui.Column(c.Key(key+"-box")).Grow(1).MaxWidth(colMaxW).MinWidth(0).
				Padding(9, 12).Radius(8).Gap(8).
				Background(p.SurfaceSubtle).Border(1, tones.CardBorder).Children(func() {
				ui.Row(c.Key(key + "-top")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					remoteStatusDot(c, remoteStatusDotOpts{
						key: key + "-dot", p: p, color: dotColor, size: 7,
						pulsing: pulsing, disableMotion: a.agentMotionDisabled(c),
					})
					ui.Text(c, bannerText).FontSize(12).TextColor(tones.Secondary).
						Grow(1).MinWidth(0)
				})
				if hasActions {
					ui.Row(c.Key(key + "-actions")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(renderActions)
				}
			})
			return
		}
		ui.Row(c.Key(key+"-box")).Grow(1).MaxWidth(colMaxW).MinWidth(0).
			Padding(7, 10).Radius(8).Gap(8).AlignItems(ui.Center).
			Background(p.SurfaceSubtle).Border(1, tones.CardBorder).Children(func() {
			remoteStatusDot(c, remoteStatusDotOpts{
				key: key + "-dot", p: p, color: dotColor, size: 7,
				pulsing: pulsing, disableMotion: a.agentMotionDisabled(c),
			})
			ui.Text(c, bannerText).FontSize(12).TextColor(tones.Secondary).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			renderActions()
		})
	})
}
