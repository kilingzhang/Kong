package kongproto

import (
	"maps"
	"slices"
	"strings"
)

const (
	AIProtocolOpenAICompatible = "openai_compatible"
	AIProtocolSystemOne        = "systemone"

	DefaultSystemOneURL       = "http://127.0.0.1:3425/v1/systemone"
	DefaultSystemOneModel     = "typesafe/jev-latest"
	DefaultSystemOneTimeoutMs = 1800
	MinSystemOneTimeoutMs     = 300
	MaxSystemOneTimeoutMs     = 30000

	TranslationProviderCustom  = ""
	TranslationProviderDefault = "default"
)

// AIProviderConfig configures one model API endpoint owned by a Kong node.
// APIKey is write-only on config.node.set RPC input and stored only in the
// node's 0600 secret store.
type AIProviderConfig struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Protocol        string `json:"protocol"`
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"base_url"`
	DefaultModel    string `json:"default_model,omitempty"`
	AllowMeshBorrow bool   `json:"allow_mesh_borrow,omitempty"`
	HasAPIKey       bool   `json:"has_api_key,omitempty"`
	APIKey          string `json:"api_key,omitempty"`
	ClearAPIKey     bool   `json:"clear_api_key,omitempty"`
	// BackgroundModel names the model for small background tasks such as
	// session titles and prompt suggestions. Empty falls back to DefaultModel.
	BackgroundModel string `json:"background_model,omitempty"`
}

// SystemOneConfig configures this node's optional SystemOne Noul endpoint.
// Token is write-only on config.node.set RPC input and stored only in the
// node's 0600 secret store.
type SystemOneConfig struct {
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint,omitempty"`
	Model      string `json:"model,omitempty"`
	TimeoutMs  int    `json:"timeout_ms,omitempty"`
	HasToken   bool   `json:"has_token,omitempty"`
	Token      string `json:"token,omitempty"`
	ClearToken bool   `json:"clear_token,omitempty"`
}

// NodeAIConfig stores per-node AI provider endpoints and SystemOne settings.
type NodeAIConfig struct {
	DefaultProviderID string             `json:"default_provider_id,omitempty"`
	Providers         []AIProviderConfig `json:"providers,omitempty"`
	SystemOne         SystemOneConfig    `json:"systemone,omitempty"`
}

// ResolvedTranslationBackend describes the effective endpoint, model, and
// enablement resolved from NodeConfig.Translation and NodeConfig.AI.
type ResolvedTranslationBackend struct {
	UsingProvider   bool
	Enabled         bool
	AllowMeshBorrow bool
	HasAPIKey       bool
	MissingProvider bool
	ProviderID      string
	ProviderName    string
	BaseURL         string
	Model           string
}

// ResolveAIProvider resolves ref against ai.Providers. Passing "default"
// resolves DefaultProviderID, or falls back to the first enabled provider, or
// the first configured provider.
func ResolveAIProvider(ai NodeAIConfig, ref string) (AIProviderConfig, bool) {
	id := strings.TrimSpace(ref)
	if id == "" || len(ai.Providers) == 0 {
		return AIProviderConfig{}, false
	}
	if id == TranslationProviderDefault {
		if defID := strings.TrimSpace(ai.DefaultProviderID); defID != "" {
			for _, p := range ai.Providers {
				if strings.TrimSpace(p.ID) == defID {
					return p, true
				}
			}
		}
		for _, p := range ai.Providers {
			if p.Enabled {
				return p, true
			}
		}
		return ai.Providers[0], true
	}
	for _, p := range ai.Providers {
		if strings.TrimSpace(p.ID) == id {
			return p, true
		}
	}
	return AIProviderConfig{}, false
}

// ResolveTranslationBackend computes the effective local translation backend
// from nc.Translation and (when bound) nc.AI.
func ResolveTranslationBackend(nc NodeConfig) ResolvedTranslationBackend {
	provRef := strings.TrimSpace(nc.Translation.ProviderID)
	if provRef == TranslationProviderCustom {
		base := strings.TrimRight(strings.TrimSpace(nc.Translation.BaseURL), "/")
		if base == "" {
			base = DefaultTranslateBaseURL
		}
		return ResolvedTranslationBackend{
			UsingProvider:   false,
			Enabled:         nc.Translation.Enabled,
			AllowMeshBorrow: nc.Translation.AllowMeshBorrow,
			HasAPIKey:       nc.Translation.HasAPIKey,
			BaseURL:         base,
			Model:           strings.TrimSpace(nc.Translation.Model),
		}
	}
	p, ok := ResolveAIProvider(nc.AI, provRef)
	if !ok {
		return ResolvedTranslationBackend{
			UsingProvider:   true,
			MissingProvider: true,
			ProviderID:      provRef,
		}
	}
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	model := strings.TrimSpace(nc.Translation.Model)
	if model == "" {
		model = strings.TrimSpace(p.DefaultModel)
	}
	return ResolvedTranslationBackend{
		UsingProvider:   true,
		Enabled:         p.Enabled && base != "",
		AllowMeshBorrow: p.Enabled && p.AllowMeshBorrow && nc.Translation.AllowMeshBorrow,
		HasAPIKey:       p.HasAPIKey,
		ProviderID:      strings.TrimSpace(p.ID),
		ProviderName:    strings.TrimSpace(p.Name),
		BaseURL:         base,
		Model:           model,
	}
}

// CloneNodeConfig returns a copy of nc whose slice and map fields do not alias
// the source struct.
func CloneNodeConfig(nc NodeConfig) NodeConfig {
	nc.Network.IrohRelays = slices.Clone(nc.Network.IrohRelays)
	nc.Integrations.FavoriteModels = slices.Clone(nc.Integrations.FavoriteModels)
	nc.Translation.Plugin.AgentOverrides = maps.Clone(nc.Translation.Plugin.AgentOverrides)
	nc.Translation.Plugin.SessionOverrides = maps.Clone(nc.Translation.Plugin.SessionOverrides)
	nc.AI.Providers = slices.Clone(nc.AI.Providers)
	return nc
}

// StripNodeConfigSecrets clears all write-only secrets and clear flags from nc.
func StripNodeConfigSecrets(nc *NodeConfig) {
	if nc == nil {
		return
	}
	nc.Network.AuthKey = ""
	nc.Translation.APIKey = ""
	nc.Translation.ClearAPIKey = false
	for i := range nc.AI.Providers {
		nc.AI.Providers[i].APIKey = ""
		nc.AI.Providers[i].ClearAPIKey = false
	}
	nc.AI.SystemOne.Token = ""
	nc.AI.SystemOne.ClearToken = false
}
