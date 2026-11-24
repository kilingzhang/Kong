package creation

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// IsForbiddenRepoPath returns true for host, gate, signing, and packaging files that creation may never modify.
func IsForbiddenRepoPath(rel string) bool {
	s := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
	switch {
	case s == "cmd/kong-host" || strings.HasPrefix(s, "cmd/kong-host/"):
		return true
	case s == "cmd/kong" || strings.HasPrefix(s, "cmd/kong/"):
		return true
	case s == "internal/creation" || strings.HasPrefix(s, "internal/creation/"):
		return true
	case s == "internal/notices" || strings.HasPrefix(s, "internal/notices/"):
		return true
	case s == "internal/applecloud" || strings.HasPrefix(s, "internal/applecloud/"):
		return true
	case s == "internal/windowchrome" || strings.HasPrefix(s, "internal/windowchrome/"):
		return true
	case s == "internal/remotehost" || strings.HasPrefix(s, "internal/remotehost/"):
		return true
	case s == "internal/remoteview" || strings.HasPrefix(s, "internal/remoteview/"):
		return true
	case strings.Contains(s, "/swift/") || strings.HasSuffix(s, "_native.go"):
		return true
	case s == "mygo.json" || s == "go.mod" || s == "go.sum" || s == "script/build-creation-bundle.sh":
		return true
	case s == ".git" || strings.HasPrefix(s, ".git/") ||
		s == "vendor" || strings.HasPrefix(s, "vendor/") ||
		s == "build" || strings.HasPrefix(s, "build/"):
		return true
	case strings.HasPrefix(s, "../") || s == ".." || filepath.IsAbs(s):
		return true
	}
	return false
}

// MatchesServerDomain reports whether rel modifies kongd/agentsvc/termsvc/servercli/creation, requiring paired kong compilation.
func MatchesServerDomain(rel string) bool {
	s := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
	return strings.HasPrefix(s, "internal/kongd/") ||
		strings.HasPrefix(s, "internal/agentsvc/") ||
		strings.HasPrefix(s, "internal/termsvc/") ||
		strings.HasPrefix(s, "internal/servercli/") ||
		strings.HasPrefix(s, "internal/remotehost/") ||
		strings.HasPrefix(s, "internal/remotehostsvc/") ||
		strings.HasPrefix(s, "internal/serverui/") ||
		strings.HasPrefix(s, "internal/agentinspect/") ||
		strings.HasPrefix(s, "internal/creation/") ||
		strings.HasPrefix(s, "cmd/kong/") ||
		s == "go.mod" || s == "go.sum"
}

func loadFeatureIndex(stateDir string) (FeatureIndex, error) {
	var idx FeatureIndex
	err := ReadJSONFile(FeaturesIndexPath(stateDir), &idx)
	if errors.Is(err, os.ErrNotExist) {
		return FeatureIndex{V: 1}, nil
	}
	if err != nil {
		return FeatureIndex{V: 1}, err
	}
	if idx.V == 0 {
		idx.V = 1
	}
	return idx, nil
}

// LoadBaseline loads the baseline indicated by features/index.json (or latest baseline).
func LoadActiveBaseline(stateDir string) (*Baseline, error) {
	idx, err := loadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	if idx.Base != "" {
		var b Baseline
		if err := ReadJSONFile(BaselinePath(stateDir, idx.Base), &b); err == nil {
			return &b, nil
		}
	}
	entries, err := os.ReadDir(BaselinesDir(stateDir))
	if err != nil {
		return nil, err
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".json") {
			var b Baseline
			if err := ReadJSONFile(filepath.Join(BaselinesDir(stateDir), ent.Name()), &b); err == nil {
				return &b, nil
			}
		}
	}
	return nil, os.ErrNotExist
}

// ListFeatures returns ordered FeaturePatches from disk.
func ListFeatures(stateDir string) ([]FeaturePatch, error) {
	idx, err := loadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	var out []FeaturePatch
	for _, id := range idx.Order {
		var fp FeaturePatch
		if err := ReadJSONFile(FeaturePath(stateDir, id), &fp); err == nil {
			out = append(out, fp)
		}
	}
	return out, nil
}

type stackEntry struct {
	data []byte
	sha  string
	mode uint32
}

func applyDeltasToTree(stateDir string, tree map[string]stackEntry, deltas []FileDelta, label string) error {
	readContent := func(rel string) (string, bool, uint32, error) {
		cur, ok := tree[rel]
		if !ok {
			return "", false, 0644, nil
		}
		if cur.data != nil {
			return string(cur.data), true, cur.mode, nil
		}
		b, err := readObject(stateDir, cur.sha)
		if err != nil {
			return "", false, 0644, err
		}
		cur.data = b
		tree[rel] = cur
		return string(b), true, cur.mode, nil
	}

	for _, delta := range deltas {
		curText, existed, _, err := readContent(delta.Path)
		if err != nil {
			return fmt.Errorf("read stacked %s: %w", delta.Path, err)
		}
		var baseBytes, targetBytes []byte
		if delta.BaseSHA256 != "" {
			if baseBytes, err = readObject(stateDir, delta.BaseSHA256); err != nil {
				return err
			}
		}
		if !delta.Deleted && delta.TargetSHA256 != "" {
			if targetBytes, err = readObject(stateDir, delta.TargetSHA256); err != nil {
				return err
			}
		}
		baseText := string(baseBytes)
		targetText := string(targetBytes)
		mode := delta.Mode
		if mode == 0 {
			mode = 0644
		}

		if delta.Deleted {
			if !existed || curText == baseText {
				delete(tree, delta.Path)
				continue
			}
			return fmt.Errorf("%q conflicts on deleted file %s", label, delta.Path)
		}
		if curText == baseText || (!existed && baseText == "") {
			tree[delta.Path] = stackEntry{data: targetBytes, sha: delta.TargetSHA256, mode: mode}
			continue
		}
		merged, clean, _ := Merge3(baseText, targetText, curText)
		if !clean {
			return fmt.Errorf("%q conflicts with active changes on %s", label, delta.Path)
		}
		mBytes := []byte(merged)
		mSHA, err := storeObject(stateDir, mBytes)
		if err != nil {
			return err
		}
		tree[delta.Path] = stackEntry{data: mBytes, sha: mSHA, mode: mode}
	}
	return nil
}

func baselineTree(base *Baseline) map[string]stackEntry {
	tree := make(map[string]stackEntry, len(base.Files))
	for rel, entry := range base.Files {
		tree[rel] = stackEntry{sha: entry.SHA256, mode: entry.Mode}
	}
	return tree
}

func computeStackedTree(stateDir string, base *Baseline, features []FeaturePatch, includeDisabledID string) (map[string]stackEntry, error) {
	tree := baselineTree(base)
	if wv, err := ActiveWorkingVersion(stateDir); err == nil && wv != nil && len(wv.Files) > 0 {
		if err := applyDeltasToTree(stateDir, tree, wv.Files, wv.Name); err != nil {
			return nil, err
		}
	}

	for _, fp := range features {
		active := (fp.Enabled && fp.Status == FeatureStatusActive) || fp.ID == includeDisabledID
		if !active {
			continue
		}
		if err := applyDeltasToTree(stateDir, tree, fp.Files, fp.Title); err != nil {
			return nil, err
		}
	}
	return tree, nil
}

func materializeTreeToRepo(stateDir string, tree map[string]stackEntry) error {
	repo := RepoDir(stateDir)
	if err := EnsurePrivateDir(repo); err != nil {
		return err
	}

	// Remove files previously tracked or added inside repo/ that are no longer in tree.
	var stale []string
	if err := filepath.WalkDir(repo, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil || rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if shouldSkipSourcePath(slash, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if _, keep := tree[slash]; !keep {
			stale = append(stale, path)
		}
		return nil
	}); err != nil {
		return err
	}
	for _, p := range stale {
		_ = os.Remove(p)
	}

	// Write changed or missing files cleanly without touching unmodified files (preserves Go build cache mtimes!).
	paths := make([]string, 0, len(tree))
	for p := range tree {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, rel := range paths {
		ent := tree[rel]
		dst := filepath.Join(repo, filepath.FromSlash(rel))
		existing, rErr := os.ReadFile(dst)
		if rErr == nil {
			if ent.data == nil {
				if obj, err := readObject(stateDir, ent.sha); err == nil {
					ent.data = obj
				}
			}
			if string(existing) == string(ent.data) {
				continue
			}
		}
		if ent.data == nil {
			obj, err := readObject(stateDir, ent.sha)
			if err != nil {
				return fmt.Errorf("load object %s for %s: %w", ent.sha, rel, err)
			}
			ent.data = obj
		}
		perm := os.FileMode(ent.mode)
		if perm == 0 {
			perm = 0644
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		if err := WriteBytesAtomicNoSync(dst, ent.data, perm); err != nil {
			return err
		}
	}
	return nil
}

// MaterializeRepo deterministically syncs <StateDir>/creation/repo with Baseline + active base version + enabled patches.
func MaterializeRepo(stateDir string) error {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return err
	}
	features, err := ListFeatures(stateDir)
	if err != nil {
		return err
	}
	tree, err := computeStackedTree(stateDir, base, features, "")
	if err != nil {
		return err
	}
	return materializeTreeToRepo(stateDir, tree)
}

func diffTreeAgainstRepo(stateDir string, expected map[string]stackEntry) ([]FileDelta, error) {
	repo := RepoDir(stateDir)
	actualPaths := make(map[string]os.FileInfo)
	if err := filepath.WalkDir(repo, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil || rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if shouldSkipSourcePath(slash, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks not allowed in creation repo: %s", slash)
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		actualPaths[slash] = info
		return nil
	}); err != nil {
		return nil, err
	}

	var deltas []FileDelta
	allSet := make(map[string]struct{}, len(expected)+len(actualPaths))
	for k := range expected {
		allSet[k] = struct{}{}
	}
	for k := range actualPaths {
		allSet[k] = struct{}{}
	}
	all := make([]string, 0, len(allSet))
	for k := range allSet {
		all = append(all, k)
	}
	sort.Strings(all)

	for _, rel := range all {
		exp, hadExp := expected[rel]
		info, hasAct := actualPaths[rel]
		var expBytes, actBytes []byte
		var err error
		if hadExp {
			if exp.data != nil {
				expBytes = exp.data
			} else if expBytes, err = readObject(stateDir, exp.sha); err != nil {
				return nil, err
			}
		}
		if hasAct {
			actBytes, err = os.ReadFile(filepath.Join(repo, filepath.FromSlash(rel)))
			if err != nil {
				return nil, err
			}
		}
		if hadExp && hasAct && string(expBytes) == string(actBytes) {
			continue
		}
		if IsForbiddenRepoPath(rel) {
			return nil, fmt.Errorf("protected file cannot be modified by creation: %s", rel)
		}
		var baseSHA, targetSHA string
		if hadExp {
			baseSHA = exp.sha
		}
		var mode uint32 = 0644
		if hasAct {
			mode = uint32(info.Mode().Perm())
			targetSHA, err = storeObject(stateDir, actBytes)
			if err != nil {
				return nil, err
			}
		}
		deltas = append(deltas, FileDelta{
			Path:         rel,
			BaseSHA256:   baseSHA,
			TargetSHA256: targetSHA,
			Mode:         mode,
			Deleted:      !hasAct,
			Diff:         UnifiedDiff(rel, string(expBytes), string(actBytes)),
		})
	}
	return deltas, nil
}

// WorktreeDiff computes changed/added/deleted FileDeltas between the active stack and repo/.
func WorktreeDiff(stateDir string) ([]FileDelta, error) {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := ListFeatures(stateDir)
	if err != nil {
		return nil, err
	}
	expected, err := computeStackedTree(stateDir, base, features, "")
	if err != nil {
		return nil, err
	}
	return diffTreeAgainstRepo(stateDir, expected)
}

var errWorktreeDirtyFound = errors.New("worktree dirty")

func fileMatchesExpected(stateDir, path string, exp stackEntry, h hash.Hash, copyBuf []byte) (bool, error) {
	if exp.data != nil {
		actBytes, err := os.ReadFile(path)
		if err != nil {
			return false, err
		}
		return bytes.Equal(exp.data, actBytes), nil
	}
	if exp.sha != "" {
		f, err := os.Open(path)
		if err != nil {
			return false, err
		}
		h.Reset()
		_, copyErr := io.CopyBuffer(h, f, copyBuf)
		closeErr := f.Close()
		if copyErr != nil {
			return false, copyErr
		}
		if closeErr != nil {
			return false, closeErr
		}
		var sum [sha256.Size]byte
		return strings.EqualFold(hex.EncodeToString(h.Sum(sum[:0])), exp.sha), nil
	}
	expBytes, err := readObject(stateDir, exp.sha)
	if err != nil {
		return false, err
	}
	actBytes, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	return bytes.Equal(expBytes, actBytes), nil
}

// IsWorktreeDirty reports whether repo/ differs from the active stacked tree without
// reading objects/ or computing full unified diffs, returning on the first difference.
func IsWorktreeDirty(stateDir string) (bool, error) {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return false, err
	}
	features, err := ListFeatures(stateDir)
	if err != nil {
		return false, err
	}
	expected, err := computeStackedTree(stateDir, base, features, "")
	if err != nil {
		return false, err
	}

	repo := RepoDir(stateDir)
	h := sha256.New()
	copyBuf := make([]byte, 32*1024)
	seen := 0
	walkErr := filepath.WalkDir(repo, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(repo, path)
		if err != nil || rel == "." {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if shouldSkipSourcePath(slash, d.IsDir()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlinks not allowed in creation repo: %s", slash)
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}

		exp, hadExp := expected[slash]
		if !hadExp {
			if IsForbiddenRepoPath(slash) {
				return fmt.Errorf("protected file cannot be modified by creation: %s", slash)
			}
			return errWorktreeDirtyFound
		}
		seen++
		same, err := fileMatchesExpected(stateDir, path, exp, h, copyBuf)
		if err != nil {
			return err
		}
		if !same {
			if IsForbiddenRepoPath(slash) {
				return fmt.Errorf("protected file cannot be modified by creation: %s", slash)
			}
			return errWorktreeDirtyFound
		}
		return nil
	})
	if errors.Is(walkErr, errWorktreeDirtyFound) {
		return true, nil
	}
	if walkErr != nil {
		return false, walkErr
	}
	if seen != len(expected) {
		for rel := range expected {
			if IsForbiddenRepoPath(rel) {
				if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(rel))); err != nil {
					return false, fmt.Errorf("protected file cannot be modified by creation: %s", rel)
				}
			}
		}
		return true, nil
	}
	return false, nil
}

type RecordFeatureRequest struct {
	ID            string
	Slug          string
	Title         string
	PromptSummary string
	Receipt       *GateReceipt
}

func randomHex8() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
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
func RecordFeatureFromWorktree(stateDir string, req RecordFeatureRequest) (*FeaturePatch, error) {
	base, err := LoadActiveBaseline(stateDir)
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
	idx, err := loadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = fmt.Sprintf("feat-%s-%s", time.Now().UTC().Format("20060102-150405"), randomHex8())
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Creation " + time.Now().Format("15:04")
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = slugify(title)
	}

	fp := FeaturePatch{
		ID:            id,
		Slug:          slug,
		Title:         title,
		PromptSummary: strings.TrimSpace(req.PromptSummary),
		BaseVersion:   base.Version,
		BaseSrcSHA256: base.SrcSHA256,
		Enabled:       true,
		Status:        FeatureStatusActive,
		PatchID:       ComputePatchID(deltas),
		Files:         deltas,
		GateReceipt:   req.Receipt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := WriteJSONAtomic(FeaturePath(stateDir, fp.ID), fp); err != nil {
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
	if err := WriteJSONAtomic(FeaturesIndexPath(stateDir), idx); err != nil {
		return nil, err
	}
	return &fp, nil
}

// ToggleFeature enables or disables one FeaturePatch, checking merge conflicts cleanly and re-materializing repo/.
func ToggleFeature(stateDir, featID string, enabled bool) (*FeaturePatch, error) {
	base, err := LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := ListFeatures(stateDir)
	if err != nil {
		return nil, err
	}
	var target *FeaturePatch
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
		target.Status = FeatureStatusActive
		if _, err := computeStackedTree(stateDir, base, features, ""); err != nil {
			target.Enabled = false
			target.Status = FeatureStatusDisabled
			return nil, err
		}
	} else {
		target.Enabled = false
		if target.Status == FeatureStatusActive {
			target.Status = FeatureStatusDisabled
		}
	}
	target.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := WriteJSONAtomic(FeaturePath(stateDir, target.ID), target); err != nil {
		return nil, err
	}
	if err := MaterializeRepo(stateDir); err != nil {
		return nil, err
	}
	return target, nil
}

// MigrateStackToBaseline replays each FeaturePatch against a new official baseline using 3-way merge.
// Converged patches automatically retire to StatusUpstreamed; conflicting patches isolate as StatusNeedsAdaptation.
func MigrateStackToBaseline(stateDir string, oldBase, newBase *Baseline) (*MigrationReport, error) {
	idx, err := loadFeatureIndex(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := ListFeatures(stateDir)
	if err != nil {
		return nil, err
	}
	report := &MigrationReport{
		OldVersion: oldBase.Version,
		NewVersion: newBase.Version,
		MigratedAt: time.Now().UTC().Format(time.RFC3339),
	}

	for i := range features {
		fp := &features[i]
		if !fp.Enabled || fp.Status == FeatureStatusUpstreamed || fp.Status == FeatureStatusDisabled {
			continue
		}
		var nextDeltas []FileDelta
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
				delta.Conflicts = []ConflictHunk{{BaseStartLine: 1, BaseLines: splitLinesPreserve(string(newBytes))}}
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
			nextDeltas = append(nextDeltas, FileDelta{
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
			fp.Status = FeatureStatusUpstreamed
			fp.Enabled = false
			fp.UpstreamedInVersion = newBase.Version
			report.UpstreamIDs = append(report.UpstreamIDs, fp.ID)
		} else if hasConflict {
			fp.Status = FeatureStatusNeedsAdaptation
			fp.Enabled = false
			fp.Files = nextDeltas
			report.ConflictIDs = append(report.ConflictIDs, fp.ID)
		} else {
			fp.Status = FeatureStatusActive
			fp.Enabled = true
			fp.Files = nextDeltas
			fp.PatchID = ComputePatchID(nextDeltas)
			report.CleanIDs = append(report.CleanIDs, fp.ID)
		}
		if err := WriteJSONAtomic(FeaturePath(stateDir, fp.ID), fp); err != nil {
			return nil, err
		}
	}

	idx.Base = newBase.Version
	idx.SrcSHA = newBase.SrcSHA256
	if err := WriteJSONAtomic(FeaturesIndexPath(stateDir), idx); err != nil {
		return nil, err
	}
	if err := MaterializeRepo(stateDir); err != nil {
		return nil, err
	}
	return report, nil
}

// MarkFeatureAdapted updates or retires a conflicted FeaturePatch after AI adaptation succeeds in repo/.
func MarkFeatureAdapted(stateDir, featID string, receipt *GateReceipt) (*FeaturePatch, error) {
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
func BuildAdaptationPrompt(stateDir string, fp FeaturePatch) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Kong upgraded cleanly to %s. Your previous creation feature %q conflicted during 3-way merge and was safely isolated in %s.\n\n",
		fp.BaseVersion, fp.Title, RepoDir(stateDir))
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
func ExportContributionBundle(stateDir, featID, destDir string) (*ExportResult, error) {
	var fp FeaturePatch
	if err := ReadJSONFile(FeaturePath(stateDir, featID), &fp); err != nil {
		return nil, err
	}
	if destDir == "" {
		destDir = filepath.Join(ExportsDir(stateDir), sanitizeComponent(fp.Slug)+"-"+sanitizeComponent(fp.ID))
	}
	if err := EnsurePrivateDir(destDir); err != nil {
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

	patchName := "0001-" + sanitizeComponent(fp.Slug) + ".patch"
	patchPath := filepath.Join(destDir, patchName)
	if err := WriteBytesAtomic(patchPath, []byte(sanitized), 0644); err != nil {
		return nil, err
	}

	receiptPath := filepath.Join(destDir, "receipt.json")
	receipt := fp.GateReceipt
	if receipt == nil {
		receipt = &GateReceipt{V: 1, BaseVersion: fp.BaseVersion}
	}
	if err := WriteJSONAtomic(receiptPath, receipt); err != nil {
		return nil, err
	}

	return &ExportResult{
		FeatureID:   fp.ID,
		PatchPath:   patchPath,
		ReceiptPath: receiptPath,
		DiffText:    sanitized,
	}, nil
}
