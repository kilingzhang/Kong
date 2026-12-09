package remotedesktop

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"strconv"
	"strings"
	"time"
)

type rdChromePalette struct {
	stageBg      ui.Color
	barBg        ui.Color
	pillBg       ui.Color
	pillHover    ui.Color
	pillBorder   ui.Color
	popBg        ui.Color
	popBorder    ui.Color
	fgPrimary    ui.Color
	fgMuted      ui.Color
	fgFaint      ui.Color
	emerald      ui.Color
	emeraldBg    ui.Color
	emeraldRim   ui.Color
	amber        ui.Color
	info         ui.Color
	accent       ui.Color
	danger       ui.Color
	dangerBg     ui.Color
	dangerBorder ui.Color
}

func remoteDesktopChrome(p kit.Palette) rdChromePalette {
	return rdChromePalette{
		stageBg:      ui.Hex("#07080C"),
		barBg:        ui.Hex("#11131B"),
		pillBg:       ui.RGBA(255, 255, 255, 0.07),
		pillHover:    ui.RGBA(255, 255, 255, 0.13),
		pillBorder:   ui.RGBA(255, 255, 255, 0.11),
		popBg:        ui.Hex("#171A24"),
		popBorder:    ui.RGBA(255, 255, 255, 0.14),
		fgPrimary:    ui.Hex("#F3F5FA"),
		fgMuted:      ui.RGBA(243, 245, 250, 0.66),
		fgFaint:      ui.RGBA(243, 245, 250, 0.42),
		emerald:      ui.Hex("#34D399"),
		emeraldBg:    ui.RGBA(52, 211, 153, 0.14),
		emeraldRim:   ui.RGBA(52, 211, 153, 0.36),
		amber:        ui.Hex("#FBBF24"),
		info:         ui.Hex("#60A5FA"),
		accent:       p.Accent,
		danger:       ui.Hex("#F87171"),
		dangerBg:     ui.RGBA(248, 113, 113, 0.14),
		dangerBorder: ui.RGBA(248, 113, 113, 0.36),
	}
}

func (r *Controller) remoteDesktopUseMobileStage(c *ui.Context) bool {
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

func (r *Controller) remoteDesktopTransportKindFor(st *remoteDesktopState) string {
	if st == nil {
		return "wss"
	}
	if st.isAppleShare() {
		return "appleshare"
	}
	if st.decoder.transportName == "iroh_rtp" {
		pathKind := st.decoder.irohPathKind
		if pathKind == "" && st.client != nil {
			if pi, ok := st.client.IrohPathInfo(); ok {
				pathKind = pi.PathKind
			}
		}
		switch pathKind {
		case "direct":
			return "quic_p2p"
		case "relay":
			return "quic_relay"
		}
		// Fallback when PathKind is unavailable (e.g. headless unit tests):
		// high measured RTT (>= 120ms) indicates relay; otherwise check endpoint.
		if st.viewportHUD.hasRTT && st.viewportHUD.rttUs >= 120_000 {
			return "quic_relay"
		}
		if conn, ok := r.host.HostConnSnapshot(st.recordID); ok && strings.Contains(strings.ToLower(conn.ActiveEndpoint), "p2p://") {
			if conn.IrohPathKind == "relay" {
				return "quic_relay"
			}
			return "quic_p2p"
		}
		return "quic_relay"
	}
	return "wss"
}

func (r *Controller) remoteDesktopRouteSummary(tx locales.Messages) string {
	st := r.remoteDesktopState()
	switch r.remoteDesktopTransportKind() {
	case "appleshare":
		if st.apple != nil && st.apple.hpStatus.Active {
			return tx.RemoteDesktopRouteAppleShareHP()
		}
		return tx.RemoteDesktopRouteAppleShare()
	case "quic_p2p":
		return tx.RemoteDesktopRouteDirect()
	case "quic_relay":
		return tx.RemoteDesktopRouteRelay()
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
	case "quic_p2p":
		return "QUIC P2P"
	case "quic_relay":
		return "QUIC Relay"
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
	pref := st.applePreferredMode()
	if (st.apple == nil || st.apple.preferredMode == "") && rec.RemoteDesktopMode != "" {
		pref = kongproto.NormalizeRemoteDesktopMode(rec.RemoteDesktopMode)
	}
	if (pref == kongproto.RemoteDesktopModeAppleShare || pref == kongproto.RemoteDesktopModeAuto) &&
		strings.TrimSpace(rec.AppleShareAddr) == "" && st.apple != nil && st.apple.addr == st.apple.derivedAddr {
		// Re-derive the Apple Share address from the latest RoutePolicy and
		// endpoints. A typed address stays.
		st.apple.addr = ""
	}
	oldClient := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	releaseOld := func() {
		if oldClient == nil {
			return
		}
		cCtx, cCancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		if oldLease != "" && oldSession != "" {
			_, _ = oldClient.Call(cCtx, "remotehost.control.release", map[string]any{
				"session_id": oldSession, "lease_id": oldLease,
			}, nil)
		}
		if oldSession != "" {
			_, _ = oldClient.Call(cCtx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		cCancel()
		oldClient.Close(context.Background())
	}
	st.client = nil
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	st.teardownLocal()
	st.gen = r.allocateGen()
	gen := st.gen
	if pref == kongproto.RemoteDesktopModeAppleShare {
		if oldClient != nil {
			go releaseOld()
		}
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
	st.appLib.appRefreshRunning = false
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
	stateDir := r.host.StateDir()
	clientLabel := r.host.ClientLabelLookup()
	if r.isActiveSession(st) {
		r.syncRemoteDesktopNativeInteraction()
	}
	r.host.InvalidateAllWindows()
	if pref == kongproto.RemoteDesktopModeAuto {
		if oldClient != nil {
			go releaseOld()
		}
		r.startRemoteDesktopAutoConnectWithEndpoint(st, rec, preferredEndpoint)
		return
	}
	ep := strings.TrimSpace(preferredEndpoint)
	if ep == "" {
		ep = r.desktopEndpointFor(rec)
	}
	go func() {
		releaseOld()
		r.remoteDesktopConnectAsync(gen, ep, rec, stateDir, clientLabel)
	}()
}

// ---------------------------------------------------------------------------
// Host Picker Dialog (for Local Sessions with Multiple Paired Macs)
// ---------------------------------------------------------------------------

func (r *Controller) remoteDesktopHostPickerDialog(c *ui.Context, p kit.Palette) {
	st := r.remoteDesktopState()
	if !st.pickerOpen {
		return
	}
	tx := r.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	hosts := r.enabledRemoteHosts()

	ui.DialogBase(c.Key("remote-desktop-picker"), &st.pickerOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		closePicker := func() {
			st.pickerOpen = false
			r.host.InvalidateAllWindows()
		}
		_, bodyMaxH, dismissed := r.host.BindAdaptiveDialog(c, backdrop, panel, AdaptiveDialogConfig{
			Key:           "remote-desktop-picker",
			MaxWidth:      420,
			BorderColor:   t.Text.Alpha(borderAlpha),
			DesktopRadius: 13,
			TopPad:        14,
			HorizPad:      16,
			BottomPad:     14,
			Open:          &st.pickerOpen,
			OnDismiss:     closePicker,
			BaseAlpha:     scrimAlpha,
		})
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(10).Clip()
		if dismissed {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closePicker)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kit.WSRemoteDesktopIcon.StandardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.RemoteDesktopPickHostTitle()).Grow(1).MinWidth(0).FontSize(14).FontWeight(600).TextColor(p.Text).SingleLine()
				kit.SettingsButton(c, "rd-picker-close", p, tx.RemoteDesktopClose()).OnClick(closePicker)
			})
			rowH := r.host.TouchControlSize(c, 42)
			ui.Scroll(c.Key("rd-picker-scroll")).FillWidth().MaxHeight(max(160, bodyMaxH)).Children(func() {
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					for _, rec := range hosts {
						hostRec := rec
						conn, _ := r.host.HostConnSnapshot(hostRec.ID)
						label := remoteDesktopRecordDisplayLabel(hostRec)
						if label == "" {
							label = tx.DevicesPairedUnnamed()
						}
						sub := ""
						if conn.ActiveEndpoint != "" {
							sub = conn.ActiveEndpoint
						} else if len(hostRec.Endpoints) > 0 {
							sub = hostRec.Endpoints[0]
						}
						btn := ui.ButtonBase(c.Key("rd-pick-host-"+hostRec.ID)).
							FillWidth().MinHeight(rowH).Padding(8, 12).Radius(10).
							Background(trackColor).Border(0.5, p.Border).
							AlignItems(ui.Center).Label(label)
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if btn.Hovered() {
							btn.Background(p.Hover)
						}
						btn.Children(func() {
							ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
								dotColor := p.Muted
								if conn.Connected {
									dotColor = p.Success
								} else if conn.Connecting {
									dotColor = p.Accent
								}
								ui.Box(c).Size(8, 8).Radius(4).Background(dotColor).Shrink(0)
								ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
									ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
									if sub != "" {
										ui.Text(c, sub).FontSize(11).TextColor(p.Muted).SingleLine().Ellipsis("…")
									}
								})
								kit.WSChevronRightIcon.StandardView(c, p.Muted).Shrink(0)
							})
						})
						btn.OnClick(func() {
							kit.PlayTouchHapticLight(c)
							targetBlockID := st.connMeta.pickerTargetBlockID
							st.pickerOpen = false
							st.connMeta.pickerTargetBlockID = ""
							if targetBlockID != "" || r.host.IsDesktopPlatform() {
								if targetBlockID == "" {
									targetBlockID = r.remoteDesktopWorkspaceAnchorBlockID()
								}
								if targetBlockID != "" {
									r.openRemoteDesktopHostEmbedded(hostRec, targetBlockID)
									return
								}
							}
							r.openRemoteDesktopHostInWindow(hostRec, false)
						})
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.End).Children(func() {
				kit.SettingsButton(c, "rd-picker-manage", p, tx.RemoteDesktopManageDevices()).MinHeight(r.host.TouchControlSize(c, 30)).OnClick(func() {
					st.pickerOpen = false
					r.host.OpenSettingsCategory("devices")
				})
			})
		})
	})
}

// ---------------------------------------------------------------------------
// Dedicated Native Desktop Window View + Adaptive Dialog Entry
// ---------------------------------------------------------------------------

// remoteDesktopWindowView renders the dedicated macOS Remote Desktop window
// (Apple Screen Sharing / Parsec style: 40pt dark toolbar + edge-to-edge video).
func (r *Controller) remoteDesktopWindowView(c *ui.Context) {
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	st.syncTelemetryFlags()
	p := r.host.ThemePalette(c.Theme().Dark, kit.Colors(c.Theme().Dark))
	tx := r.host.Tx(c)
	services := c.Services()
	bindRemoteDesktopClipboardServices(st, services)
	r.remoteDesktopDesktopStage(c, p, tx, true, func() { r.closeRemoteDesktop(true) })
}
