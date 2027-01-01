package remotedesktop

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type rdChromePalette struct {
	stageBg      s.Color
	barBg        s.Color
	pillBg       s.Color
	pillHover    s.Color
	pillBorder   s.Color
	popBg        s.Color
	popBorder    s.Color
	fgPrimary    s.Color
	fgMuted      s.Color
	fgFaint      s.Color
	emerald      s.Color
	emeraldBg    s.Color
	emeraldRim   s.Color
	amber        s.Color
	info         s.Color
	accent       s.Color
	danger       s.Color
	dangerBg     s.Color
	dangerBorder s.Color
}

func remoteDesktopChrome(p kit.Palette) rdChromePalette {
	return rdChromePalette{
		stageBg:      s.Hex("#07080C"),
		barBg:        s.Hex("#11131B"),
		pillBg:       s.RGBA(255, 255, 255, 0.07),
		pillHover:    s.RGBA(255, 255, 255, 0.13),
		pillBorder:   s.RGBA(255, 255, 255, 0.11),
		popBg:        s.Hex("#171A24"),
		popBorder:    s.RGBA(255, 255, 255, 0.14),
		fgPrimary:    s.Hex("#F3F5FA"),
		fgMuted:      s.RGBA(243, 245, 250, 0.66),
		fgFaint:      s.RGBA(243, 245, 250, 0.42),
		emerald:      s.Hex("#34D399"),
		emeraldBg:    s.RGBA(52, 211, 153, 0.14),
		emeraldRim:   s.RGBA(52, 211, 153, 0.36),
		amber:        s.Hex("#FBBF24"),
		info:         s.Hex("#60A5FA"),
		accent:       p.Accent,
		danger:       s.Hex("#F87171"),
		dangerBg:     s.RGBA(248, 113, 113, 0.14),
		dangerBorder: s.RGBA(248, 113, 113, 0.36),
	}
}

func (r *Controller) remoteDesktopUseMobileStage() bool {
	// Never swap between desktop and mobile stages while resizing a desktop OS
	// window (which would unmount/remount ui.NativeView mid-resize).
	return !r.host.IsDesktopPlatform()
}

func remoteDesktopWindowLabel(w kongproto.RemoteHostWindow, fallback string) string {
	appName := strings.TrimSpace(w.AppName)
	title := strings.TrimSpace(w.Title)
	switch {
	case appName != "" && title != "" && appName != title:
		return appName + " · " + title
	case appName != "":
		return appName
	case title != "":
		return title
	default:
		return fallback
	}
}

func (r *Controller) remoteDesktopActiveTargetLabel(tx locales.Messages) string {
	st := r.remoteDesktopState()
	switch st.target.Kind {
	case "display":
		for _, d := range st.displays {
			if d.ID == st.target.DisplayID {
				if d.Name != "" {
					return d.Name
				}
				return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(d.ID), 10))
			}
		}
		if st.target.DisplayID != 0 {
			return tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(st.target.DisplayID), 10))
		}
	case "window":
		for _, w := range st.windows {
			if w.ID == st.target.WindowID {
				return remoteDesktopWindowLabel(w, tx.RemoteDesktopDisplayFallback(strconv.FormatUint(uint64(w.ID), 10)))
			}
		}
	}
	return tx.RemoteDesktopSwitchTarget()
}

func (r *Controller) remoteDesktopTelemetrySummary(tx locales.Messages) string {
	st := r.remoteDesktopState()
	var parts []string
	if st.codec != "" {
		parts = append(parts, strings.ToUpper(string(st.codec)))
	}
	if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
		parts = append(parts, fmt.Sprintf("%d×%d", st.decoder.frameW, st.decoder.frameH))
	}
	fps := st.decoder.measuredFPS
	if fps <= 0 {
		fps = st.decoder.streamFPS
	}
	if fps > 0 {
		parts = append(parts, fmt.Sprintf("%dfps", fps))
	}
	return strings.Join(parts, " · ")
}

func (r *Controller) remoteDesktopTransportKind() string {
	return r.remoteDesktopTransportKindFor(r.remoteDesktopState())
}

// remoteDesktopTransportKindFor names how the screen reaches the window:
// "appleshare", "wss", or "link" for a stream on the device link.
func (r *Controller) remoteDesktopTransportKindFor(st *remoteDesktopState) string {
	if st == nil {
		return "wss"
	}
	if st.isAppleShare() {
		return "appleshare"
	}
	if st.decoder.transportName == "iroh_rtp" {
		return "link"
	}
	return "wss"
}

// remoteDesktopLinkPath is the path of the device link to the computer the
// session shows: "lan", "direct", "tailnet" or "relay", or "" while it is not
// known.
func (r *Controller) remoteDesktopLinkPath(st *remoteDesktopState) string {
	if st == nil {
		return ""
	}
	path := st.decoder.irohPathKind
	if path == "" && st.client != nil {
		if pi, ok := st.client.IrohPathInfo(); ok {
			path = pi.PathKind
		}
	}
	if path == "" {
		if conn, ok := r.host.HostConnSnapshot(st.recordID); ok {
			path = conn.LinkPath
		}
	}
	if !kit.IsLinkPath(path) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(path))
}

func (r *Controller) remoteDesktopRouteSummary(tx locales.Messages) string {
	st := r.remoteDesktopState()
	switch r.remoteDesktopTransportKind() {
	case "appleshare":
		if st.apple != nil && st.apple.hpStatus.Active {
			return tx.RemoteDesktopRouteAppleShareHP()
		}
		return tx.RemoteDesktopRouteAppleShare()
	case "link":
		if path := kit.TransportBadgeText(tx, r.remoteDesktopLinkPath(st)); path != "" {
			return "Iroh P2P · " + path
		}
		return "Iroh P2P"
	default:
		return tx.RemoteDesktopRouteWS()
	}
}

func (r *Controller) remoteDesktopHUDTransportLabel() string {
	st := r.remoteDesktopState()
	switch r.remoteDesktopTransportKind() {
	case "appleshare":
		if st.apple != nil && st.apple.hpStatus.Active {
			return "Apple HP"
		}
		return "Apple RFB"
	case "link":
		switch r.remoteDesktopLinkPath(st) {
		case "lan":
			return "QUIC LAN"
		case "direct":
			return "QUIC P2P"
		case "tailnet":
			return "QUIC Tailscale"
		case "relay":
			return "QUIC Relay"
		}
		return "QUIC"
	default:
		return "WSS"
	}
}

func (r *Controller) remoteDesktopRetryConnect() {
	r.remoteDesktopRetryConnectSession(r.remoteDesktopState())
}

func (r *Controller) remoteDesktopRetryConnectSession(st *remoteDesktopState) {
	r.remoteDesktopRetryConnectSessionWithEndpoint(st, "")
}

func (r *Controller) remoteDesktopRetryConnectSessionWithEndpoint(st *remoteDesktopState, preferredEndpoint string) {
	if st == nil || !st.open {
		return
	}
	rec := r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
	r.wakeAway(st)
	pref := st.applePreferredMode()
	if (st.apple == nil || st.apple.preferredMode == "") && rec.RemoteDesktopMode != "" {
		pref = kongproto.NormalizeRemoteDesktopMode(rec.RemoteDesktopMode)
	}
	if pref == kongproto.RemoteDesktopModeAppleShare && !r.remoteDesktopSupportsAppleShare(st) {
		pref = kongproto.RemoteDesktopModeKong
	}
	if (pref == kongproto.RemoteDesktopModeAppleShare || pref == kongproto.RemoteDesktopModeAuto) &&
		strings.TrimSpace(rec.AppleShareAddr) == "" && st.apple != nil && st.apple.addr == st.apple.derivedAddr {
		// Re-derive the Apple Share address from the latest record. A typed
		// address stays.
		st.apple.addr = ""
	}
	oldClient := st.client
	oldSession := st.sessionID
	releaseOld := func() {
		if oldClient != nil {
			leaveRemoteHost(oldClient, oldSession, false, false)
		}
	}
	st.client = nil
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	st.teardownLocal()
	st.gen = r.allocateGen()
	if pref == kongproto.RemoteDesktopModeAppleShare {
		go releaseOld()
		as := st.ensureApple()
		as.preferredMode = kongproto.RemoteDesktopModeAppleShare
		as.mode = kongproto.RemoteDesktopModeAppleShare
		r.startAppleShareConnect(st, true)
		return
	}
	st.phase = remoteDesktopConnecting
	st.detail = ""
	st.errText = ""
	st.busy = false
	st.switching = false
	st.streamGen++
	st.appStage.appOpGen++
	st.appStage.appVirtualEnsuring = false
	st.appLib.appsLoading = false
	st.appLib.appRefresh.Stop()
	st.appLib.appRefresh = nil
	st.unlockUI.autoUnlocking = false
	st.avDisplay.pipArmed = false
	remoteDesktopClearAppBusy(st)
	remoteDesktopDismissAppScreenshot(st)
	st.leaseInput.autoRecoverAttempts = 0
	st.residency.reconnecting = false
	st.residency.reconnectAttempt = 0
	st.residency.reconnectSeq++
	if st.residency.reconnectWake != nil {
		select {
		case st.residency.reconnectWake <- struct{}{}:
		default:
		}
	}
	st.residency.lastDisconnectErr = ""
	st.residency.tierApplied = false
	st.viewportHUD.resetTelemetry()
	st.cursorClip.touch.reset()
	st.closeMenus()
	if r.isActiveSession(st) {
		r.syncRemoteDesktopNativeInteraction()
	}
	r.host.InvalidateAllWindows()
	// The old connection may be dead: nothing waits for its goodbye.
	go releaseOld()
	if pref == kongproto.RemoteDesktopModeAuto {
		r.startRemoteDesktopAutoConnectWithEndpoint(st, rec, preferredEndpoint)
		return
	}
	go r.connectSession(r.planConnect(st, strings.TrimSpace(preferredEndpoint), rec))
}

// hostLine says how the computer is reached, or since when it is not.
func hostLine(tx locales.Messages, rec kongproto.HostRecord, conn HostConnInfo) string {
	if away := hostAwayText(tx, conn); away != "" {
		return away
	}
	if road := kit.TransportBadgeText(tx, conn.LinkPath); road != "" {
		return road
	}
	for _, endpoint := range rec.Endpoints {
		if endpoint = strings.TrimSpace(endpoint); strings.HasPrefix(endpoint, "ssh://") {
			return endpoint
		}
	}
	return ""
}

// renderRDHostPicker asks which of several computers to show.
func (r *Controller) renderRDHostPicker(p kit.Palette) {
	tx, dark := r.host.Tx(), kit.IsDark()
	edge, shade, shadow := float32(.13), float32(.30), float32(.26)
	if dark {
		edge, shade, shadow = .18, .58, .54
	}
	_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	shut := func() { r.remoteDesktopState().pickerOpen = false }
	kit.Dialog(live.Field(func() *bool { return &r.remoteDesktopState().pickerOpen }), kit.DialogOpts{
		Key: "remote-desktop-picker", Title: tx.RemoteDesktopPickHostTitle(), Width: 420, Radius: 13, Top: 14, Side: 16, Bottom: 14, Gap: 10,
		Edge: p.Text.Alpha(edge), Shade: shade, Shadow: s.BoxShadow{Y: 20, Blur: 52, Color: s.RGBA(0, 0, 0, shadow)},
	}, func(_ ui.Element, room kit.DialogRoom) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			kit.WSRemoteDesktopIcon.StandardView(p.Accent).Style(s.NoShrink(true))
			ui.Text(tx.RemoteDesktopPickHostTitle()).Style(s.Grow(1), s.MinWidth(0), rdWords(kit.FontReading, kit.WeightStrong, p.Text))
			kit.SettingsButton("rd-picker-close", p, tx.RemoteDesktopClose()).OnClick(shut)
		})
		ui.ScrollView().Key("rd-picker-scroll").Style(s.Width(s.Fill), s.MaxHeight(func() float32 { return max(160, room.Height()) })).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				live.Each(r.enabledRemoteHosts, func(rec kongproto.HostRecord) string { return rec.ID }, func(id string, rec func() kongproto.HostRecord) {
					conn := live.Of(func() HostConnInfo { conn, _ := r.host.HostConnSnapshot(id); return conn })
					label := live.Of(func() string {
						return kit.FirstNonEmptyString(remoteDesktopRecordDisplayLabel(rec()), tx.DevicesUnnamed())
					})
					about := live.Of(func() string { return hostLine(tx, rec(), conn()) })
					ui.ButtonBase().Key("rd-pick-host-"+id).Label(label).Style(s.Width(s.Fill), s.MinHeight(kit.WorkspaceControlSize(42)), s.Padding(8, 12), s.Radius(10), s.Gap(10), s.Align(s.Center),
						s.Background(track), rdRim(p.Border), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
						OnClick(func() {
							kit.PlayTouchHapticLight()
							r.pickHost(rec())
						}).Children(func() {
						kit.RenderStatusDot(8, func() s.Color {
							switch now := conn(); {
							case now.Connected:
								return p.Success
							case now.Connecting:
								return p.Accent
							}
							return p.Muted
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(label).Style(rdWords(kit.FontBody, kit.WeightMedium, p.Text), s.Ellipsis("…"))
							ui.Show(func() bool { return about() != "" }, func() {
								ui.Text(about).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
							})
						})
						kit.WSChevronRightIcon.StandardView(p.Muted).Style(s.NoShrink(true))
					})
				})
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.End), s.NoShrink(true)).Children(func() {
			kit.SettingsButton("rd-picker-manage", p, tx.RemoteDesktopManageDevices()).Style(s.MinHeight(kit.WorkspaceControlSize(30))).OnClick(func() {
				shut()
				r.host.OpenSettingsCategory("devices")
			})
		})
	})
}

// pickHost opens the computer that was picked where the picker was asked for.
func (r *Controller) pickHost(rec kongproto.HostRecord) {
	st := r.remoteDesktopState()
	anchor := st.connMeta.pickerTargetBlockID
	st.pickerOpen, st.connMeta.pickerTargetBlockID = false, ""
	if anchor == "" && r.host.IsDesktopPlatform() {
		anchor = r.remoteDesktopWorkspaceAnchorBlockID()
	}
	if st.connMeta.pickerForPanel && anchor != "" {
		r.openRemoteDesktopHostEmbedded(rec, anchor)
		return
	}
	r.openComputer(rec, anchor)
}
