// Package agentproto provides zero-dependency engine identifiers and
// declarative capability contracts shared across UI, client adapters, and L1/L2 drivers.
// Active spec: docs/specs/scheduling-and-sessions.md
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
	DriverFake   = "fake"
)

// ProviderCapabilities declares runtime behaviors supported by a provider driver
// so UI views and session orchestration query capabilities instead of engine names.
//
//archlint:allow ARCH-STATE flat JSON-RPC provider capability wire schema
type ProviderCapabilities struct {
	SupportsNonDestructiveSteer     bool `json:"supports_non_destructive_steer,omitempty"`
	SupportsSelectionSwitchViaSteer bool `json:"supports_selection_switch_via_steer,omitempty"`
	SupportsInSessionModelSwitch    bool `json:"supports_in_session_model_switch,omitempty"`
	SupportsDynamicMCP              bool `json:"supports_dynamic_mcp,omitempty"`
	SupportsNativeFork              bool `json:"supports_native_fork,omitempty"`
	SupportsManualCompact           bool `json:"supports_manual_compact,omitempty"`
	SupportsNativeReview            bool `json:"supports_native_review,omitempty"`
	SupportsTurnRollback            bool `json:"supports_turn_rollback,omitempty"`
	SupportsBackgroundTasks         bool `json:"supports_background_tasks,omitempty"`
	SupportsStopTask                bool `json:"supports_stop_task,omitempty"`
	SupportsExternalHistoryImport   bool `json:"supports_external_history_import,omitempty"`
	SupportsRuntimeModeLimits       bool `json:"supports_runtime_mode_limits,omitempty"`
	SupportsMCPOAuth                bool `json:"supports_mcp_oauth,omitempty"`
	SupportsFastMode                bool `json:"supports_fast_mode,omitempty"`
	SupportsPromptUltrathink        bool `json:"supports_prompt_ultrathink,omitempty"`
	SupportsDeveloperInstructions   bool `json:"supports_developer_instructions,omitempty"`
	// SupportsBareTools: a session can run with Kong's tools only, without the
	// agent's own shell, files, and web search. A Bot talks on such an agent.
	SupportsBareTools bool `json:"supports_bare_tools,omitempty"`
	// SupportsBaseInstructions tells that a conversation can run on a system
	// prompt of Kong's in place of the engine's own.
	SupportsBaseInstructions bool `json:"supports_base_instructions,omitempty"`
	SupportsHooks            bool `json:"supports_hooks,omitempty"`
	PreserveBackgroundOnIdle bool `json:"preserve_background_on_idle,omitempty"`
}

// ParseEngine maps a canonical engine slug or supported alias to its canonical runtime identifier.
// It returns ("", false) when raw is empty or unrecognized instead of silently defaulting to Codex.
func ParseEngine(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EngineCodex, "codex:default":
		return EngineCodex, true
	case EngineAntigravity, "agy", "acp:antigravity", "acp:agy":
		return EngineAntigravity, true
	case EngineClaude, "claude:default":
		return EngineClaude, true
	case EngineOpenCode, "acp:opencode":
		return EngineOpenCode, true
	case EngineGrok, "acp:grok":
		return EngineGrok, true
	case EnginePi, "acp:pi", "pi:default":
		return EnginePi, true
	case EngineKimi, "acp:kimi":
		return EngineKimi, true
	case EngineCursor, "cursor-agent", "acp:cursor":
		return EngineCursor, true
	case EngineFake, "fake:default":
		return EngineFake, true
	default:
		return "", false
	}
}

// NormalizeEngine maps raw or empty engine strings to a canonical runtime identifier,
// falling back to EngineCodex for unrecognized inputs.
func NormalizeEngine(raw string) string {
	if eng, ok := ParseEngine(raw); ok {
		return eng
	}
	return EngineCodex
}

// DefaultCapabilitiesForEngine returns baseline declarative capabilities for an engine slug
// when a live ProviderStatusSnapshot has not supplied an explicit override yet.
func DefaultCapabilitiesForEngine(engine string) ProviderCapabilities {
	switch NormalizeEngine(engine) {
	case EngineClaude:
		return ProviderCapabilities{
			SupportsNonDestructiveSteer:     true,
			SupportsSelectionSwitchViaSteer: true,
			SupportsInSessionModelSwitch:    true,
			SupportsDynamicMCP:              true,
			SupportsManualCompact:           true,
			SupportsBackgroundTasks:         true,
			SupportsStopTask:                true,
			SupportsExternalHistoryImport:   true,
			SupportsRuntimeModeLimits:       true,
			SupportsMCPOAuth:                true,
			SupportsFastMode:                true,
			SupportsPromptUltrathink:        true,
			SupportsBaseInstructions:        true,
			SupportsBareTools:               true,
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
			SupportsNonDestructiveSteer:     true,
			SupportsSelectionSwitchViaSteer: true,
			SupportsInSessionModelSwitch:    true,
			SupportsDynamicMCP:              true,
			SupportsNativeFork:              true,
			SupportsManualCompact:           true,
			SupportsNativeReview:            true,
			SupportsTurnRollback:            true,
			SupportsBackgroundTasks:         true,
			SupportsStopTask:                true,
			SupportsRuntimeModeLimits:       true,
			SupportsFastMode:                true,
			SupportsPromptUltrathink:        true,
			SupportsBareTools:               true,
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
			SupportsBaseInstructions:      true,
			SupportsHooks:                 true,
			PreserveBackgroundOnIdle:      true,
			SupportsBareTools:             true,
		}
	}
}
