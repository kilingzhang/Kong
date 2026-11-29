package creation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/workshopslot"
)

func init() {
	workshopslot.DiffWorktreeAgainstBaselineFunc = DiffWorktreeAgainstBaseline
}

// DiffWorktreeAgainstBaseline returns all deltas between the official Baseline and current creation/repo.
func DiffWorktreeAgainstBaseline(stateDir string) ([]kongproto.FileDelta, error) {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	return diffTreeAgainstRepo(stateDir, baselineTree(base))
}

// CheckoutSavedVersion resets creation/repo to Factory ("factory" or "") or to the named SavedVersion's source tree.
func CheckoutSavedVersion(stateDir, versionID string) (*kongproto.SavedVersion, error) {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(versionID)
	var version *kongproto.SavedVersion
	tree := baselineTree(base)
	if targetID != "" && targetID != kongproto.SlotFactory {
		v, err := workshopslot.GetSavedVersion(stateDir, targetID)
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
	if features, fErr := workshopslot.ListFeatures(stateDir); fErr == nil {
		now := time.Now().UTC().Format(time.RFC3339)
		for i := range features {
			fp := &features[i]
			if !fp.Enabled && fp.Status != kongproto.FeatureStatusActive {
				continue
			}
			fp.Enabled = false
			if fp.Status == kongproto.FeatureStatusActive {
				fp.Status = kongproto.FeatureStatusDisabled
			}
			fp.UpdatedAt = now
			if wErr := workshopslot.WriteJSONAtomic(workshopslot.FeaturePath(stateDir, fp.ID), fp); wErr != nil {
				return nil, wErr
			}
		}
	}

	if err := materializeTreeToRepo(stateDir, tree); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(workshopslot.SlotDir(stateDir, kongproto.SlotPending))

	idx, err := workshopslot.LoadSavedVersionIndex(stateDir)
	if err != nil {
		return nil, err
	}
	idx.WorkingVersionID = targetID
	if err := workshopslot.SaveSavedVersionIndex(stateDir, idx); err != nil {
		return nil, err
	}
	return version, nil
}

// StageSavedVersionToPending stages a compatible saved version's binaries into builds/pending/ for Gate 3 promotion.
// Returns (receipt, false, nil) when ready for instant hot-swap, or (nil, true, nil) when a rebuild is needed.
func StageSavedVersionToPending(stateDir, versionID, currentBundleVersion, currentBundleSrcSHA string) (*kongproto.GateReceipt, bool, error) {
	v, err := workshopslot.GetSavedVersion(stateDir, versionID)
	if err != nil {
		return nil, false, err
	}
	if !workshopslot.VersionHasCachedFiles(stateDir, *v) || v.Receipt == nil || !workshopslot.VersionMatchesBundle(*v, currentBundleVersion, currentBundleSrcSHA) {
		return nil, true, nil
	}

	verDir := workshopslot.VersionDir(stateDir, v.ID)
	if v.Receipt.DylibSHA256 != "" {
		sha, err := workshopslot.FileSHA256(filepath.Join(verDir, "libKongCore.dylib"))
		if err != nil || !strings.EqualFold(sha, v.Receipt.DylibSHA256) {
			return nil, true, nil
		}
	}
	if v.Receipt.ServerChanged && v.Receipt.ServerSHA != "" {
		sSHA, err := workshopslot.FileSHA256(filepath.Join(verDir, "kong"))
		if err != nil || !strings.EqualFold(sSHA, v.Receipt.ServerSHA) {
			return nil, true, nil
		}
	}

	pendingDir := workshopslot.SlotDir(stateDir, kongproto.SlotPending)
	_ = os.RemoveAll(pendingDir)
	if _, err := workshopslot.CopyVersionArtifacts(verDir, pendingDir, v.Receipt); err != nil {
		return nil, false, err
	}
	if len(v.Files) > 0 {
		_ = workshopslot.WriteJSONAtomic(workshopslot.SlotSourceDeltasPath(stateDir, kongproto.SlotPending), v.Files)
	}
	return v.Receipt, false, nil
}
