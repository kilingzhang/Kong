// Active spec: docs/specs/scheduling-and-sessions.md
// Package agentproto provides zero-dependency engine identifiers and
// declarative capability contracts shared across UI, client adapters, and L1/L2 drivers.
package agentproto

import "strings"

// Engine / vendor runtime identifiers.
const (
	EngineCodex       = "codex"
	EngineAntigravity = "antigravity"
	EngineClaude      = "claude"
	EngineOpenCode    = "opencode"
	EngineGrok        = "grok"
	EnginePi          = "pi"
	EngineKimi        = "kimi"
	EngineCursor      = "cursor"
	EngineFake        = "fake"
)

// Driver family identifiers used by ProviderDriver and ExecutionProfile.Driver.
const (
	DriverCodex  = "codex"
	DriverClaude = "claude"
	DriverACP    = "acp"
	DriverPi     = "pi"
	DriverRemote = "remote"
	DriverFake   = "fake"
)

// ProviderCapabilities declares runtime behaviors supported by a provider driver
// so UI views and session orchestration query capabilities instead of engine names.
//archlint:allow ARCH-STATE flat JSON-RPC provider capability wire schema
type ProviderCapabilities struct {
	SupportsNonDestructiveSteer   bool `json:"supports_non_destructive_steer,omitempty"`
	SupportsInSessionModelSwitch  bool `json:"supports_in_session_model_switch,omitempty"`
	SupportsDynamicMCP            bool `json:"supports_dynamic_mcp,omitempty"`
	SupportsNativeFork            bool `json:"supports_native_fork,omitempty"`
	SupportsManualCompact         bool `json:"supports_manual_compact,omitempty"`
	SupportsNativeReview          bool `json:"supports_native_review,omitempty"`
	SupportsTurnRollback          bool `json:"supports_turn_rollback,omitempty"`
	SupportsBackgroundTasks       bool `json:"supports_background_tasks,omitempty"`
	SupportsStopTask              bool `json:"supports_stop_task,omitempty"`
	SupportsExternalHistoryImport bool `json:"supports_external_history_import,omitempty"`
	SupportsRuntimeModeLimits     bool `json:"supports_runtime_mode_limits,omitempty"`
	SupportsMCPOAuth              bool `json:"supports_mcp_oauth,omitempty"`
	SupportsFastMode              bool `json:"supports_fast_mode,omitempty"`
	SupportsPromptUltrathink      bool `json:"supports_prompt_ultrathink,omitempty"`
	SupportsDeveloperInstructions bool `json:"supports_developer_instructions,omitempty"`
	PreserveBackgroundOnIdle      bool `json:"preserve_background_on_idle,omitempty"`
}

// NormalizeEngine maps raw or empty engine strings to a canonical runtime identifier.
func NormalizeEngine(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EngineAntigravity, "agy", "acp:antigravity", "acp:agy":
		return EngineAntigravity
	case EngineClaude, "claude:default":
		return EngineClaude
	case EngineOpenCode, "acp:opencode":
		return EngineOpenCode
	case EngineGrok, "acp:grok":
		return EngineGrok
	case EnginePi, "acp:pi", "pi:default":
		return EnginePi
	case EngineKimi, "acp:kimi":
		return EngineKimi
	case EngineCursor, "cursor-agent", "acp:cursor":
		return EngineCursor
	case EngineFake, "fake:default":
		return EngineFake
	default:
		return EngineCodex
	}
}

// DefaultCapabilitiesForEngine returns baseline declarative capabilities for an engine slug
// when a live ProviderStatusSnapshot has not supplied an explicit override yet.
func DefaultCapabilitiesForEngine(engine string) ProviderCapabilities {
	switch NormalizeEngine(engine) {
	case EngineClaude:
		return ProviderCapabilities{
			SupportsNonDestructiveSteer:   true,
			SupportsInSessionModelSwitch:  true,
			SupportsDynamicMCP:            true,
			SupportsManualCompact:         true,
			SupportsBackgroundTasks:       true,
			SupportsStopTask:              true,
			SupportsExternalHistoryImport: true,
			SupportsRuntimeModeLimits:     true,
			SupportsMCPOAuth:              true,
			SupportsFastMode:              true,
			SupportsPromptUltrathink:      true,
		}
	case EngineAntigravity:
		return ProviderCapabilities{
			SupportsInSessionModelSwitch:  true,
			SupportsDynamicMCP:            true,
			SupportsExternalHistoryImport: true,
			SupportsRuntimeModeLimits:     true,
		}
	case EnginePi:
		return ProviderCapabilities{
			SupportsInSessionModelSwitch: true,
			SupportsManualCompact:        true,
		}
	case EngineFake:
		return ProviderCapabilities{
			SupportsNonDestructiveSteer:   true,
			SupportsInSessionModelSwitch:  true,
			SupportsDynamicMCP:            true,
			SupportsNativeFork:            true,
			SupportsManualCompact:         true,
			SupportsNativeReview:          true,
			SupportsTurnRollback:          true,
			SupportsBackgroundTasks:       true,
			SupportsStopTask:              true,
			SupportsRuntimeModeLimits:     true,
			SupportsFastMode:              true,
			SupportsPromptUltrathink:      true,
		}
	case EngineOpenCode, EngineGrok, EngineKimi, EngineCursor:
		return ProviderCapabilities{
			SupportsInSessionModelSwitch: true,
			SupportsDynamicMCP:           true,
		}
	default:
		return ProviderCapabilities{
			SupportsNonDestructiveSteer:   true,
			SupportsInSessionModelSwitch:  true,
			SupportsDynamicMCP:            true,
			SupportsNativeFork:            true,
			SupportsManualCompact:         true,
			SupportsNativeReview:          true,
			SupportsTurnRollback:          true,
			SupportsBackgroundTasks:       true,
			SupportsExternalHistoryImport: true,
			SupportsFastMode:              true,
			SupportsDeveloperInstructions: true,
			PreserveBackgroundOnIdle:      true,
		}
	}
}
