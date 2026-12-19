package devices

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/locales"
)

// networkRulesSnippet is what Copy Rules puts on the clipboard when a proxy
// app's fake addresses block direct links: Clash, Mihomo, and Stash rules
// that leave Kong's UDP and its relays' names alone and keep TCP proxied.
const networkRulesSnippet = `# Clash / Mihomo / Stash: let Kong link your devices directly
dns:
  fake-ip-filter:
    - "+.iroh.link"
    - "+.iroh-svc.com"

rules:
  - DOMAIN-SUFFIX,iroh.link,DIRECT
  - DOMAIN-SUFFIX,iroh-svc.com,DIRECT
  - AND,((PROCESS-NAME,kong),(NETWORK,UDP)),DIRECT
  - AND,((PROCESS-NAME,Kong),(NETWORK,UDP)),DIRECT`

// networkSummary counts the user's other devices by how they connect, for
// the Network page's status line and its Direct links check.
type networkSummary struct {
	total, online, relayed int
	relayedNames           []string
}

func (s networkSummary) direct() int { return s.online - s.relayed }

func (d *Controller) networkSummary(tx locales.Messages, p kit.Palette) networkSummary {
	var s networkSummary
	for _, item := range d.yourDeviceItems(tx) {
		if item.self {
			continue
		}
		st := d.deviceItemStatus(tx, p, item)
		if !st.known {
			continue
		}
		s.total++
		if st.online {
			s.online++
			if st.slow {
				s.relayed++
				s.relayedNames = append(s.relayedNames, item.name)
			}
		}
	}
	return s
}

// networkStatusLine is the Network page's first line: whether the user's
// devices are connected, and how.
func networkStatusLine(tx locales.Messages, s networkSummary) string {
	var head string
	switch {
	case s.total == 0:
		return tx.NetworkStatusNone()
	case s.online == 0:
		return tx.NetworkStatusNoneOnline()
	case s.online == s.total:
		head = tx.NetworkStatusAll()
	default:
		head = tx.NetworkStatusSome(s.online, s.total)
	}
	var parts []string
	if n := s.direct(); n > 0 {
		parts = append(parts, tx.NetworkStatusDirect(n))
	}
	if s.relayed > 0 {
		parts = append(parts, tx.NetworkStatusRelayed(s.relayed))
	}
	if n := s.total - s.online; n > 0 {
		parts = append(parts, tx.NetworkStatusOffline(n))
	}
	if len(parts) == 0 {
		return head
	}
	return head + " · " + strings.Join(parts, tx.NetworkListSeparator())
}

type netCheckState int

const (
	netCheckOK netCheckState = iota
	netCheckWarn
	netCheckFail
	// netCheckSkipped is a line that could not be checked, or has nothing
	// to check.
	netCheckSkipped
)

// netCheckLine is one line of Check Network: what works, or what doesn't,
// why, and the fix.
type netCheckLine struct {
	title     string
	state     netCheckState
	text      string
	fix       string
	copyRules bool
}

// netInternet is what the plain internet check found.
type netInternet int

const (
	// netInternetUnknown: not checked (tests), so the relays decide.
	netInternetUnknown netInternet = iota
	netInternetUp
	netInternetDown
)

// networkCheckLines turns a probe into the checklist of
// docs/specs/devices.md 3.6: Internet, This network, Relays, Direct links.
func (d *Controller) networkCheckLines(tx locales.Messages, probe p2p.ProbeResult, s networkSummary, proxyApp string, inet netInternet) []netCheckLine {
	relayUp := kongproto.IrohRelaysConnected(probe.Relays)
	reachedRelay := relayUp || probe.HasPublicAddr
	for _, pr := range probe.RelayProbes {
		reachedRelay = reachedRelay || pr.Reachable
	}
	// probed is false when the probe found nothing at all, such as while
	// this device's server is still starting its links.
	probed := len(probe.Relays) > 0 || len(probe.RelayProbes) > 0 || probe.HasPublicAddr

	internet := netCheckLine{title: tx.NetworkCheckInternet(), state: netCheckOK, text: tx.NetworkInternetOK()}
	online := true
	switch {
	case inet == netInternetDown || (inet == netInternetUnknown && probed && !reachedRelay):
		online = false
		internet.state, internet.text, internet.fix = netCheckFail, tx.NetworkInternetFail(), tx.NetworkInternetFix()
	case inet == netInternetUnknown && !probed:
		internet.state, internet.text = netCheckSkipped, tx.NetworkCouldNotCheck()
	}
	skipped := func(l *netCheckLine) bool {
		switch {
		case !online:
			l.state, l.text = netCheckSkipped, tx.NetworkNeedsInternet()
		case !probed:
			l.state, l.text = netCheckSkipped, tx.NetworkCouldNotCheck()
		default:
			return false
		}
		return true
	}

	here := netCheckLine{title: tx.NetworkCheckThisNetwork()}
	switch {
	case skipped(&here):
	case probe.HolePunchReady:
		here.state, here.text = netCheckOK, tx.NetworkThisOK()
	case probe.FakeIPTUNDetected:
		here.state, here.fix, here.copyRules = netCheckWarn, tx.NetworkThisFakeFix(), true
		here.text = tx.NetworkThisFakeUnknown()
		if proxyApp != "" {
			here.text = tx.NetworkThisFakeApp(proxyApp)
		}
	default:
		here.state, here.text, here.fix = netCheckWarn, tx.NetworkThisBlocked(), tx.NetworkThisBlockedFix()
	}

	relays := netCheckLine{title: tx.NetworkRelays()}
	switch {
	case skipped(&relays):
	case !relayUp:
		relays.state, relays.text, relays.fix = netCheckFail, tx.NetworkRelaysFail(), tx.NetworkRelaysFailFix()
	default:
		home := probe.Relays[0]
		for _, r := range probe.Relays {
			if r.Connected {
				home = r
				break
			}
		}
		name, ms := d.relayName(tx, home.URL), relayRTT(probe, home)
		switch {
		case hasWarning(probe, p2p.WarnHighRelayLatency):
			relays.state, relays.fix = netCheckWarn, tx.NetworkRelaysSlowFix()
			relays.text = tx.NetworkRelaysSlow(name, strconv.FormatInt(ms, 10))
		case ms > 0:
			relays.state, relays.text = netCheckOK, tx.NetworkRelaysOK(name, strconv.FormatInt(ms, 10))
		default:
			relays.state, relays.text = netCheckOK, tx.NetworkRelaysOKPlain(name)
		}
	}

	direct := netCheckLine{title: tx.NetworkCheckDirect()}
	switch {
	case s.online == 0:
		direct.state, direct.text = netCheckSkipped, tx.NetworkDirectNone()
	case s.relayed == 0:
		direct.state, direct.text = netCheckOK, tx.NetworkDirectAll(s.online)
	default:
		direct.state, direct.text = netCheckWarn, tx.NetworkDirectSome(strings.Join(s.relayedNames, tx.NetworkListSeparator()))
		if here.state == netCheckOK {
			// This network lets links through, so the other side blocks them.
			direct.fix = tx.NetworkDirectSomeFix()
		}
	}
	return []netCheckLine{internet, here, relays, direct}
}

func hasWarning(probe p2p.ProbeResult, code string) bool {
	for _, w := range probe.Warnings {
		if w == code {
			return true
		}
	}
	return false
}

// relayRTT is the round trip to a relay: what the check measured, else
// what the endpoint last saw.
func relayRTT(probe p2p.ProbeResult, r kongproto.IrohRelayStatus) int64 {
	host := strings.ToLower(meshconn.FormatIrohRelayHost(r.URL))
	for _, pr := range probe.RelayProbes {
		if pr.Reachable && strings.ToLower(meshconn.FormatIrohRelayHost(pr.URL)) == host {
			return pr.RTTMs
		}
	}
	return r.LatencyMs
}

// publicRelayRegions names Kong's public relays by where they are.
var publicRelayRegions = map[string]func(locales.Messages) string{
	"aps1": locales.Messages.NetworkRegionAsia,
	"usw1": locales.Messages.NetworkRegionUSWest,
	"use1": locales.Messages.NetworkRegionUSEast,
	"euc1": locales.Messages.NetworkRegionEurope,
}

// relayName is a relay as the checklist says it: the name the user gave
// their own, or where a public one is.
func (d *Controller) relayName(tx locales.Messages, rawURL string) string {
	relays, _ := d.PersonalIrohRelaysSnapshot()
	if _, ok := meshconn.MatchCustomIrohRelay(rawURL, relays); ok {
		return d.FormatIrohRelayDisplay(rawURL)
	}
	host := meshconn.FormatIrohRelayHost(rawURL)
	if !strings.HasSuffix(host, ".iroh.link") {
		return host
	}
	region, _, _ := strings.Cut(host, "-")
	if name, ok := publicRelayRegions[region]; ok {
		return tx.NetworkRelayPublicIn(name(tx))
	}
	return tx.NetworkRelayPublic()
}

// internetCheckURL is the page Apple devices load to find a captive
// portal. It answers everywhere, so it tells "no internet" apart from
// "relays blocked".
const internetCheckURL = "http://captive.apple.com/hotspot-detect.html"

func internetReachable(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, internetCheckURL, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

// CheckNetwork runs Check Network: it measures the links to the user's
// devices, probes the relays and this network, checks the internet, and
// looks for a proxy app.
func (d *Controller) CheckNetwork() {
	d.P2PDiag.CheckShown = true
	d.runNetworkProbe()
	if !d.host.RuntimeReady() {
		// Without the app's main loop (tests), look for a proxy app right
		// away and leave the internet to the relays.
		d.P2PDiag.ProxyApp = detectProxyApp()
		return
	}
	if d.P2PDiag.Looking {
		return
	}
	d.P2PDiag.Looking = true
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		inet := netInternetDown
		if internetReachable(ctx) {
			inet = netInternetUp
		}
		cancel()
		app := detectProxyApp()
		mygo.RunOnMain(func() {
			d.P2PDiag.Looking = false
			d.P2PDiag.Internet = inet
			d.P2PDiag.ProxyApp = app
			d.host.InvalidateAllWindows()
		})
	}()
}

// checking reports whether Check Network is still running.
func (d *Controller) checking() bool {
	return d.P2PDiag.P2PProbing || d.P2PDiag.Looking
}

// OpenNetworkPage opens Devices › Network.
func (d *Controller) OpenNetworkPage() {
	d.host.ShowDevicesSettings()
	d.host.NavigateSettingsSubpage(networkPage)
}

// OpenNetworkCheck opens Devices › Network and runs Check Network.
func (d *Controller) OpenNetworkCheck() {
	d.OpenNetworkPage()
	d.CheckNetwork()
}

// probeLocalServer asks this device's server to probe its relays and
// network.
func (d *Controller) probeLocalServer() {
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

// runNetworkProbe measures the links to the user's devices and probes the
// relays: through this device's server when it has one, else from the app.
func (d *Controller) runNetworkProbe() {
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
		d.probeLocalServer()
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

// effectiveP2PProbeSnapshot is the last probe, filled in from the server's
// status where the probe has nothing.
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

// networkReport is Copy Report: the checklist, then the technical details
// support needs.
func (d *Controller) networkReport(probe p2p.ProbeResult, lines []netCheckLine) string {
	var b strings.Builder
	b.WriteString("Kong Network Report\n")
	if !probe.ProbedAt.IsZero() {
		b.WriteString("Probed At: " + probe.ProbedAt.Local().Format(time.RFC3339) + "\n")
	}
	states := map[netCheckState]string{netCheckOK: "ok", netCheckWarn: "warning", netCheckFail: "failed", netCheckSkipped: "skipped"}
	for _, l := range lines {
		b.WriteString(fmt.Sprintf("%s: %s · %s\n", l.title, states[l.state], l.text))
	}
	b.WriteString(fmt.Sprintf("Internet Check: %s\n", map[netInternet]string{netInternetUnknown: "not run", netInternetUp: "ok", netInternetDown: "failed"}[d.P2PDiag.Internet]))
	if app := d.P2PDiag.ProxyApp; app != "" {
		b.WriteString("Proxy App: " + app + "\n")
	}
	b.WriteString(fmt.Sprintf("\nEndpoint ID: %s\n", probe.IrohEndpointID))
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
	var peerLines []string
	for _, rec := range d.host.RemoteHostsSnapshot() {
		conn, _ := d.host.RemoteConnSnapshot(rec.ID)
		if !hostHasP2PRoute(rec, conn) {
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
			kit.FirstNonEmptyString(kit.HostRecordDisplayLabel(rec), d.host.Msg().DevicesUnnamed()), state, conn.RTTMs, relayHostLabels(rec.IrohRelayURLs), len(peerPub), peerFake, conn.DisconnectCount)
		if conn.LastDisconnectReason != "" {
			line += fmt.Sprintf(" last_disconnect=%q", conn.LastDisconnectReason)
		} else if conn.LastErr != "" {
			line += fmt.Sprintf(" last_err=%q", conn.LastErr)
		}
		peerLines = append(peerLines, line)
	}
	if len(peerLines) > 0 {
		b.WriteString("\nDevices:\n")
		for _, line := range peerLines {
			b.WriteString(line + "\n")
		}
	}
	return b.String()
}

// relayHostLabels is the hosts of relay URLs, comma separated.
func relayHostLabels(urls []string) string {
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

func hostHasP2PRoute(rec kongproto.HostRecord, conn RemoteConnInfo) bool {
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
