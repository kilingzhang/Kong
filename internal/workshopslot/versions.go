package workshopslot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/kongproto"
)

// DiffWorktreeAgainstBaselineFunc optionally computes uncommitted baseline deltas
// when creation patchstack support is registered in-process (unused in UI client slots).
var DiffWorktreeAgainstBaselineFunc func(stateDir string) ([]kongproto.FileDelta, error)

func diffWorktreeAgainstBaseline(stateDir string) ([]kongproto.FileDelta, error) {
	if DiffWorktreeAgainstBaselineFunc == nil {
		return nil, os.ErrNotExist
	}
	return DiffWorktreeAgainstBaselineFunc(stateDir)
}

const (
	maxVersionNameRunes    = 80
	maxCachedVersionBinary = 10
)

func LoadSavedVersionIndex(stateDir string) (kongproto.SavedVersionIndex, error) {
	var idx kongproto.SavedVersionIndex
	err := ReadJSONFile(VersionsIndexPath(stateDir), &idx)
	if errors.Is(err, os.ErrNotExist) {
		return kongproto.SavedVersionIndex{V: 1}, nil
	}
	if err != nil {
		return kongproto.SavedVersionIndex{V: 1}, err
	}
	if idx.V == 0 {
		idx.V = 1
	}
	return idx, nil
}

func SaveSavedVersionIndex(stateDir string, idx kongproto.SavedVersionIndex) error {
	if idx.V == 0 {
		idx.V = 1
	}
	if err := EnsurePrivateDir(VersionsDir(stateDir)); err != nil {
		return err
	}
	return WriteJSONAtomic(VersionsIndexPath(stateDir), idx)
}

func NormalizeVersionName(raw string) (string, error) {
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

func VersionMatchesBundle(v kongproto.SavedVersion, bundleVersion, bundleSrcSHA string) bool {
	if bundleVersion != "" && v.BaseVersion != "" && v.BaseVersion != bundleVersion {
		return false
	}
	if bundleSrcSHA != "" && v.BaseSrcSHA256 != "" && !strings.EqualFold(v.BaseSrcSHA256, bundleSrcSHA) {
		return false
	}
	return true
}

func VersionHasCachedFiles(stateDir string, v kongproto.SavedVersion) bool {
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

// ListSavedVersions returns ordered SavedVersions (newest first) along with the saved index.
func ListSavedVersions(stateDir, currentBundleVersion, currentBundleSrcSHA string) ([]kongproto.SavedVersion, kongproto.SavedVersionIndex, error) {
	idx, err := LoadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, idx, err
	}
	out := make([]kongproto.SavedVersion, 0, len(idx.Order))
	for _, id := range idx.Order {
		var v kongproto.SavedVersion
		if err := ReadJSONFile(VersionMetaPath(stateDir, id), &v); err != nil {
			continue
		}
		v.ArtifactCached = VersionHasCachedFiles(stateDir, v)
		v.NeedsRebuild = !v.ArtifactCached || !VersionMatchesBundle(v, currentBundleVersion, currentBundleSrcSHA)
		out = append(out, v)
	}
	return out, idx, nil
}

// GetSavedVersion reads metadata for one kongproto.SavedVersion by ID.
func GetSavedVersion(stateDir, id string) (*kongproto.SavedVersion, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("version id is required")
	}
	var v kongproto.SavedVersion
	if err := ReadJSONFile(VersionMetaPath(stateDir, id), &v); err != nil {
		return nil, err
	}
	v.ArtifactCached = VersionHasCachedFiles(stateDir, v)
	v.NeedsRebuild = !v.ArtifactCached
	return &v, nil
}

// ActiveWorkingVersion returns the kongproto.SavedVersion currently backing creation/repo, or nil if based on Factory.
func ActiveWorkingVersion(stateDir string) (*kongproto.SavedVersion, error) {
	idx, err := LoadSavedVersionIndex(stateDir)
	if err != nil || strings.TrimSpace(idx.WorkingVersionID) == "" {
		return nil, err
	}
	v, err := GetSavedVersion(stateDir, idx.WorkingVersionID)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return v, err
}

func CopyVersionArtifacts(srcDir, dstDir string, receipt *kongproto.GateReceipt) (bool, error) {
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
		return kongproto.SlotPending, nil
	}
	if active, err := ReadActiveSlotState(stateDir); err == nil && (active.ActiveSlot == kongproto.SlotA || active.ActiveSlot == kongproto.SlotB) {
		return active.ActiveSlot, nil
	}
	return "", errors.New("no built customization slot available to save")
}

// SaveVersion persists a built slot (pending, slot-a, or slot-b) as a named kongproto.SavedVersion.
func SaveVersion(stateDir string, req kongproto.SaveVersionRequest) (*kongproto.SavedVersion, error) {
	slot, err := resolveSaveSourceSlot(stateDir, req.SourceSlot)
	if err != nil {
		return nil, err
	}
	slotDir := SlotDir(stateDir, slot)
	var receipt kongproto.GateReceipt
	if err := ReadJSONFile(filepath.Join(slotDir, "receipt.json"), &receipt); err != nil {
		return nil, fmt.Errorf("read slot %s receipt: %w", slot, err)
	}

	idx, err := LoadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Format(time.RFC3339)

	// Deduplicate repeated saves of the same build unless ForceNew is requested.
	if !req.ForceNew && receipt.BuildID != "" {
		for _, existingID := range idx.Order {
			var existing kongproto.SavedVersion
			if rErr := ReadJSONFile(VersionMetaPath(stateDir, existingID), &existing); rErr != nil {
				continue
			}
			if existing.BuildID != receipt.BuildID {
				continue
			}
			changed := false
			if trimmed := strings.TrimSpace(req.Name); trimmed != "" && (!req.NameIsDefault || strings.TrimSpace(existing.Name) == "") {
				name, nErr := NormalizeVersionName(trimmed)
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
			if !VersionHasCachedFiles(stateDir, existing) {
				if cached, cErr := CopyVersionArtifacts(slotDir, VersionDir(stateDir, existing.ID), &receipt); cErr == nil && cached {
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
				if wErr := SaveSavedVersionIndex(stateDir, idx); wErr != nil {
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
	name, err := NormalizeVersionName(rawName)
	if err != nil {
		return nil, err
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = fmt.Sprintf("ver-%s-%s", time.Now().UTC().Format("20060102-150405"), RandomHex8())
	} else {
		id = SanitizeComponent(id)
	}

	var files []kongproto.FileDelta
	if rErr := ReadJSONFile(SlotSourceDeltasPath(stateDir, slot), &files); rErr != nil {
		if dFiles, dErr := diffWorktreeAgainstBaseline(stateDir); dErr == nil {
			files = dFiles
		}
	}

	var items []kongproto.CollectionItem
	if features, fErr := ListFeatures(stateDir); fErr == nil {
		for _, fp := range features {
			if fp.Enabled && fp.Status == kongproto.FeatureStatusActive {
				items = append(items, kongproto.CollectionItem{ID: fp.ID, Title: fp.Title})
			}
		}
	}

	verDir := VersionDir(stateDir, id)
	cached, err := CopyVersionArtifacts(slotDir, verDir, &receipt)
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

	v := kongproto.SavedVersion{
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
	if err := SaveSavedVersionIndex(stateDir, idx); err != nil {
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
		var v kongproto.SavedVersion
		if rErr := ReadJSONFile(VersionMetaPath(stateDir, id), &v); rErr == nil {
			v.ArtifactCached = false
			v.NeedsRebuild = true
			_ = WriteJSONAtomic(VersionMetaPath(stateDir, id), v)
		}
	}
}

// RenameSavedVersion updates a saved version's display name.
func RenameSavedVersion(stateDir, id, newName string) (*kongproto.SavedVersion, error) {
	name, err := NormalizeVersionName(newName)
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
	idx, err := LoadSavedVersionIndex(stateDir)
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
	if err := SaveSavedVersionIndex(stateDir, idx); err != nil {
		return err
	}

	if active, aErr := ReadActiveSlotState(stateDir); aErr == nil && active.VersionID == id {
		active.VersionID = ""
		_ = WriteJSONAtomic(ActivePath(stateDir), active)
	}
	_ = os.RemoveAll(VersionDir(stateDir, id))
	return nil
}
