package translation

import (
	"maps"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
)

func scopedSessionKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	_, rawID := splitServerEntityID(sid)
	return strings.TrimSpace(rawID)
}

// sessionServerID resolves the node that owns sessionID. Sessions without a
// server qualifier belong to the local node.
func sessionServerID(sessionID string) string {
	sid, _ := splitServerEntityID(sessionID)
	return sid
}

// PrefsForServer returns one device's Phrase Translate settings.
func (c *Controller) PrefsForServer(serverID string) prefs.TranslationPluginPreferences {
	if c == nil || c.host == nil {
		return prefs.DefaultTranslationPluginPreferences()
	}
	return c.host.TranslationPrefs(serverID)
}

// PrefsForSession returns the settings of the device that hosts sessionID.
func (c *Controller) PrefsForSession(sessionID string) prefs.TranslationPluginPreferences {
	return c.PrefsForServer(sessionServerID(sessionID))
}

func lookupSessionOverride(overrides map[string]bool, sessionID string) (bool, bool) {
	if len(overrides) == 0 {
		return false, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false, false
	}
	ownerSID, rawID := splitServerEntityID(sid)
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return false, false
	}
	if v, ok := overrides[rawID]; ok {
		return v, true
	}
	if ownerSID != localServerID {
		if q := qualifyServerEntityID(ownerSID, rawID); q != "" {
			if v, ok := overrides[q]; ok {
				return v, true
			}
		}
	}
	suffix := "/" + rawID
	for k, v := range overrides {
		if strings.HasSuffix(k, suffix) {
			return v, true
		}
	}
	return false, false
}

func pruneQualifiedSessionOverrideVariants(overrides map[string]bool, rawID string) bool {
	if len(overrides) == 0 || rawID == "" {
		return false
	}
	removed := false
	suffix := "/" + rawID
	for k := range overrides {
		if k != rawID && strings.HasSuffix(k, suffix) {
			delete(overrides, k)
			removed = true
		}
	}
	return removed
}

// EnabledFor reports whether automatic translation is active for sessionID and engine.
func (c *Controller) EnabledFor(sessionID, engine string) bool {
	if c == nil || c.host == nil {
		return false
	}
	tp := c.PrefsForSession(sessionID)
	if !tp.Enabled {
		return false
	}
	if v, ok := lookupSessionOverride(tp.SessionOverrides, sessionID); ok {
		return v
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(tp.AgentOverrides) > 0 {
		if v, ok := tp.AgentOverrides[eng]; ok {
			return v
		}
	}
	return tp.DefaultEnabled
}

// ScopeSource returns which override level ("off", "session", "agent", "global") governs sessionID/engine.
func (c *Controller) ScopeSource(sessionID, engine string) string {
	if c == nil || c.host == nil {
		return "off"
	}
	tp := c.PrefsForSession(sessionID)
	if !tp.Enabled {
		return "off"
	}
	if _, ok := lookupSessionOverride(tp.SessionOverrides, sessionID); ok {
		return "session"
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(tp.AgentOverrides) > 0 {
		if _, ok := tp.AgentOverrides[eng]; ok {
			return "agent"
		}
	}
	return "global"
}

// AgentEnabled reports the default/override enabled state for engine on serverID.
func (c *Controller) AgentEnabled(serverID, engine string) bool {
	if c == nil || c.host == nil {
		return true
	}
	tp := c.PrefsForServer(serverID)
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(tp.AgentOverrides) > 0 {
		if v, ok := tp.AgentOverrides[eng]; ok {
			return v
		}
	}
	return tp.DefaultEnabled
}

// SetSessionOverride records a per-session translation toggle override on the
// device that hosts sessionID.
func (c *Controller) SetSessionOverride(sessionID string, enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	key := scopedSessionKey(sessionID)
	if key == "" {
		return
	}
	serverID := sessionServerID(sessionID)
	cur := c.PrefsForServer(serverID).SessionOverrides
	if prev, ok := lookupSessionOverride(cur, sessionID); ok && prev == enabled {
		if _, exact := cur[key]; exact {
			return
		}
	}
	c.CommitPluginConfig(serverID, func(tr *kongproto.NodeTranslationServiceConfig) {
		next := maps.Clone(tr.Plugin.SessionOverrides)
		if next == nil {
			next = make(map[string]bool, 1)
		}
		pruneQualifiedSessionOverrideVariants(next, key)
		next[key] = enabled
		tr.Plugin.SessionOverrides = next
	})
}

// ClearSessionOverride removes any per-session translation toggle override.
func (c *Controller) ClearSessionOverride(sessionID string) {
	if c == nil || c.host == nil {
		return
	}
	key := scopedSessionKey(sessionID)
	if key == "" {
		return
	}
	serverID := sessionServerID(sessionID)
	cur := c.PrefsForServer(serverID).SessionOverrides
	_, hadExact := cur[key]
	hasVariant := false
	suffix := "/" + key
	for k := range cur {
		if k != key && strings.HasSuffix(k, suffix) {
			hasVariant = true
			break
		}
	}
	if !hadExact && !hasVariant {
		return
	}
	c.CommitPluginConfig(serverID, func(tr *kongproto.NodeTranslationServiceConfig) {
		if len(tr.Plugin.SessionOverrides) == 0 {
			return
		}
		next := maps.Clone(tr.Plugin.SessionOverrides)
		delete(next, key)
		pruneQualifiedSessionOverrideVariants(next, key)
		if len(next) == 0 {
			next = nil
		}
		tr.Plugin.SessionOverrides = next
	})
}

// SetAgentOverride stores a per-agent default translation override on serverID.
func (c *Controller) SetAgentOverride(serverID, engine string, enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	eng := agentproto.NormalizeEngine(engine)
	if eng == "" {
		return
	}
	tp := c.PrefsForServer(serverID)
	if prev, ok := tp.AgentOverrides[eng]; ok && prev == enabled {
		return
	}
	c.CommitPluginConfig(serverID, func(tr *kongproto.NodeTranslationServiceConfig) {
		next := maps.Clone(tr.Plugin.AgentOverrides)
		if next == nil {
			next = make(map[string]bool, len(AgentEngines))
		}
		next[eng] = enabled
		tr.Plugin.AgentOverrides = next
	})
}

// SetAllAgentOverrides sets every known agent engine and global default to enabled on serverID.
func (c *Controller) SetAllAgentOverrides(serverID string, enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	c.CommitPluginConfig(serverID, func(tr *kongproto.NodeTranslationServiceConfig) {
		next := maps.Clone(tr.Plugin.AgentOverrides)
		if next == nil {
			next = make(map[string]bool, len(AgentEngines))
		}
		for _, eng := range AgentEngines {
			next[eng] = enabled
		}
		tr.Plugin.AgentOverrides = next
		tr.Plugin.DefaultEnabled = enabled
	})
}

// InheritSessionOverride copies a parent session override to a forked/branch child.
func (c *Controller) InheritSessionOverride(parentSessionID, childSessionID string) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.PrefsForSession(parentSessionID)
	if v, ok := lookupSessionOverride(tp.SessionOverrides, parentSessionID); ok {
		c.SetSessionOverride(childSessionID, v)
	}
}

func agentActiveInPrefs(tp *prefs.TranslationPluginPreferences, engineID string) bool {
	if tp == nil {
		return true
	}
	active := tp.DefaultEnabled
	if len(tp.AgentOverrides) > 0 {
		if v, ok := tp.AgentOverrides[engineID]; ok {
			active = v
		}
	}
	return active
}
