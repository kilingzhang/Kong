package agentproto

// CodexWireTraceSnapshot captures the structured low-level Codex rollout + RPC wire stream
// for one session along with per-model token, cache hit-rate, USD cost rollups, and per-turn summaries.
type CodexWireTraceSnapshot struct {
	SessionID            string                         `json:"session_id"`
	ThreadID             string                         `json:"thread_id,omitempty"`
	RolloutPath          string                         `json:"rollout_path,omitempty"`
	FileOffset           int64                          `json:"file_offset"`
	FileSize             int64                          `json:"file_size"`
	RPCSeq               uint64                         `json:"rpc_seq,omitempty"`
	Reset                bool                           `json:"reset,omitempty"`
	Unchanged            bool                           `json:"unchanged,omitempty"`
	ContextWindow        int64                          `json:"context_window,omitempty"`
	CurrentTokens        int64                          `json:"current_tokens,omitempty"`
	CompactionCount      int                            `json:"compaction_count"`
	TotalCostUSD         float64                        `json:"total_cost_usd"`
	TotalCacheSaved      float64                        `json:"total_cache_saved_usd"`
	ModelStats           []CodexWireModelStats          `json:"model_stats,omitempty"`
	SingleModelEstimates []CodexWireSingleModelEstimate `json:"single_model_estimates,omitempty"`
	Diagnostics          CodexWireDiagnostics           `json:"diagnostics"`
	Turns                []CodexWireTurnSummary         `json:"turns,omitempty"`
	TotalTurns           int                            `json:"total_turns"`
	Entries              []CodexWireTraceEntry          `json:"entries,omitempty"`
	TotalEntries         int                            `json:"total_entries"`
}

// CodexWireSingleModelEstimate projects the entire session's token workload onto one single model
// so orchestration strategies can compare mixed-model routing against running a single model all-in.
type CodexWireSingleModelEstimate struct {
	Model            string  `json:"model"`
	InSession        bool    `json:"in_session,omitempty"`
	EstCostUSD       float64 `json:"est_cost_usd"`
	EstCacheSavedUSD float64 `json:"est_cache_saved_usd"`
	CostPer1MTokens  float64 `json:"cost_per_1m_tokens"`
	DeltaUSD         float64 `json:"delta_usd,omitempty"`
	DeltaPct         float64 `json:"delta_pct,omitempty"`
	HasDelta         bool    `json:"has_delta,omitempty"`
}

// CodexWireDiagnostics summarizes orchestration efficiency, pricing coverage, and cache-break signals.
type CodexWireDiagnostics struct {
	PricedTokenShare   float64 `json:"priced_token_share"`
	HasUnpricedModels  bool    `json:"has_unpriced_models,omitempty"`
	AllUnpriced        bool    `json:"all_unpriced,omitempty"`
	ModelSwitchCount   int     `json:"model_switch_count,omitempty"`
	SwitchCacheDrops   int     `json:"switch_cache_drops,omitempty"`
	LowCacheCallCount  int     `json:"low_cache_call_count,omitempty"`
	LowCacheTurnCount  int     `json:"low_cache_turn_count,omitempty"`
	SwitchedTurnCount  int     `json:"switched_turn_count,omitempty"`
	AvgCallsPerTurn    float64 `json:"avg_calls_per_turn,omitempty"`
	AvgCostPerTurnUSD  float64 `json:"avg_cost_per_turn_usd,omitempty"`
	EffectiveCostPer1M float64 `json:"effective_cost_per_1m,omitempty"`
}

// CodexWireTurnSummary aggregates one Codex turn's telemetry, model usage, compactions,
// and chronological raw wire entries for progressive-disclosure inspection.
type CodexWireTurnSummary struct {
	Index             int                   `json:"index"` // 1-based turn number (0 = session init/bootstrap)
	TurnID            string                `json:"turn_id,omitempty"`
	StartedAt         string                `json:"started_at,omitempty"`
	EndedAt           string                `json:"ended_at,omitempty"`
	Model             string                `json:"model,omitempty"`
	Models            []string              `json:"models,omitempty"`
	ModelSwitched     bool                  `json:"model_switched,omitempty"`
	Effort            string                `json:"effort,omitempty"`
	PromptPreview     string                `json:"prompt_preview,omitempty"`
	Calls             int                   `json:"calls"`
	ToolCalls         int                   `json:"tool_calls"`
	ReasoningCount    int                   `json:"reasoning_count"`
	DeveloperCount    int                   `json:"developer_count"`
	RPCCount          int                   `json:"rpc_count"`
	CompactionCount   int                   `json:"compaction_count"`
	CompactionPreTok  int64                 `json:"compaction_pre_tokens,omitempty"`
	CompactionPostTok int64                 `json:"compaction_post_tokens,omitempty"`
	InputTokens       int64                 `json:"input_tokens"`
	UncachedTokens    int64                 `json:"uncached_tokens"`
	CachedTokens      int64                 `json:"cached_tokens"`
	OutputTokens      int64                 `json:"output_tokens"`
	NetDeltaTokens    int64                 `json:"net_delta_tokens"`
	PeakDeltaTokens   int64                 `json:"peak_delta_tokens"`
	CacheHitRate      float64               `json:"cache_hit_rate"`
	HasCacheRate      bool                  `json:"has_cache_rate,omitempty"`
	CostUSD           float64               `json:"cost_usd"`
	CacheSavingsUSD   float64               `json:"cache_savings_usd"`
	CostSource        string                `json:"cost_source,omitempty"`
	EntriesTrimmed    bool                  `json:"entries_trimmed,omitempty"`
	Entries           []CodexWireTraceEntry `json:"entries,omitempty"`
}

// CodexWireTurnDetailResult returns the full budgeted chronological wire entries for a single turn.
type CodexWireTurnDetailResult struct {
	SessionID string                `json:"session_id"`
	TurnIndex int                   `json:"turn_index"`
	TurnID    string                `json:"turn_id,omitempty"`
	Entries   []CodexWireTraceEntry `json:"entries,omitempty"`
}

// CodexWireModelStats summarizes cumulative usage, cache efficiency, and cost for one model.
type CodexWireModelStats struct {
	Model               string  `json:"model"`
	Calls               int     `json:"calls"`
	InputTokens         int64   `json:"input_tokens"`
	UncachedInputTokens int64   `json:"uncached_input_tokens"`
	CachedInputTokens   int64   `json:"cached_input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	ReasoningTokens     int64   `json:"reasoning_tokens,omitempty"`
	CacheHitRate        float64 `json:"cache_hit_rate"`
	CostUSD             float64 `json:"cost_usd"`
	CacheSavingsUSD     float64 `json:"cache_savings_usd"`
	CostSource          string  `json:"cost_source,omitempty"`
}

// CodexWireTraceEntry represents one low-level wire item from Codex rollout or Kong RPC.
type CodexWireTraceEntry struct {
	ID                string                  `json:"id"`
	Seq               int                     `json:"seq"`
	TurnIndex         int                     `json:"turn_index,omitempty"`
	TurnID            string                  `json:"turn_id,omitempty"`
	CallID            string                  `json:"call_id,omitempty"`
	Line              int                     `json:"line,omitempty"`
	Timestamp         string                  `json:"timestamp,omitempty"`
	Kind              string                  `json:"kind"` // "developer" | "user" | "assistant" | "reasoning" | "tool_call" | "tool_output" | "compaction" | "turn_context" | "rpc"
	Direction         string                  `json:"direction,omitempty"`
	Role              string                  `json:"role,omitempty"`
	Model             string                  `json:"model,omitempty"`
	Effort            string                  `json:"effort,omitempty"`
	ToolName          string                  `json:"tool_name,omitempty"`
	Title             string                  `json:"title,omitempty"`
	Preview           string                  `json:"preview,omitempty"`
	Content           string                  `json:"content,omitempty"`
	RawBytes          int                     `json:"raw_bytes,omitempty"`
	Truncated         bool                    `json:"truncated,omitempty"`
	InputTokens       int64                   `json:"input_tokens,omitempty"`
	CachedInputTokens int64                   `json:"cached_input_tokens,omitempty"`
	OutputTokens      int64                   `json:"output_tokens,omitempty"`
	DeltaInputTokens  int64                   `json:"delta_input_tokens,omitempty"`
	CacheHitRate      float64                 `json:"cache_hit_rate,omitempty"`
	HasCacheRate      bool                    `json:"has_cache_rate,omitempty"`
	CostUSD           float64                 `json:"cost_usd,omitempty"`
	CompactionPreTok  int64                   `json:"compaction_pre_tokens,omitempty"`
	CompactionPostTok int64                   `json:"compaction_post_tokens,omitempty"`
	CompactionSummary []CodexCompactionBucket `json:"compaction_summary,omitempty"`
}

// CodexCompactionBucket breaks down retained replacement_history size by content category.
type CodexCompactionBucket struct {
	Label     string  `json:"label"`
	Count     int     `json:"count"`
	Bytes     int     `json:"bytes"`
	EstTokens int64   `json:"est_tokens"`
	SharePct  float64 `json:"share_pct"`
}
