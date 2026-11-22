package agentsvc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	agentlegacy "kong/internal/agentsvc/legacy"
)

// ConvertLegacyV1Session lifts a Schema v1 flat session into Schema v2.
// It is shared by `kong state migrate` and by the wire decoder used when a
// newer client connects to a peer that still runs a Schema v1 server.
func ConvertLegacyV1Session(old agentlegacy.Session) Session {
	runtimeMode := legacyRuntimeMode(old.SandboxMode)
	sel := legacyExecutionProfile(old.Engine, old.Model, old.ReasoningEffort)

	kind := LineageKindRoot
	switch {
	case old.SideChat && old.SideChatRetained:
		kind = LineageKindSideChatRetained
	case old.SideChat:
		kind = LineageKindSideChatFleeting
	case old.Subagent:
		kind = LineageKindSubagent
	}

	lineage := SessionLineage{
		ParentSessionID: strings.TrimSpace(old.ParentSessionID),
		ForkedFromID:    strings.TrimSpace(old.ForkedFromID),
		Kind:            kind,
		Role:            strings.TrimSpace(old.Role),
	}

	var sideChat *SideChatState
	if old.SideChat ||
		old.ForkPending ||
		old.SideChatForked ||
		len(old.SideChatOwnTurnIDs) > 0 ||
		old.SideChatCompletedTurnID != "" ||
		old.ContextFraming != "" ||
		old.ContextDigest != "" ||
		old.ContextDelivered ||
		old.MergeBackPending ||
		old.MergeBackDigest != "" ||
		old.MergeBackSourceSessionID != "" ||
		old.MergeBackPrefix != "" ||
		len(old.MergeBackPrefixes) > 0 ||
		old.MergedBackAt != nil {
		sideChat = &SideChatState{
			ForkPending:              old.ForkPending,
			ForkedFromParent:         old.SideChatForked,
			OwnTurnIDs:               slices.Clone(old.SideChatOwnTurnIDs),
			CompletedTurnID:          old.SideChatCompletedTurnID,
			ContextFraming:           old.ContextFraming,
			ContextDigest:            old.ContextDigest,
			ContextDelivered:         old.ContextDelivered,
			MergeBackPending:         old.MergeBackPending,
			MergeBackDigest:          old.MergeBackDigest,
			MergeBackSourceSessionID: old.MergeBackSourceSessionID,
			MergeBackPrefix:          old.MergeBackPrefix,
			MergeBackPrefixes:        slices.Clone(old.MergeBackPrefixes),
			MergedBackAt:             old.MergedBackAt,
		}
	}

	var subagent *ProviderSubagentMeta
	if old.Subagent {
		origin := strings.TrimSpace(old.SubagentOrigin)
		if origin == "" {
			origin = SubagentOriginProviderNative
		}
		subagent = &ProviderSubagentMeta{
			Origin:                 origin,
			Status:                 strings.TrimSpace(old.SubagentStatus),
			SubagentID:             strings.TrimSpace(old.SubagentID),
			AgentPath:              strings.TrimSpace(old.SubagentPath),
			Role:                   strings.TrimSpace(old.SubagentRole),
			ParentThreadID:         strings.TrimSpace(old.ParentThreadID),
			ParentTurn:             strings.TrimSpace(old.ParentTurnID),
			Prompt:                 old.SubagentPrompt,
			Result:                 old.SubagentResult,
			StartedAt:              old.SubagentStartedAt,
			CompletedAt:            old.SubagentCompletedAt,
			WorktreePath:           strings.TrimSpace(old.WorktreePath),
			Branch:                 strings.TrimSpace(old.Branch),
			RemoteEnvironmentID:    strings.TrimSpace(old.RemoteEnvironmentID),
			RemoteEnvironmentLabel: strings.TrimSpace(old.RemoteEnvironmentLabel),
			RemoteThreadID:         strings.TrimSpace(old.RemoteThreadID),
		}
	}

	var schedulers SessionSchedulers
	if old.Goal != nil && (strings.TrimSpace(old.Goal.Objective) != "" || strings.TrimSpace(old.Goal.Status) != "") {
		var maxTokens int64
		if old.Goal.TokenBudget != nil && *old.Goal.TokenBudget > 0 {
			maxTokens = *old.Goal.TokenBudget
		}
		status := strings.TrimSpace(old.Goal.Status)
		if status == "" {
			status = "active"
		}
		schedulers.Goal = &GoalState{
			Status:          status,
			Objective:       old.Goal.Objective,
			MaxTokens:       maxTokens,
			UsedTokens:      old.Goal.TokensUsed,
			TimeUsedSeconds: old.Goal.TimeUsedSeconds,
			CreatedAt:       old.Goal.CreatedAt,
			UpdatedAt:       old.Goal.UpdatedAt,
		}
	}

	sessStatus := strings.TrimSpace(old.Status)
	if sessStatus == "" {
		sessStatus = "idle"
	}

	sess := Session{
		ID:                   old.ID,
		ProjectID:            old.ProjectID,
		Title:                old.Title,
		TitleAuto:            old.TitleAuto,
		TitlePending:         old.TitlePending,
		Branch:               strings.TrimSpace(old.Branch),
		Lineage:              lineage,
		SideChat:             sideChat,
		ProviderSubagent:     subagent,
		UserSelection:        sel,
		RuntimeMode:          runtimeMode,
		ProviderThreads:      []ProviderThreadBinding{},
		Schedulers:           schedulers,
		Status:               sessStatus,
		HasUnread:            old.HasUnread,
		LastUnreadKey:        old.LastUnreadKey,
		AckedUnreadKey:       old.AckedUnreadKey,
		MessageCount:         old.MessageCount,
		PendingCount:         old.PendingCount,
		PendingApprovalCount: old.PendingApprovalCount,
		PinnedAt:             old.PinnedAt,
		PinOrderKey:          old.PinOrderKey,
		TurnStartedAt:        old.TurnStartedAt,
		SettledAt:            old.SettledAt,
		CreatedAt:            old.CreatedAt,
		UpdatedAt:            old.UpdatedAt,
		ArchivedAt:           old.ArchivedAt,
		LastError:            old.LastError,
	}
	if tid := strings.TrimSpace(old.ThreadID); tid != "" {
		sess.BindProviderThread(sel.Driver, sel.ProviderInstanceID, sel.ServerID, tid, old.CreatedAt)
	}
	return sess
}

func legacyRuntimeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case RuntimeModeWorkspaceWrite:
		return RuntimeModeWorkspaceWrite
	case RuntimeModeReadOnly:
		return RuntimeModeReadOnly
	case "danger-full-access", RuntimeModeFullAccess, "":
		return RuntimeModeFullAccess
	default:
		return NormalizeRuntimeMode(raw)
	}
}

func legacyExecutionProfile(engine, model, effort string) ExecutionProfile {
	driver, instanceID := DriverAndInstanceForEngine(engine)
	return NormalizeExecutionProfile(ExecutionProfile{
		ID:                 ProfileSlotInherit,
		ProviderInstanceID: instanceID,
		Driver:             driver,
		Model:              strings.TrimSpace(model),
		Effort:             strings.TrimSpace(effort),
	})
}

// UnmarshalJSON accepts Schema v2 and Schema v1 session indexes. A newer app
// can therefore connect to a peer whose Kong server has not been upgraded yet.
func (s *IndexSnapshot) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	var wire struct {
		Projects         []Project          `json:"projects"`
		Sessions         []json.RawMessage  `json:"sessions"`
		ArchivedSessions []json.RawMessage  `json:"archived_sessions,omitempty"`
		Profiles         []ExecutionProfile `json:"profiles,omitempty"`
		Revision         uint64             `json:"revision"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	out := IndexSnapshot{
		Projects: wire.Projects,
		Profiles: wire.Profiles,
		Revision: wire.Revision,
	}
	var err error
	if out.Sessions, err = decodeSessionList(wire.Sessions); err != nil {
		return err
	}
	if out.ArchivedSessions, err = decodeSessionList(wire.ArchivedSessions); err != nil {
		return err
	}
	*s = out
	return nil
}

func decodeSessionList(raw []json.RawMessage) ([]Session, error) {
	if raw == nil {
		return nil, nil
	}
	out := make([]Session, len(raw))
	for i, item := range raw {
		sess, err := decodeWireSession(item)
		if err != nil {
			return nil, fmt.Errorf("session %d: %w", i, err)
		}
		out[i] = sess
	}
	return out, nil
}

func decodeWireSession(raw json.RawMessage) (Session, error) {
	if looksLikeLegacyV1Session(raw) {
		var old agentlegacy.Session
		if err := json.Unmarshal(raw, &old); err != nil {
			return Session{}, err
		}
		return ConvertLegacyV1Session(old), nil
	}
	var wire sessionV2
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Session{}, err
	}
	sess := Session(wire)
	normalizeWireSession(&sess)
	return sess, nil
}

// sessionV2 keeps the default field decoding while bypassing Session.UnmarshalJSON.
type sessionV2 Session

// UnmarshalJSON accepts a Schema v2 session and a Schema v1 session returned by
// a peer that still runs an older Kong server.
func (s *Session) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil
	}
	decoded, err := decodeWireSession(data)
	if err != nil {
		return err
	}
	*s = decoded
	return nil
}

func looksLikeLegacyV1Session(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return false
	}
	for _, v2Field := range []string{"lineage", "provider_threads", "user_selection"} {
		if _, ok := fields[v2Field]; ok {
			return false
		}
	}
	if side, ok := fields["side_chat"]; ok {
		trimmed := bytes.TrimSpace(side)
		if len(trimmed) > 0 && (trimmed[0] == 't' || trimmed[0] == 'f') {
			return true
		}
	}
	for _, v1Field := range []string{
		"thread_id", "forked_from_id", "parent_session_id", "model",
		"reasoning_effort", "sandbox_mode", "engine", "goal", "subagent",
		"side_chat_retained", "merge_back_pending", "subagent_started_at",
	} {
		if _, ok := fields[v1Field]; ok {
			return true
		}
	}
	return false
}

func normalizeWireSession(sess *Session) {
	if sess.Lineage.Kind == "" {
		switch {
		case sess.ProviderSubagent != nil:
			sess.Lineage.Kind = LineageKindSubagent
		default:
			sess.Lineage.Kind = LineageKindRoot
		}
	}
	sess.RuntimeMode = NormalizeRuntimeMode(sess.RuntimeMode)
	if sess.ProviderThreads == nil {
		sess.ProviderThreads = []ProviderThreadBinding{}
	}
}
