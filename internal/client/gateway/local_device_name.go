package gateway

import (
	"context"
	"strings"
	"time"
)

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
