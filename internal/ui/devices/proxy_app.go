//go:build !ios && !android

package devices

import (
	"strings"

	ps "github.com/mitchellh/go-ps"
)

// proxyApps are proxy apps that hand out fake addresses, most specific
// first: a process name matches when it equals one of names or contains one
// of parts.
var proxyApps = []struct {
	app   string
	names []string
	parts []string
}{
	{app: "ClashX", parts: []string{"clashx"}},
	{app: "Clash Verge", parts: []string{"clash verge", "clash-verge", "verge-mihomo"}},
	{app: "FlClash", parts: []string{"flclash"}},
	{app: "Clash for Windows", parts: []string{"clash for windows"}},
	{app: "Mihomo", names: []string{"mihomo"}},
	{app: "Clash", names: []string{"clash", "clash-meta"}},
	{app: "Stash", names: []string{"stash"}},
	{app: "Surge", names: []string{"surge"}, parts: []string{"surge-mac"}},
	{app: "Shadowrocket", parts: []string{"shadowrocket"}},
	{app: "Quantumult X", parts: []string{"quantumult"}},
	{app: "sing-box", parts: []string{"sing-box"}},
	{app: "Hiddify", parts: []string{"hiddify"}},
	{app: "V2RayN", parts: []string{"v2rayn"}},
	{app: "V2RayU", parts: []string{"v2rayu"}},
}

// detectProxyApp names the proxy app running on this computer, or returns
// "" when there is none it knows.
func detectProxyApp() string {
	procs, err := ps.Processes()
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(procs))
	for _, p := range procs {
		names = append(names, strings.TrimSuffix(strings.ToLower(p.Executable()), ".exe"))
	}
	return matchProxyApp(names)
}

func matchProxyApp(processes []string) string {
	for _, a := range proxyApps {
		for _, proc := range processes {
			for _, n := range a.names {
				if proc == n {
					return a.app
				}
			}
			for _, part := range a.parts {
				if strings.Contains(proc, part) {
					return a.app
				}
			}
		}
	}
	return ""
}
