package gateway

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"
)

// HostName is the name this computer has in the network, without ".local" and
// empty if it has none, asked for once: what the window shows asks for it with
// every change, and the system takes its time to tell.
var HostName = sync.OnceValue(func() string {
	name, _ := os.Hostname()
	return strings.TrimSuffix(strings.TrimSpace(name), ".local")
})

// localSystemDeviceName returns the operating system's user-facing device
// name (for example the macOS computer name), cached because some lookup
// backends cross the Apple Cloud service boundary.
func (g *Manager) localSystemDeviceName() string {
	if g == nil || g.host == nil {
		return ""
	}
	g.localNameMu.Lock()
	if g.localName != "" {
		name := g.localName
		g.localNameMu.Unlock()
		return name
	}
	if !g.localNameCheckedAt.IsZero() && time.Since(g.localNameCheckedAt) < 5*time.Second {
		g.localNameMu.Unlock()
		return ""
	}
	g.localNameCheckedAt = time.Now()
	g.localNameMu.Unlock()

	lookup := g.host.SystemDeviceNameLookup()
	if lookup == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	name := strings.TrimSpace(lookup(ctx))
	if name == "" || IsGenericClientLabel(name) {
		return ""
	}
	g.localNameMu.Lock()
	g.localName = name
	g.localNameMu.Unlock()
	return name
}
