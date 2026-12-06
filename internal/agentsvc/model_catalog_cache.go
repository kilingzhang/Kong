//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"
)

const codexModelsCacheConfigKey = "codex_models_cache"

type codexCatalogState struct {
	mu             sync.RWMutex
	modelsLoaded   bool
	cachedModels   []agentproto.ModelOption
	cachedAccount  agentproto.AccountStatus
	cachedBinPath  string
	cachedVersion  string
	lastBroadcast  string
	onStatusChange func(agentproto.DaemonStatus)
}

type persistedCodexModelsCache struct {
	CodexPath     string                   `json:"codex_path,omitempty"`
	ServerVersion string                   `json:"server_version,omitempty"`
	Account       agentproto.AccountStatus `json:"account,omitempty"`
	Models        []agentproto.ModelOption `json:"models,omitempty"`
	UpdatedAt     int64                    `json:"updated_at,omitempty"`
}

func (s *Service) initCodexModelsCache() {
	var cached persistedCodexModelsCache
	if !s.readConfigJSON(codexModelsCacheConfigKey, &cached) {
		return
	}
	s.codex.catalog.mu.Lock()
	if len(cached.Models) > 0 {
		s.codex.catalog.cachedModels = agentproto.CloneModelOptions(cached.Models)
		s.codex.catalog.modelsLoaded = true
	}
	s.codex.catalog.cachedAccount = cached.Account
	s.codex.catalog.cachedBinPath = strings.TrimSpace(cached.CodexPath)
	s.codex.catalog.cachedVersion = strings.TrimSpace(cached.ServerVersion)
	s.codex.catalog.mu.Unlock()
}

func (s *Service) saveCodexModelsCacheLocked() {
	if len(s.codex.catalog.cachedModels) == 0 {
		return
	}
	doc := persistedCodexModelsCache{
		CodexPath:     s.codex.catalog.cachedBinPath,
		ServerVersion: s.codex.catalog.cachedVersion,
		Account:       s.codex.catalog.cachedAccount,
		Models:        agentproto.CloneModelOptions(s.codex.catalog.cachedModels),
		UpdatedAt:     time.Now().UnixMilli(),
	}
	_ = s.writeConfigJSON(codexModelsCacheConfigKey, doc)
}

// CachedCodexCatalogSnapshot returns the currently cached Codex models, account summary, binary path, and version.
func (s *Service) CachedCodexCatalogSnapshot() (models []agentproto.ModelOption, acct agentproto.AccountStatus, binPath, serverVer string) {
	if s == nil {
		return nil, agentproto.AccountStatus{}, "", ""
	}
	s.codex.catalog.mu.RLock()
	defer s.codex.catalog.mu.RUnlock()
	return agentproto.CloneModelOptions(s.codex.catalog.cachedModels),
		s.codex.catalog.cachedAccount,
		s.codex.catalog.cachedBinPath,
		s.codex.catalog.cachedVersion
}

// RecordCodexStatusCache persists the latest observed Codex account and model catalog.
func (s *Service) RecordCodexStatusCache(binPath, serverVer string, acct agentproto.AccountStatus, models []agentproto.ModelOption) {
	if s == nil {
		return
	}
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = agentproto.CloneModelOptions(models)
	s.codex.catalog.modelsLoaded = true
	if strings.TrimSpace(binPath) != "" {
		s.codex.catalog.cachedBinPath = strings.TrimSpace(binPath)
	}
	if strings.TrimSpace(serverVer) != "" {
		s.codex.catalog.cachedVersion = strings.TrimSpace(serverVer)
	}
	s.codex.catalog.cachedAccount = acct
	s.saveCodexModelsCacheLocked()
	s.codex.catalog.mu.Unlock()
}

// RecordCodexSignedOut replaces the cached account with an explicit signed-out
// status without touching the cached model catalog.
func (s *Service) RecordCodexSignedOut() {
	if s == nil {
		return
	}
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedAccount = agentproto.AccountStatus{RequiresOpenaiAuth: true}
	s.saveCodexModelsCacheLocked()
	s.codex.catalog.mu.Unlock()
}

// MaybeBroadcastCodexStatus emits OnCodexStatusChanged only when serialized status changes.
func (s *Service) MaybeBroadcastCodexStatus(status agentproto.DaemonStatus) {
	if s == nil {
		return
	}
	cb := s.codex.catalog.onStatusChange
	if cb == nil {
		return
	}
	fpBytes, err := json.Marshal(status)
	if err != nil {
		return
	}
	fp := string(fpBytes)
	s.codex.catalog.mu.Lock()
	if s.codex.catalog.lastBroadcast == fp {
		s.codex.catalog.mu.Unlock()
		return
	}
	s.codex.catalog.lastBroadcast = fp
	s.codex.catalog.mu.Unlock()
	cb(status)
}

// SetCachedCodexModels replaces the cached Codex model list and persists it.
func (s *Service) SetCachedCodexModels(models []agentproto.ModelOption) {
	if s == nil {
		return
	}
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = agentproto.CloneModelOptions(models)
	s.codex.catalog.modelsLoaded = true
	s.saveCodexModelsCacheLocked()
	s.codex.catalog.mu.Unlock()
}

func (s *Service) clearCachedCodexModels() {
	if s == nil {
		return
	}
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = nil
	s.codex.catalog.modelsLoaded = false
	s.codex.catalog.mu.Unlock()
}
