package agentchat

import (
	"kong/internal/agentproto"
	"time"
)

// AntigravitySettingsFormState holds per-server Antigravity account auth form state.
type AntigravitySettingsFormState struct {
	Inited         bool
	LastSynced     agentproto.AntigravityAuthConfig
	AuthMethod     string
	APIKeyDraft    string
	GCPProject     string
	GCPLocation    string
	CallbackURL    string
	AutoCompactStr string
	Busy           bool
	FeedbackErr    string
}

// ClaudeStatusQuery tracks an in-flight or failed Claude status probe.
// A failed initial query is retained so a redraw cannot retry it; an explicit
// refresh or a new connection clears it.
type ClaudeStatusQuery struct {
	Generation uint64
	Fallback   bool
	Err        error
}

// Matches reports whether q belongs to generation and fallback mode.
func (q *ClaudeStatusQuery) Matches(generation uint64, fallback bool) bool {
	return q != nil && q.Generation == generation && q.Fallback == fallback
}

// ClaudeSettingsFormState holds per-server Claude account & configuration form state.
type ClaudeSettingsFormState struct {
	StatusQuery      *ClaudeStatusQuery
	Inited           bool
	LastSynced       agentproto.ClaudeConfig
	ActiveInstanceID string
	AddingInstance   bool
	NewInstanceName  string
	NewInstanceDir   string
	ConfigDir        string
	AutoCompactStr   string
	DefaultEffort    string
	IdleCompactMode  string
	LaunchArgs       string
	CustomModels     string
	EnvText          string
	ShowAdvanced     bool
	Busy             bool
	FeedbackErr      string
	FeedbackMsg      string
}

// ProviderStatusState caches local Codex, Antigravity, and Claude provider status snapshots.
type ProviderStatusState struct {
	Catalog                  ProviderCatalog
	Daemon                   agentproto.DaemonStatus
	DaemonLoaded             bool
	DaemonLoading            bool
	DaemonUpdatedAt          time.Time
	DaemonErr                string
	Antigravity              agentproto.AntigravityStatus
	AntigravityLoaded        bool
	AntigravityLoading       bool
	AntigravityUpdatedAt     time.Time
	AntigravityAutoRefreshed bool
	AntigravityErr           string
	AntigravityCallbackIn    string
	AntigravityAutoOpened    string
	AgySettings              AntigravitySettingsFormState
	ClaudeLoaded             bool
	ClaudeSettings           ClaudeSettingsFormState
}

// CodexBinUIState holds local Codex runtime binary installation state and test dispatch hooks.
type CodexBinUIState struct {
	Binary                agentproto.ProviderBinaryState
	BinaryLoaded          bool
	BinaryLoading         bool
	BinaryReqBusy         bool
	BinaryModeDraft       string
	BinaryCustomPathDraft string
	BinaryPathDirty       bool
	BinaryCopiedUntil     time.Time
	RestartContinueSent   map[string]int64
	BinaryDispatchMain    func(func())
}

// AgyBinUIState holds local Antigravity & external CLI runtime loading flags.
type AgyBinUIState struct {
	AgyBinaryLoaded  bool
	AgyBinaryLoading bool
	AgyBinaryReqBusy bool
	ExtBinaryLoading bool
}
