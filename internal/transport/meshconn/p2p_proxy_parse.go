package meshconn

import "strings"

// parseWindowsProxyServer parses Windows Internet Settings `ProxyServer` strings
// (`host:port` or `http=host:port;https=host:port`), prioritizing HTTPS then HTTP.
func parseWindowsProxyServer(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if !strings.Contains(trimmed, "=") {
		if norm := normalizeHTTPProxyURL(trimmed); norm != "" {
			return []string{norm}
		}
		return nil
	}
	var httpsAddr, httpAddr string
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
		case "https":
			if httpsAddr == "" {
				httpsAddr = addr
			}
		case "http":
			if httpAddr == "" {
				httpAddr = addr
			}
		}
	}
	var out []string
	seen := make(map[string]struct{}, 2)
	for _, rawAddr := range []string{httpsAddr, httpAddr} {
		norm := normalizeHTTPProxyURL(rawAddr)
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
