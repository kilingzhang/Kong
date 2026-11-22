// Package legacy holds the Schema v1 wire and disk shapes that are still
// encountered when a newer client connects to an older Kong server or reads a
// pre-migration store.
//
// Values from this package are converted to agentsvc Schema v2 immediately and
// are never persisted or exposed at runtime.
package legacy

// Goal is the Schema v1 ThreadGoalSnapshot shape.
type Goal struct {
	Objective       string `json:"objective"`
	Status          string `json:"status"`
	TokensUsed      int64  `json:"tokensUsed"`
	TokenBudget     *int64 `json:"tokenBudget,omitempty"`
	TimeUsedSeconds int64  `json:"timeUsedSeconds"`
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// Session is the Schema v1 flat session shape.
type Session struct {
	ID                       string   `json:"id"`
	ProjectID                string   `json:"project_id"`
	ThreadID                 string   `json:"thread_id,omitempty"`
	ForkedFromID             string   `json:"forked_from_id,omitempty"`
	ParentSessionID          string   `json:"parent_session_id,omitempty"`
	SideChat                 bool     `json:"side_chat,omitempty"`
	Subagent                 bool     `json:"subagent,omitempty"`
	SubagentOrigin           string   `json:"subagent_origin,omitempty"`
	SubagentStatus           string   `json:"subagent_status,omitempty"`
	SubagentID               string   `json:"subagent_id,omitempty"`
	SubagentPath             string   `json:"subagent_path,omitempty"`
	SubagentRole             string   `json:"subagent_role,omitempty"`
	ParentThreadID           string   `json:"parent_thread_id,omitempty"`
	ParentTurnID             string   `json:"parent_turn_id,omitempty"`
	SubagentPrompt           string   `json:"subagent_prompt,omitempty"`
	SubagentResult           string   `json:"subagent_result,omitempty"`
	WorktreePath             string   `json:"worktree_path,omitempty"`
	Branch                   string   `json:"branch,omitempty"`
	RemoteEnvironmentID      string   `json:"remote_environment_id,omitempty"`
	RemoteEnvironmentLabel   string   `json:"remote_environment_label,omitempty"`
	RemoteThreadID           string   `json:"remote_thread_id,omitempty"`
	SideChatRetained         bool     `json:"side_chat_retained,omitempty"`
	ForkPending              bool     `json:"fork_pending,omitempty"`
	SideChatForked           bool     `json:"side_chat_forked,omitempty"`
	SideChatOwnTurnIDs       []string `json:"side_chat_own_turn_ids,omitempty"`
	SideChatCompletedTurnID  string   `json:"side_chat_completed_turn_id,omitempty"`
	ContextFraming           string   `json:"context_framing,omitempty"`
	ContextDigest            string   `json:"context_digest,omitempty"`
	ContextDelivered         bool     `json:"context_delivered,omitempty"`
	MessageCount             int      `json:"message_count,omitempty"`
	MergeBackPending         bool     `json:"merge_back_pending,omitempty"`
	MergeBackDigest          string   `json:"merge_back_digest,omitempty"`
	MergeBackSourceSessionID string   `json:"merge_back_source_session_id,omitempty"`
	MergeBackPrefix          string   `json:"merge_back_prefix,omitempty"`
	MergeBackPrefixes        []string `json:"merge_back_prefixes,omitempty"`
	MergedBackAt             *int64   `json:"merged_back_at,omitempty"`
	Title                    string   `json:"title,omitempty"`
	TitleAuto                bool     `json:"title_auto,omitempty"`
	TitlePending             bool     `json:"title_pending,omitempty"`
	Model                    string   `json:"model,omitempty"`
	ReasoningEffort          string   `json:"reasoning_effort,omitempty"`
	SandboxMode              string   `json:"sandbox_mode,omitempty"`
	Engine                   string   `json:"engine,omitempty"`
	Role                     string   `json:"role,omitempty"`
	Status                   string   `json:"status"`
	HasUnread                bool     `json:"has_unread,omitempty"`
	LastUnreadKey            string   `json:"last_unread_key,omitempty"`
	AckedUnreadKey           string   `json:"acked_unread_key,omitempty"`
	Goal                     *Goal    `json:"goal,omitempty"`
	CreatedAt                int64    `json:"created_at"`
	UpdatedAt                int64    `json:"updated_at"`
	TurnStartedAt            *int64   `json:"turn_started_at,omitempty"`
	SubagentStartedAt        *int64   `json:"subagent_started_at,omitempty"`
	SubagentCompletedAt      *int64   `json:"subagent_completed_at,omitempty"`
	PinnedAt                 *int64   `json:"pinned_at,omitempty"`
	PinOrderKey              string   `json:"pin_order_key,omitempty"`
	SettledAt                *int64   `json:"settled_at,omitempty"`
	ArchivedAt               *int64   `json:"archived_at,omitempty"`
	LastError                string   `json:"last_error,omitempty"`
	PendingCount             int      `json:"pendingCount,omitempty"`
	PendingApprovalCount     int      `json:"pendingApprovalCount,omitempty"`
}
