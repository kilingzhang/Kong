package agentproto

import (
	"encoding/json"
	"slices"
	"strings"
)

// PiAuthProvider describes one credential entry stored by the Pi CLI.
// Token values are intentionally omitted from this wire type.
type PiAuthProvider struct {
	Provider string `json:"provider"`
	Type     string `json:"type,omitempty"`
}

// PiModelProvider describes one configured Pi model provider.
type PiModelProvider struct {
	Name       string `json:"name"`
	API        string `json:"api,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	ModelCount int    `json:"model_count"`
	HasAPIKey  bool   `json:"has_api_key,omitempty"`
}

// PiStatus is the safe, UI-facing view of a Pi installation and its local configuration.
type PiStatus struct {
	Installed       bool              `json:"installed"`
	Version         string            `json:"version,omitempty"`
	BinaryPath      string            `json:"binary_path,omitempty"`
	AuthStatus      string            `json:"auth_status,omitempty"`
	AuthProviders   []PiAuthProvider  `json:"auth_providers,omitempty"`
	ConfigDir       string            `json:"config_dir,omitempty"`
	AuthPath        string            `json:"auth_path,omitempty"`
	SettingsPath    string            `json:"settings_path,omitempty"`
	ModelsPath      string            `json:"models_path,omitempty"`
	DefaultProvider string            `json:"default_provider,omitempty"`
	DefaultModel    string            `json:"default_model,omitempty"`
	DefaultThinking string            `json:"default_thinking,omitempty"`
	ModelProviders  []PiModelProvider `json:"model_providers,omitempty"`
	Models          []ModelOption     `json:"models,omitempty"`
	Warnings        []string          `json:"warnings,omitempty"`
	Error           string            `json:"error,omitempty"`
}

// BuildPiProviderStatusSnapshot wraps PiStatus into the unified ProviderStatusSnapshot.
func BuildPiProviderStatusSnapshot(st PiStatus) ProviderStatusSnapshot {
	detail, _ := json.Marshal(st)
	ready := st.Installed && st.AuthStatus == ExternalCLIAuthAuthenticated && len(st.Models) > 0 && strings.TrimSpace(st.Error) == ""
	return ProviderStatusSnapshot{
		Driver:          EnginePi,
		InstanceID:      "pi:default",
		Running:         st.Installed,
		Installed:       st.Installed,
		Authenticated:   st.AuthStatus == ExternalCLIAuthAuthenticated,
		Ready:           ready,
		Version:         strings.TrimSpace(st.Version),
		BinaryPath:      strings.TrimSpace(st.BinaryPath),
		HasCapabilities: true,
		Capabilities:    DefaultCapabilitiesForEngine(EnginePi),
		Models:          CloneModelOptions(st.Models),
		Error:           strings.TrimSpace(st.Error),
		Detail:          detail,
	}
}

// ClonePiStatus returns a deep copy safe for sharing across UI state.
func ClonePiStatus(st PiStatus) PiStatus {
	out := st
	out.AuthProviders = slices.Clone(st.AuthProviders)
	out.ModelProviders = slices.Clone(st.ModelProviders)
	out.Models = CloneModelOptions(st.Models)
	out.Warnings = slices.Clone(st.Warnings)
	return out
}
