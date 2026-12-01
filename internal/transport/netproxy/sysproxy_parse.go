package netproxy

import (
	"net"
	"strconv"
	"strings"
)

// parseMacOSScutilProxyOutput extracts enabled HTTP, HTTPS, SOCKS proxy URLs,
// ExceptionsList entries, and ExcludeSimpleHostnames from `scutil --proxy`.
func parseMacOSScutilProxyOutput(raw string) systemProxySnapshot {
	kv := make(map[string]string, 16)
	var exceptions []string
	inExceptions := false

	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if inExceptions {
			if trimmed == "}" {
				inExceptions = false
				continue
			}
			if idx := strings.IndexByte(trimmed, ':'); idx > 0 {
				if val := strings.TrimSpace(trimmed[idx+1:]); val != "" {
					exceptions = append(exceptions, val)
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "ExceptionsList") && strings.Contains(trimmed, "{") {
			inExceptions = true
			continue
		}
		idx := strings.IndexByte(trimmed, ':')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(trimmed[:idx])
		v := strings.TrimSpace(trimmed[idx+1:])
		if k != "" && v != "" {
			kv[k] = v
		}
	}

	buildURL := func(enableKey, hostKey, portKey, scheme string) string {
		if kv[enableKey] != "1" {
			return ""
		}
		host := strings.TrimSpace(kv[hostKey])
		port := strings.TrimSpace(kv[portKey])
		if host == "" || port == "" {
			return ""
		}
		pnum, err := strconv.Atoi(port)
		if err != nil || pnum <= 0 || pnum > 65535 {
			return ""
		}
		return normalizeProxyURL(scheme+"://"+net.JoinHostPort(host, strconv.Itoa(pnum)), scheme)
	}

	return systemProxySnapshot{
		httpURL:                buildURL("HTTPEnable", "HTTPProxy", "HTTPPort", "http"),
		httpsURL:               buildURL("HTTPSEnable", "HTTPSProxy", "HTTPSPort", "http"),
		socksURL:               buildURL("SOCKSEnable", "SOCKSProxy", "SOCKSPort", "socks5"),
		exceptions:             exceptions,
		excludeSimpleHostnames: kv["ExcludeSimpleHostnames"] == "1",
	}
}

// parseWindowsProxySettings extracts HTTP, HTTPS, SOCKS proxies and bypass list
// from Windows Internet Settings `ProxyServer` and `ProxyOverride` values.
func parseWindowsProxySettings(serverRaw, overrideRaw string) systemProxySnapshot {
	var snap systemProxySnapshot
	snap.exceptions = splitBypassList(overrideRaw)

	trimmed := strings.TrimSpace(serverRaw)
	if trimmed == "" {
		return snap
	}
	if !strings.Contains(trimmed, "=") {
		norm := normalizeProxyURL(trimmed, "http")
		if isHTTPProxyScheme(norm) {
			snap.httpURL = norm
			snap.httpsURL = norm
		} else if norm != "" {
			snap.socksURL = norm
		}
		return snap
	}

	for _, part := range strings.Split(trimmed, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		scheme := strings.ToLower(strings.TrimSpace(part[:eq]))
		addr := strings.TrimSpace(part[eq+1:])
		if addr == "" {
			continue
		}
		switch scheme {
		case "http":
			if snap.httpURL == "" {
				snap.httpURL = normalizeProxyURL(addr, "http")
			}
		case "https":
			if snap.httpsURL == "" {
				snap.httpsURL = normalizeProxyURL(addr, "http")
			}
		case "socks", "socks5":
			if snap.socksURL == "" {
				snap.socksURL = normalizeProxyURL(addr, "socks5")
			}
		}
	}
	return snap
}
