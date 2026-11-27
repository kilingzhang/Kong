package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/locales"
)

const p2pProxyBypassSnippet = `# Clash / Mihomo / Stash: bypass Fake-IP & proxy for Kong Iroh P2P (keeps TCP proxy intact)
dns:
  fake-ip-filter:
    - "+.iroh.link"
    - "+.iroh-svc.com"

rules:
  - DOMAIN-SUFFIX,iroh.link,DIRECT
  - DOMAIN-SUFFIX,iroh-svc.com,DIRECT
  - AND,((PROCESS-NAME,kong),(NETWORK,UDP)),DIRECT
  - AND,((PROCESS-NAME,Kong),(NETWORK,UDP)),DIRECT`

func (a *app) openP2PDiagnostics() {
	a.server.p2pDiag.p2pDiagOpen = true
	a.invalidateAllWindows()
	a.runP2PDiagnosticsAsync()
}

func (a *app) probeRemoteP2PHostAsync(hostID string) {
	if hostID == "" {
		return
	}
	if a.server.p2pDiag.remoteP2PProbing[hostID] {
		return
	}
	if !a.hasControlBackendFor(hostID) {
		return
	}
	if a.server.p2pDiag.remoteP2PProbing == nil {
		a.server.p2pDiag.remoteP2PProbing = make(map[string]bool)
	}
	a.server.p2pDiag.remoteP2PProbing[hostID] = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		var res p2p.ProbeResult
		_, err := a.callServerNode(ctx, hostID, "p2p.probe", map[string]any{"force": true}, &res)
		cancel()
		apply := func() {
			delete(a.server.p2pDiag.remoteP2PProbing, hostID)
			if err == nil {
				if a.server.p2pDiag.remoteP2PProbes == nil {
					a.server.p2pDiag.remoteP2PProbes = make(map[string]p2p.ProbeResult)
				}
				a.server.p2pDiag.remoteP2PProbes[hostID] = res
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) runP2PDiagnosticsAsync() {
	// Refresh connected P2P remote hosts' RTT and path kind on demand.
	for _, host := range a.remoteHostsSnapshot() {
		conn, ok := a.remoteConnSnapshot(host.ID)
		if !ok || !conn.connected || conn.pinging {
			continue
		}
		if a.hostTransportKind(host, conn) == "p2p" {
			a.pingRemoteHost(host.ID)
		}
	}

	if a.server.connected && a.gateway() != nil {
		a.probeP2PAsync()
		return
	}

	// Mobile / client-only fallback: inspect shared client Iroh endpoint + probe relays directly.
	if a.server.p2pDiag.p2pProbing {
		return
	}
	relays, disableDef := a.personalIrohRelaysSnapshot()
	customRelay := kongd.EffectiveIrohRelayCSV(relays, a.server.prefsSync.draft.IrohRelayURL)
	a.server.p2pDiag.p2pProbing = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		info, _ := kongd.SharedIrohClientStatus()
		probes := kongd.ProbeIrohRelays(ctx, customRelay, disableDef, "")
		pubAddrs, fakeIP := kongd.ClassifyIrohDirectAddrs(info.DirectAddrs)
		for _, pr := range probes {
			if pr.FakeIP {
				fakeIP = true
				break
			}
		}
		hasPublic := len(pubAddrs) > 0
		res := p2p.ProbeResult{
			IrohEndpointID:    info.EndpointID,
			IrohRelayURL:      info.RelayURL,
			RelayConnected:    info.RelayConnected,
			RelayError:        strings.TrimSpace(info.RelayError),
			DirectAddrs:       append([]string(nil), info.DirectAddrs...),
			PublicAddrs:       pubAddrs,
			HasPublicAddr:     hasPublic,
			FakeIPTUNDetected: fakeIP,
			HolePunchReady:    hasPublic,
			Warnings:          kongd.BuildP2PProbeWarnings(info.RelayConnected, hasPublic, fakeIP, info.RelayURL, probes),
			RelayProbes:       probes,
			ProbedAt:          time.Now().UTC(),
		}
		apply := func() {
			a.server.p2pDiag.p2pProbing = false
			a.server.p2pDiag.p2pProbe = res
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func p2pRelayHostLabel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if ru, err := url.Parse(trimmed); err == nil && ru.Hostname() != "" {
		return strings.TrimSuffix(ru.Hostname(), ".")
	}
	return strings.TrimSuffix(trimmed, ".")
}

func hostHasP2PRoute(rec kongd.HostRecord, conn serverConnState) bool {
	if strings.EqualFold(conn.transportKind, "p2p") {
		return true
	}
	for _, ep := range rec.Endpoints {
		if _, _, ok := kongd.ParseP2PTarget(ep); ok {
			return true
		}
	}
	return false
}

func (a *app) effectiveP2PProbeSnapshot() p2p.ProbeResult {
	s := &a.server
	res := s.p2pDiag.p2pProbe
	n := s.status.Network
	if res.IrohEndpointID == "" {
		res.IrohEndpointID = n.IrohEndpointID
	}
	if res.IrohRelayURL == "" {
		res.IrohRelayURL = n.IrohRelayURL
	}
	if !res.RelayConnected && n.IrohRelayConnected {
		res.RelayConnected = true
	}
	if res.RelayError == "" {
		res.RelayError = n.IrohRelayError
	}
	if len(res.DirectAddrs) == 0 && len(n.IrohDirectAddrs) > 0 {
		res.DirectAddrs = append([]string(nil), n.IrohDirectAddrs...)
	}
	if len(res.PublicAddrs) == 0 && len(res.DirectAddrs) > 0 {
		pub, fake := kongd.ClassifyIrohDirectAddrs(res.DirectAddrs)
		res.PublicAddrs = pub
		res.HasPublicAddr = len(pub) > 0
		res.HolePunchReady = res.HasPublicAddr
		if fake {
			res.FakeIPTUNDetected = true
		}
	}
	if n.IrohHasPublicAddr {
		res.HasPublicAddr = true
		res.HolePunchReady = true
	}
	if n.IrohFakeIPTUN {
		res.FakeIPTUNDetected = true
	}
	if len(res.Warnings) == 0 && (res.IrohEndpointID != "" || len(res.RelayProbes) > 0) {
		res.Warnings = kongd.BuildP2PProbeWarnings(res.RelayConnected, res.HasPublicAddr, res.FakeIPTUNDetected, res.IrohRelayURL, res.RelayProbes)
	}
	return res
}

type p2pVerdictKind int

const (
	p2pVerdictHealthy p2pVerdictKind = iota
	p2pVerdictWarning
	p2pVerdictError
)

func classifyP2PVerdict(tx locales.Messages, probe p2p.ProbeResult) (p2pVerdictKind, string, string, bool) {
	hasWarn := func(code string) bool {
		for _, w := range probe.Warnings {
			if w == code {
				return true
			}
		}
		return false
	}
	switch {
	case !probe.RelayConnected && (probe.RelayError != "" || hasWarn(p2p.WarnRelayDisconnected)):
		detail := probe.RelayError
		if detail == "" {
			detail = tx.ServerP2PDiagVerdictDisconnectedDetail()
		}
		return p2pVerdictError, tx.ServerP2PDiagVerdictDisconnectedTitle(), detail, false
	case hasWarn(p2p.WarnFakeIPTUNBlockingQAD):
		return p2pVerdictWarning, tx.ServerP2PDiagVerdictFakeIPTitle(), tx.ServerP2PDiagVerdictFakeIPDetail(), true
	case hasWarn(p2p.WarnNoPublicUDPAddr):
		return p2pVerdictWarning, tx.ServerP2PDiagVerdictNoPublicTitle(), tx.ServerP2PDiagVerdictNoPublicDetail(), false
	case hasWarn(p2p.WarnHighRelayLatency):
		return p2pVerdictWarning, tx.ServerP2PDiagVerdictHighRTTTitle(), tx.ServerP2PDiagVerdictHighRTTDetail(), false
	default:
		return p2pVerdictHealthy, tx.ServerP2PDiagVerdictHealthyTitle(), tx.ServerP2PDiagVerdictHealthyDetail(), false
	}
}

func (a *app) formatP2PDiagnosticsReport(probe p2p.ProbeResult) string {
	var b strings.Builder
	b.WriteString("Kong P2P Diagnostics Report\n")
	if !probe.ProbedAt.IsZero() {
		b.WriteString("Probed At: " + probe.ProbedAt.Local().Format(time.RFC3339) + "\n")
	}
	b.WriteString(fmt.Sprintf("Endpoint ID: %s\n", probe.IrohEndpointID))
	b.WriteString(fmt.Sprintf("Home Relay: %s (connected=%t)\n", probe.IrohRelayURL, probe.RelayConnected))
	if probe.RelayError != "" {
		b.WriteString(fmt.Sprintf("Relay Error: %s\n", probe.RelayError))
	}
	if probe.ActiveProxyURL != "" {
		b.WriteString(fmt.Sprintf("Relay Proxy: %s\n", probe.ActiveProxyURL))
	} else {
		b.WriteString("Relay Proxy: direct (OS route)\n")
	}
	b.WriteString(fmt.Sprintf("Hole-Punch Ready: %t (public_addrs=%d, fake_ip_tun=%t)\n", probe.HolePunchReady, len(probe.PublicAddrs), probe.FakeIPTUNDetected))
	if len(probe.PublicAddrs) > 0 {
		b.WriteString("Public Addrs: " + strings.Join(probe.PublicAddrs, ", ") + "\n")
	}
	if len(probe.DirectAddrs) > 0 {
		b.WriteString("Direct Addrs: " + strings.Join(probe.DirectAddrs, ", ") + "\n")
	}
	if len(probe.Warnings) > 0 {
		b.WriteString("Warnings: " + strings.Join(probe.Warnings, ", ") + "\n")
	}
	if len(probe.RelayProbes) > 0 {
		b.WriteString("\nRelay Probes:\n")
		for _, pr := range probe.RelayProbes {
			tags := ""
			if pr.FakeIP {
				tags += " [FAKE-IP]"
			}
			if pr.ResolvedIP != "" {
				tags += " ip=" + pr.ResolvedIP
			}
			if pr.Reachable {
				b.WriteString(fmt.Sprintf("  - %s: %dms%s\n", pr.URL, pr.RTTMs, tags))
			} else {
				b.WriteString(fmt.Sprintf("  - %s: UNREACHABLE (%s)%s\n", pr.URL, pr.Error, tags))
			}
		}
	}
	hosts := a.remoteHostsSnapshot()
	var peerLines []string
	for _, rec := range hosts {
		conn, _ := a.remoteConnSnapshot(rec.ID)
		if !hostHasP2PRoute(rec, conn) {
			continue
		}
		state := "offline"
		if conn.connected {
			if conn.irohPathKind == "direct" {
				state = "direct"
			} else if conn.irohPathKind == "relay" {
				state = "relay"
			} else {
				state = "connected"
			}
		}
		peerPub, peerFake := kongd.ClassifyIrohDirectAddrs(rec.IrohDirectAddrs)
		line := fmt.Sprintf("  - %s: state=%s rtt=%dms relay=%s peer_public=%d peer_fake_ip=%t disconnects=%d",
			displayHostLabel(rec.Label), state, conn.rttMs, p2pRelayHostLabel(rec.IrohRelayURL), len(peerPub), peerFake, conn.disconnectCount)
		if conn.lastDisconnectReason != "" {
			line += fmt.Sprintf(" last_disconnect=%q", conn.lastDisconnectReason)
		} else if conn.lastErr != "" {
			line += fmt.Sprintf(" last_err=%q", conn.lastErr)
		}
		peerLines = append(peerLines, line)
	}
	if len(peerLines) > 0 {
		b.WriteString("\nRemote P2P Hosts:\n")
		for _, line := range peerLines {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

func (a *app) serverP2PDiagnosticsDialog(c *ui.Context, p uiPalette) {
	s := &a.server
	if !s.p2pDiag.p2pDiagOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := settingsSurfacesFor(t)
	probe := a.effectiveP2PProbeSnapshot()
	services := c.Services()

	dismiss := func() {
		s.p2pDiag.p2pDiagOpen = false
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("server-p2p-diag-modal"), &s.p2pDiag.p2pDiagOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 540)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 14, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "server-p2p-diag-modal", sheet, &s.p2pDiag.p2pDiagOpen, dismiss, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)

			// Header
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				ui.Text(c, tx.ServerP2PDiagTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerP2PDiagSubtitle()).FontSize(12).TextColor(p.Muted)
			})

			// Scrollable diagnostic body
			scroll := ui.Scroll(c.Key("p2p-diag-scroll")).Vertical().TrackScroll(&s.p2pDiag.p2pDiagScroll).FillWidth().MaxHeight(480)
			scroll.Children(func() {
				ui.Column(c).FillWidth().Gap(12).Padding(0, 2, 2, 0).Children(func() {
					// 1. Verdict card
					verdictKind, verdictTitle, verdictDetail, showBypass := classifyP2PVerdict(tx, probe)
					verdictTone := p.Success
					if verdictKind == p2pVerdictWarning {
						verdictTone = p.Warning
					} else if verdictKind == p2pVerdictError {
						verdictTone = p.Danger
					}
					ui.Column(c.Key("p2p-diag-verdict")).FillWidth().Padding(10, 12).Radius(10).
						Background(verdictTone.Alpha(.10)).Border(1, verdictTone.Alpha(.28)).Gap(6).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(8, 8).Radius(4).Background(verdictTone).Shrink(0)
							ui.Text(c, verdictTitle).FontSize(13).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0)
						})
						ui.Text(c, verdictDetail).FontSize(11.5).TextColor(p.Muted)
						if showBypass {
							bypassLbl := tx.ServerP2PDiagCopyBypass()
							if time.Now().Before(s.p2pDiag.p2pBypassCopiedUntil) {
								bypassLbl = tx.ServerCopied()
							}
							ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
								settingsButton(c, "p2p-diag-copy-bypass", p, bypassLbl).Height(26).OnClick(func() {
									services.WriteClipboard(p2pProxyBypassSnippet)
									s.p2pDiag.p2pBypassCopiedUntil = time.Now().Add(2 * time.Second)
									a.invalidateAllWindows()
								})
							})
						}
					})

					// 2. Local endpoint summary
					ui.Column(c.Key("p2p-diag-local")).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.ServerP2PDiagLocalSection()).FontSize(12).FontWeight(600).TextColor(p.Muted)
						ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(6).Children(func() {
							relayVal := a.formatIrohRelayDisplay(probe.IrohRelayURL)
							if relayVal == "" {
								relayVal = tx.ServerP2PDiagNone()
							}
							routeVal := tx.ServerP2PDiagRouteDirect()
							if probe.ActiveProxyURL != "" {
								routeVal = probe.ActiveProxyURL
							}
							pubVal := tx.ServerP2PDiagPublicMissing()
							pubColor := p.Warning
							if probe.HolePunchReady {
								pubColor = p.Success
								if len(probe.PublicAddrs) > 0 {
									pubVal = strings.Join(probe.PublicAddrs, ", ")
								} else {
									pubVal = tx.ServerP2PProbeSummaryDirect()
								}
							}
							localVal := tx.ServerP2PDiagNone()
							if len(probe.DirectAddrs) > 0 {
								localVal = strings.Join(probe.DirectAddrs, ", ")
							}
							diagKVRow(c, p, a.monoFontFamily(), tx.ServerP2PDiagHomeRelay(), relayVal, p.Text)
							diagKVRow(c, p, a.monoFontFamily(), tx.ServerP2PDiagProxyRoute(), routeVal, p.Text)
							diagKVRow(c, p, a.monoFontFamily(), tx.ServerP2PDiagPublicUDP(), pubVal, pubColor)
							diagKVRow(c, p, a.monoFontFamily(), tx.ServerP2PDiagDirectAddrs(), localVal, p.Muted)
						})
					})

					// 3. Relay latency & DNS probes + inline personal relay management
					personalRelays, _ := a.personalIrohRelaysSnapshot()
					ui.Column(c.Key("p2p-diag-relays")).FillWidth().Gap(6).Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, tx.ServerP2PDiagRelaysSection()).FontSize(12).FontWeight(600).TextColor(p.Muted).Grow(1).MinWidth(0)
							settingsButton(c, "p2p-diag-manage-relays", p, tx.ServerIrohRelayManage()).
								Height(24).
								OnClick(func() {
									s.p2pDiag.p2pDiagManageRelays = !s.p2pDiag.p2pDiagManageRelays
									a.invalidateAllWindows()
								})
						})
						if s.p2pDiag.p2pDiagManageRelays {
							ui.Column(c.Key("p2p-diag-manage-panel")).FillWidth().Padding(2, 12).Radius(10).
								Background(popupColor).Border(1, t.Text.Alpha(.10)).Children(func() {
								a.renderPersonalIrohRelaysSection(c, p, "diag-iroh", false)
							})
						}
						ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(6).Children(func() {
							if s.p2pDiag.p2pProbing && len(probe.RelayProbes) == 0 {
								ui.Text(c, tx.ServerP2PDiagProbing()).FontSize(12).TextColor(p.Muted)
							} else if len(probe.RelayProbes) == 0 {
								ui.Text(c, tx.ServerP2PDiagNoProbes()).FontSize(12).TextColor(p.Muted)
							} else {
								activeHost := strings.ToLower(kongd.FormatIrohRelayHost(probe.IrohRelayURL))
								for idx, pr := range probe.RelayProbes {
									if idx > 0 {
										ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
									}
									host := kongd.FormatIrohRelayHost(pr.URL)
									customMatch, isCustom := kongd.MatchCustomIrohRelay(pr.URL, personalRelays)
									displayLabel := host
									if isCustom && strings.TrimSpace(customMatch.Name) != "" {
										displayLabel = strings.TrimSpace(customMatch.Name)
									}
									isActive := activeHost != "" && strings.EqualFold(host, activeHost)
									rttText := tx.ServerP2PProbeRelayUnreachable()
									rttColor := p.Danger
									if pr.Reachable {
										rttText = fmt.Sprintf("%d ms", pr.RTTMs)
										switch {
										case pr.RTTMs < 100:
											rttColor = p.Success
										case pr.RTTMs < 250:
											rttColor = p.Warning
										default:
											rttColor = p.Danger
										}
									}
									ui.Row(c.Key(fmt.Sprintf("p2p-diag-relay-%d", idx))).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
											ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
												ui.Text(c, displayLabel).FontSize(12).Font(a.monoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…")
												if isCustom {
													ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Success.Alpha(.15)).Center().Shrink(0).Children(func() {
														ui.Text(c, tx.ServerIrohRelayCustomTag()).FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
													})
												}
												if isActive {
													ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
														ui.Text(c, tx.ServerP2PDiagActiveTag()).FontSize(10).FontWeight(600).TextColor(p.Accent).SingleLine()
													})
												}
												if pr.FakeIP {
													ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Warning.Alpha(.18)).Center().Shrink(0).Children(func() {
														ui.Text(c, tx.ServerP2PProbeFakeIPTag()).FontSize(10).FontWeight(600).TextColor(p.Warning).SingleLine()
													})
												}
											})
											sub := pr.ResolvedIP
											if isCustom && strings.TrimSpace(customMatch.Name) != "" && host != "" && host != sub {
												if sub != "" {
													sub = host + " · " + sub
												} else {
													sub = host
												}
											}
											if !pr.Reachable && pr.Error != "" {
												if sub != "" {
													sub += " · " + pr.Error
												} else {
													sub = pr.Error
												}
											}
											if sub != "" {
												ui.Text(c, sub).FontSize(10.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
											}
										})
										ui.Text(c, rttText).FontSize(12).FontWeight(600).Font(a.monoFontFamily()).TextColor(rttColor).SingleLine().Shrink(0)
									})
								}
							}
						})
					})

					// 4. Remote P2P peers
					hosts := a.remoteHostsSnapshot()
					var p2pHosts []kongd.HostRecord
					for _, rec := range hosts {
						conn, _ := a.remoteConnSnapshot(rec.ID)
						if hostHasP2PRoute(rec, conn) {
							p2pHosts = append(p2pHosts, rec)
						}
					}
					if len(p2pHosts) > 0 {
						ui.Column(c.Key("p2p-diag-peers")).FillWidth().Gap(6).Children(func() {
							ui.Text(c, tx.ServerP2PDiagPeersSection()).FontSize(12).FontWeight(600).TextColor(p.Muted)
							ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(8).Children(func() {
								for idx, rec := range p2pHosts {
									if idx > 0 {
										ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
									}
									conn, _ := a.remoteConnSnapshot(rec.ID)
									pathLbl := tx.RemoteStatusOffline()
									pathColor := p.Danger
									if conn.connected {
										switch conn.irohPathKind {
										case "direct":
											pathLbl = tx.RemoteTransportP2P()
											pathColor = p.Success
										case "relay":
											pathLbl = tx.RemoteTransportP2PRelay()
											pathColor = p.Warning
										default:
											pathLbl = tx.RemoteTransportP2P()
											pathColor = p.Success
										}
									}
									rttStr := ""
									if conn.connected && conn.rttMs > 0 {
										rttStr = fmt.Sprintf("%d ms", conn.rttMs)
									}
									peerPub, peerFake := kongd.ClassifyIrohDirectAddrs(rec.IrohDirectAddrs)
									var details []string
									remoteProbe, hasRemoteProbe := s.p2pDiag.remoteP2PProbes[rec.ID]
									relayHint := rec.IrohRelayURL
									if hasRemoteProbe && remoteProbe.IrohRelayURL != "" {
										relayHint = remoteProbe.IrohRelayURL
									}
									if rh := a.formatIrohRelayDisplay(relayHint); rh != "" {
										details = append(details, rh)
									}
									if hasRemoteProbe {
										if remoteProbe.HolePunchReady && len(remoteProbe.PublicAddrs) > 0 {
											details = append(details, tx.ServerP2PProbeSummaryDirect()+" ("+remoteProbe.PublicAddrs[0]+")")
										} else if remoteProbe.FakeIPTUNDetected {
											details = append(details, tx.ServerP2PDiagPeerFakeIP())
										} else if !remoteProbe.HolePunchReady {
											details = append(details, tx.ServerP2PDiagPeerNoPublic())
										}
									} else if len(rec.IrohDirectAddrs) > 0 && len(peerPub) == 0 {
										if peerFake {
											details = append(details, tx.ServerP2PDiagPeerFakeIP())
										} else {
											details = append(details, tx.ServerP2PDiagPeerNoPublic())
										}
									}
									if conn.disconnectCount > 0 {
										reason := conn.lastDisconnectReason
										if reason == "" {
											reason = "disconnected"
										}
										details = append(details, tx.ServerP2PDiagPeerDisconnectsFmt(fmt.Sprint(conn.disconnectCount), reason))
									} else if !conn.connected && conn.lastErr != "" {
										details = append(details, conn.lastErr)
									}
									hostID := rec.ID
									probingPeer := s.p2pDiag.remoteP2PProbing[hostID]
									ui.Column(c.Key("p2p-diag-peer-" + rec.ID)).FillWidth().Gap(2).Children(func() {
										ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
											ui.Text(c, displayHostLabel(rec.Label)).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
											ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(pathColor.Alpha(.15)).Center().Shrink(0).Children(func() {
												ui.Text(c, pathLbl).FontSize(10.5).FontWeight(600).TextColor(pathColor).SingleLine()
											})
											if rttStr != "" {
												ui.Text(c, rttStr).FontSize(11.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Shrink(0)
											}
											if conn.connected {
												peerBtnLbl := tx.ServerP2PDiagProbePeer()
												if probingPeer {
													peerBtnLbl = tx.ServerP2PRefreshing()
												}
												settingsButton(c, "p2p-diag-probe-peer-"+hostID, p, peerBtnLbl).
													Height(22).
													Disabled(probingPeer).
													OnClick(func() { a.probeRemoteP2PHostAsync(hostID) })
											}
										})
										if len(details) > 0 {
											ui.Text(c, strings.Join(details, " · ")).FontSize(11).TextColor(p.Muted)
										}
									})
								}
							})
						})
					}
				})
			})

			// Footer actions
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				runLbl := tx.ServerP2PDiagRunAgain()
				if s.p2pDiag.p2pProbing {
					runLbl = tx.ServerP2PRefreshing()
				}
				settingsButton(c, "p2p-diag-rerun", p, runLbl).
					Disabled(s.p2pDiag.p2pProbing).
					OnClick(a.runP2PDiagnosticsAsync)
				copyLbl := tx.ServerP2PDiagCopyReport()
				if time.Now().Before(s.p2pDiag.p2pDiagCopiedUntil) {
					copyLbl = tx.ServerCopied()
				}
				settingsButton(c, "p2p-diag-copy-report", p, copyLbl).
					OnClick(func() {
						services.WriteClipboard(a.formatP2PDiagnosticsReport(probe))
						s.p2pDiag.p2pDiagCopiedUntil = time.Now().Add(2 * time.Second)
						a.invalidateAllWindows()
					})
				ui.Box(c).Grow(1)
				settingsPrimaryButton(c, "p2p-diag-close", p, tx.PairModalDone()).
					OnClick(dismiss)
			})
		})
	})
}

func diagKVRow(c *ui.Context, p uiPalette, monoFont, label, value string, valueColor ui.Color) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(104).Shrink(0).FontSize(11.5).TextColor(p.Muted).SingleLine()
		ui.Text(c, value).Grow(1).MinWidth(0).FontSize(11.5).Font(monoFont).TextColor(valueColor)
	})
}
