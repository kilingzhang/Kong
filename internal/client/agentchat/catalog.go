// Active spec: docs/specs/scheduling-and-sessions.md
// Package agentchat provides the headless L3-Client conversation port and
// declarative provider capability catalog consumed by the pure UI layer.
package agentchat

import (
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

const localServerID = "local"

// ProviderEntry stores the latest unified provider snapshot observed on a server node.
type ProviderEntry struct {
	Snapshot  agentproto.ProviderStatusSnapshot
	UpdatedAt time.Time
}

// ProviderCatalog caches per-(serverID, engine) provider snapshots, model options,
// and declarative runtime capabilities in memory for pure UI rendering.
type ProviderCatalog struct {
	mu      sync.RWMutex
	entries map[string]map[string]ProviderEntry
}

// NormalizeServerID canonicalizes empty and `"self"` server identifiers to `"local"`.
func NormalizeServerID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, localServerID) || strings.EqualFold(s, "self") {
		return localServerID
	}
	return s
}

// ApplyStatusSnapshot records snap under (serverID, normalized(snap.Driver)).
func (c *ProviderCatalog) ApplyStatusSnapshot(serverID string, snap agentproto.ProviderStatusSnapshot) {
	if c == nil || strings.TrimSpace(snap.Driver) == "" {
		return
	}
	sid := NormalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(snap.Driver)
	cp := snap
	cp.Driver = eng
	cp.Models = agentproto.CloneModelOptions(snap.Models)
	cp.SlashCommands = slices.Clone(snap.SlashCommands)
	cp.SupportedRuntimeModes = slices.Clone(snap.SupportedRuntimeModes)

	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]map[string]ProviderEntry)
	}
	byEngine := c.entries[sid]
	if byEngine == nil {
		byEngine = make(map[string]ProviderEntry)
		c.entries[sid] = byEngine
	}
	byEngine[eng] = ProviderEntry{
		Snapshot:  cp,
		UpdatedAt: time.Now(),
	}
	c.mu.Unlock()
}

// Snapshot returns the recorded ProviderStatusSnapshot for (serverID, engine), if any.
func (c *ProviderCatalog) Snapshot(serverID, engine string) (agentproto.ProviderStatusSnapshot, bool) {
	if c == nil {
		return agentproto.ProviderStatusSnapshot{}, false
	}
	sid := NormalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	c.mu.RLock()
	entry, ok := c.entries[sid][eng]
	c.mu.RUnlock()
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, false
	}
	out := entry.Snapshot
	out.Models = agentproto.CloneModelOptions(entry.Snapshot.Models)
	out.SlashCommands = slices.Clone(entry.Snapshot.SlashCommands)
	out.SupportedRuntimeModes = slices.Clone(entry.Snapshot.SupportedRuntimeModes)
	return out, true
}

// Capabilities returns the declared ProviderCapabilities for (serverID, engine),
// falling back to agentproto.DefaultCapabilitiesForEngine when no explicit snapshot arrived yet.
func (c *ProviderCatalog) Capabilities(serverID, engine string) agentproto.ProviderCapabilities {
	eng := agentproto.NormalizeEngine(engine)
	if snap, ok := c.Snapshot(serverID, eng); ok && snap.HasCapabilities {
		return snap.Capabilities
	}
	return agentproto.DefaultCapabilitiesForEngine(eng)
}

// Models returns the cloned model catalog for (serverID, engine), if recorded.
func (c *ProviderCatalog) Models(serverID, engine string) []agentproto.ModelOption {
	snap, ok := c.Snapshot(serverID, engine)
	if !ok || len(snap.Models) == 0 {
		return nil
	}
	return agentproto.CloneModelOptions(snap.Models)
}

// SlashCommands returns cloned provider-advertised slash commands for (serverID, engine).
func (c *ProviderCatalog) SlashCommands(serverID, engine string) []agentproto.ProviderSlashCommand {
	snap, ok := c.Snapshot(serverID, engine)
	if !ok || len(snap.SlashCommands) == 0 {
		return nil
	}
	return slices.Clone(snap.SlashCommands)
}

// SupportedRuntimeModes returns cloned runtime modes advertised for (serverID, engine).
func (c *ProviderCatalog) SupportedRuntimeModes(serverID, engine string) []string {
	snap, ok := c.Snapshot(serverID, engine)
	if !ok || len(snap.SupportedRuntimeModes) == 0 {
		return nil
	}
	return slices.Clone(snap.SupportedRuntimeModes)
}

// FindModel resolves modelID (or the default model when empty) for (serverID, engine).
func (c *ProviderCatalog) FindModel(serverID, engine, modelID string) (agentproto.ModelOption, bool) {
	return agentproto.FindModelOption(c.Models(serverID, engine), modelID)
}

// SupportsFast reports whether (serverID, engine, modelID) permits fast/priority execution.
func (c *ProviderCatalog) SupportsFast(serverID, engine, modelID string) bool {
	caps := c.Capabilities(serverID, engine)
	if !caps.SupportsFastMode {
		return false
	}
	if m, ok := c.FindModel(serverID, engine, modelID); ok {
		return m.SupportsFast()
	}
	return true
}
