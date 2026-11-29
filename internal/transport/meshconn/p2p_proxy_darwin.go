//go:build darwin && !ios

package meshconn

import (
	"context"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// discoverSystemIrohProxies reads macOS SCDynamicStore system HTTP(S) proxy
// settings once on Iroh endpoint startup or network handoff so GUI launches
// without shell HTTP_PROXY env vars can still race direct vs system proxy.
func discoverSystemIrohProxies() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	return parseMacOSScutilProxyOutput(string(out))
}

// parseMacOSScutilProxyOutput extracts enabled HTTPS and HTTP proxy URLs from
// `scutil --proxy` output.
func parseMacOSScutilProxyOutput(raw string) []string {
	kv := make(map[string]string, 16)
	for _, line := range strings.Split(raw, "\n") {
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if k != "" && v != "" {
			kv[k] = v
		}
	}

	var out []string
	seen := make(map[string]struct{}, 2)
	add := func(enableKey, hostKey, portKey string) {
		if kv[enableKey] != "1" {
			return
		}
		host := strings.TrimSpace(kv[hostKey])
		port := strings.TrimSpace(kv[portKey])
		if host == "" || port == "" {
			return
		}
		pnum, err := strconv.Atoi(port)
		if err != nil || pnum <= 0 || pnum > 65535 {
			return
		}
		u := normalizeHTTPProxyURL("http://" + net.JoinHostPort(host, strconv.Itoa(pnum)))
		if u == "" {
			return
		}
		if _, dup := seen[u]; dup {
			return
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}

	add("HTTPSEnable", "HTTPSProxy", "HTTPSPort")
	add("HTTPEnable", "HTTPProxy", "HTTPPort")
	return out
}
