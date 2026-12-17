package agentproto

import (
	"strings"
)

// IsCreation reports whether the session runs the internal Creation Mode agent role.
func (s Session) IsCreation() bool {
	return s.Lineage.Role == SessionRoleCreation
}

// IsSideChat reports whether the session is a side chat attached to a parent session.
func (s Session) IsSideChat() bool {
	return s.Lineage.Kind == LineageKindSideChatFleeting
}

// IsBotChat reports whether the session is a bot's single permanent chat.
func (s Session) IsBotChat() bool {
	return s.Lineage.Kind == LineageKindBot
}

// IsBotCheckIn reports whether the session is where a primary bot wakes on its own.
func (s Session) IsBotCheckIn() bool {
	return s.Lineage.Kind == LineageKindBotCheckIn
}

// ActsAsBot reports whether the bot itself runs in the session: its chat, or
// where it wakes on its own. The work it starts does not.
func (s Session) ActsAsBot() bool {
	return s.IsBotChat() || s.IsBotCheckIn()
}

// RuntimeModeFor resolves the mode a turn asks for. A bot itself always works
// under Auto Review, whatever a client sends.
func (s Session) RuntimeModeFor(requested string) string {
	if s.ActsAsBot() {
		return RuntimeModeReviewed
	}
	if strings.TrimSpace(requested) == "" {
		requested = s.RuntimeMode
	}
	return NormalizeRuntimeMode(requested)
}

// Reviewed reports whether Auto Review answers for this session: it is a
// bot's, and its engine asks before it acts.
func (s Session) Reviewed() bool {
	return s.BotID != "" && NormalizeRuntimeMode(s.RuntimeMode) == RuntimeModeReviewed
}

// IsSwarmChild reports whether the session is a child worker spawned by Swarm.
func (s Session) IsSwarmChild() bool {
	return s.Lineage.Kind == LineageKindSwarmChild
}

// SessionAlwaysNeedsThreadReadTool reports whether the session's lineage or portable side-chat
// context requires `session_read` from Turn 1 across every native thread.
func (s Session) SessionAlwaysNeedsThreadReadTool() bool {
	if s.IsSideChat() {
		return true
	}
	if strings.TrimSpace(s.Lineage.ForkedFromID) != "" {
		return true
	}
	if s.SideChat != nil && strings.TrimSpace(s.SideChat.ContextDigest) != "" {
		return true
	}
	return false
}

// NeedsThreadReadTool reports whether the active/opening native thread should expose the lazy
// `session_read` MCP tool. Tool exposure is pinned per native thread at thread creation time
// (via ProviderThreadBinding.ThreadReadToolAttached) so resuming an existing thread never mutates
// its MCP tool catalog or invalidates its prompt KV cache.
func (s Session) NeedsThreadReadTool() bool {
	if s.SessionAlwaysNeedsThreadReadTool() {
		return true
	}
	if s.OpeningThreadReadTool != nil {
		return *s.OpeningThreadReadTool
	}
	if pt, ok := s.ActiveThread(); ok && strings.TrimSpace(pt.NativeThreadID) != "" {
		return pt.ThreadReadToolAttached
	}
	return false
}

// IsSubagent reports whether the session is a provider-native or app-owned subagent child.
func (s Session) IsSubagent() bool {
	return s.ProviderSubagent != nil || s.Lineage.Kind == LineageKindSubagent
}

// IsHiddenChild reports whether the session is hidden from top-level sidebar/switcher lists.
func (s Session) IsHiddenChild() bool {
	return s.IsSideChat() || s.IsSubagent() || s.IsSwarmChild()
}

// SidebarGroupParentID returns the parent/origin session ID used to group visible child
// sessions (agent-spawned tasks, manual forks, promoted sidechats, and active wake children)
// into a parent folder in the sidebar.
func (s Session) SidebarGroupParentID() string {
	for _, candidate := range []string{
		s.Lineage.SpawnedBySessionID,
		s.Lineage.ForkedFromID,
		s.Lineage.WakeParentSessionID,
	} {
		id := strings.TrimSpace(candidate)
		if id != "" && id != s.ID {
			return id
		}
	}
	return ""
}

// IsProviderNativeSubagent reports whether the session is a provider-managed subagent thread.
func (s Session) IsProviderNativeSubagent() bool {
	if !s.IsSubagent() {
		return false
	}
	if s.ProviderSubagent == nil {
		return true
	}
	return s.ProviderSubagent.Origin == "" || s.ProviderSubagent.Origin == SubagentOriginProviderNative
}

// HasActiveSchedulers reports whether a built-in scheduler or Claude cron is active on s.
func (s Session) HasActiveSchedulers() bool {
	if s.Schedulers.Goal != nil && NormalizeThreadGoalStatus(s.Schedulers.Goal.Status) == "active" {
		return true
	}
	if s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled {
		return true
	}
	if s.Schedulers.Swarm != nil && s.Schedulers.Swarm.SwarmID != "" {
		return true
	}
	if s.Schedulers.ClaudeCron != nil && len(s.Schedulers.ClaudeCron.Jobs) > 0 {
		return true
	}
	return false
}
