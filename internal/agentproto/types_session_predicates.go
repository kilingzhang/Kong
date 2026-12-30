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

// MayUseKongAPI reports whether the session's agent can do in Kong what the
// user can: a bot's helpers, and the user's own chats with full access. A
// bot's chat only talks, and gives what is to be done in Kong to a helper.
// Side chats, subagents, members of a hive, and other sessions of a bot cannot.
func (s Session) MayUseKongAPI() bool {
	if s.BotID != "" {
		return s.Helper != nil && s.Lineage.Kind != LineageKindRoomMember
	}
	return !s.IsHiddenChild() && !s.IsCreation() && strings.TrimSpace(s.Lineage.ParentSessionID) == "" &&
		(s.Lineage.Kind != LineageKindRoomMember || s.LeadsHive()) && NormalizeRuntimeMode(s.RuntimeMode) == RuntimeModeFullAccess
}

// IsBotWork reports whether the session is work started by a bot outside its chat.
func (s Session) IsBotWork() bool {
	return s.BotID != "" && !s.IsBotChat()
}

// NeverTimesOut reports whether the session's work goes on however long it is
// silent. Kong only warns about a Bot: nobody sits beside it to start it again.
func (s Session) NeverTimesOut() bool {
	return s.BotID != ""
}

// IsHiddenBotWork reports whether the session is bot background work that has
// not been explicitly moved into the user's Sessions list.
func (s Session) IsHiddenBotWork() bool {
	return s.IsBotWork() && !s.ShowInSessions
}

// IsHiddenBotSession reports whether the session is omitted from the user's
// Sessions lists, search, notices, and Live Activities: a bot's chat, or unmoved
// bot background work.
func (s Session) IsHiddenBotSession() bool {
	return s.IsBotChat() || s.IsHiddenBotWork()
}

// RuntimeModeFor resolves the mode a turn asks for. A Bot's sessions keep the
// mode the user picked for it, whatever a turn asks for.
func (s Session) RuntimeModeFor(requested string) string {
	if strings.TrimSpace(requested) == "" || s.BotID != "" {
		requested = s.RuntimeMode
	}
	return NormalizeRuntimeMode(requested)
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
	return s.IsSideChat() || s.IsSubagent()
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
	if s.Schedulers.ClaudeCron != nil && len(s.Schedulers.ClaudeCron.Jobs) > 0 {
		return true
	}
	return false
}
