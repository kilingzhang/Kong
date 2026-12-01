package netproxy

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

const sysProxyCacheTTL = 15 * time.Second

type systemProxySnapshot struct {
	httpURL                string
	httpsURL               string
	socksURL               string
	exceptions             []string
	excludeSimpleHostnames bool
}

func (s systemProxySnapshot) hasAny() bool {
	return s.httpURL != "" || s.httpsURL != "" || s.socksURL != ""
}

func (s systemProxySnapshot) primaryURL() string {
	for _, candidate := range []string{s.httpsURL, s.httpURL, s.socksURL} {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

type proxyManagerState struct {
	mu           sync.RWMutex
	cfg          kongproto.NodeProxyConfig
	sysCache     systemProxySnapshot
	sysExpiresAt time.Time
	sysLoaded    bool
}

var globalProxy = &proxyManagerState{
	cfg: kongproto.NodeProxyConfig{Mode: kongproto.ProxyModeSystem},
}

// InstallDefaultTransport configures Go's http.DefaultTransport to use Kong's
// process-wide dynamic proxy resolver. Safe to call multiple times.
func InstallDefaultTransport() {
	if tr, ok := http.DefaultTransport.(*http.Transport); ok && tr != nil {
		tr.Proxy = proxyFunc
	}
}

// NewOutboundTransport returns a cloned outbound http.Transport backed by Kong's
// dynamic proxy resolver with bounded connection/header timeouts suitable for
// long-running downloads controlled by request contexts.
func NewOutboundTransport() *http.Transport {
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.Proxy = proxyFunc
	tr.DialContext = (&net.Dialer{
		Timeout:   20 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = 30 * time.Second
	return tr
}

// CurrentConfig returns the active normalized proxy configuration.
func CurrentConfig() kongproto.NodeProxyConfig {
	globalProxy.mu.RLock()
	cfg := globalProxy.cfg
	globalProxy.mu.RUnlock()
	return normalizeConfig(cfg)
}

// ApplyConfig updates the process-wide proxy configuration immediately,
// clears cached OS proxy discovery, and drops idle HTTP connections when changed.
func ApplyConfig(cfg kongproto.NodeProxyConfig) {
	next := normalizeConfig(cfg)
	globalProxy.mu.Lock()
	changed := globalProxy.cfg != next
	globalProxy.cfg = next
	globalProxy.sysLoaded = false
	globalProxy.sysExpiresAt = time.Time{}
	globalProxy.mu.Unlock()
	if changed {
		if tr, ok := http.DefaultTransport.(*http.Transport); ok && tr != nil {
			tr.CloseIdleConnections()
		}
	}
}

// InvalidateSystemCache forces the next proxy lookup to re-read OS proxy settings.
func InvalidateSystemCache() {
	globalProxy.mu.Lock()
	globalProxy.sysLoaded = false
	globalProxy.sysExpiresAt = time.Time{}
	globalProxy.mu.Unlock()
}

func normalizeConfig(cfg kongproto.NodeProxyConfig) kongproto.NodeProxyConfig {
	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case kongproto.ProxyModeOff:
		cfg.Mode = kongproto.ProxyModeOff
	case kongproto.ProxyModeManual:
		cfg.Mode = kongproto.ProxyModeManual
	default:
		cfg.Mode = kongproto.ProxyModeSystem
	}
	cfg.URL = strings.TrimSpace(cfg.URL)
	cfg.NoProxy = strings.TrimSpace(cfg.NoProxy)
	return cfg
}

// ValidateManualURL validates and normalizes a user-supplied manual proxy URL.
// Bare host:port values default to the http:// scheme.
func ValidateManualURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil {
		return "", errors.New("invalid proxy URL")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", errors.New("proxy URL must use http, https, or socks5")
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return "", errors.New("proxy URL is missing a host")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n <= 0 || n > 65535 {
			return "", errors.New("proxy URL has an invalid port")
		}
	}
	u.Scheme = scheme
	u.Path = ""
	u.RawQuery = ""
	u.Fragment = ""
	return u.String(), nil
}

func normalizeProxyURL(raw, defaultScheme string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, "://") {
		if defaultScheme == "" {
			defaultScheme = "http"
		}
		trimmed = defaultScheme + "://" + trimmed
	}
	norm, err := ValidateManualURL(trimmed)
	if err != nil {
		return ""
	}
	return norm
}

func redactProxyURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return ""
	}
	u.User = nil
	return u.String()
}

func cachedSystemProxy() systemProxySnapshot {
	now := time.Now()
	globalProxy.mu.RLock()
	if globalProxy.sysLoaded && now.Before(globalProxy.sysExpiresAt) {
		snap := globalProxy.sysCache
		globalProxy.mu.RUnlock()
		return snap
	}
	globalProxy.mu.RUnlock()

	snap := discoverSystemProxy()
	globalProxy.mu.Lock()
	globalProxy.sysCache = snap
	globalProxy.sysExpiresAt = time.Now().Add(sysProxyCacheTTL)
	globalProxy.sysLoaded = true
	globalProxy.mu.Unlock()
	return snap
}

func proxyFunc(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	return resolveRequestProxy(req, CurrentConfig(), cachedSystemProxy(), http.ProxyFromEnvironment)
}

func resolveRequestProxy(
	req *http.Request,
	cfg kongproto.NodeProxyConfig,
	sys systemProxySnapshot,
	envProxy func(*http.Request) (*url.URL, error),
) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}
	host := req.URL.Hostname()
	if isAlwaysBypassedHost(host) {
		return nil, nil
	}
	switch cfg.Mode {
	case kongproto.ProxyModeOff:
		return nil, nil
	case kongproto.ProxyModeManual:
		if cfg.URL == "" {
			return nil, nil
		}
		if matchesBypassList(host, splitBypassList(cfg.NoProxy), false) {
			return nil, nil
		}
		norm, err := ValidateManualURL(cfg.URL)
		if err != nil || norm == "" {
			return nil, nil
		}
		return url.Parse(norm)
	default: // ProxyModeSystem
		if sys.hasAny() {
			if matchesBypassList(host, sys.exceptions, sys.excludeSimpleHostnames) {
				return nil, nil
			}
			chosen := pickSystemProxyForScheme(sys, req.URL.Scheme)
			if chosen == "" {
				return nil, nil
			}
			return url.Parse(chosen)
		}
		if envProxy != nil {
			return envProxy(req)
		}
		return nil, nil
	}
}

func pickSystemProxyForScheme(sys systemProxySnapshot, scheme string) string {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case "https":
		for _, cand := range []string{sys.httpsURL, sys.httpURL, sys.socksURL} {
			if cand != "" {
				return cand
			}
		}
	default:
		for _, cand := range []string{sys.httpURL, sys.httpsURL, sys.socksURL} {
			if cand != "" {
				return cand
			}
		}
	}
	return ""
}

// EffectiveStatus reports the live resolved outbound proxy state on this host.
func EffectiveStatus() kongproto.ProxyStatus {
	return computeEffectiveStatus(CurrentConfig(), cachedSystemProxy(), os.Getenv)
}

func computeEffectiveStatus(cfg kongproto.NodeProxyConfig, sys systemProxySnapshot, getenv func(string) string) kongproto.ProxyStatus {
	st := kongproto.ProxyStatus{Mode: cfg.Mode}
	switch cfg.Mode {
	case kongproto.ProxyModeOff:
		st.Source = "off"
		return st
	case kongproto.ProxyModeManual:
		if cfg.URL == "" {
			st.Source = "none"
			return st
		}
		norm, err := ValidateManualURL(cfg.URL)
		if err != nil {
			st.Source = "manual"
			st.Error = err.Error()
			return st
		}
		st.Active = true
		st.Source = "manual"
		st.ProxyURL = redactProxyURL(norm)
		return st
	default:
		if primary := sys.primaryURL(); primary != "" {
			st.Active = true
			st.Source = "system"
			st.ProxyURL = redactProxyURL(primary)
			return st
		}
		if envURL := firstEnvProxy(getenv); envURL != "" {
			st.Active = true
			st.Source = "env"
			st.ProxyURL = redactProxyURL(envURL)
			return st
		}
		st.Source = "none"
		return st
	}
}

func firstEnvProxy(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		if norm := normalizeProxyURL(getenv(key), "http"); norm != "" {
			return norm
		}
	}
	return ""
}

// ActiveHTTPProxyCandidates returns deduplicated HTTP(S) proxy URLs allowed by
// the current global proxy policy for HTTP CONNECT dialers such as Iroh relays.
func ActiveHTTPProxyCandidates() []string {
	return resolveHTTPProxyCandidates(CurrentConfig(), cachedSystemProxy(), os.Getenv)
}

func resolveHTTPProxyCandidates(cfg kongproto.NodeProxyConfig, sys systemProxySnapshot, getenv func(string) string) []string {
	var raw []string
	switch cfg.Mode {
	case kongproto.ProxyModeOff:
		return nil
	case kongproto.ProxyModeManual:
		if norm, err := ValidateManualURL(cfg.URL); err == nil && isHTTPProxyScheme(norm) {
			return []string{norm}
		}
		return nil
	default:
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
			if getenv != nil {
				if norm := normalizeProxyURL(getenv(k), "http"); isHTTPProxyScheme(norm) {
					raw = append(raw, norm)
				}
			}
		}
		for _, candidate := range []string{sys.httpsURL, sys.httpURL} {
			if isHTTPProxyScheme(candidate) {
				raw = append(raw, candidate)
			}
		}
	}
	var out []string
	for _, candidate := range raw {
		if !slices.Contains(out, candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

func isHTTPProxyScheme(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

var proxyEnvKeys = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
	"NO_PROXY", "no_proxy",
}

// ApplySubprocessEnv aligns child process proxy environment variables
// (HTTP_PROXY, HTTPS_PROXY, ALL_PROXY, NO_PROXY) with Kong's active proxy policy.
func ApplySubprocessEnv(env []string) []string {
	return applySubprocessEnvWith(env, CurrentConfig(), cachedSystemProxy())
}

func applySubprocessEnvWith(env []string, cfg kongproto.NodeProxyConfig, sys systemProxySnapshot) []string {
	switch cfg.Mode {
	case kongproto.ProxyModeOff:
		return stripProxyEnv(env)
	case kongproto.ProxyModeManual:
		norm, err := ValidateManualURL(cfg.URL)
		if err != nil || norm == "" {
			return stripProxyEnv(env)
		}
		out := stripProxyEnv(env)
		noProxy := buildSubprocessNoProxy(splitBypassList(cfg.NoProxy))
		if isHTTPProxyScheme(norm) {
			out = setEnvPair(out, "HTTP_PROXY", norm)
			out = setEnvPair(out, "HTTPS_PROXY", norm)
			out = setEnvPair(out, "http_proxy", norm)
			out = setEnvPair(out, "https_proxy", norm)
		} else {
			out = setEnvPair(out, "ALL_PROXY", norm)
			out = setEnvPair(out, "all_proxy", norm)
		}
		out = setEnvPair(out, "NO_PROXY", noProxy)
		out = setEnvPair(out, "no_proxy", noProxy)
		return out
	default: // ProxyModeSystem
		if !sys.hasAny() {
			return env
		}
		out := stripProxyEnv(env)
		httpVal := sys.httpURL
		if httpVal == "" {
			httpVal = sys.httpsURL
		}
		httpsVal := sys.httpsURL
		if httpsVal == "" {
			httpsVal = sys.httpURL
		}
		if httpVal != "" {
			out = setEnvPair(out, "HTTP_PROXY", httpVal)
			out = setEnvPair(out, "http_proxy", httpVal)
		}
		if httpsVal != "" {
			out = setEnvPair(out, "HTTPS_PROXY", httpsVal)
			out = setEnvPair(out, "https_proxy", httpsVal)
		}
		if sys.socksURL != "" {
			out = setEnvPair(out, "ALL_PROXY", sys.socksURL)
			out = setEnvPair(out, "all_proxy", sys.socksURL)
		}
		noProxy := buildSubprocessNoProxy(sys.exceptions)
		out = setEnvPair(out, "NO_PROXY", noProxy)
		out = setEnvPair(out, "no_proxy", noProxy)
		return out
	}
}

func stripProxyEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if ok && slices.Contains(proxyEnvKeys, key) {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func setEnvPair(env []string, key, value string) []string {
	prefix := key + "="
	for i, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}

var defaultBypassTokens = []string{
	"localhost",
	"127.0.0.1",
	"::1",
	".local",
	".ts.net",
	"10.0.0.0/8",
	"100.64.0.0/10",
	"169.254.0.0/16",
	"172.16.0.0/12",
	"192.168.0.0/16",
}

func buildSubprocessNoProxy(extra []string) string {
	out := make([]string, 0, len(defaultBypassTokens)+len(extra))
	for _, token := range defaultBypassTokens {
		out = append(out, token)
	}
	for _, raw := range extra {
		token := strings.TrimSpace(raw)
		if token == "" || token == "<local>" {
			continue
		}
		token = strings.TrimPrefix(token, "*")
		if token != "" && !slices.Contains(out, token) {
			out = append(out, token)
		}
	}
	return strings.Join(out, ",")
}

var tailscaleCGNATPrefix = netip.MustParsePrefix("100.64.0.0/10")

func isAlwaysBypassedHost(rawHost string) bool {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return true
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".ts.net") {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		return addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
			addr.IsPrivate() || tailscaleCGNATPrefix.Contains(addr)
	}
	return false
}

func splitBypassList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func matchesBypassList(rawHost string, list []string, excludeSimple bool) bool {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	isIP := err == nil
	if isIP {
		addr = addr.Unmap()
	}
	if excludeSimple && !isIP && !strings.Contains(host, ".") {
		return true
	}
	for _, rawRule := range list {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if rule == "<local>" {
			if !isIP && !strings.Contains(host, ".") {
				return true
			}
			continue
		}
		if strings.Contains(rule, "/") {
			if isIP {
				if pfx, err := netip.ParsePrefix(rule); err == nil && pfx.Contains(addr) {
					return true
				}
			}
			continue
		}
		if rHost, _, err := net.SplitHostPort(rule); err == nil && rHost != "" {
			rule = rHost
		}
		rule = strings.TrimSuffix(rule, ".")
		if strings.HasPrefix(rule, "*.") {
			suffix := rule[1:] // ".example.com"
			if strings.HasSuffix(host, suffix) || host == rule[2:] {
				return true
			}
			continue
		}
		if strings.HasPrefix(rule, ".") {
			if strings.HasSuffix(host, rule) || host == rule[1:] {
				return true
			}
			continue
		}
		if host == rule {
			return true
		}
	}
	return false
}
