package creation

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxVersionNameRunes    = 80
	maxCachedVersionBinary = 10
)

// SaveVersionRequest specifies how to snapshot a built customization slot as a named SavedVersion.
type SaveVersionRequest struct {
	ID            string
	Name          string
	Description   string
	SourceSlot    string
	NameIsDefault bool
	ForceNew      bool
	SetWorking    bool
}

func loadSavedVersionIndex(stateDir string) (SavedVersionIndex, error) {
	var idx SavedVersionIndex
	err := ReadJSONFile(VersionsIndexPath(stateDir), &idx)
	if errors.Is(err, os.ErrNotExist) {
		return SavedVersionIndex{V: 1}, nil
	}
	if err != nil {
		return SavedVersionIndex{V: 1}, err
	}
	if idx.V == 0 {
		idx.V = 1
	}
	return idx, nil
}

func saveSavedVersionIndex(stateDir string, idx SavedVersionIndex) error {
	if idx.V == 0 {
		idx.V = 1
	}
	if err := EnsurePrivateDir(VersionsDir(stateDir)); err != nil {
		return err
	}
	return WriteJSONAtomic(VersionsIndexPath(stateDir), idx)
}

func normalizeVersionName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("version name cannot be empty")
	}
	if utf8.RuneCountInString(trimmed) > maxVersionNameRunes {
		runes := []rune(trimmed)
		trimmed = strings.TrimSpace(string(runes[:maxVersionNameRunes]))
	}
	return trimmed, nil
}

func versionMatchesBundle(v SavedVersion, bundleVersion, bundleSrcSHA string) bool {
	if bundleVersion != "" && v.BaseVersion != "" && v.BaseVersion != bundleVersion {
		return false
	}
	if bundleSrcSHA != "" && v.BaseSrcSHA256 != "" && !strings.EqualFold(v.BaseSrcSHA256, bundleSrcSHA) {
		return false
	}
	return true
}

func versionHasCachedFiles(stateDir string, v SavedVersion) bool {
	verDir := VersionDir(stateDir, v.ID)
	if info, err := os.Stat(filepath.Join(verDir, "libKongCore.dylib")); err != nil || info.IsDir() {
		return false
	}
	needServer := v.ServerChanged || (v.Receipt != nil && v.Receipt.ServerChanged)
	if needServer {
		if info, err := os.Stat(filepath.Join(verDir, "kong")); err != nil || info.IsDir() {
			return false
		}
	}
	return true
}

// DiffWorktreeAgainstBaseline returns all deltas between the official Baseline and current creation/repo.
func DiffWorktreeAgainstBaseline(stateDir string) ([]FileDelta, error) {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	return diffTreeAgainstRepo(stateDir, baselineTree(base))
}

// ListSavedVersions returns ordered SavedVersions (newest first) along with the saved index.
func ListSavedVersions(stateDir, currentBundleVersion, currentBundleSrcSHA string) ([]SavedVersion, SavedVersionIndex, error) {
	idx, err := loadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, idx, err
	}
	out := make([]SavedVersion, 0, len(idx.Order))
	for _, id := range idx.Order {
		var v SavedVersion
		if err := ReadJSONFile(VersionMetaPath(stateDir, id), &v); err != nil {
			continue
		}
		v.ArtifactCached = versionHasCachedFiles(stateDir, v)
		v.NeedsRebuild = !v.ArtifactCached || !versionMatchesBundle(v, currentBundleVersion, currentBundleSrcSHA)
		out = append(out, v)
	}
	return out, idx, nil
}

// GetSavedVersion reads metadata for one SavedVersion by ID.
func GetSavedVersion(stateDir, id string) (*SavedVersion, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("version id is required")
	}
	var v SavedVersion
	if err := ReadJSONFile(VersionMetaPath(stateDir, id), &v); err != nil {
		return nil, err
	}
	v.ArtifactCached = versionHasCachedFiles(stateDir, v)
	v.NeedsRebuild = !v.ArtifactCached
	return &v, nil
}

// ActiveWorkingVersion returns the SavedVersion currently backing creation/repo, or nil if based on Factory.
func ActiveWorkingVersion(stateDir string) (*SavedVersion, error) {
	idx, err := loadSavedVersionIndex(stateDir)
	if err != nil || strings.TrimSpace(idx.WorkingVersionID) == "" {
		return nil, err
	}
	v, err := GetSavedVersion(stateDir, idx.WorkingVersionID)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return v, err
}

func copyVersionArtifacts(srcDir, dstDir string, receipt *GateReceipt) (bool, error) {
	if err := EnsurePrivateDir(dstDir); err != nil {
		return false, err
	}
	srcDylib := filepath.Join(srcDir, "libKongCore.dylib")
	dstDylib := filepath.Join(dstDir, "libKongCore.dylib")
	if err := copyFileExact(srcDylib, dstDylib, 0700); err != nil {
		return false, err
	}
	if receipt != nil && receipt.DylibSHA256 != "" {
		sha, err := FileSHA256(dstDylib)
		if err != nil || !strings.EqualFold(sha, receipt.DylibSHA256) {
			return false, fmt.Errorf("version dylib digest mismatch for %s", receipt.BuildID)
		}
	}
	if receipt != nil && receipt.ServerChanged {
		srcSrv := filepath.Join(srcDir, "kong")
		dstSrv := filepath.Join(dstDir, "kong")
		if err := copyFileExact(srcSrv, dstSrv, 0700); err != nil {
			return false, err
		}
		if receipt.ServerSHA != "" {
			sSHA, err := FileSHA256(dstSrv)
			if err != nil || !strings.EqualFold(sSHA, receipt.ServerSHA) {
				return false, fmt.Errorf("version kong digest mismatch for %s", receipt.BuildID)
			}
		}
	}
	if receipt != nil {
		if err := WriteJSONAtomic(filepath.Join(dstDir, "receipt.json"), receipt); err != nil {
			return false, err
		}
	}
	return true, nil
}

func resolveSaveSourceSlot(stateDir, requested string) (string, error) {
	s := strings.TrimSpace(requested)
	if s != "" {
		return s, nil
	}
	if _, err := PendingReceipt(stateDir); err == nil {
		return SlotPending, nil
	}
	if active, err := ReadActiveSlotState(stateDir); err == nil && (active.ActiveSlot == SlotA || active.ActiveSlot == SlotB) {
		return active.ActiveSlot, nil
	}
	return "", errors.New("no built customization slot available to save")
}

// SaveVersion persists a built slot (pending, slot-a, or slot-b) as a named SavedVersion.
func SaveVersion(stateDir string, req SaveVersionRequest) (*SavedVersion, error) {
	slot, err := resolveSaveSourceSlot(stateDir, req.SourceSlot)
	if err != nil {
		return nil, err
	}
	slotDir := SlotDir(stateDir, slot)
	var receipt GateReceipt
	if err := ReadJSONFile(filepath.Join(slotDir, "receipt.json"), &receipt); err != nil {
		return nil, fmt.Errorf("read slot %s receipt: %w", slot, err)
	}

	idx, err := loadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)

	// Deduplicate repeated saves of the same build unless ForceNew is requested.
	if !req.ForceNew && receipt.BuildID != "" {
		for _, existingID := range idx.Order {
			var existing SavedVersion
			if rErr := ReadJSONFile(VersionMetaPath(stateDir, existingID), &existing); rErr != nil {
				continue
			}
			if existing.BuildID != receipt.BuildID {
				continue
			}
			changed := false
			if trimmed := strings.TrimSpace(req.Name); trimmed != "" && (!req.NameIsDefault || strings.TrimSpace(existing.Name) == "") {
				name, nErr := normalizeVersionName(trimmed)
				if nErr != nil {
					return nil, nErr
				}
				if existing.Name != name {
					existing.Name = name
					changed = true
				}
			}
			if desc := strings.TrimSpace(req.Description); desc != "" && existing.Description != desc {
				existing.Description = desc
				changed = true
			}
			if !versionHasCachedFiles(stateDir, existing) {
				if cached, cErr := copyVersionArtifacts(slotDir, VersionDir(stateDir, existing.ID), &receipt); cErr == nil && cached {
					existing.ArtifactCached = true
					changed = true
				}
			} else {
				existing.ArtifactCached = true
			}
			if changed {
				existing.UpdatedAt = now
				if wErr := WriteJSONAtomic(VersionMetaPath(stateDir, existing.ID), existing); wErr != nil {
					return nil, wErr
				}
			}
			if req.SetWorking && idx.WorkingVersionID != existing.ID {
				idx.WorkingVersionID = existing.ID
				if wErr := saveSavedVersionIndex(stateDir, idx); wErr != nil {
					return nil, wErr
				}
			}
			return &existing, nil
		}
	}

	rawName := strings.TrimSpace(req.Name)
	if rawName == "" {
		rawName = "Collection " + time.Now().Format("01-02 15:04")
	}
	name, err := normalizeVersionName(rawName)
	if err != nil {
		return nil, err
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = fmt.Sprintf("ver-%s-%s", time.Now().UTC().Format("20060102-150405"), randomHex8())
	} else {
		id = sanitizeComponent(id)
	}

	var files []FileDelta
	if rErr := ReadJSONFile(SlotSourceDeltasPath(stateDir, slot), &files); rErr != nil {
		if dFiles, dErr := DiffWorktreeAgainstBaseline(stateDir); dErr == nil {
			files = dFiles
		}
	}

	var items []CollectionItem
	if features, fErr := ListFeatures(stateDir); fErr == nil {
		for _, fp := range features {
			if fp.Enabled && fp.Status == FeatureStatusActive {
				items = append(items, CollectionItem{ID: fp.ID, Title: fp.Title})
			}
		}
	}

	verDir := VersionDir(stateDir, id)
	cached, err := copyVersionArtifacts(slotDir, verDir, &receipt)
	if err != nil {
		return nil, err
	}

	baseVersion := receipt.BaseVersion
	baseSrcSHA := receipt.SrcSHA256
	if base, bErr := LoadActiveBaseline(stateDir); bErr == nil {
		if baseVersion == "" {
			baseVersion = base.Version
		}
		if baseSrcSHA == "" {
			baseSrcSHA = base.SrcSHA256
		}
	}

	v := SavedVersion{
		ID:             id,
		Name:           name,
		Description:    strings.TrimSpace(req.Description),
		BuildID:        receipt.BuildID,
		BaseVersion:    baseVersion,
		BaseSrcSHA256:  baseSrcSHA,
		Items:          items,
		Files:          files,
		ServerChanged:  receipt.ServerChanged,
		ArtifactCached: cached,
		Receipt:        &receipt,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := WriteJSONAtomic(VersionMetaPath(stateDir, id), v); err != nil {
		return nil, err
	}

	nextOrder := make([]string, 0, len(idx.Order)+1)
	nextOrder = append(nextOrder, id)
	for _, oldID := range idx.Order {
		if oldID != id {
			nextOrder = append(nextOrder, oldID)
		}
	}
	idx.Order = nextOrder
	if req.SetWorking {
		idx.WorkingVersionID = id
	}
	if err := saveSavedVersionIndex(stateDir, idx); err != nil {
		return nil, err
	}

	active, _ := ReadActiveSlotState(stateDir)
	pruneOldVersionBinaries(stateDir, idx.Order, active.VersionID, maxCachedVersionBinary)
	return &v, nil
}

func pruneOldVersionBinaries(stateDir string, order []string, activeVersionID string, keepCount int) {
	if keepCount <= 0 {
		return
	}
	kept := 0
	for _, id := range order {
		if id == activeVersionID {
			continue
		}
		verDir := VersionDir(stateDir, id)
		dylibPath := filepath.Join(verDir, "libKongCore.dylib")
		if _, err := os.Stat(dylibPath); err != nil {
			continue
		}
		kept++
		if kept <= keepCount {
			continue
		}
		_ = os.Remove(dylibPath)
		_ = os.Remove(filepath.Join(verDir, "kong"))
		var v SavedVersion
		if rErr := ReadJSONFile(VersionMetaPath(stateDir, id), &v); rErr == nil {
			v.ArtifactCached = false
			v.NeedsRebuild = true
			_ = WriteJSONAtomic(VersionMetaPath(stateDir, id), v)
		}
	}
}

// RenameSavedVersion updates a saved version's display name.
func RenameSavedVersion(stateDir, id, newName string) (*SavedVersion, error) {
	name, err := normalizeVersionName(newName)
	if err != nil {
		return nil, err
	}
	v, err := GetSavedVersion(stateDir, id)
	if err != nil {
		return nil, err
	}
	v.Name = name
	v.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := WriteJSONAtomic(VersionMetaPath(stateDir, v.ID), v); err != nil {
		return nil, err
	}
	return v, nil
}

// DeleteSavedVersion removes a saved version directory and clears dangling active/working references.
func DeleteSavedVersion(stateDir, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("version id is required")
	}
	idx, err := loadSavedVersionIndex(stateDir)
	if err != nil {
		return err
	}
	next := make([]string, 0, len(idx.Order))
	found := false
	for _, cur := range idx.Order {
		if cur == id {
			found = true
			continue
		}
		next = append(next, cur)
	}
	if !found {
		return fmt.Errorf("saved version %q not found", id)
	}
	idx.Order = next
	if idx.WorkingVersionID == id {
		idx.WorkingVersionID = ""
	}
	if err := saveSavedVersionIndex(stateDir, idx); err != nil {
		return err
	}

	if active, aErr := ReadActiveSlotState(stateDir); aErr == nil && active.VersionID == id {
		active.VersionID = ""
		_ = WriteJSONAtomic(ActivePath(stateDir), active)
	}
	_ = os.RemoveAll(VersionDir(stateDir, id))
	return nil
}

// CheckoutSavedVersion resets creation/repo to Factory ("factory" or "") or to the named SavedVersion's source tree.
func CheckoutSavedVersion(stateDir, versionID string) (*SavedVersion, error) {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(versionID)
	var version *SavedVersion
	tree := baselineTree(base)
	if targetID != "" && targetID != SlotFactory {
		v, err := GetSavedVersion(stateDir, targetID)
		if err != nil {
			return nil, fmt.Errorf("load saved version %q: %w", targetID, err)
		}
		if err := applyDeltasToTree(stateDir, tree, v.Files, v.Name); err != nil {
			return nil, err
		}
		version = v
		targetID = v.ID
	} else {
		targetID = ""
	}

	// Clear active feature stack so the newly selected version starts cleanly.
	if features, fErr := ListFeatures(stateDir); fErr == nil {
		now := time.Now().UTC().Format(time.RFC3339)
		for i := range features {
			fp := &features[i]
			if !fp.Enabled && fp.Status != FeatureStatusActive {
				continue
			}
			fp.Enabled = false
			if fp.Status == FeatureStatusActive {
				fp.Status = FeatureStatusDisabled
			}
			fp.UpdatedAt = now
			if wErr := WriteJSONAtomic(FeaturePath(stateDir, fp.ID), fp); wErr != nil {
				return nil, wErr
			}
		}
	}

	if err := materializeTreeToRepo(stateDir, tree); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(SlotDir(stateDir, SlotPending))

	idx, err := loadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, err
	}
	idx.WorkingVersionID = targetID
	if err := saveSavedVersionIndex(stateDir, idx); err != nil {
		return nil, err
	}
	return version, nil
}

// StageSavedVersionToPending stages a compatible saved version's binaries into builds/pending/ for Gate 3 promotion.
// Returns (receipt, false, nil) when ready for instant hot-swap, or (nil, true, nil) when a rebuild is needed.
func StageSavedVersionToPending(stateDir, versionID, currentBundleVersion, currentBundleSrcSHA string) (*GateReceipt, bool, error) {
	v, err := GetSavedVersion(stateDir, versionID)
	if err != nil {
		return nil, false, err
	}
	if !versionHasCachedFiles(stateDir, *v) || v.Receipt == nil || !versionMatchesBundle(*v, currentBundleVersion, currentBundleSrcSHA) {
		return nil, true, nil
	}

	verDir := VersionDir(stateDir, v.ID)
	if v.Receipt.DylibSHA256 != "" {
		sha, err := FileSHA256(filepath.Join(verDir, "libKongCore.dylib"))
		if err != nil || !strings.EqualFold(sha, v.Receipt.DylibSHA256) {
			return nil, true, nil
		}
	}
	if v.Receipt.ServerChanged && v.Receipt.ServerSHA != "" {
		sSHA, err := FileSHA256(filepath.Join(verDir, "kong"))
		if err != nil || !strings.EqualFold(sSHA, v.Receipt.ServerSHA) {
			return nil, true, nil
		}
	}

	pendingDir := SlotDir(stateDir, SlotPending)
	_ = os.RemoveAll(pendingDir)
	if _, err := copyVersionArtifacts(verDir, pendingDir, v.Receipt); err != nil {
		return nil, false, err
	}
	if len(v.Files) > 0 {
		_ = WriteJSONAtomic(SlotSourceDeltasPath(stateDir, SlotPending), v.Files)
	}
	return v.Receipt, false, nil
}
