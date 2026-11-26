package agentsvc

import (
	"encoding/json"
	"strings"
)

// ProviderCapabilities declares runtime behaviors supported by a ProviderDriver so core
// session orchestration queries capabilities instead of switching on engine names.
type ProviderCapabilities struct {
	SupportsNonDestructiveSteer  bool `json:"supports_non_destructive_steer,omitempty"`
	SupportsInSessionModelSwitch bool `json:"supports_in_session_model_switch,omitempty"`
	SupportsDynamicMCP           bool `json:"supports_dynamic_mcp,omitempty"`
	SupportsNativeFork           bool `json:"supports_native_fork,omitempty"`
	SupportsManualCompact        bool `json:"supports_manual_compact,omitempty"`
	// DriverManagedTurnLifecycle indicates the driver's StartTurn/SteerTurn/InterruptTurn
	// owns turn-start store updates, user item emission, and event fan-out internally.
	DriverManagedTurnLifecycle bool `json:"-"`
}

// ProviderStatusOptions configures a unified provider status or refresh query.
type ProviderStatusOptions struct {
	InstanceID    string `json:"instance_id,omitempty"`
	Cached        bool   `json:"cached,omitempty"`
	Force         bool   `json:"force,omitempty"`
	RefreshModels bool   `json:"refresh_models,omitempty"`
}

// ProviderStatusSnapshot is the unified wire representation for any provider's readiness,
// models, and engine-specific detail payload across desktop, mobile, and remote clients.
type ProviderStatusSnapshot struct {
	Driver        string          `json:"driver"`
	InstanceID    string          `json:"instance_id,omitempty"`
	Running       bool            `json:"running"`
	Installed     bool            `json:"installed"`
	Authenticated bool            `json:"authenticated"`
	Ready         bool            `json:"ready"`
	Version       string          `json:"version,omitempty"`
	BinaryPath    string          `json:"binary_path,omitempty"`
	Models        []ModelOption   `json:"models,omitempty"`
	Error         string          `json:"error,omitempty"`
	Detail        json.RawMessage `json:"detail,omitempty"`
}

// DecodeProviderStatusDetail decodes snap.Detail into T when present.
func DecodeProviderStatusDetail[T any](snap ProviderStatusSnapshot) (T, bool) {
	var out T
	if len(snap.Detail) == 0 {
		return out, false
	}
	if err := json.Unmarshal(snap.Detail, &out); err != nil {
		return out, false
	}
	return out, true
}

// BuildCodexProviderStatusSnapshot wraps DaemonStatus into the unified ProviderStatusSnapshot.
func BuildCodexProviderStatusSnapshot(st DaemonStatus) ProviderStatusSnapshot {
	detail, _ := json.Marshal(st)
	installed := st.Running || strings.TrimSpace(st.CodexPath) != "" || strings.TrimSpace(st.ServerVersion) != ""
	authed := st.Account.SignedIn || !st.Account.RequiresOpenaiAuth
	return ProviderStatusSnapshot{
		Driver:        EngineCodex,
		InstanceID:    "codex:default",
		Running:       st.Running,
		Installed:     installed,
		Authenticated: authed,
		Ready:         st.Running && authed && strings.TrimSpace(st.Error) == "",
		Version:       strings.TrimSpace(st.ServerVersion),
		BinaryPath:    strings.TrimSpace(st.CodexPath),
		Models:        cloneModelOptions(st.Models),
		Error:         strings.TrimSpace(st.Error),
		Detail:        detail,
	}
}

// BuildAntigravityProviderStatusSnapshot wraps AntigravityStatus into the unified ProviderStatusSnapshot.
func BuildAntigravityProviderStatusSnapshot(st AntigravityStatus) ProviderStatusSnapshot {
	detail, _ := json.Marshal(st)
	authed := st.Account.SignedIn
	return ProviderStatusSnapshot{
		Driver:        EngineAntigravity,
		InstanceID:    "acp:antigravity",
		Running:       st.Running,
		Installed:     st.Installed,
		Authenticated: authed,
		Ready:         st.Installed && authed && strings.TrimSpace(st.Error) == "",
		Version:       strings.TrimSpace(st.ServerVersion),
		BinaryPath:    strings.TrimSpace(st.BinaryPath),
		Models:        cloneModelOptions(st.Models),
		Error:         strings.TrimSpace(st.Error),
		Detail:        detail,
	}
}

// BuildClaudeProviderStatusSnapshot wraps ClaudeStatus into the unified ProviderStatusSnapshot.
func BuildClaudeProviderStatusSnapshot(instanceID string, st ClaudeStatus) ProviderStatusSnapshot {
	detail, _ := json.Marshal(st)
	inst := strings.TrimSpace(instanceID)
	if inst == "" {
		inst = "claude:default"
	}
	authed := st.AuthStatus == "authenticated" || st.Account.SignedIn
	return ProviderStatusSnapshot{
		Driver:        EngineClaude,
		InstanceID:    inst,
		Running:       st.Installed,
		Installed:     st.Installed,
		Authenticated: authed,
		Ready:         st.Installed && authed && strings.TrimSpace(st.Error) == "",
		Version:       strings.TrimSpace(st.Version),
		BinaryPath:    strings.TrimSpace(st.BinaryPath),
		Models:        cloneModelOptions(st.Models),
		Error:         strings.TrimSpace(st.Error),
		Detail:        detail,
	}
}

// BuildExternalProviderStatusSnapshot builds a unified ProviderStatusSnapshot for generic external CLI/ACP/Pi engines.
func BuildExternalProviderStatusSnapshot(driver string, bin CodexBinaryState, models []ModelOption) ProviderStatusSnapshot {
	eng := NormalizeEngine(driver)
	_, inst := DriverAndInstanceForEngine(eng)
	detail, _ := json.Marshal(bin)
	authed := bin.AuthStatus == "" || bin.AuthStatus == "authenticated"
	return ProviderStatusSnapshot{
		Driver:        eng,
		InstanceID:    inst,
		Running:       bin.Installed,
		Installed:     bin.Installed,
		Authenticated: authed,
		Ready:         bin.Installed && authed && strings.TrimSpace(bin.ErrorDetail) == "",
		Version:       strings.TrimSpace(bin.InstalledVersion),
		BinaryPath:    strings.TrimSpace(bin.ExecutablePath),
		Models:        cloneModelOptions(models),
		Error:         strings.TrimSpace(bin.ErrorDetail),
		Detail:        detail,
	}
}

// ProviderTextGenRequest is the unified request for one-shot provider text generation.
type ProviderTextGenRequest = ClaudeTextGenRequest

// ProviderTextGenResult is the unified response for one-shot provider text generation.
type ProviderTextGenResult = ClaudeTextGenResult
