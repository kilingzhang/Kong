package translation

import (
	"strings"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
)

func scopedSessionKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	_, rawID := splitServerEntityID(sid)
	return strings.TrimSpace(rawID)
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
	tp := c.host.Prefs()
	if tp == nil || !tp.Enabled {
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
	tp := c.host.Prefs()
	if tp == nil || !tp.Enabled {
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

// AgentEnabled reports the default/override enabled state for engine.
func (c *Controller) AgentEnabled(engine string) bool {
	if c == nil || c.host == nil {
		return true
	}
	tp := c.host.Prefs()
	if tp == nil {
		return true
	}
	if eng := agentproto.NormalizeEngine(engine); eng != "" && len(tp.AgentOverrides) > 0 {
		if v, ok := tp.AgentOverrides[eng]; ok {
			return v
		}
	}
	return tp.DefaultEnabled
}

// SetSessionOverride records a per-session translation toggle override.
func (c *Controller) SetSessionOverride(sessionID string, enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.host.Prefs()
	if tp == nil {
		return
	}
	key := scopedSessionKey(sessionID)
	if key == "" {
		return
	}
	if tp.SessionOverrides == nil {
		tp.SessionOverrides = make(map[string]bool)
	}
	pruned := pruneQualifiedSessionOverrideVariants(tp.SessionOverrides, key)
	if prev, ok := tp.SessionOverrides[key]; ok && prev == enabled && !pruned {
		return
	}
	tp.SessionOverrides[key] = enabled
	c.host.PreferencesChanged()
}

// ClearSessionOverride removes any per-session translation toggle override.
func (c *Controller) ClearSessionOverride(sessionID string) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.host.Prefs()
	if tp == nil || len(tp.SessionOverrides) == 0 {
		return
	}
	key := scopedSessionKey(sessionID)
	if key == "" {
		return
	}
	_, hadExact := tp.SessionOverrides[key]
	delete(tp.SessionOverrides, key)
	pruned := pruneQualifiedSessionOverrideVariants(tp.SessionOverrides, key)
	if !hadExact && !pruned {
		return
	}
	c.host.PreferencesChanged()
}

// SetAgentOverride stores a per-agent default translation override.
func (c *Controller) SetAgentOverride(engine string, enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.host.Prefs()
	if tp == nil {
		return
	}
	eng := agentproto.NormalizeEngine(engine)
	if eng == "" {
		return
	}
	if tp.AgentOverrides == nil {
		tp.AgentOverrides = make(map[string]bool)
	}
	if prev, ok := tp.AgentOverrides[eng]; ok && prev == enabled {
		return
	}
	tp.AgentOverrides[eng] = enabled
	c.host.PreferencesChanged()
}

// SetAllAgentOverrides sets every known agent engine and global default to enabled.
func (c *Controller) SetAllAgentOverrides(enabled bool) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.host.Prefs()
	if tp == nil {
		return
	}
	if tp.AgentOverrides == nil {
		tp.AgentOverrides = make(map[string]bool, len(AgentEngines))
	}
	for _, eng := range AgentEngines {
		tp.AgentOverrides[eng] = enabled
	}
	tp.DefaultEnabled = enabled
	c.host.PreferencesChanged()
}

// InheritSessionOverride copies a parent session override to a forked/branch child.
func (c *Controller) InheritSessionOverride(parentSessionID, childSessionID string) {
	if c == nil || c.host == nil {
		return
	}
	tp := c.host.Prefs()
	if tp == nil {
		return
	}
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
