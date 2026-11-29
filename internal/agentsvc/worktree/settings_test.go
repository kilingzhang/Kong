//go:build !ios && !android

package worktree

import (
	"kong/internal/agentproto"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSettingsStoreInheritanceAndPersistence(t *testing.T) {
	stateDir := t.TempDir()
	purged := 0
	store, err := NewSettingsStore(stateDir, func() { purged++ })
	if err != nil {
		t.Fatalf("NewSettingsStore: %v", err)
	}

	defaults := store.Get()
	if defaults.FastCheckout != (runtime.GOOS == "darwin") {
		t.Fatalf("default FastCheckout=%v, want %v", defaults.FastCheckout, runtime.GOOS == "darwin")
	}
	if defaults.NewWorktreesStartFromOrigin {
		t.Fatalf("default NewWorktreesStartFromOrigin should be false")
	}
	if defaults.BranchNamingMode != agentproto.BranchNamingSemantic {
		t.Fatalf("default BranchNamingMode=%q, want %q", defaults.BranchNamingMode, agentproto.BranchNamingSemantic)
	}
	if defaults.BranchNamePrefix != "kong/" {
		t.Fatalf("default BranchNamePrefix=%q, want kong/", defaults.BranchNamePrefix)
	}
	if defaults.WorktreeSubmodules != agentproto.WorktreeSubmodulesRecursive {
		t.Fatalf("default WorktreeSubmodules=%q, want recursive", defaults.WorktreeSubmodules)
	}
	if defaults.Cleanup.WorktreeKeepWhen != agentproto.WorktreeKeepUncommittedChanges {
		t.Fatalf("default WorktreeKeepWhen=%q, want uncommitted-changes", defaults.Cleanup.WorktreeKeepWhen)
	}
	if defaults.Cleanup.WorktreeOnDelete || defaults.Cleanup.WorktreeOnMerge || defaults.Cleanup.WorktreeUnchanged {
		t.Fatalf("all auto-cleanup flags must default to false")
	}

	// Updating WorktreesDirectory records previous directory, and disabling FastCheckout triggers purge callback.
	dirA := filepath.Join(stateDir, "wt-a")
	dirB := filepath.Join(stateDir, "wt-b")
	if _, err := store.Update(func(s *agentproto.WorktreeSettings) {
		s.WorktreesDirectory = dirA
		s.FastCheckout = true
		s.Cleanup.WorktreeOnDelete = true
	}); err != nil {
		t.Fatalf("Update 1: %v", err)
	}
	updated, err := store.Update(func(s *agentproto.WorktreeSettings) {
		s.WorktreesDirectory = dirB
		s.FastCheckout = false
	})
	if err != nil {
		t.Fatalf("Update 2: %v", err)
	}
	if len(updated.PreviousWorktreesDirectories) != 1 || updated.PreviousWorktreesDirectories[0] != dirA {
		t.Fatalf("PreviousWorktreesDirectories=%v, want [%q]", updated.PreviousWorktreesDirectories, dirA)
	}
	if purged != 1 {
		t.Fatalf("expected FastCheckout disable callback once, got %d", purged)
	}

	// Project overrides: inherit, off, custom.
	days := 7
	startOrigin := true
	staticMode := agentproto.BranchNamingStatic
	if _, err := store.Update(func(s *agentproto.WorktreeSettings) {
		if s.ProjectOverrides == nil {
			s.ProjectOverrides = map[string]agentproto.ProjectWorktreeOverride{}
		}
		s.ProjectOverrides["proj-off"] = agentproto.ProjectWorktreeOverride{
			CleanupMode: agentproto.WorktreeCleanupModeOff,
		}
		s.ProjectOverrides["proj-custom"] = agentproto.ProjectWorktreeOverride{
			NewWorktreesStartFromOrigin: &startOrigin,
			BranchNamingMode:            &staticMode,
			CleanupMode:                 agentproto.WorktreeCleanupModeCustom,
			Cleanup: &agentproto.WorktreeCleanupRules{
				WorktreeAfterDays: &days,
				WorktreeKeepWhen:  agentproto.WorktreeKeepAnyLocalFiles,
			},
		}
	}); err != nil {
		t.Fatalf("Update overrides: %v", err)
	}

	// Reload from disk to verify persistence.
	reloaded, err := NewSettingsStore(stateDir, nil)
	if err != nil {
		t.Fatalf("reload NewSettingsStore: %v", err)
	}

	resInherit := reloaded.ResolveForProject("proj-inherit")
	if !resInherit.Cleanup.WorktreeOnDelete {
		t.Fatalf("proj-inherit should inherit global WorktreeOnDelete=true")
	}

	resOff := reloaded.ResolveForProject("proj-off")
	if resOff.Cleanup.WorktreeOnDelete || resOff.Cleanup.WorktreeAfterDays != nil {
		t.Fatalf("proj-off cleanup should all be disabled, got %+v", resOff.Cleanup)
	}

	resCustom := reloaded.ResolveForProject("proj-custom")
	if !resCustom.NewWorktreesStartFromOrigin || resCustom.BranchNamingMode != agentproto.BranchNamingStatic {
		t.Fatalf("proj-custom overrides not applied: %+v", resCustom)
	}
	if resCustom.Cleanup.WorktreeOnDelete {
		t.Fatalf("proj-custom should not inherit global WorktreeOnDelete when custom rules set")
	}
	if resCustom.Cleanup.WorktreeAfterDays == nil || *resCustom.Cleanup.WorktreeAfterDays != 7 {
		t.Fatalf("proj-custom WorktreeAfterDays=%v, want 7", resCustom.Cleanup.WorktreeAfterDays)
	}
	if resCustom.Cleanup.WorktreeKeepWhen != agentproto.WorktreeKeepAnyLocalFiles {
		t.Fatalf("proj-custom WorktreeKeepWhen=%q, want any-local-files", resCustom.Cleanup.WorktreeKeepWhen)
	}
}
