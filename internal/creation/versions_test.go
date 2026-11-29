package creation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"os"
	"path/filepath"
	"testing"
)

func seedBuiltPendingSlot(t *testing.T, stateDir, buildID, bundleVersion, srcSHA, dylibPayload string, serverChanged bool) *kongproto.GateReceipt {
	t.Helper()
	pendingDir := workshopslot.SlotDir(stateDir, kongproto.SlotPending)
	_ = os.RemoveAll(pendingDir)
	if err := workshopslot.EnsurePrivateDir(pendingDir); err != nil {
		t.Fatal(err)
	}
	dylibBytes := []byte(dylibPayload)
	if err := workshopslot.WriteBytesAtomic(filepath.Join(pendingDir, "libKongCore.dylib"), dylibBytes, 0700); err != nil {
		t.Fatal(err)
	}
	dSum := sha256.Sum256(dylibBytes)
	dSHA := hex.EncodeToString(dSum[:])

	var srvSHA string
	if serverChanged {
		srvBytes := []byte("kong-" + buildID)
		if err := workshopslot.WriteBytesAtomic(filepath.Join(pendingDir, "kong"), srvBytes, 0700); err != nil {
			t.Fatal(err)
		}
		sSum := sha256.Sum256(srvBytes)
		srvSHA = hex.EncodeToString(sSum[:])
	}

	deltas, err := DiffWorktreeAgainstBaseline(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	changed := make([]string, 0, len(deltas))
	for _, d := range deltas {
		changed = append(changed, d.Path)
	}
	receipt := &kongproto.GateReceipt{
		V:             1,
		BuildID:       buildID,
		BaseVersion:   bundleVersion,
		SrcSHA256:     srcSHA,
		DylibSHA256:   dSHA,
		DylibCDHash:   "abababababababababababababababababababab",
		ServerSHA:     srvSHA,
		ServerChanged: serverChanged,
		BundleID:      "app.kong",
		TeamID:        "TESTTEAM01",
		ChangedFiles:  changed,
		BuiltAt:       "2026-11-16T15:00:00Z",
	}
	if err := workshopslot.WriteJSONAtomic(filepath.Join(pendingDir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	if err := workshopslot.WriteJSONAtomic(workshopslot.SlotSourceDeltasPath(stateDir, kongproto.SlotPending), deltas); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestSavedVersionsSaveRenameCheckoutStageAndDelete(t *testing.T) {
	tmp := t.TempDir()
	srcV1 := filepath.Join(tmp, "src-v1")
	arcV1 := filepath.Join(tmp, "v1.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, srcV1, map[string]string{
		"go.mod":   "module kongtest\n\ngo 1.24\n",
		"ui.go":    "package main\n\nconst sidebarStyle = \"default\"\n",
		"theme.go": "package main\n\nconst themeMode = \"system\"\n",
	})
	shaV1, err := PackSourceTarZst(srcV1, arcV1)
	if err != nil {
		t.Fatalf("PackSourceTarZst: %v", err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", shaV1, arcV1); err != nil {
		t.Fatalf("BootstrapBaselineFromArchive: %v", err)
	}

	// 1. Modify ui.go + add helper file, build pending, and save as V1 ("极简侧边栏").
	uiPath := filepath.Join(workshopslot.RepoDir(stateDir), "ui.go")
	extraPath := filepath.Join(workshopslot.RepoDir(stateDir), "sidebar_compact.go")
	if err := os.WriteFile(uiPath, []byte("package main\n\nconst sidebarStyle = \"compact\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extraPath, []byte("package main\n\nfunc isCompact() bool { return true }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r1 := seedBuiltPendingSlot(t, stateDir, "sd-v1", "1.0.0", shaV1, "dylib-v1-bytes", false)

	v1, err := workshopslot.SaveVersion(stateDir, kongproto.SaveVersionRequest{
		Name:       "极简侧边栏",
		SourceSlot: kongproto.SlotPending,
		SetWorking: true,
	})
	if err != nil {
		t.Fatalf("SaveVersion V1: %v", err)
	}
	if !v1.ArtifactCached || v1.BuildID != r1.BuildID || len(v1.Files) != 2 {
		t.Fatalf("unexpected V1: %+v", v1)
	}

	// Saving again with the same BuildID and NameIsDefault=true deduplicates and keeps custom name.
	v1Dup, err := workshopslot.SaveVersion(stateDir, kongproto.SaveVersionRequest{
		Name:          "合集 15:30",
		NameIsDefault: true,
		SourceSlot:    kongproto.SlotPending,
	})
	if err != nil {
		t.Fatalf("dedup SaveVersion V1: %v", err)
	}
	if v1Dup.ID != v1.ID || v1Dup.Name != "极简侧边栏" {
		t.Fatalf("expected dedup preserving name, got %+v", v1Dup)
	}

	// Rename V1.
	renamed, err := workshopslot.RenameSavedVersion(stateDir, v1.ID, "超紧凑侧边栏")
	if err != nil {
		t.Fatalf("RenameSavedVersion: %v", err)
	}
	if renamed.Name != "超紧凑侧边栏" {
		t.Fatalf("expected renamed title, got %q", renamed.Name)
	}

	// 2. Start from Factory ("factory") -> removes extraPath and restores baseline ui.go cleanly.
	if _, err := CheckoutSavedVersion(stateDir, kongproto.SlotFactory); err != nil {
		t.Fatalf("CheckoutSavedVersion factory: %v", err)
	}
	if _, err := os.Stat(extraPath); !os.IsNotExist(err) {
		t.Fatalf("expected sidebar_compact.go removed on factory checkout, err=%v", err)
	}
	uiRaw, err := os.ReadFile(uiPath)
	if err != nil || string(uiRaw) != "package main\n\nconst sidebarStyle = \"default\"\n" {
		t.Fatalf("expected factory ui.go, got %q err=%v", string(uiRaw), err)
	}
	if diffs, err := WorktreeDiff(stateDir); err != nil || len(diffs) != 0 {
		t.Fatalf("expected clean factory worktree, diffs=%+v err=%v", diffs, err)
	}
	if wv, err := workshopslot.ActiveWorkingVersion(stateDir); err != nil || wv != nil {
		t.Fatalf("expected nil working version on factory, got wv=%+v err=%v", wv, err)
	}

	// 3. Edit theme.go from factory baseline and save V2 ("暖色大字版", serverChanged=true).
	themePath := filepath.Join(workshopslot.RepoDir(stateDir), "theme.go")
	if err := os.WriteFile(themePath, []byte("package main\n\nconst themeMode = \"warm\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	r2 := seedBuiltPendingSlot(t, stateDir, "sd-v2", "1.0.0", shaV1, "dylib-v2-bytes", true)
	v2, err := workshopslot.SaveVersion(stateDir, kongproto.SaveVersionRequest{
		Name:       "暖色大字版",
		SourceSlot: kongproto.SlotPending,
		SetWorking: true,
	})
	if err != nil {
		t.Fatalf("SaveVersion V2: %v", err)
	}
	if !v2.ServerChanged || !v2.ArtifactCached || v2.BuildID != r2.BuildID {
		t.Fatalf("unexpected V2: %+v", v2)
	}

	// 4. Checkout V1 to develop from it -> restores V1 files, drops V2 theme change, sets WorkingVersionID.
	coV1, err := CheckoutSavedVersion(stateDir, v1.ID)
	if err != nil {
		t.Fatalf("CheckoutSavedVersion V1: %v", err)
	}
	if coV1 == nil || coV1.ID != v1.ID {
		t.Fatalf("expected checkout V1, got %+v", coV1)
	}
	uiRaw, _ = os.ReadFile(uiPath)
	themeRaw, _ := os.ReadFile(themePath)
	if string(uiRaw) != "package main\n\nconst sidebarStyle = \"compact\"\n" {
		t.Fatalf("expected V1 ui.go content, got %q", string(uiRaw))
	}
	if string(themeRaw) != "package main\n\nconst themeMode = \"system\"\n" {
		t.Fatalf("expected V2 change reverted after checking out V1, got %q", string(themeRaw))
	}
	if _, err := os.Stat(extraPath); err != nil {
		t.Fatalf("expected V1 sidebar_compact.go restored: %v", err)
	}
	// WorktreeDiff relative to V1 working base should be clean right after checkout.
	if diffs, err := WorktreeDiff(stateDir); err != nil || len(diffs) != 0 {
		t.Fatalf("expected clean worktree relative to V1, got %+v err=%v", diffs, err)
	}
	// Editing theme.go atop V1 produces combined baseline diff of 3 files (V1's 2 + theme.go).
	if err := os.WriteFile(themePath, []byte("package main\n\nconst themeMode = \"night\"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	baseDiffs, err := DiffWorktreeAgainstBaseline(stateDir)
	if err != nil || len(baseDiffs) != 3 {
		t.Fatalf("expected 3 cumulative files vs baseline when editing atop V1, got %d (%+v) err=%v", len(baseDiffs), baseDiffs, err)
	}

	// 5. Stage V2 into pending/ for instant hot-swap on matching bundle, and require rebuild on upgraded bundle.
	stagedRec, needsRebuild, err := StageSavedVersionToPending(stateDir, v2.ID, "1.0.0", shaV1)
	if err != nil || needsRebuild || stagedRec == nil || stagedRec.BuildID != r2.BuildID {
		t.Fatalf("StageSavedVersionToPending failed: rec=%+v rebuild=%v err=%v", stagedRec, needsRebuild, err)
	}
	stagedDylibSHA, err := workshopslot.FileSHA256(filepath.Join(workshopslot.SlotDir(stateDir, kongproto.SlotPending), "libKongCore.dylib"))
	if err != nil || stagedDylibSHA != r2.DylibSHA256 {
		t.Fatalf("staged dylib mismatch: %q vs %q err=%v", stagedDylibSHA, r2.DylibSHA256, err)
	}

	_, upgRebuild, err := StageSavedVersionToPending(stateDir, v2.ID, "2.0.0", "deadbeef")
	if err != nil || !upgRebuild {
		t.Fatalf("expected NeedsRebuild=true after bundle upgrade, got rebuild=%v err=%v", upgRebuild, err)
	}

	versions, idx, err := workshopslot.ListSavedVersions(stateDir, "2.0.0", "deadbeef")
	if err != nil || len(versions) != 2 || idx.WorkingVersionID != v1.ID {
		t.Fatalf("unexpected ListSavedVersions: %+v idx=%+v err=%v", versions, idx, err)
	}
	if !versions[0].NeedsRebuild {
		t.Fatalf("expected NeedsRebuild computed in ListSavedVersions on bundle upgrade")
	}

	// 6. Deleting an active version clears active.json VersionID cleanly while keeping active slot alive.
	if err := workshopslot.SetActiveSlotWithVersion(stateDir, kongproto.SlotA, "creation", r1.BuildID, v1.ID); err != nil {
		t.Fatal(err)
	}
	if err := workshopslot.DeleteSavedVersion(stateDir, v1.ID); err != nil {
		t.Fatalf("DeleteSavedVersion V1: %v", err)
	}
	activeAfter, err := workshopslot.ReadActiveSlotState(stateDir)
	if err != nil || activeAfter.ActiveSlot != kongproto.SlotA || activeAfter.BuildID != r1.BuildID || activeAfter.VersionID != "" {
		t.Fatalf("expected active slot preserved with cleared VersionID, got %+v err=%v", activeAfter, err)
	}
	if _, err := os.Stat(workshopslot.VersionDir(stateDir, v1.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected V1 dir removed, err=%v", err)
	}
	if wv, _ := workshopslot.ActiveWorkingVersion(stateDir); wv != nil {
		t.Fatalf("expected working version cleared after deleting V1, got %+v", wv)
	}
}

func TestSaveVersionPrunesOldCachedBinaries(t *testing.T) {
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	arc := filepath.Join(tmp, "v1.tar.zst")
	stateDir := filepath.Join(tmp, "state")

	writeTestRepoTree(t, src, map[string]string{
		"go.mod": "module kongtest\n\ngo 1.24\n",
		"ui.go":  "package main\nconst v = 0\n",
	})
	sha, err := PackSourceTarZst(src, arc)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := BootstrapBaselineFromArchive(stateDir, "1.0.0", sha, arc); err != nil {
		t.Fatal(err)
	}

	var savedIDs []string
	const maxCached = 10
	total := maxCached + 2
	for i := 1; i <= total; i++ {
		_ = os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "ui.go"), []byte(fmt.Sprintf("package main\nconst v = %d\n", i)), 0644)
		seedBuiltPendingSlot(t, stateDir, fmt.Sprintf("sd-%02d", i), "1.0.0", sha, fmt.Sprintf("dylib-%d", i), false)
		v, err := workshopslot.SaveVersion(stateDir, kongproto.SaveVersionRequest{
			Name:       fmt.Sprintf("Ver %d", i),
			SourceSlot: kongproto.SlotPending,
		})
		if err != nil {
			t.Fatalf("SaveVersion %d: %v", i, err)
		}
		savedIDs = append(savedIDs, v.ID)
	}

	versions, _, err := workshopslot.ListSavedVersions(stateDir, "1.0.0", sha)
	if err != nil || len(versions) != total {
		t.Fatalf("expected all %d version metadata entries preserved, got %d err=%v", total, len(versions), err)
	}
	cachedCount := 0
	for _, v := range versions {
		if v.ArtifactCached {
			cachedCount++
		}
	}
	if cachedCount != maxCached {
		t.Fatalf("expected %d cached binaries after prune, got %d", maxCached, cachedCount)
	}
	// Oldest two should still exist cleanly as metadata-only (NeedsRebuild=true).
	oldest, err := workshopslot.GetSavedVersion(stateDir, savedIDs[0])
	if err != nil || oldest.ArtifactCached || !oldest.NeedsRebuild {
		t.Fatalf("expected oldest version metadata kept with ArtifactCached=false, got %+v err=%v", oldest, err)
	}
}
