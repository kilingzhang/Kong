//go:build !ios && !android

package worktree

import (
	"fmt"
	"kong/internal/agentproto"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
)

const worktreeSettingsConfigKey = "worktree_settings"

type persistedSettingsDoc struct {
	Version  int                         `json:"version"`
	Settings agentproto.WorktreeSettings `json:"settings"`
}

// SettingsStore manages persisted global and per-project Git worktree settings in <StateDir>/kong.db.
type SettingsStore struct {
	db                     *kongdb.DB
	onFastCheckoutDisabled func()

	mu       sync.RWMutex
	settings agentproto.WorktreeSettings
}

// NewSettingsStore loads or initializes WorktreeSettings under stateDir.
func NewSettingsStore(stateDir string, onFastCheckoutDisabled func()) (*SettingsStore, error) {
	trimmed := strings.TrimSpace(stateDir)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: state_dir is required", ErrInvalidOption)
	}
	absState, err := filepath.Abs(trimmed)
	if err != nil {
		return nil, err
	}
	db, err := kongdb.OpenStateDir(absState)
	if err != nil {
		return nil, err
	}
	s := &SettingsStore{
		db:                     db,
		onFastCheckoutDisabled: onFastCheckoutDisabled,
		settings:               agentproto.DefaultWorktreeSettings(),
	}
	if err := s.load(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the settings store's SQLite handle.
func (s *SettingsStore) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	db := s.db
	s.db = nil
	s.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

func (s *SettingsStore) load() error {
	if s.db == nil {
		return nil
	}
	var doc persistedSettingsDoc
	_, ok, err := s.db.GetConfigJSON(worktreeSettingsConfigKey, &doc)
	if err != nil {
		return fmt.Errorf("parse worktree settings: %w", err)
	}
	if !ok {
		return nil
	}
	s.settings = normalizeWorktreeSettings(doc.Settings)
	return nil
}

// Get returns a deep copy of the current global WorktreeSettings.
func (s *SettingsStore) Get() agentproto.WorktreeSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneWorktreeSettings(s.settings)
}

// Update atomically mutates, normalizes, and persists WorktreeSettings.
// When WorktreesDirectory changes, the previous non-empty value is recorded in PreviousWorktreesDirectories.
// When FastCheckout transitions from true to false, onFastCheckoutDisabled is invoked immediately.
func (s *SettingsStore) Update(mutate func(*agentproto.WorktreeSettings)) (agentproto.WorktreeSettings, error) {
	s.mu.Lock()
	prevDir := strings.TrimSpace(s.settings.WorktreesDirectory)
	prevFast := s.settings.FastCheckout
	next := cloneWorktreeSettings(s.settings)
	if mutate != nil {
		mutate(&next)
	}
	nextDir := strings.TrimSpace(next.WorktreesDirectory)
	if prevDir != "" && prevDir != nextDir && !slices.Contains(next.PreviousWorktreesDirectories, prevDir) {
		next.PreviousWorktreesDirectories = append(next.PreviousWorktreesDirectories, prevDir)
	}
	next = normalizeWorktreeSettings(next)
	if err := s.saveLocked(next); err != nil {
		s.mu.Unlock()
		return agentproto.WorktreeSettings{}, err
	}
	s.settings = next
	disableCallback := s.onFastCheckoutDisabled
	fastDisabled := prevFast && !next.FastCheckout
	out := cloneWorktreeSettings(next)
	s.mu.Unlock()

	if fastDisabled && disableCallback != nil {
		disableCallback()
	}
	return out, nil
}

// ResolveForProject returns the effective flat WorktreeSettings for projectID,
// applying per-project overrides and cleanup inheritance (inherit / off / custom).
func (s *SettingsStore) ResolveForProject(projectID string) agentproto.ResolvedWorktreeSettings {
	s.mu.RLock()
	base := cloneWorktreeSettings(s.settings)
	s.mu.RUnlock()

	resolved := agentproto.ResolvedWorktreeSettings{
		WorktreesDirectory:           base.WorktreesDirectory,
		PreviousWorktreesDirectories: slices.Clone(base.PreviousWorktreesDirectories),
		FastCheckout:                 base.FastCheckout,
		NewWorktreesStartFromOrigin:  base.NewWorktreesStartFromOrigin,
		WorktreeSubmodules:           base.WorktreeSubmodules,
		BranchNamingMode:             base.BranchNamingMode,
		BranchNamePrefix:             base.BranchNamePrefix,
		BranchNameInstructions:       base.BranchNameInstructions,
		Cleanup:                      cloneCleanupRules(base.Cleanup),
	}

	ov, ok := base.ProjectOverrides[strings.TrimSpace(projectID)]
	if !ok {
		return resolved
	}
	if ov.NewWorktreesStartFromOrigin != nil {
		resolved.NewWorktreesStartFromOrigin = *ov.NewWorktreesStartFromOrigin
	}
	if ov.WorktreeSubmodules != nil {
		resolved.WorktreeSubmodules = agentproto.NormalizeWorktreeSubmodules(*ov.WorktreeSubmodules)
	}
	if ov.BranchNamingMode != nil {
		resolved.BranchNamingMode = agentproto.NormalizeBranchNamingMode(*ov.BranchNamingMode)
	}
	if ov.BranchNamePrefix != nil {
		resolved.BranchNamePrefix = strings.TrimSpace(*ov.BranchNamePrefix)
	}
	if ov.BranchNameInstructions != nil {
		resolved.BranchNameInstructions = strings.TrimSpace(*ov.BranchNameInstructions)
	}

	switch agentproto.NormalizeWorktreeCleanupMode(ov.CleanupMode) {
	case agentproto.WorktreeCleanupModeOff:
		resolved.Cleanup = agentproto.WorktreeCleanupRules{
			WorktreeKeepWhen: resolved.Cleanup.WorktreeKeepWhen,
		}
	case agentproto.WorktreeCleanupModeCustom:
		if ov.Cleanup != nil {
			resolved.Cleanup = normalizeCleanupRules(*ov.Cleanup)
		} else {
			resolved.Cleanup = agentproto.WorktreeCleanupRules{
				WorktreeKeepWhen: resolved.Cleanup.WorktreeKeepWhen,
			}
		}
	}
	return resolved
}

func (s *SettingsStore) saveLocked(settings agentproto.WorktreeSettings) error {
	if s.db == nil {
		return nil
	}
	doc := persistedSettingsDoc{
		Version:  1,
		Settings: settings,
	}
	return s.db.PutConfigJSON(worktreeSettingsConfigKey, 1, "", time.Now().UnixMilli(), doc)
}

func normalizeWorktreeSettings(in agentproto.WorktreeSettings) agentproto.WorktreeSettings {
	in.WorktreesDirectory = strings.TrimSpace(in.WorktreesDirectory)
	in.WorktreeSubmodules = agentproto.NormalizeWorktreeSubmodules(in.WorktreeSubmodules)
	in.BranchNamingMode = agentproto.NormalizeBranchNamingMode(in.BranchNamingMode)
	in.BranchNamePrefix = strings.TrimSpace(in.BranchNamePrefix)
	in.BranchNameInstructions = strings.TrimSpace(in.BranchNameInstructions)
	in.Cleanup = normalizeCleanupRules(in.Cleanup)
	var cleanPrev []string
	seen := make(map[string]struct{})
	for _, p := range in.PreviousWorktreesDirectories {
		p = strings.TrimSpace(p)
		if p == "" || p == in.WorktreesDirectory {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		cleanPrev = append(cleanPrev, p)
	}
	in.PreviousWorktreesDirectories = cleanPrev
	if len(in.ProjectOverrides) > 0 {
		norm := make(map[string]agentproto.ProjectWorktreeOverride, len(in.ProjectOverrides))
		for k, ov := range in.ProjectOverrides {
			pid := strings.TrimSpace(k)
			if pid == "" {
				continue
			}
			ov.CleanupMode = agentproto.NormalizeWorktreeCleanupMode(ov.CleanupMode)
			if ov.Cleanup != nil {
				c := normalizeCleanupRules(*ov.Cleanup)
				ov.Cleanup = &c
			}
			norm[pid] = ov
		}
		in.ProjectOverrides = norm
	}
	return in
}

func normalizeCleanupRules(in agentproto.WorktreeCleanupRules) agentproto.WorktreeCleanupRules {
	in.WorktreeKeepWhen = agentproto.NormalizeWorktreeKeepWhen(in.WorktreeKeepWhen)
	if in.WorktreeAfterDays != nil {
		v := max(1, min(3650, *in.WorktreeAfterDays))
		in.WorktreeAfterDays = &v
	}
	if in.WorktreeSettledAfterDays != nil {
		v := max(0, min(3650, *in.WorktreeSettledAfterDays))
		in.WorktreeSettledAfterDays = &v
	}
	return in
}

func cloneCleanupRules(in agentproto.WorktreeCleanupRules) agentproto.WorktreeCleanupRules {
	out := in
	if in.WorktreeAfterDays != nil {
		v := *in.WorktreeAfterDays
		out.WorktreeAfterDays = &v
	}
	if in.WorktreeSettledAfterDays != nil {
		v := *in.WorktreeSettledAfterDays
		out.WorktreeSettledAfterDays = &v
	}
	return out
}

func cloneWorktreeSettings(in agentproto.WorktreeSettings) agentproto.WorktreeSettings {
	out := in
	out.PreviousWorktreesDirectories = slices.Clone(in.PreviousWorktreesDirectories)
	out.Cleanup = cloneCleanupRules(in.Cleanup)
	if in.ProjectOverrides != nil {
		out.ProjectOverrides = make(map[string]agentproto.ProjectWorktreeOverride, len(in.ProjectOverrides))
		for k, ov := range in.ProjectOverrides {
			copied := ov
			if ov.NewWorktreesStartFromOrigin != nil {
				v := *ov.NewWorktreesStartFromOrigin
				copied.NewWorktreesStartFromOrigin = &v
			}
			if ov.WorktreeSubmodules != nil {
				v := *ov.WorktreeSubmodules
				copied.WorktreeSubmodules = &v
			}
			if ov.BranchNamingMode != nil {
				v := *ov.BranchNamingMode
				copied.BranchNamingMode = &v
			}
			if ov.BranchNamePrefix != nil {
				v := *ov.BranchNamePrefix
				copied.BranchNamePrefix = &v
			}
			if ov.BranchNameInstructions != nil {
				v := *ov.BranchNameInstructions
				copied.BranchNameInstructions = &v
			}
			if ov.Cleanup != nil {
				c := cloneCleanupRules(*ov.Cleanup)
				copied.Cleanup = &c
			}
			out.ProjectOverrides[k] = copied
		}
	}
	return out
}
