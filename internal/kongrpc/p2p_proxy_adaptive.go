package kongrpc

import (
	"context"
	"crypto/tls"
	"flag"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"kong/internal/transport/p2p"
)

const (
	irohProxyProbeTimeout    = 2500 * time.Millisecond
	irohDirectTieBreakBias   = 15 * time.Millisecond
	irohProxyCacheTTL        = 10 * time.Second
	sysIrohProxyCacheTTL     = 15 * time.Second
	irohHighRelayLatencyMs   = 250
	irohMaxRelayProbeTargets = 8
)

var (
	rfc2544FakeIPPrefix = netip.MustParsePrefix("198.18.0.0/15")
	rfc6598CGNATPrefix  = netip.MustParsePrefix("100.64.0.0/10")
)

// isFakeIPAddress reports whether addr falls inside 198.18.0.0/15 (RFC 2544,
// commonly allocated by Clash/Mihomo/Stash/Surge TUN Fake-IP stacks).
func isFakeIPAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.Is4() && rfc2544FakeIPPrefix.Contains(addr)
}

// isPublicRoutableAddr reports whether addr is a globally routable public IP
// (excluding loopback, private LAN, link-local, CGNAT, and Fake-IP TUN ranges).
func isPublicRoutableAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4() && (rfc2544FakeIPPrefix.Contains(addr) || rfc6598CGNATPrefix.Contains(addr)) {
		return false
	}
	return true
}

// ClassifyIrohDirectAddrs inspects observed Iroh UDP socket addresses (ip:port)
// to separate globally routable public reflexive addresses from LAN/virtual ones
// and detect Fake-IP TUN interfaces (198.18.0.0/15).
func ClassifyIrohDirectAddrs(addrs []string) (publicAddrs []string, fakeIPTUN bool) {
	seen := make(map[string]struct{}, len(addrs))
	for _, raw := range addrs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		var addr netip.Addr
		if ap, err := netip.ParseAddrPort(trimmed); err == nil {
			addr = ap.Addr()
		} else if ip, err := netip.ParseAddr(trimmed); err == nil {
			addr = ip
		} else {
			continue
		}
		if isFakeIPAddress(addr) {
			fakeIPTUN = true
			continue
		}
		if isPublicRoutableAddr(addr) {
			if _, dup := seen[trimmed]; !dup {
				seen[trimmed] = struct{}{}
				publicAddrs = append(publicAddrs, trimmed)
			}
		}
	}
	return publicAddrs, fakeIPTUN
}

// FilterPublishableIrohDirectAddrs removes Fake-IP TUN addresses (198.18.0.0/15)
// and loopback addresses that are unreachable from remote peers so they are never
// advertised in iCloud Mesh cards or pairing bundles.
func isUnpublishableIrohDirectAddr(addr netip.Addr) bool {
	return isUndialableIrohDirectAddr(addr) || addr.Unmap().IsLoopback()
}

func isUndialableIrohDirectAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return false
	}
	return isFakeIPAddress(addr) ||
		rfc6598CGNATPrefix.Contains(addr) ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified()
}

func filterIrohDirectAddrs(addrs []string, reject func(netip.Addr) bool) []string {
	cleaned := UniqueTrimmedStrings(addrs)
	if len(cleaned) == 0 {
		return nil
	}
	out := make([]string, 0, len(cleaned))
	for _, raw := range cleaned {
		var addr netip.Addr
		if ap, err := netip.ParseAddrPort(raw); err == nil {
			addr = ap.Addr()
		} else if ip, err := netip.ParseAddr(raw); err == nil {
			addr = ip
		}
		if reject(addr) {
			continue
		}
		out = append(out, raw)
	}
	return out
}

func FilterPublishableIrohDirectAddrs(addrs []string) []string {
	return filterIrohDirectAddrs(addrs, isUnpublishableIrohDirectAddr)
}

// FilterDialableIrohDirectAddrs strips CGNAT, Fake-IP TUN, link-local,
// multicast, and unspecified hints while keeping loopback for local tests.
func FilterDialableIrohDirectAddrs(addrs []string) []string {
	return filterIrohDirectAddrs(addrs, isUndialableIrohDirectAddr)
}

func normalizeRelayHostKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(raw), "/"))
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	port := u.Port()
	path := strings.TrimRight(u.Path, "/")
	if port != "" {
		return strings.ToLower(u.Scheme) + "://" + host + ":" + port + path
	}
	return strings.ToLower(u.Scheme) + "://" + host + path
}

var (
	adaptiveIrohProxyCacheMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded TTL cache of probed relay proxy URLs
	adaptiveIrohProxyCache = map[string]adaptiveIrohProxyCacheEntry{}
	sysIrohProxyCache      sysIrohProxyCacheEntry
)

type adaptiveIrohProxyCacheEntry struct {
	proxyURL  string
	expiresAt time.Time
}

type sysIrohProxyCacheEntry struct {
	proxies   []string
	expiresAt time.Time
	loaded    bool
}

func InvalidateAdaptiveIrohProxyCache() {
	adaptiveIrohProxyCacheMu.Lock()
	clear(adaptiveIrohProxyCache)
	sysIrohProxyCache = sysIrohProxyCacheEntry{}
	adaptiveIrohProxyCacheMu.Unlock()
}

var defaultIrohRelayProbeTargets = []string{
	"https://aps1-1.relay.n0.iroh.link/",
	"https://usw1-1.relay.n0.iroh.link/",
	"https://use1-1.relay.n0.iroh.link/",
	"https://euc1-1.relay.n0.iroh.link/",
}

// irohProbeResult reports whether one route (direct or proxy) reached at least
// one Iroh relay target and the fastest observed round-trip latency.
type irohProbeResult struct {
	proxyURL string
	ok       bool
	rtt      time.Duration
}

// parseIrohRelayProbeTargets returns the HTTPS/HTTP relay endpoints to probe
// when racing direct vs proxy paths or running on-demand P2P diagnostics.
// When disableDefaultRelays is false, custom relay URLs are merged with the
// default global relays (matching irohp2p's RelayMap merge behavior) so a fast
// domestic relay wins direct probing without forcing traffic through a proxy.
func ParseIrohRelayProbeTargets(customRelayURL string, disableDefaultRelays bool) []string {
	var targets []string
	fields := strings.FieldsFunc(customRelayURL, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	seen := make(map[string]struct{}, irohMaxRelayProbeTargets)
	appendURL := func(raw string) {
		if len(targets) >= irohMaxRelayProbeTargets {
			return
		}
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u == nil || u.Host == "" {
			return
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "https" && scheme != "http" {
			return
		}
		key := normalizeRelayHostKey(u.String())
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		targets = append(targets, u.String())
	}
	for _, raw := range fields {
		appendURL(raw)
	}
	if !disableDefaultRelays {
		for _, def := range defaultIrohRelayProbeTargets {
			appendURL(def)
		}
	}
	return targets
}

// normalizeHTTPProxyURL validates and normalizes an HTTP(S) proxy URL compatible
// with iroh-relay's HTTP CONNECT dialer. Unsupported schemes (e.g. socks5) are skipped.
func normalizeHTTPProxyURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return ""
	}
	u.Scheme = scheme
	return u.String()
}

// discoverEnvIrohProxies inspects standard proxy environment variables for
// HTTP(S) proxy candidates.
func discoverEnvIrohProxies() []string {
	keys := []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"}
	out := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, k := range keys {
		norm := normalizeHTTPProxyURL(os.Getenv(k))
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func cachedSystemIrohProxies() []string {
	now := time.Now()
	adaptiveIrohProxyCacheMu.Lock()
	if sysIrohProxyCache.loaded && now.Before(sysIrohProxyCache.expiresAt) {
		cached := append([]string(nil), sysIrohProxyCache.proxies...)
		adaptiveIrohProxyCacheMu.Unlock()
		return cached
	}
	adaptiveIrohProxyCacheMu.Unlock()

	sysProxies := discoverSystemIrohProxies()
	adaptiveIrohProxyCacheMu.Lock()
	sysIrohProxyCache = sysIrohProxyCacheEntry{
		proxies:   append([]string(nil), sysProxies...),
		expiresAt: time.Now().Add(sysIrohProxyCacheTTL),
		loaded:    true,
	}
	adaptiveIrohProxyCacheMu.Unlock()
	return sysProxies
}

// discoverIrohProxyCandidates merges environment and OS system HTTP(S) proxy
// settings into a deduplicated candidate list.
func discoverIrohProxyCandidates() []string {
	envProxies := discoverEnvIrohProxies()
	sysProxies := cachedSystemIrohProxies()
	out := make([]string, 0, len(envProxies)+len(sysProxies))
	seen := make(map[string]struct{}, len(envProxies)+len(sysProxies))
	for _, list := range [][]string{envProxies, sysProxies} {
		for _, raw := range list {
			norm := normalizeHTTPProxyURL(raw)
			if norm == "" {
				continue
			}
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}

// resolveAdaptiveIrohProxy races direct access against any discovered local/env
// HTTP(S) proxy against the active Iroh relay targets, picking whichever route
// is reachable and fastest. Returns "" to use direct access.
func ResolveAdaptiveIrohProxy(ctx context.Context, customRelayURL string, disableDefaultRelays bool) string {
	targets := ParseIrohRelayProbeTargets(customRelayURL, disableDefaultRelays)
	if len(targets) == 0 {
		return ""
	}
	// Avoid hitting public n0 relays during offline unit tests.
	if flag.Lookup("test.v") != nil && strings.TrimSpace(customRelayURL) == "" {
		return ""
	}
	envProxies := discoverEnvIrohProxies()
	cacheKey := strings.Join(targets, "|") + "::" + strings.Join(envProxies, "|")
	now := time.Now()
	adaptiveIrohProxyCacheMu.Lock()
	if entry, ok := adaptiveIrohProxyCache[cacheKey]; ok && now.Before(entry.expiresAt) {
		adaptiveIrohProxyCacheMu.Unlock()
		return entry.proxyURL
	}
	adaptiveIrohProxyCacheMu.Unlock()

	candidates := discoverIrohProxyCandidates()
	chosen := ""
	if len(candidates) > 0 {
		chosen = selectFastestIrohProxy(ctx, targets, candidates, nil)
	}
	adaptiveIrohProxyCacheMu.Lock()
	adaptiveIrohProxyCache[cacheKey] = adaptiveIrohProxyCacheEntry{
		proxyURL:  chosen,
		expiresAt: time.Now().Add(irohProxyCacheTTL),
	}
	adaptiveIrohProxyCacheMu.Unlock()
	return chosen
}

// selectFastestIrohProxy probes direct access ("") and each candidate proxy in
// parallel and chooses whichever path is reachable and fastest (preferring direct
// on ties within irohDirectTieBreakBias to avoid an unnecessary proxy hop).
func selectFastestIrohProxy(ctx context.Context, targets []string, proxyCandidates []string, probeFn func(context.Context, []string, string) (time.Duration, bool)) string {
	if len(targets) == 0 || len(proxyCandidates) == 0 {
		return ""
	}
	if probeFn == nil {
		probeFn = func(pctx context.Context, urls []string, proxyURL string) (time.Duration, bool) {
			return probeIrohRelayPath(pctx, urls, proxyURL, nil)
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, irohProxyProbeTimeout)
	defer cancel()

	// Candidate list: index 0 is always direct (""), followed by unique proxies.
	routes := make([]string, 0, 1+len(proxyCandidates))
	routes = append(routes, "")
	seen := map[string]struct{}{"": {}}
	for _, p := range proxyCandidates {
		norm := normalizeHTTPProxyURL(p)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		routes = append(routes, norm)
	}
	if len(routes) <= 1 {
		return ""
	}

	results := make([]irohProbeResult, len(routes))
	type indexedRes struct {
		idx int
		res irohProbeResult
	}
	resCh := make(chan indexedRes, len(routes))
	var wg sync.WaitGroup
	for i, route := range routes {
		wg.Add(1)
		go func(idx int, proxyURL string) {
			defer wg.Done()
			rtt, ok := probeFn(probeCtx, targets, proxyURL)
			resCh <- indexedRes{
				idx: idx,
				res: irohProbeResult{
					proxyURL: proxyURL,
					ok:       ok,
					rtt:      rtt,
				},
			}
		}(i, route)
	}
	go func() {
		wg.Wait()
		close(resCh)
	}()

	// Early-cut race timer: once ANY route succeeds in `firstRTT`, another route
	// taking more than `max(firstRTT+100ms, 250ms)` cannot meaningfully beat it,
	// so cut off hung/dead proxies rapidly instead of blocking startup for 2.5s.
	var cutTimer *time.Timer
	var cutCh <-chan time.Time
	received := 0
	for received < len(routes) {
		select {
		case item, ok := <-resCh:
			if !ok {
				received = len(routes)
				break
			}
			results[item.idx] = item.res
			received++
			if item.res.ok && cutTimer == nil && received < len(routes) {
				grace := item.res.rtt + 100*time.Millisecond
				if grace < 250*time.Millisecond {
					grace = 250 * time.Millisecond
				}
				cutTimer = time.NewTimer(grace)
				cutCh = cutTimer.C
			}
		case <-cutCh:
			cancel()
			received = len(routes)
		}
	}
	if cutTimer != nil {
		cutTimer.Stop()
	}
	cancel()

	directRes := results[0]
	var bestProxy string
	var bestProxyRTT time.Duration
	for _, res := range results[1:] {
		if !res.ok {
			continue
		}
		if bestProxy == "" || res.rtt < bestProxyRTT {
			bestProxy = res.proxyURL
			bestProxyRTT = res.rtt
		}
	}

	if !directRes.ok {
		return bestProxy
	}
	if bestProxy == "" {
		return ""
	}
	if bestProxyRTT+irohDirectTieBreakBias < directRes.rtt {
		return bestProxy
	}
	return ""
}

// probeIrohRelayPath races HEAD probes to all relay targets over either direct
// (proxyURL == "") or the given HTTP(S) proxy, returning the fastest successful
// RTT as soon as the first relay responds cleanly (< 500).
func probeIrohRelayPath(ctx context.Context, targets []string, proxyURL string, tlsCfg *tls.Config) (time.Duration, bool) {
	if len(targets) == 0 {
		return 0, false
	}
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   1800 * time.Millisecond,
			KeepAlive: -1,
		}).DialContext,
		TLSHandshakeTimeout:   1800 * time.Millisecond,
		ResponseHeaderTimeout: 2000 * time.Millisecond,
		DisableKeepAlives:     true,
		TLSClientConfig:       tlsCfg,
	}
	if proxyURL != "" {
		pu, err := url.Parse(proxyURL)
		if err != nil {
			return 0, false
		}
		tr.Proxy = http.ProxyURL(pu)
	} else {
		// Explicitly bypass environment proxies when probing the direct route.
		tr.Proxy = nil
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	raceCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type singleResult struct {
		rtt time.Duration
		ok  bool
	}
	ch := make(chan singleResult, len(targets))
	for _, target := range targets {
		go func(u string) {
			start := time.Now()
			cleanURL, authToken := splitRelayAuthToken(u)
			probeURL := strings.TrimRight(cleanURL, "/") + "/ping"
			req, err := http.NewRequestWithContext(raceCtx, http.MethodHead, probeURL, nil)
			if err != nil {
				ch <- singleResult{}
				return
			}
			if authToken != "" {
				req.Header.Set("Authorization", "Bearer "+authToken)
			}
			resp, err := client.Do(req)
			if err != nil {
				ch <- singleResult{}
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 100 && resp.StatusCode < 500 {
				ch <- singleResult{rtt: time.Since(start), ok: true}
				return
			}
			ch <- singleResult{}
		}(target)
	}

	for range targets {
		res := <-ch
		if res.ok {
			cancel()
			return res.rtt, true
		}
	}
	return 0, false
}

// probeIrohRelaysDetailed probes every target relay concurrently (on-demand only)
// to report per-relay HTTPS latency, resolved IP, and whether DNS returned a
// Fake-IP (198.18.0.0/15) address.
func ProbeIrohRelaysDetailed(ctx context.Context, targets []string, proxyURL string, tlsCfg *tls.Config) []p2p.RelayProbeResult {
	if len(targets) == 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, irohProxyProbeTimeout)
	defer cancel()

	out := make([]p2p.RelayProbeResult, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func(idx int, rawURL string) {
			defer wg.Done()
			cleanURL, authToken := splitRelayAuthToken(rawURL)
			res := p2p.RelayProbeResult{URL: cleanURL}
			var resolvedIP string
			dialer := &net.Dialer{
				Timeout:   1800 * time.Millisecond,
				KeepAlive: -1,
			}
			tr := &http.Transport{
				DialContext: func(dCtx context.Context, network, addr string) (net.Conn, error) {
					conn, err := dialer.DialContext(dCtx, network, addr)
					if err == nil && conn != nil && conn.RemoteAddr() != nil {
						if host, _, splitErr := net.SplitHostPort(conn.RemoteAddr().String()); splitErr == nil {
							resolvedIP = host
						}
					}
					return conn, err
				},
				TLSHandshakeTimeout:   1800 * time.Millisecond,
				ResponseHeaderTimeout: 2000 * time.Millisecond,
				DisableKeepAlives:     true,
				TLSClientConfig:       tlsCfg,
			}
			if proxyURL != "" {
				if pu, err := url.Parse(proxyURL); err == nil {
					tr.Proxy = http.ProxyURL(pu)
				}
			} else {
				tr.Proxy = nil
			}
			defer tr.CloseIdleConnections()

			// Also inspect system DNS directly when not using an explicit HTTP proxy
			// so Fake-IP (198.18.x.x) resolution is captured even if TLS fails.
			if proxyURL == "" {
				if u, err := url.Parse(rawURL); err == nil && u.Hostname() != "" {
					dnsCtx, dnsCancel := context.WithTimeout(probeCtx, 400*time.Millisecond)
					if ips, lErr := net.DefaultResolver.LookupIP(dnsCtx, "ip4", u.Hostname()); lErr == nil && len(ips) > 0 {
						resolvedIP = ips[0].String()
					}
					dnsCancel()
				}
			}

			client := &http.Client{
				Transport: tr,
				CheckRedirect: func(*http.Request, []*http.Request) error {
					return http.ErrUseLastResponse
				},
			}
			probeURL := strings.TrimRight(cleanURL, "/") + "/ping"
			start := time.Now()
			req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, probeURL, nil)
			if err != nil {
				res.Error = err.Error()
				out[idx] = res
				return
			}
			if authToken != "" {
				req.Header.Set("Authorization", "Bearer "+authToken)
			}
			resp, err := client.Do(req)
			rtt := time.Since(start)
			if resolvedIP != "" {
				res.ResolvedIP = resolvedIP
				if ip, pErr := netip.ParseAddr(resolvedIP); pErr == nil && isFakeIPAddress(ip) {
					res.FakeIP = true
				}
			}
			if err != nil {
				res.Error = err.Error()
				out[idx] = res
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode >= 100 && resp.StatusCode < 500 {
				res.Reachable = true
				res.RTTMs = max(rtt.Milliseconds(), 1)
			} else {
				res.Error = http.StatusText(resp.StatusCode)
			}
			out[idx] = res
		}(i, target)
	}
	wg.Wait()
	return out
}

func BuildP2PProbeWarningsInternal(relayConnected, hasPublicAddr, fakeIPTUN bool, activeRelayURL string, probes []p2p.RelayProbeResult) []string {
	var warnings []string
	if !relayConnected {
		warnings = append(warnings, p2p.WarnRelayDisconnected)
	}
	if !hasPublicAddr {
		if fakeIPTUN {
			warnings = append(warnings, p2p.WarnFakeIPTUNBlockingQAD)
		} else {
			warnings = append(warnings, p2p.WarnNoPublicUDPAddr)
		}
	}
	if activeRelayURL != "" && len(probes) > 0 {
		activeKey := normalizeRelayHostKey(activeRelayURL)
		for _, pr := range probes {
			if normalizeRelayHostKey(pr.URL) == activeKey && pr.Reachable && pr.RTTMs >= irohHighRelayLatencyMs {
				warnings = append(warnings, p2p.WarnHighRelayLatency)
				break
			}
		}
	}
	return warnings
}

// ProbeIrohRelays runs an on-demand concurrent latency and DNS Fake-IP probe
// across configured custom relays merged with default global relays.
func ProbeIrohRelays(ctx context.Context, customRelayURL string, disableDefaultRelays bool, proxyURL string) []p2p.RelayProbeResult {
	targets := ParseIrohRelayProbeTargets(customRelayURL, disableDefaultRelays)
	return ProbeIrohRelaysDetailed(ctx, targets, proxyURL, nil)
}

// BuildP2PProbeWarnings returns structured diagnostic warning codes from live
// endpoint and relay probe measurements.
func BuildP2PProbeWarnings(relayConnected, hasPublicAddr, fakeIPTUN bool, activeRelayURL string, probes []p2p.RelayProbeResult) []string {
	return BuildP2PProbeWarningsInternal(relayConnected, hasPublicAddr, fakeIPTUN, activeRelayURL, probes)
}
