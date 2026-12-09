package devices

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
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

// ProbeP2PAsync runs a forced P2P probe on the connected ingress node and updates cached state.
func (d *Controller) ProbeP2PAsync() {
	cli := d.host.ActiveKongdClient()
	snap := d.host.LocalServerSnapshot()
	if d.P2PDiag.P2PProbing || !snap.Ops.Connected || cli == nil {
		return
	}
	d.P2PDiag.P2PProbing = true
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := cli.ProbeP2P(ctx, true)
		cancel()
		mygo.RunOnMain(func() {
			d.P2PDiag.P2PProbing = false
			if err == nil {
				d.P2PDiag.P2PProbe = res
				d.host.ApplyLocalP2PProbeResult(res)
			}
			d.host.InvalidateAllWindows()
		})
	}()
}

// OpenP2PDiagnostics opens the P2P diagnostics modal and kicks off a probe pass.
func (d *Controller) OpenP2PDiagnostics() {
	d.openP2PDiagnostics(0)
}

// OpenP2PDiagnosticsInSettings opens the P2P diagnostics modal anchored to the
// Settings window on desktop.
func (d *Controller) OpenP2PDiagnosticsInSettings() {
	inSettings := uint8(0)
	if d.host.IsDesktopPlatform() {
		inSettings = 1
	}
	d.openP2PDiagnostics(inSettings)
}

func (d *Controller) openP2PDiagnostics(inSettings uint8) {
	d.P2PDiag.P2PDiagOpen = true
	d.P2PDiag.OpenedInSettings = inSettings
	d.host.InvalidateAllWindows()
	d.RunP2PDiagnosticsAsync()
}

// ProbeRemoteP2PHostAsync probes a single peer host's P2P reachability.
func (d *Controller) ProbeRemoteP2PHostAsync(hostID string) {
	if hostID == "" {
		return
	}
	if d.P2PDiag.RemoteP2PProbing[hostID] {
		return
	}
	if !d.host.HasControlBackendFor(hostID) {
		return
	}
	if d.P2PDiag.RemoteP2PProbing == nil {
		d.P2PDiag.RemoteP2PProbing = make(map[string]bool)
	}
	d.P2PDiag.RemoteP2PProbing[hostID] = true
	d.host.InvalidateAllWindows()
	go func() {
		ctx := context.Background()
		var res p2p.ProbeResult
		err := d.host.CallServerNode(ctx, hostID, "p2p.probe", map[string]any{"force": true}, &res)
		apply := func() {
			delete(d.P2PDiag.RemoteP2PProbing, hostID)
			if err == nil {
				if d.P2PDiag.RemoteP2PProbes == nil {
					d.P2PDiag.RemoteP2PProbes = make(map[string]p2p.ProbeResult)
				}
				d.P2PDiag.RemoteP2PProbes[hostID] = res
			}
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// RunP2PDiagnosticsAsync refreshes P2P peers, relays, and NAT reachability.
func (d *Controller) RunP2PDiagnosticsAsync() {
	for _, host := range d.host.RemoteHostsSnapshot() {
		conn, ok := d.host.RemoteConnSnapshot(host.ID)
		if !ok || !conn.Connected || conn.Pinging {
			continue
		}
		if kit.IsLinkPath(conn.LinkPath) {
			d.host.PingRemoteHost(host.ID)
		}
	}

	snap := d.host.LocalServerSnapshot()
	if snap.Ops.Connected && d.host.Gateway() != nil {
		d.ProbeP2PAsync()
		return
	}

	if d.P2PDiag.P2PProbing {
		return
	}
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	customRelay := meshconn.EffectiveIrohRelayCSV(relays, snap.Draft.IrohRelayURL)
	d.P2PDiag.P2PProbing = true
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		info, _ := meshconn.ClientLinkStatus()
		probes := meshconn.ProbeIrohRelays(ctx, customRelay, disableDef, "")
		pubAddrs, fakeIP := kongproto.ClassifyIrohDirectAddrs(info.DirectAddrs)
		for _, pr := range probes {
			if pr.FakeIP {
				fakeIP = true
				break
			}
		}
		hasPublic := len(pubAddrs) > 0
		res := p2p.ProbeResult{
			IrohEndpointID:    info.EndpointID,
			Relays:            meshconn.RelayStatuses(info),
			DirectAddrs:       append([]string(nil), info.DirectAddrs...),
			PublicAddrs:       pubAddrs,
			HasPublicAddr:     hasPublic,
			FakeIPTUNDetected: fakeIP,
			HolePunchReady:    hasPublic,
			Warnings:          meshconn.BuildP2PProbeWarnings(meshconn.RelayStatuses(info), hasPublic, fakeIP, probes),
			RelayProbes:       probes,
			ProbedAt:          time.Now().UTC(),
		}
		apply := func() {
			d.P2PDiag.P2PProbing = false
			d.P2PDiag.P2PProbe = res
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

// p2pRelayHostLabels is the hosts of relay URLs, comma separated.
func p2pRelayHostLabels(urls []string) string {
	var hosts []string
	for _, raw := range urls {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if ru, err := url.Parse(trimmed); err == nil && ru.Hostname() != "" {
			trimmed = ru.Hostname()
		}
		hosts = append(hosts, strings.TrimSuffix(trimmed, "."))
	}
	return strings.Join(hosts, ",")
}

func (d *Controller) hostHasP2PRoute(rec kongproto.HostRecord, conn RemoteConnInfo) bool {
	if kit.IsLinkPath(conn.LinkPath) {
		return true
	}
	for _, ep := range rec.Endpoints {
		if _, ok := kongproto.ParseP2PEndpoint(ep); ok {
			return true
		}
	}
	return false
}

func (d *Controller) effectiveP2PProbeSnapshot() p2p.ProbeResult {
	snap := d.host.LocalServerSnapshot()
	res := d.P2PDiag.P2PProbe
	n := snap.Status.Network
	if res.IrohEndpointID == "" {
		res.IrohEndpointID = n.IrohEndpointID
	}
	if len(res.Relays) == 0 {
		res.Relays = append([]kongproto.IrohRelayStatus(nil), n.IrohRelays...)
	}
	if len(res.DirectAddrs) == 0 && len(n.IrohDirectAddrs) > 0 {
		res.DirectAddrs = append([]string(nil), n.IrohDirectAddrs...)
	}
	if len(res.PublicAddrs) == 0 && len(res.DirectAddrs) > 0 {
		pub, fake := kongproto.ClassifyIrohDirectAddrs(res.DirectAddrs)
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
		res.Warnings = meshconn.BuildP2PProbeWarnings(res.Relays, res.HasPublicAddr, res.FakeIPTUNDetected, res.RelayProbes)
	}
	return res
}

// firstRelayError is the first connection error among relays.
func firstRelayError(relays []kongproto.IrohRelayStatus) string {
	for _, r := range relays {
		if r.Error != "" {
			return r.Error
		}
	}
	return ""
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
	case !kongproto.IrohRelaysConnected(probe.Relays) && (firstRelayError(probe.Relays) != "" || hasWarn(p2p.WarnRelayDisconnected)):
		detail := firstRelayError(probe.Relays)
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

func (d *Controller) formatP2PDiagnosticsReport(probe p2p.ProbeResult) string {
	var b strings.Builder
	b.WriteString("Kong P2P Diagnostics Report\n")
	if !probe.ProbedAt.IsZero() {
		b.WriteString("Probed At: " + probe.ProbedAt.Local().Format(time.RFC3339) + "\n")
	}
	b.WriteString(fmt.Sprintf("Endpoint ID: %s\n", probe.IrohEndpointID))
	for _, r := range probe.Relays {
		b.WriteString(fmt.Sprintf("Relay: %s (connected=%t, %d ms)\n", r.URL, r.Connected, r.LatencyMs))
		if r.Error != "" {
			b.WriteString(fmt.Sprintf("Relay Error: %s\n", r.Error))
		}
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
	hosts := d.host.RemoteHostsSnapshot()
	var peerLines []string
	for _, rec := range hosts {
		conn, _ := d.host.RemoteConnSnapshot(rec.ID)
		if !d.hostHasP2PRoute(rec, conn) {
			continue
		}
		state := "offline"
		if conn.Connected {
			state = "connected"
			if kit.IsLinkPath(conn.LinkPath) {
				state = conn.LinkPath
			}
		}
		peerPub, peerFake := kongproto.ClassifyIrohDirectAddrs(rec.IrohDirectAddrs)
		line := fmt.Sprintf("  - %s: state=%s rtt=%dms relay=%s peer_public=%d peer_fake_ip=%t disconnects=%d",
			kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(rec), d.host.Msg().DevicesPairedUnnamed()), state, conn.RTTMs, p2pRelayHostLabels(rec.IrohRelayURLs), len(peerPub), peerFake, conn.DisconnectCount)
		if conn.LastDisconnectReason != "" {
			line += fmt.Sprintf(" last_disconnect=%q", conn.LastDisconnectReason)
		} else if conn.LastErr != "" {
			line += fmt.Sprintf(" last_err=%q", conn.LastErr)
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

type p2pDiagDialogCtx struct {
	t          *ui.Theme
	p          kit.Palette
	tx         locales.Messages
	trackColor ui.Color
	popupColor ui.Color
	probe      p2p.ProbeResult
}

func (d *Controller) renderP2PDiagVerdictAndLocal(c *ui.Context, dc p2pDiagDialogCtx) {
	t, p, tx, probe := dc.t, dc.p, dc.tx, dc.probe
	services := c.Services()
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
			if time.Now().Before(d.P2PDiag.P2PBypassCopiedUntil) {
				bypassLbl = tx.ServerCopied()
			}
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "p2p-diag-copy-bypass", p, bypassLbl).Height(26).OnClick(func() {
					services.WriteClipboard(p2pProxyBypassSnippet)
					d.P2PDiag.P2PBypassCopiedUntil = time.Now().Add(2 * time.Second)
					d.host.InvalidateAllWindows()
				})
			})
		}
	})

	ui.Column(c.Key("p2p-diag-local")).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.ServerP2PDiagLocalSection()).FontSize(12).FontWeight(600).TextColor(p.Muted)
		ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(dc.trackColor).Border(1, t.Text.Alpha(.08)).Gap(6).Children(func() {
			connectedRelays, _ := d.connectedRelayLabels(probe.Relays)
			relayVal := kit.FirstNonEmptyString(connectedRelays, tx.ServerP2PDiagNone())
			routeVal := kit.FirstNonEmptyString(probe.ActiveProxyURL, tx.ServerP2PDiagRouteDirect())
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
			diagKVRow(c, p, d.host.MonoFontFamily(), tx.ServerP2PDiagRelays(), relayVal, p.Text)
			diagKVRow(c, p, d.host.MonoFontFamily(), tx.ServerP2PDiagProxyRoute(), routeVal, p.Text)
			diagKVRow(c, p, d.host.MonoFontFamily(), tx.ServerP2PDiagPublicUDP(), pubVal, pubColor)
			diagKVRow(c, p, d.host.MonoFontFamily(), tx.ServerP2PDiagDirectAddrs(), localVal, p.Muted)
		})
	})
}

func (d *Controller) renderP2PDiagRelaysSection(c *ui.Context, dc p2pDiagDialogCtx) {
	t, p, tx, probe := dc.t, dc.p, dc.tx, dc.probe
	personalRelays, _ := d.PersonalIrohRelaysSnapshot()
	ui.Column(c.Key("p2p-diag-relays")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerP2PDiagRelaysSection()).FontSize(12).FontWeight(600).TextColor(p.Muted).Grow(1).MinWidth(0)
			kit.SettingsButton(c, "p2p-diag-manage-relays", p, tx.ServerIrohRelayManage()).
				Height(24).
				OnClick(func() {
					d.P2PDiag.P2PDiagManageRelays = !d.P2PDiag.P2PDiagManageRelays
					d.host.InvalidateAllWindows()
				})
		})
		if d.P2PDiag.P2PDiagManageRelays {
			ui.Column(c.Key("p2p-diag-manage-panel")).FillWidth().Padding(2, 12).Radius(10).
				Background(dc.popupColor).Border(1, t.Text.Alpha(.10)).Children(func() {
				d.renderPersonalIrohRelaysSection(c, p, "diag-iroh", false)
			})
		}
		ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(dc.trackColor).Border(1, t.Text.Alpha(.08)).Gap(6).Children(func() {
			if d.P2PDiag.P2PProbing && len(probe.RelayProbes) == 0 {
				ui.Text(c, tx.ServerP2PDiagProbing()).FontSize(12).TextColor(p.Muted)
				return
			}
			if len(probe.RelayProbes) == 0 {
				ui.Text(c, tx.ServerP2PDiagNoProbes()).FontSize(12).TextColor(p.Muted)
				return
			}
			connected := connectedRelayHosts(probe.Relays)
			for idx, pr := range probe.RelayProbes {
				if idx > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
				}
				host := meshconn.FormatIrohRelayHost(pr.URL)
				customMatch, isCustom := meshconn.MatchCustomIrohRelay(pr.URL, personalRelays)
				displayLabel := host
				if isCustom && strings.TrimSpace(customMatch.Name) != "" {
					displayLabel = strings.TrimSpace(customMatch.Name)
				}
				isActive := connected[strings.ToLower(host)]
				rttText, rttColor := tx.ServerP2PProbeRelayUnreachable(), p.Danger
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
							ui.Text(c, displayLabel).FontSize(12).Font(d.host.MonoFontFamily()).TextColor(p.Text).SingleLine().Ellipsis("…")
							if isCustom {
								ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Success.Alpha(.15)).Center().Shrink(0).Children(func() {
									ui.Text(c, tx.ServerIrohRelayCustomTag()).FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
								})
							}
							if isActive {
								ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
									ui.Text(c, tx.ServerP2PDiagConnectedTag()).FontSize(10).FontWeight(600).TextColor(p.Accent).SingleLine()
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
							ui.Text(c, sub).FontSize(10.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
						}
					})
					ui.Text(c, rttText).FontSize(12).FontWeight(600).Font(d.host.MonoFontFamily()).TextColor(rttColor).SingleLine().Shrink(0)
				})
			}
		})
	})
}

func (d *Controller) renderP2PDiagPeersSection(c *ui.Context, dc p2pDiagDialogCtx) {
	t, p, tx := dc.t, dc.p, dc.tx
	hosts := d.host.RemoteHostsSnapshot()
	var p2pHosts []kongproto.HostRecord
	for _, rec := range hosts {
		conn, _ := d.host.RemoteConnSnapshot(rec.ID)
		if d.hostHasP2PRoute(rec, conn) {
			p2pHosts = append(p2pHosts, rec)
		}
	}
	if len(p2pHosts) == 0 {
		return
	}
	ui.Column(c.Key("p2p-diag-peers")).FillWidth().Gap(6).Children(func() {
		ui.Text(c, tx.ServerP2PDiagPeersSection()).FontSize(12).FontWeight(600).TextColor(p.Muted)
		ui.Column(c).FillWidth().Padding(8, 12).Radius(10).Background(dc.trackColor).Border(1, t.Text.Alpha(.08)).Gap(8).Children(func() {
			for idx, rec := range p2pHosts {
				if idx > 0 {
					ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
				}
				conn, _ := d.host.RemoteConnSnapshot(rec.ID)
				pathLbl, pathColor := tx.RemoteStatusOffline(), p.Danger
				if conn.Connected {
					pathLbl, pathColor = kit.FirstNonEmptyString(kit.TransportBadgeText(tx, conn.LinkPath), tx.SettingsTargetOnlineBadge()), p.Success
					if kit.IsRelayPath(conn.LinkPath) {
						pathColor = p.Warning
					}
				}
				rttStr := ""
				if conn.Connected && conn.RTTMs > 0 {
					rttStr = fmt.Sprintf("%d ms", conn.RTTMs)
				}
				peerPub, peerFake := kongproto.ClassifyIrohDirectAddrs(rec.IrohDirectAddrs)
				var details []string
				remoteProbe, hasRemoteProbe := d.P2PDiag.RemoteP2PProbes[rec.ID]
				relayHint := rec.IrohRelayURLs
				if hasRemoteProbe {
					if urls := kongproto.IrohRelayURLs(remoteProbe.Relays); len(urls) > 0 {
						relayHint = urls
					}
				}
				var relayNames []string
				for _, u := range relayHint {
					if rh := d.FormatIrohRelayDisplay(u); rh != "" {
						relayNames = append(relayNames, rh)
					}
				}
				if len(relayNames) > 0 {
					details = append(details, strings.Join(relayNames, ", "))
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
				if conn.DisconnectCount > 0 {
					reason := kit.FirstNonEmptyString(conn.LastDisconnectReason, "disconnected")
					details = append(details, tx.ServerP2PDiagPeerDisconnectsFmt(fmt.Sprint(conn.DisconnectCount), reason))
				} else if !conn.Connected && conn.LastErr != "" {
					details = append(details, conn.LastErr)
				}
				hostID := rec.ID
				probingPeer := d.P2PDiag.RemoteP2PProbing[hostID]
				ui.Column(c.Key("p2p-diag-peer-" + rec.ID)).FillWidth().Gap(2).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(rec), tx.DevicesPairedUnnamed())).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(pathColor.Alpha(.15)).Center().Shrink(0).Children(func() {
							ui.Text(c, pathLbl).FontSize(10.5).FontWeight(600).TextColor(pathColor).SingleLine()
						})
						if rttStr != "" {
							ui.Text(c, rttStr).FontSize(11.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Shrink(0)
						}
						if conn.Connected {
							peerBtnLbl := tx.ServerP2PDiagProbePeer()
							if probingPeer {
								peerBtnLbl = tx.ServerP2PRefreshing()
							}
							kit.SettingsButton(c, "p2p-diag-probe-peer-"+hostID, p, peerBtnLbl).
								Height(22).Disabled(probingPeer).
								OnClick(func() { d.ProbeRemoteP2PHostAsync(hostID) })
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

// RenderP2PDiagnosticsDialog renders the P2P connectivity & relay diagnostics dialog when open.
func (d *Controller) RenderP2PDiagnosticsDialog(c *ui.Context, p kit.Palette) {
	if !d.P2PDiag.P2PDiagOpen {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)
	dc := p2pDiagDialogCtx{
		t: t, p: p, tx: tx, trackColor: trackColor, popupColor: popupColor,
		probe: d.effectiveP2PProbeSnapshot(),
	}
	services := c.Services()
	dismiss := func() {
		d.P2PDiag.P2PDiagOpen = false
		d.host.InvalidateAllWindows()
	}

	ui.DialogBase(c.Key("server-p2p-diag-modal"), &d.P2PDiag.P2PDiagOpen, func(backdrop, panel ui.Element) {
		scrimAlpha, shadowAlpha, borderAlpha := float32(.30), float32(.26), float32(.13)
		if t.Dark {
			scrimAlpha, shadowAlpha, borderAlpha = .58, .54, .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 540)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(12).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 14, TopPad: 18, HorizPad: 0, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "server-p2p-diag-modal", Sheet: sheet, Open: &d.P2PDiag.P2PDiagOpen, OnDismiss: dismiss, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, dismiss)
			ui.Column(c).FillWidth().Padding(0, 18).Gap(3).Children(func() {
				ui.Text(c, tx.ServerP2PDiagTitle()).FontSize(15.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerP2PDiagSubtitle()).FontSize(12).TextColor(p.Muted)
			})
			scroll := ui.Scroll(c.Key("p2p-diag-scroll")).Vertical().TrackScroll(&d.P2PDiag.P2PDiagScroll).FillWidth().MaxHeight(480).ScrollbarInsets(0, 2, 2, 0)
			scroll.Children(func() {
				ui.Column(c).FillWidth().Gap(12).Padding(0, 18, 2, 18).Children(func() {
					d.renderP2PDiagVerdictAndLocal(c, dc)
					d.renderP2PDiagRelaysSection(c, dc)
					d.renderP2PDiagPeersSection(c, dc)
				})
			})
			ui.Row(c).FillWidth().Padding(0, 18).Gap(8).AlignItems(ui.Center).Children(func() {
				runLbl := tx.ServerP2PDiagRunAgain()
				if d.P2PDiag.P2PProbing {
					runLbl = tx.ServerP2PRefreshing()
				}
				kit.SettingsButton(c, "p2p-diag-rerun", p, runLbl).
					Disabled(d.P2PDiag.P2PProbing).OnClick(d.RunP2PDiagnosticsAsync)
				copyLbl := tx.ServerP2PDiagCopyReport()
				if time.Now().Before(d.P2PDiag.P2PDiagCopiedUntil) {
					copyLbl = tx.ServerCopied()
				}
				kit.SettingsButton(c, "p2p-diag-copy-report", p, copyLbl).
					OnClick(func() {
						services.WriteClipboard(d.formatP2PDiagnosticsReport(dc.probe))
						d.P2PDiag.P2PDiagCopiedUntil = time.Now().Add(2 * time.Second)
						d.host.InvalidateAllWindows()
					})
				ui.Box(c).Grow(1)
				kit.SettingsPrimaryButton(c, "p2p-diag-close", p, tx.PairModalDone()).OnClick(dismiss)
			})
		})
	})
}

func diagKVRow(c *ui.Context, p kit.Palette, monoFont, label, value string, valueColor ui.Color) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Text(c, label).Width(104).Shrink(0).FontSize(11.5).TextColor(p.Muted).SingleLine()
		ui.Text(c, value).Grow(1).MinWidth(0).FontSize(11.5).Font(monoFont).TextColor(valueColor)
	})
}
