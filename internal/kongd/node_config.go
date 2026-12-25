//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

	"kong/internal/aiprovider"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/translate"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/netproxy"
)

const (
	nodeConfigKey  = "node_config"
	nodeSecretsKey = "node_secrets"
)

type nodeSecretsFile struct {
	Version           int               `json:"version"`
	TranslationAPIKey string            `json:"translation_api_key,omitempty"`
	AIProviderAPIKeys map[string]string `json:"ai_provider_api_keys,omitempty"`
	SystemOneToken    string            `json:"systemone_token,omitempty"`
}

func (s *Server) loadNodeSecretsLocked() nodeSecretsFile {
	if s.docs.nodeSecretsLoaded {
		return s.docs.nodeSecrets
	}
	s.docs.nodeSecretsLoaded = true
	var sec nodeSecretsFile
	sec.Version = 1
	if s.db != nil {
		_, _, _ = s.db.GetConfigJSON(nodeSecretsKey, &sec)
	}
	s.docs.nodeSecrets = sec
	return s.docs.nodeSecrets
}

func (s *Server) saveNodeSecretsLocked(sec nodeSecretsFile) error {
	sec.Version = 1
	if s.db != nil {
		if err := s.db.PutConfigJSON(nodeSecretsKey, 1, s.hostID, time.Now().UnixMilli(), sec); err != nil {
			return err
		}
	}
	s.docs.nodeSecrets = sec
	s.docs.nodeSecretsLoaded = true
	return nil
}

// TranslationAPIKey returns this node's local translation gateway API key from
// the 0600 node secret store.
func (s *Server) TranslationAPIKey() string {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return strings.TrimSpace(s.loadNodeSecretsLocked().TranslationAPIKey)
}

// SetTranslationAPIKey persists or clears this node's local translation API key.
func (s *Server) SetTranslationAPIKey(key string) error {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	sec := s.loadNodeSecretsLocked()
	clean := strings.TrimSpace(key)
	if sec.TranslationAPIKey == clean {
		return nil
	}
	sec.TranslationAPIKey = clean
	return s.saveNodeSecretsLocked(sec)
}

// AIProviderAPIKey returns the node-local API key for providerID from the 0600 secret store.
func (s *Server) AIProviderAPIKey(providerID string) string {
	id := strings.TrimSpace(providerID)
	if id == "" {
		return ""
	}
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return strings.TrimSpace(s.loadNodeSecretsLocked().AIProviderAPIKeys[id])
}

// AIProviderAPIKeysSnapshot returns a cloned map of stored provider API keys.
func (s *Server) AIProviderAPIKeysSnapshot() map[string]string {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return maps.Clone(s.loadNodeSecretsLocked().AIProviderAPIKeys)
}

// SystemOneToken returns this node's SystemOne bearer token from the 0600 secret store.
func (s *Server) SystemOneToken() string {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	return strings.TrimSpace(s.loadNodeSecretsLocked().SystemOneToken)
}

func applyNodeSecretMetadataLocked(cfg *kongproto.NodeConfig, sec nodeSecretsFile) {
	if cfg == nil {
		return
	}
	kongproto.StripNodeConfigSecrets(cfg)
	cfg.Translation.HasAPIKey = strings.TrimSpace(sec.TranslationAPIKey) != ""
	for i := range cfg.AI.Providers {
		id := strings.TrimSpace(cfg.AI.Providers[i].ID)
		cfg.AI.Providers[i].HasAPIKey = id != "" && strings.TrimSpace(sec.AIProviderAPIKeys[id]) != ""
	}
	cfg.AI.SystemOne.HasToken = strings.TrimSpace(sec.SystemOneToken) != ""
}

func (s *Server) loadNodeConfigLocked() kongproto.NodeConfig {
	if s.docs.nodeConfigLoaded {
		return s.nodeConfig
	}
	s.docs.nodeConfigLoaded = true
	defNet := defaultServerSettings()
	if s.settings.Hostname != "" {
		defNet = s.settings
	}
	cfg := kongproto.DefaultNodeConfig(defNet)
	if s.db != nil {
		if _, ok, err := s.db.GetConfigJSON(nodeConfigKey, &cfg); err == nil && ok {
			kongrpc.NormalizeNodeConfig(&cfg)
		} else {
			cfg = kongproto.DefaultNodeConfig(defNet)
		}
		// One-time adoption: if this host previously recorded onboarding completion
		// or favorite models in its own MeshProfile before they moved to machine-local
		// NodeConfig, preserve them locally without trusting another peer's MeshProfile.
		if !cfg.OnboardingCompleted || len(cfg.Integrations.FavoriteModels) == 0 {
			var rawMesh struct {
				OriginHostID string `json:"origin_host_id"`
				Interface    struct {
					OnboardingCompleted bool     `json:"onboarding_completed"`
					FavoriteModels      []string `json:"favorite_models"`
				} `json:"interface"`
			}
			if _, ok, err := s.db.GetConfigJSON(meshProfileConfigKey, &rawMesh); err == nil && ok {
				if strings.TrimSpace(rawMesh.OriginHostID) != "" && strings.TrimSpace(rawMesh.OriginHostID) == strings.TrimSpace(s.hostID) {
					adopted := false
					adoptedFavs := false
					if !cfg.OnboardingCompleted && rawMesh.Interface.OnboardingCompleted {
						cfg.OnboardingCompleted = true
						adopted = true
					}
					if len(cfg.Integrations.FavoriteModels) == 0 && len(rawMesh.Interface.FavoriteModels) > 0 {
						cfg.Integrations.FavoriteModels = append([]string(nil), rawMesh.Interface.FavoriteModels...)
						kongrpc.NormalizeNodeConfig(&cfg)
						if len(cfg.Integrations.FavoriteModels) > 0 {
							adopted = true
							adoptedFavs = true
						}
					}
					if adopted {
						if cfg.Revision == 0 {
							cfg.Revision = 1
						}
						if cfg.UpdatedAtUnixMs == 0 {
							cfg.UpdatedAtUnixMs = time.Now().UnixMilli()
						}
						_ = s.saveNodeConfigLocked(cfg)
						if adoptedFavs {
							var rawMP kongproto.MeshProfile
							if _, mpOK, mpErr := s.db.GetConfigJSON(meshProfileConfigKey, &rawMP); mpErr == nil && mpOK {
								rawMP.Interface.FavoriteModels = nil
								kongrpc.NormalizeMeshProfile(&rawMP)
								rev := rawMP.Revision
								if rev == 0 {
									rev = 1
								}
								_ = s.db.PutConfigJSON(meshProfileConfigKey, int64(rev), rawMP.OriginHostID, rawMP.UpdatedAtUnixMs, rawMP)
								s.meshProfile.Interface.FavoriteModels = nil
							}
						}
					}
				}
			}
		}
		// One-time adoption: Phrase Translate presentation settings used to live
		// in the replicated MeshProfile. Each node keeps its own last synced copy
		// in the local config store, so adopt that local copy and never let a
		// peer's profile decide this device's settings afterward.
		if !cfg.Translation.Plugin.Configured {
			var rawMesh struct {
				Translation struct {
					Enabled          bool            `json:"enabled"`
					DefaultEnabled   *bool           `json:"default_enabled"`
					SourceLang       string          `json:"source_lang"`
					TargetLang       string          `json:"target_lang"`
					ReadingMode      string          `json:"reading_mode"`
					LearningEnabled  bool            `json:"learning_enabled"`
					LearningExpanded bool            `json:"learning_expanded"`
					AgentOverrides   map[string]bool `json:"agent_overrides"`
					SessionOverrides map[string]bool `json:"session_overrides"`
				} `json:"translation"`
			}
			if _, ok, err := s.db.GetConfigJSON(meshProfileConfigKey, &rawMesh); err == nil {
				if ok {
					tr := &cfg.Translation
					tr.Plugin.Enabled = rawMesh.Translation.Enabled
					if rawMesh.Translation.DefaultEnabled != nil {
						tr.Plugin.DefaultEnabled = *rawMesh.Translation.DefaultEnabled
					}
					tr.Plugin.SourceLang = rawMesh.Translation.SourceLang
					tr.Plugin.TargetLang = rawMesh.Translation.TargetLang
					tr.Plugin.ReadingMode = rawMesh.Translation.ReadingMode
					tr.Plugin.LearningEnabled = rawMesh.Translation.LearningEnabled
					tr.Plugin.LearningExpanded = rawMesh.Translation.LearningExpanded
					tr.Plugin.AgentOverrides = rawMesh.Translation.AgentOverrides
					tr.Plugin.SessionOverrides = rawMesh.Translation.SessionOverrides
				}
				cfg.Translation.Plugin.Configured = true
				kongrpc.NormalizeNodeConfig(&cfg)
				if cfg.Revision == 0 {
					cfg.Revision = 1
				}
				if cfg.UpdatedAtUnixMs == 0 {
					cfg.UpdatedAtUnixMs = time.Now().UnixMilli()
				}
				_ = s.saveNodeConfigLocked(cfg)
			}
		}
	}
	// Never keep write-only secrets in NodeConfig struct memory or JSON.
	applyNodeSecretMetadataLocked(&cfg, s.loadNodeSecretsLocked())
	s.nodeConfig = cfg
	return s.nodeConfig
}

// TranslationConfigSnapshot returns this node's translation backend and plugin
// settings with override maps cloned for lock-free readers.
func (s *Server) TranslationConfigSnapshot() kongproto.NodeTranslationServiceConfig {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	tr := s.loadNodeConfigLocked().Translation
	tr.Plugin.AgentOverrides = maps.Clone(tr.Plugin.AgentOverrides)
	tr.Plugin.SessionOverrides = maps.Clone(tr.Plugin.SessionOverrides)
	return tr
}

// followCLIUpdatePolicy makes every agent CLI on this node follow the node
// config's update setting.
func (s *Server) followCLIUpdatePolicy(ctx context.Context) {
	if s.agent == nil {
		return
	}
	s.docs.configMu.Lock()
	integ := s.loadNodeConfigLocked().Integrations
	s.docs.configMu.Unlock()
	s.agent.ConfigureCLIUpdatePolicy(ctx, integ.RuntimeUpdatePolicy, integ.RuntimeCheckIntervalHours)
}

func (s *Server) saveNodeConfigLocked(cfg kongproto.NodeConfig) error {
	cfg = kongproto.CloneNodeConfig(cfg)
	kongrpc.NormalizeNodeConfig(&cfg)
	applyNodeSecretMetadataLocked(&cfg, s.loadNodeSecretsLocked())

	if s.db != nil {
		rev := cfg.Revision
		if rev == 0 {
			rev = 1
		}
		if err := s.db.PutConfigJSON(nodeConfigKey, int64(rev), s.hostID, cfg.UpdatedAtUnixMs, cfg); err != nil {
			return err
		}
	}
	s.nodeConfig = cfg
	s.docs.nodeConfigLoaded = true
	return nil
}

// RedactedNodeConfig returns this node's NodeConfig with secret presence flags
// populated and write-only secrets cleared.
func (s *Server) RedactedNodeConfig() kongproto.NodeConfig {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	cfg := kongproto.CloneNodeConfig(s.loadNodeConfigLocked())
	cfg.Network = s.currentNetworkSettingsSnapshot()
	applyNodeSecretMetadataLocked(&cfg, s.loadNodeSecretsLocked())
	return cfg
}

func (s *Server) currentNetworkSettingsSnapshot() kongproto.ServerSettings {
	s.mu.Lock()
	st := s.settings
	s.mu.Unlock()
	if st.Hostname == "" {
		return defaultServerSettings()
	}
	return st
}

type nodeSecretMutationInput struct {
	aiAbsent          bool
	providers         []kongproto.AIProviderConfig
	newAPIKey         string
	clearAPIKey       bool
	newProviderKeys   map[string]string
	clearProviderKeys map[string]bool
	newSysToken       string
	clearSysToken     bool
}

func applyNodeSecretMutations(sec *nodeSecretsFile, in nodeSecretMutationInput) bool {
	if sec == nil {
		return false
	}
	changed := false
	if in.clearAPIKey {
		if sec.TranslationAPIKey != "" {
			sec.TranslationAPIKey = ""
			changed = true
		}
	} else if in.newAPIKey != "" && sec.TranslationAPIKey != in.newAPIKey {
		sec.TranslationAPIKey = in.newAPIKey
		changed = true
	}

	for id := range in.clearProviderKeys {
		if sec.AIProviderAPIKeys != nil && sec.AIProviderAPIKeys[id] != "" {
			delete(sec.AIProviderAPIKeys, id)
			changed = true
		}
	}
	for id, k := range in.newProviderKeys {
		if sec.AIProviderAPIKeys == nil {
			sec.AIProviderAPIKeys = make(map[string]string)
		}
		if sec.AIProviderAPIKeys[id] != k {
			sec.AIProviderAPIKeys[id] = k
			changed = true
		}
	}
	if !in.aiAbsent && len(sec.AIProviderAPIKeys) > 0 {
		keep := make(map[string]bool, len(in.providers))
		for _, p := range in.providers {
			if id := strings.TrimSpace(p.ID); id != "" {
				keep[id] = true
			}
		}
		for id := range sec.AIProviderAPIKeys {
			if !keep[id] {
				delete(sec.AIProviderAPIKeys, id)
				changed = true
			}
		}
	}

	if in.clearSysToken {
		if sec.SystemOneToken != "" {
			sec.SystemOneToken = ""
			changed = true
		}
	} else if in.newSysToken != "" && sec.SystemOneToken != in.newSysToken {
		sec.SystemOneToken = in.newSysToken
		changed = true
	}
	return changed
}

func nodeConfigContentEqual(a, b kongproto.NodeConfig) bool {
	a = kongproto.CloneNodeConfig(a)
	b = kongproto.CloneNodeConfig(b)
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	kongproto.StripNodeConfigSecrets(&a)
	kongproto.StripNodeConfigSecrets(&b)
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
}

func nodeAIConfigZero(ai kongproto.NodeAIConfig) bool {
	return strings.TrimSpace(ai.DefaultProviderID) == "" &&
		len(ai.Providers) == 0 &&
		!ai.SystemOne.Enabled &&
		strings.TrimSpace(ai.SystemOne.Endpoint) == "" &&
		strings.TrimSpace(ai.SystemOne.Model) == "" &&
		ai.SystemOne.TimeoutMs == 0 &&
		strings.TrimSpace(ai.SystemOne.Token) == "" &&
		!ai.SystemOne.ClearToken
}

// nodeTranslationPluginZero reports whether p carries no Phrase Translate
// settings. Clients older than the per-device plugin section send exactly
// this, and must not wipe settings this device already chose.
func nodeTranslationPluginZero(p kongproto.NodeTranslationPluginConfig) bool {
	return !p.Configured && !p.Enabled && !p.DefaultEnabled &&
		p.SourceLang == "" && p.TargetLang == "" && p.ReadingMode == "" &&
		!p.LearningEnabled && !p.LearningExpanded &&
		len(p.AgentOverrides) == 0 && len(p.SessionOverrides) == 0
}

func extractAndValidateNodeConfigInputs(incoming *kongproto.NodeConfig) (nodeSecretMutationInput, *kongproto.APIError) {
	if rawURL := strings.TrimSpace(incoming.Translation.BaseURL); rawURL != "" {
		normURL, err := translate.ValidateBaseURL(rawURL)
		if err != nil {
			return nodeSecretMutationInput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		incoming.Translation.BaseURL = normURL
	}
	for i := range incoming.AI.Providers {
		if rawURL := strings.TrimSpace(incoming.AI.Providers[i].BaseURL); rawURL != "" {
			normURL, err := aiprovider.ValidateEndpointURL(rawURL, "AI provider base URL")
			if err != nil {
				return nodeSecretMutationInput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
			incoming.AI.Providers[i].BaseURL = normURL
		}
	}
	if rawEP := strings.TrimSpace(incoming.AI.SystemOne.Endpoint); rawEP != "" {
		normEP, err := aiprovider.ValidateEndpointURL(rawEP, "SystemOne endpoint")
		if err != nil {
			return nodeSecretMutationInput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		incoming.AI.SystemOne.Endpoint = normEP
	}
	if strings.EqualFold(strings.TrimSpace(incoming.Proxy.Mode), kongproto.ProxyModeManual) && strings.TrimSpace(incoming.Proxy.URL) != "" {
		normProxyURL, err := netproxy.ValidateManualURL(incoming.Proxy.URL)
		if err != nil {
			return nodeSecretMutationInput{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		incoming.Proxy.URL = normProxyURL
	}

	secIn := nodeSecretMutationInput{
		newAPIKey:     strings.TrimSpace(incoming.Translation.APIKey),
		clearAPIKey:   incoming.Translation.ClearAPIKey,
		newSysToken:   strings.TrimSpace(incoming.AI.SystemOne.Token),
		clearSysToken: incoming.AI.SystemOne.ClearToken,
	}
	for i := range incoming.AI.Providers {
		id := strings.TrimSpace(incoming.AI.Providers[i].ID)
		if id == "" {
			continue
		}
		if k := strings.TrimSpace(incoming.AI.Providers[i].APIKey); k != "" {
			if secIn.newProviderKeys == nil {
				secIn.newProviderKeys = make(map[string]string)
			}
			secIn.newProviderKeys[id] = k
		} else if incoming.AI.Providers[i].ClearAPIKey {
			if secIn.clearProviderKeys == nil {
				secIn.clearProviderKeys = make(map[string]bool)
			}
			secIn.clearProviderKeys[id] = true
		}
	}
	return secIn, nil
}

func (s *Server) updateNodeConfig(ctx context.Context, incoming kongproto.NodeConfig) (kongproto.NodeConfig, *kongproto.APIError) {
	incoming = kongproto.CloneNodeConfig(incoming)
	pluginAbsent := nodeTranslationPluginZero(incoming.Translation.Plugin)
	aiAbsent := nodeAIConfigZero(incoming.AI)
	limitsRefreshAbsent := incoming.Usage.LimitsRefreshMinutes == 0
	secIn, apiErr := extractAndValidateNodeConfigInputs(&incoming)
	if apiErr != nil {
		return kongproto.NodeConfig{}, apiErr
	}
	secIn.aiAbsent = aiAbsent

	// Preserve existing network settings if caller sent zero-value Network block.
	if strings.TrimSpace(incoming.Network.Hostname) == "" && strings.TrimSpace(incoming.Network.ControlURL) == "" {
		incoming.Network = s.currentNetworkSettingsSnapshot()
	} else {
		incoming.Network.Hostname = strings.TrimSpace(incoming.Network.Hostname)
		incoming.Network.ControlURL = strings.TrimRight(strings.TrimSpace(incoming.Network.ControlURL), "/")
		if incoming.Network.ControlURL == "" {
			incoming.Network.ControlURL = "https://controlplane.tailscale.com"
		}
		incoming.Network.AuthKey = ""
		if err := validateServerSettings(incoming.Network); err != nil {
			return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		if relays, csv, err := meshconn.NormalizeCustomIrohRelays(incoming.Network.IrohRelays, incoming.Network.IrohRelayURL); err == nil {
			incoming.Network.IrohRelays = relays
			incoming.Network.IrohRelayURL = csv
		}
	}

	kongproto.StripNodeConfigSecrets(&incoming)
	kongrpc.NormalizeNodeConfig(&incoming)
	secIn.providers = incoming.AI.Providers

	s.docs.configMu.Lock()
	cur := s.loadNodeConfigLocked()
	// Preserve this device's Phrase Translate settings when an older client
	// sends a NodeConfig that predates the per-device plugin section.
	if pluginAbsent && cur.Translation.Plugin.Configured {
		incoming.Translation.Plugin = cur.Translation.Plugin
	}
	// Preserve existing AI config when an older client omits it completely.
	if aiAbsent {
		incoming.AI = kongproto.CloneNodeConfig(cur).AI
	}
	if limitsRefreshAbsent {
		incoming.Usage.LimitsRefreshMinutes = cur.Usage.LimitsRefreshMinutes
	}
	// Keep local onboarding completion monotonic across partial or older-client updates.
	if cur.OnboardingCompleted {
		incoming.OnboardingCompleted = true
	}
	incoming.Version = cur.Version
	sec := s.loadNodeSecretsLocked()
	secretChanged := applyNodeSecretMutations(&sec, secIn)
	if secretChanged {
		if err := s.saveNodeSecretsLocked(sec); err != nil {
			s.docs.configMu.Unlock()
			return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
	}
	applyNodeSecretMetadataLocked(&incoming, sec)
	if !secretChanged && nodeConfigContentEqual(cur, incoming) {
		s.docs.configMu.Unlock()
		return cur, nil
	}
	proxyChanged := cur.Proxy != incoming.Proxy
	limitsRefreshChanged := cur.Usage != incoming.Usage
	incoming.Revision = cur.Revision + 1
	incoming.UpdatedAtUnixMs = time.Now().UnixMilli()
	if err := s.saveNodeConfigLocked(incoming); err != nil {
		s.docs.configMu.Unlock()
		return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	s.docs.configMu.Unlock()

	s.syncAIProviderRegistry()

	if proxyChanged {
		netproxy.ApplyConfig(incoming.Proxy)
		meshconn.InvalidateAdaptiveIrohProxyCache()
		s.transports.links.NetworkChanged()
	}

	// Keep Server.settings synchronized with NodeConfig.Network and apply live side effects.
	s.mu.Lock()
	oldNet := s.settings
	netChanged := !s.settings.Equal(incoming.Network)
	if netChanged {
		s.settings = incoming.Network
	}
	s.mu.Unlock()

	if netChanged {
		s.reconcileLinksAndAddresses()
		if s.transports.tailnet != nil {
			_ = s.transports.tailnet.Apply(ctx, incoming.Network)
		}
		s.reconcileLinksAndAddresses()
		if !slicesEqualRelays(oldNet.IrohRelays, incoming.Network.IrohRelays) || oldNet.IrohDisableDefaultRelays != incoming.Network.IrohDisableDefaultRelays {
			s.syncNetworkRelaysToMeshProfile(incoming.Network.IrohRelays, incoming.Network.IrohDisableDefaultRelays)
		}
	}

	s.followCLIUpdatePolicy(ctx)
	if limitsRefreshChanged {
		s.retimeUsageLimitsRefresh()
	}

	var probe statusProbe
	if netChanged || proxyChanged {
		probe = s.probeStatus()
	}
	s.mu.Lock()
	s.broadcastAllLocked("node_config_changed", incoming)
	if netChanged || proxyChanged {
		s.broadcastAllLocked("server_settings_changed", s.statusLocked(nil, probe))
	}
	s.mu.Unlock()
	return incoming, nil
}

// saveNetworkSettings persists host network settings exclusively into
// node_config (returning the saved NodeConfig so callers avoid duplicate writes).
func (s *Server) saveNetworkSettings(v kongproto.ServerSettings) (kongproto.NodeConfig, bool, error) {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	cur := s.loadNodeConfigLocked()
	v.AuthKey = ""
	if cur.Network.Equal(v) {
		return cur, false, nil
	}
	cur.Network = v
	cur.Revision++
	cur.UpdatedAtUnixMs = time.Now().UnixMilli()
	if err := s.saveNodeConfigLocked(cur); err != nil {
		return kongproto.NodeConfig{}, false, err
	}
	return cur, true, nil
}
