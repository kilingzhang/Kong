//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"strings"
	"time"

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
	Version           int    `json:"version"`
	TranslationAPIKey string `json:"translation_api_key,omitempty"`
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
	cfg.Network.AuthKey = ""
	cfg.Translation.APIKey = ""
	cfg.Translation.ClearAPIKey = false
	cfg.Translation.HasAPIKey = strings.TrimSpace(s.loadNodeSecretsLocked().TranslationAPIKey) != ""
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

func (s *Server) saveNodeConfigLocked(cfg kongproto.NodeConfig) error {
	kongrpc.NormalizeNodeConfig(&cfg)
	cfg.Network.AuthKey = ""
	cfg.Translation.APIKey = ""
	cfg.Translation.ClearAPIKey = false
	cfg.Translation.HasAPIKey = strings.TrimSpace(s.loadNodeSecretsLocked().TranslationAPIKey) != ""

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

// RedactedNodeConfig returns this node's NodeConfig with HasAPIKey populated
// and write-only secrets cleared.
func (s *Server) RedactedNodeConfig() kongproto.NodeConfig {
	s.docs.configMu.Lock()
	defer s.docs.configMu.Unlock()
	cfg := s.loadNodeConfigLocked()
	cfg.Network = s.currentNetworkSettingsSnapshot()
	cfg.Network.AuthKey = ""
	cfg.Translation.APIKey = ""
	cfg.Translation.ClearAPIKey = false
	cfg.Translation.HasAPIKey = strings.TrimSpace(s.loadNodeSecretsLocked().TranslationAPIKey) != ""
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

func nodeConfigContentEqual(a, b kongproto.NodeConfig) bool {
	a.Revision, b.Revision = 0, 0
	a.UpdatedAtUnixMs, b.UpdatedAtUnixMs = 0, 0
	a.Network.AuthKey, b.Network.AuthKey = "", ""
	a.Translation.APIKey, b.Translation.APIKey = "", ""
	a.Translation.ClearAPIKey, b.Translation.ClearAPIKey = false, false
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(ab, bb)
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

func (s *Server) updateNodeConfig(ctx context.Context, incoming kongproto.NodeConfig) (kongproto.NodeConfig, *kongproto.APIError) {
	pluginAbsent := nodeTranslationPluginZero(incoming.Translation.Plugin)
	// Validate translation base URL when provided.
	if rawURL := strings.TrimSpace(incoming.Translation.BaseURL); rawURL != "" {
		normURL, err := translate.ValidateBaseURL(rawURL)
		if err != nil {
			return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		incoming.Translation.BaseURL = normURL
	}
	if strings.EqualFold(strings.TrimSpace(incoming.Proxy.Mode), kongproto.ProxyModeManual) && strings.TrimSpace(incoming.Proxy.URL) != "" {
		normProxyURL, err := netproxy.ValidateManualURL(incoming.Proxy.URL)
		if err != nil {
			return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		incoming.Proxy.URL = normProxyURL
	}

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

	newAPIKey := strings.TrimSpace(incoming.Translation.APIKey)
	clearAPIKey := incoming.Translation.ClearAPIKey
	incoming.Translation.APIKey = ""
	incoming.Translation.ClearAPIKey = false
	kongrpc.NormalizeNodeConfig(&incoming)

	s.docs.configMu.Lock()
	cur := s.loadNodeConfigLocked()
	// Preserve this device's Phrase Translate settings when an older client
	// sends a NodeConfig that predates the per-device plugin section.
	if pluginAbsent && cur.Translation.Plugin.Configured {
		incoming.Translation.Plugin = cur.Translation.Plugin
	}
	// Keep local onboarding completion monotonic across partial or older-client updates.
	if cur.OnboardingCompleted {
		incoming.OnboardingCompleted = true
	}
	secretChanged := false
	if clearAPIKey {
		sec := s.loadNodeSecretsLocked()
		if sec.TranslationAPIKey != "" {
			sec.TranslationAPIKey = ""
			if err := s.saveNodeSecretsLocked(sec); err != nil {
				s.docs.configMu.Unlock()
				return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
			secretChanged = true
		}
	} else if newAPIKey != "" {
		sec := s.loadNodeSecretsLocked()
		if sec.TranslationAPIKey != newAPIKey {
			sec.TranslationAPIKey = newAPIKey
			if err := s.saveNodeSecretsLocked(sec); err != nil {
				s.docs.configMu.Unlock()
				return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
			secretChanged = true
		}
	}
	incoming.Translation.HasAPIKey = strings.TrimSpace(s.loadNodeSecretsLocked().TranslationAPIKey) != ""
	if !secretChanged && nodeConfigContentEqual(cur, incoming) {
		s.docs.configMu.Unlock()
		return cur, nil
	}
	proxyChanged := cur.Proxy != incoming.Proxy
	incoming.Revision = cur.Revision + 1
	incoming.UpdatedAtUnixMs = time.Now().UnixMilli()
	if err := s.saveNodeConfigLocked(incoming); err != nil {
		s.docs.configMu.Unlock()
		return kongproto.NodeConfig{}, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
	}
	s.docs.configMu.Unlock()

	if proxyChanged {
		netproxy.ApplyConfig(incoming.Proxy)
		meshconn.InvalidateAdaptiveIrohProxyCache()
		if s.transports.p2p != nil {
			s.transports.p2p.NotifyNetworkChanged()
		}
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
		s.reconcileDirectAndAddresses()
		if s.transports.tailnet != nil {
			_ = s.transports.tailnet.Apply(ctx, incoming.Network)
		}
		s.reconcileDirectAndAddresses()
		if !slicesEqualRelays(oldNet.IrohRelays, incoming.Network.IrohRelays) || oldNet.IrohDisableDefaultRelays != incoming.Network.IrohDisableDefaultRelays {
			s.syncNetworkRelaysToMeshProfile(incoming.Network.IrohRelays, incoming.Network.IrohDisableDefaultRelays)
		}
	}

	// Apply live agent integration policy changes on this node.
	if s.agent != nil {
		s.agent.ConfigureExternalCLISharedPolicy(ctx, incoming.Integrations.RuntimeUpdatePolicy, incoming.Integrations.RuntimeCheckIntervalHours)
	}

	s.mu.Lock()
	s.broadcastAllLocked("node_config_changed", incoming)
	if netChanged || proxyChanged {
		s.broadcastAllLocked("server_settings_changed", s.statusLocked(nil))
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
