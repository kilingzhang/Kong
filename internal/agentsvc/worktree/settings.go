//go:build !ios && !android

package worktree

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"kong/internal/agentsvc"
)

const worktreeSettingsFileName = "worktree_settings.json"

type persistedSettingsDoc struct {
	Version  int                       `json:"version"`
	Settings agentsvc.WorktreeSettings `json:"settings"`
}

// SettingsStore manages persisted global and per-project Git worktree settings under <StateDir>/worktree_settings.json.
type SettingsStore struct {
	path                   string
	onFastCheckoutDisabled func()

	mu       sync.RWMutex
	settings agentsvc.WorktreeSettings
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
	s := &SettingsStore{
		path:                   filepath.Join(absState, worktreeSettingsFileName),
		onFastCheckoutDisabled: onFastCheckoutDisabled,
		settings:               agentsvc.DefaultWorktreeSettings(),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *SettingsStore) load() error {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var doc persistedSettingsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("parse worktree settings %s: %w", s.path, err)
	}
	s.settings = normalizeWorktreeSettings(doc.Settings)
	return nil
}

// Get returns a deep copy of the current global WorktreeSettings.
func (s *SettingsStore) Get() agentsvc.WorktreeSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneWorktreeSettings(s.settings)
}

// Update atomically mutates, normalizes, and persists WorktreeSettings.
// When WorktreesDirectory changes, the previous non-empty value is recorded in PreviousWorktreesDirectories.
// When FastCheckout transitions from true to false, onFastCheckoutDisabled is invoked immediately.
func (s *SettingsStore) Update(mutate func(*agentsvc.WorktreeSettings)) (agentsvc.WorktreeSettings, error) {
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
		return agentsvc.WorktreeSettings{}, err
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
func (s *SettingsStore) ResolveForProject(projectID string) agentsvc.ResolvedWorktreeSettings {
	s.mu.RLock()
	base := cloneWorktreeSettings(s.settings)
	s.mu.RUnlock()

	resolved := agentsvc.ResolvedWorktreeSettings{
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
		resolved.WorktreeSubmodules = agentsvc.NormalizeWorktreeSubmodules(*ov.WorktreeSubmodules)
	}
	if ov.BranchNamingMode != nil {
		resolved.BranchNamingMode = agentsvc.NormalizeBranchNamingMode(*ov.BranchNamingMode)
	}
	if ov.BranchNamePrefix != nil {
		resolved.BranchNamePrefix = strings.TrimSpace(*ov.BranchNamePrefix)
	}
	if ov.BranchNameInstructions != nil {
		resolved.BranchNameInstructions = strings.TrimSpace(*ov.BranchNameInstructions)
	}

	switch agentsvc.NormalizeWorktreeCleanupMode(ov.CleanupMode) {
	case agentsvc.WorktreeCleanupModeOff:
		resolved.Cleanup = agentsvc.WorktreeCleanupRules{
			WorktreeKeepWhen: resolved.Cleanup.WorktreeKeepWhen,
		}
	case agentsvc.WorktreeCleanupModeCustom:
		if ov.Cleanup != nil {
			resolved.Cleanup = normalizeCleanupRules(*ov.Cleanup)
		} else {
			resolved.Cleanup = agentsvc.WorktreeCleanupRules{
				WorktreeKeepWhen: resolved.Cleanup.WorktreeKeepWhen,
			}
		}
	}
	return resolved
}

func (s *SettingsStore) saveLocked(settings agentsvc.WorktreeSettings) error {
	doc := persistedSettingsDoc{
		Version:  1,
		Settings: settings,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".worktree-settings-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

func normalizeWorktreeSettings(in agentsvc.WorktreeSettings) agentsvc.WorktreeSettings {
	in.WorktreesDirectory = strings.TrimSpace(in.WorktreesDirectory)
	in.WorktreeSubmodules = agentsvc.NormalizeWorktreeSubmodules(in.WorktreeSubmodules)
	in.BranchNamingMode = agentsvc.NormalizeBranchNamingMode(in.BranchNamingMode)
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
		norm := make(map[string]agentsvc.ProjectWorktreeOverride, len(in.ProjectOverrides))
		for k, ov := range in.ProjectOverrides {
			pid := strings.TrimSpace(k)
			if pid == "" {
				continue
			}
			ov.CleanupMode = agentsvc.NormalizeWorktreeCleanupMode(ov.CleanupMode)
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

func normalizeCleanupRules(in agentsvc.WorktreeCleanupRules) agentsvc.WorktreeCleanupRules {
	in.WorktreeKeepWhen = agentsvc.NormalizeWorktreeKeepWhen(in.WorktreeKeepWhen)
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

func cloneCleanupRules(in agentsvc.WorktreeCleanupRules) agentsvc.WorktreeCleanupRules {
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

func cloneWorktreeSettings(in agentsvc.WorktreeSettings) agentsvc.WorktreeSettings {
	out := in
	out.PreviousWorktreesDirectories = slices.Clone(in.PreviousWorktreesDirectories)
	out.Cleanup = cloneCleanupRules(in.Cleanup)
	if in.ProjectOverrides != nil {
		out.ProjectOverrides = make(map[string]agentsvc.ProjectWorktreeOverride, len(in.ProjectOverrides))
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
