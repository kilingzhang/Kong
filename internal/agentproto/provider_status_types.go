package agentproto

import (
	"encoding/json"
	"slices"
	"strings"
)

// ProviderStatusOptions configures a unified provider status or refresh query.
type ProviderStatusOptions struct {
	InstanceID    string `json:"instance_id,omitempty"`
	Cached        bool   `json:"cached,omitempty"`
	Force         bool   `json:"force,omitempty"`
	RefreshModels bool   `json:"refresh_models,omitempty"`
}

// ProviderSlashCommand describes one provider-advertised slash command for composer autocomplete.
type ProviderSlashCommand struct {
	Name         string `json:"name"`
	Description  string `json:"description,omitempty"`
	ArgumentHint string `json:"argument_hint,omitempty"`
}

// ProviderStatusSnapshot is the unified wire representation for any provider's readiness,
// capabilities, models, and engine-specific detail payload across desktop, mobile, and remote clients.
type ProviderStatusSnapshot struct {
	Driver                string                 `json:"driver"`
	InstanceID            string                 `json:"instance_id,omitempty"`
	Running               bool                   `json:"running"`
	Installed             bool                   `json:"installed"`
	Authenticated         bool                   `json:"authenticated"`
	Ready                 bool                   `json:"ready"`
	Version               string                 `json:"version,omitempty"`
	BinaryPath            string                 `json:"binary_path,omitempty"`
	HasCapabilities       bool                   `json:"has_capabilities,omitempty"`
	Capabilities          ProviderCapabilities   `json:"capabilities,omitempty"`
	Models                []ModelOption          `json:"models,omitempty"`
	SlashCommands         []ProviderSlashCommand `json:"slash_commands,omitempty"`
	SupportedRuntimeModes []string               `json:"supported_runtime_modes,omitempty"`
	Error                 string                 `json:"error,omitempty"`
	Detail                json.RawMessage        `json:"detail,omitempty"`
}

// ProviderRuntimeRestartResult reports what an on-demand runtime restart did.
// Deferred is true when work was in flight and the caller did not force it.
type ProviderRuntimeRestartResult struct {
	Driver    string `json:"driver"`
	Restarted bool   `json:"restarted"`
	Deferred  bool   `json:"deferred"`
}

// ProviderRuntimeRestartResponse pairs the restart outcome with a fresh status snapshot
// so clients can redraw pending-state badges from the post-restart truth.
type ProviderRuntimeRestartResponse struct {
	Result ProviderRuntimeRestartResult `json:"result"`
	Status ProviderStatusSnapshot       `json:"status"`
}

func hasProviderSlashCommand(cmds []string, want string) bool {
	for _, cmd := range cmds {
		name := strings.TrimPrefix(strings.TrimSpace(cmd), "/")
		if idx := strings.IndexAny(name, " \t"); idx >= 0 {
			name = name[:idx]
		}
		if strings.EqualFold(strings.TrimSpace(name), want) {
			return true
		}
	}
	return false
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
		Driver:          EngineCodex,
		InstanceID:      "codex:default",
		Running:         st.Running,
		Installed:       installed,
		Authenticated:   authed,
		Ready:           st.Running && authed && strings.TrimSpace(st.Error) == "",
		Version:         strings.TrimSpace(st.ServerVersion),
		BinaryPath:      strings.TrimSpace(st.CodexPath),
		HasCapabilities: true,
		Capabilities:    DefaultCapabilitiesForEngine(EngineCodex),
		Models:          CloneModelOptions(st.Models),
		SupportedRuntimeModes: []string{
			RuntimeModeFullAccess,
			RuntimeModeWorkspaceWrite,
			RuntimeModeReadOnly,
		},
		Error:  strings.TrimSpace(st.Error),
		Detail: detail,
	}
}

// BuildAntigravityProviderStatusSnapshot wraps AntigravityStatus into the unified ProviderStatusSnapshot.
func BuildAntigravityProviderStatusSnapshot(st AntigravityStatus) ProviderStatusSnapshot {
	detail, _ := json.Marshal(st)
	authed := st.Account.SignedIn
	caps := DefaultCapabilitiesForEngine(EngineAntigravity)
	if hasProviderSlashCommand(st.SlashCommands, "compact") {
		caps.SupportsManualCompact = true
	}
	return ProviderStatusSnapshot{
		Driver:                EngineAntigravity,
		InstanceID:            "acp:antigravity",
		Running:               st.Running,
		Installed:             st.Installed,
		Authenticated:         authed,
		Ready:                 st.Installed && authed && strings.TrimSpace(st.Error) == "",
		Version:               strings.TrimSpace(st.ServerVersion),
		BinaryPath:            strings.TrimSpace(st.BinaryPath),
		HasCapabilities:       true,
		Capabilities:          caps,
		Models:                CloneModelOptions(st.Models),
		SupportedRuntimeModes: slices.Clone(st.SupportedRuntimeModes),
		Error:                 strings.TrimSpace(st.Error),
		Detail:                detail,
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
		Driver:          EngineClaude,
		InstanceID:      inst,
		Running:         st.Installed,
		Installed:       st.Installed,
		Authenticated:   authed,
		Ready:           st.Installed && authed && strings.TrimSpace(st.Error) == "",
		Version:         strings.TrimSpace(st.Version),
		BinaryPath:      strings.TrimSpace(st.BinaryPath),
		HasCapabilities: true,
		Capabilities:    DefaultCapabilitiesForEngine(EngineClaude),
		Models:          CloneModelOptions(st.Models),
		SupportedRuntimeModes: []string{
			RuntimeModeFullAccess,
			RuntimeModeAuto,
			RuntimeModeWorkspaceWrite,
			RuntimeModeReadOnly,
		},
		Error:  strings.TrimSpace(st.Error),
		Detail: detail,
	}
}

// BuildExternalProviderStatusSnapshot builds a unified ProviderStatusSnapshot for generic external CLI/ACP/Pi engines.
func BuildExternalProviderStatusSnapshot(driver string, bin ProviderBinaryState, models []ModelOption) ProviderStatusSnapshot {
	eng := NormalizeEngine(driver)
	_, inst := DriverAndInstanceForEngine(eng)
	detail, _ := json.Marshal(bin)
	authed := bin.AuthStatus == "" || bin.AuthStatus == "authenticated"
	return ProviderStatusSnapshot{
		Driver:          eng,
		InstanceID:      inst,
		Running:         bin.Installed,
		Installed:       bin.Installed,
		Authenticated:   authed,
		Ready:           bin.Installed && authed && strings.TrimSpace(bin.ErrorDetail) == "",
		Version:         strings.TrimSpace(bin.InstalledVersion),
		BinaryPath:      strings.TrimSpace(bin.ExecutablePath),
		HasCapabilities: true,
		Capabilities:    DefaultCapabilitiesForEngine(eng),
		Models:          CloneModelOptions(models),
		Error:           strings.TrimSpace(bin.ErrorDetail),
		Detail:          detail,
	}
}

// ProviderTextGenRequest is the unified request for one-shot provider text generation.
type ProviderTextGenRequest = ClaudeTextGenRequest

// ProviderTextGenResult is the unified response for one-shot provider text generation.
type ProviderTextGenResult = ClaudeTextGenResult
