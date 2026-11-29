package creation

import (
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type RecordFeatureRequest struct {
	ID            string
	Slug          string
	Title         string
	PromptSummary string
	Receipt       *kongproto.GateReceipt
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 36 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "custom-feature"
	}
	return out
}

// RecordFeatureFromWorktree saves current repo/ changes as an active FeaturePatch entry.
func RecordFeatureFromWorktree(stateDir string, req RecordFeatureRequest) (*kongproto.FeaturePatch, error) {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	deltas, err := WorktreeDiff(stateDir)
	if err != nil {
		return nil, err
	}
	if len(deltas) == 0 {
		return nil, nil
	}
	idx, err := workshopslot.LoadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = fmt.Sprintf("feat-%s-%s", time.Now().UTC().Format("20060102-150405"), workshopslot.RandomHex8())
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Creation " + time.Now().Format("15:04")
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = slugify(title)
	}

	fp := kongproto.FeaturePatch{
		ID:            id,
		Slug:          slug,
		Title:         title,
		PromptSummary: strings.TrimSpace(req.PromptSummary),
		BaseVersion:   base.Version,
		BaseSrcSHA256: base.SrcSHA256,
		Enabled:       true,
		Status:        kongproto.FeatureStatusActive,
		PatchID:       ComputePatchID(deltas),
		Files:         deltas,
		GateReceipt:   req.Receipt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturePath(stateDir, fp.ID), fp); err != nil {
		return nil, err
	}
	found := false
	for _, existing := range idx.Order {
		if existing == fp.ID {
			found = true
			break
		}
	}
	if !found {
		idx.Order = append(idx.Order, fp.ID)
	}
	idx.Base = base.Version
	idx.SrcSHA = base.SrcSHA256
	if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturesIndexPath(stateDir), idx); err != nil {
		return nil, err
	}
	return &fp, nil
}

// ToggleFeature enables or disables one FeaturePatch, checking merge conflicts cleanly and re-materializing repo/.
func ToggleFeature(stateDir, featID string, enabled bool) (*kongproto.FeaturePatch, error) {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := workshopslot.ListFeatures(stateDir)
	if err != nil {
		return nil, err
	}
	var target *kongproto.FeaturePatch
	for i := range features {
		if features[i].ID == featID {
			target = &features[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("feature %q not found", featID)
	}
	if enabled {
		target.Enabled = true
		target.Status = kongproto.FeatureStatusActive
		if _, err := computeStackedTree(stateDir, base, features, ""); err != nil {
			target.Enabled = false
			target.Status = kongproto.FeatureStatusDisabled
			return nil, err
		}
	} else {
		target.Enabled = false
		if target.Status == kongproto.FeatureStatusActive {
			target.Status = kongproto.FeatureStatusDisabled
		}
	}
	target.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturePath(stateDir, target.ID), target); err != nil {
		return nil, err
	}
	if err := MaterializeRepo(stateDir); err != nil {
		return nil, err
	}
	return target, nil
}

// MigrateStackToBaseline replays each FeaturePatch against a new official baseline using 3-way merge.
// Converged patches automatically retire to StatusUpstreamed; conflicting patches isolate as StatusNeedsAdaptation.
func MigrateStackToBaseline(stateDir string, oldBase, newBase *kongproto.Baseline) (*kongproto.MigrationReport, error) {
	idx, err := workshopslot.LoadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := workshopslot.ListFeatures(stateDir)
	if err != nil {
		return nil, err
	}
	report := &kongproto.MigrationReport{
		OldVersion: oldBase.Version,
		NewVersion: newBase.Version,
		MigratedAt: time.Now().UTC().Format(time.RFC3339),
	}

	for i := range features {
		fp := &features[i]
		if !fp.Enabled || fp.Status == kongproto.FeatureStatusUpstreamed || fp.Status == kongproto.FeatureStatusDisabled {
			continue
		}
		var nextDeltas []kongproto.FileDelta
		allUpstreamed := true
		hasConflict := false

		for _, delta := range fp.Files {
			oldBytes, _ := readObject(stateDir, delta.BaseSHA256)
			targetBytes := []byte(nil)
			if !delta.Deleted {
				targetBytes, _ = readObject(stateDir, delta.TargetSHA256)
			}
			newEnt, newExists := newBase.Files[delta.Path]
			var newBytes []byte
			if newExists {
				newBytes, _ = readObject(stateDir, newEnt.SHA256)
			}

			if delta.Deleted {
				if !newExists {
					continue // upstream also deleted
				}
				if string(oldBytes) == string(newBytes) {
					allUpstreamed = false
					delta.BaseSHA256 = newEnt.SHA256
					nextDeltas = append(nextDeltas, delta)
					continue
				}
				hasConflict = true
				delta.Conflicts = []kongproto.ConflictHunk{{BaseStartLine: 1, BaseLines: splitLinesPreserve(string(newBytes))}}
				nextDeltas = append(nextDeltas, delta)
				allUpstreamed = false
				continue
			}

			if newExists && string(newBytes) == string(targetBytes) {
				continue // this file's change is already present upstream
			}

			merged, clean, conflicts := Merge3(string(oldBytes), string(targetBytes), string(newBytes))
			if !clean {
				hasConflict = true
				allUpstreamed = false
				delta.Conflicts = conflicts
				nextDeltas = append(nextDeltas, delta)
				continue
			}
			if merged == string(newBytes) {
				continue
			}
			allUpstreamed = false
			mergedBytes := []byte(merged)
			mSHA, err := storeObject(stateDir, mergedBytes)
			if err != nil {
				return nil, err
			}
			mode := delta.Mode
			if newExists && newEnt.Mode != 0 {
				mode = newEnt.Mode
			}
			nextDeltas = append(nextDeltas, kongproto.FileDelta{
				Path:         delta.Path,
				BaseSHA256:   newEnt.SHA256,
				TargetSHA256: mSHA,
				Mode:         mode,
				Diff:         UnifiedDiff(delta.Path, string(newBytes), merged),
			})
		}

		fp.BaseVersion = newBase.Version
		fp.BaseSrcSHA256 = newBase.SrcSHA256
		fp.UpdatedAt = report.MigratedAt

		if allUpstreamed && len(nextDeltas) == 0 {
			fp.Status = kongproto.FeatureStatusUpstreamed
			fp.Enabled = false
			fp.UpstreamedInVersion = newBase.Version
			report.UpstreamIDs = append(report.UpstreamIDs, fp.ID)
		} else if hasConflict {
			fp.Status = kongproto.FeatureStatusNeedsAdaptation
			fp.Enabled = false
			fp.Files = nextDeltas
			report.ConflictIDs = append(report.ConflictIDs, fp.ID)
		} else {
			fp.Status = kongproto.FeatureStatusActive
			fp.Enabled = true
			fp.Files = nextDeltas
			fp.PatchID = ComputePatchID(nextDeltas)
			report.CleanIDs = append(report.CleanIDs, fp.ID)
		}
		if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturePath(stateDir, fp.ID), fp); err != nil {
			return nil, err
		}
	}

	idx.Base = newBase.Version
	idx.SrcSHA = newBase.SrcSHA256
	if err := workshopslot.WriteJSONAtomic(workshopslot.FeaturesIndexPath(stateDir), idx); err != nil {
		return nil, err
	}
	if err := MaterializeRepo(stateDir); err != nil {
		return nil, err
	}
	return report, nil
}

// MarkFeatureAdapted updates or retires a conflicted FeaturePatch after AI adaptation succeeds in repo/.
func MarkFeatureAdapted(stateDir, featID string, receipt *kongproto.GateReceipt) (*kongproto.FeaturePatch, error) {
	recorded, err := RecordFeatureFromWorktree(stateDir, RecordFeatureRequest{
		ID:      featID,
		Receipt: receipt,
	})
	if err != nil {
		return nil, err
	}
	return recorded, MaterializeRepo(stateDir)
}

// BuildAdaptationPrompt renders an AI prompt explaining how to semantically replay a conflicted FeaturePatch.
func BuildAdaptationPrompt(stateDir string, fp kongproto.FeaturePatch) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Kong upgraded cleanly to %s. Your previous creation feature %q conflicted during 3-way merge and was safely isolated in %s.\n\n",
		fp.BaseVersion, fp.Title, workshopslot.RepoDir(stateDir))
	if fp.PromptSummary != "" {
		fmt.Fprintf(&b, "Original user intent:\n%s\n\n", fp.PromptSummary)
	}
	b.WriteString("Conflicting files and original diffs:\n")
	for _, d := range fp.Files {
		fmt.Fprintf(&b, "\n### %s\n```diff\n%s```\n", d.Path, d.Diff)
		if len(d.Conflicts) > 0 {
			for _, ch := range d.Conflicts {
				fmt.Fprintf(&b, "Conflict near line %d: ours=%d lines, upstream=%d lines.\n",
					ch.BaseStartLine, len(ch.OursLines), len(ch.TheirsLines))
			}
		}
	}
	b.WriteString("\nPlease inspect the updated files in the repository, re-implement the original feature intent cleanly against the new codebase, keep i18n catalogs synced, and rebuild.")
	return b.String()
}

// SanitizePatchText strips host-specific home directories and state dirs before upstream contribution.
func SanitizePatchText(text, stateDir string) string {
	if stateDir != "" {
		text = strings.ReplaceAll(text, stateDir, "<KONG_STATE_DIR>")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		text = strings.ReplaceAll(text, home, "~")
	}
	return text
}

// ExportContributionBundle exports a sanitized git format-patch file and GateReceipt for upstream PRs.
func ExportContributionBundle(stateDir, featID, destDir string) (*kongproto.ExportResult, error) {
	var fp kongproto.FeaturePatch
	if err := workshopslot.ReadJSONFile(workshopslot.FeaturePath(stateDir, featID), &fp); err != nil {
		return nil, err
	}
	if destDir == "" {
		destDir = filepath.Join(workshopslot.ExportsDir(stateDir), workshopslot.SanitizeComponent(fp.Slug)+"-"+workshopslot.SanitizeComponent(fp.ID))
	}
	if err := workshopslot.EnsurePrivateDir(destDir); err != nil {
		return nil, err
	}

	var diffBuf strings.Builder
	var statBuf strings.Builder
	for _, d := range fp.Files {
		ins, del := 0, 0
		for _, line := range strings.Split(d.Diff, "\n") {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				ins++
			} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
				del++
			}
		}
		fmt.Fprintf(&statBuf, " %s | %d +%d -%d\n", d.Path, ins+del, ins, del)
		fmt.Fprintf(&diffBuf, "diff --git a/%s b/%s\n%s", d.Path, d.Path, d.Diff)
	}

	commitHash := fp.PatchID
	if len(commitHash) < 40 {
		commitHash = fmt.Sprintf("%-040s", commitHash)
		commitHash = strings.ReplaceAll(commitHash, " ", "0")
	}
	subject := fp.Title
	if subject == "" {
		subject = fp.Slug
	}
	summary := fp.PromptSummary
	if summary == "" {
		summary = "Contributed via Kong Creation Mode."
	}

	rawPatch := fmt.Sprintf("From %s Mon Sep 17 00:00:00 2001\nFrom: Kong Creation Mode <creation-mode@example.com>\nDate: %s\nSubject: [PATCH] %s\n\n%s\n---\n%s\n%s-- \nKong Creation Mode\n",
		commitHash, fp.UpdatedAt, subject, summary, statBuf.String(), diffBuf.String())
	sanitized := SanitizePatchText(rawPatch, stateDir)

	patchName := "0001-" + workshopslot.SanitizeComponent(fp.Slug) + ".patch"
	patchPath := filepath.Join(destDir, patchName)
	if err := workshopslot.WriteBytesAtomic(patchPath, []byte(sanitized), 0644); err != nil {
		return nil, err
	}

	receiptPath := filepath.Join(destDir, "receipt.json")
	receipt := fp.GateReceipt
	if receipt == nil {
		receipt = &kongproto.GateReceipt{V: 1, BaseVersion: fp.BaseVersion}
	}
	if err := workshopslot.WriteJSONAtomic(receiptPath, receipt); err != nil {
		return nil, err
	}

	return &kongproto.ExportResult{
		FeatureID:   fp.ID,
		PatchPath:   patchPath,
		ReceiptPath: receiptPath,
		DiffText:    sanitized,
	}, nil
}
