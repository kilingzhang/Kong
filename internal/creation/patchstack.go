// Package creation builds Creation Mode changes as a patch stack and runs their gates.
// Active spec: docs/specs/creation-and-observability.md
package creation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"kong/internal/archlint"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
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
	case s == "internal/workshopslot" || strings.HasPrefix(s, "internal/workshopslot/"):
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
	case s == "internal/irohp2p" || strings.HasPrefix(s, "internal/irohp2p/"):
		return true
	case s == "internal/speech" || strings.HasPrefix(s, "internal/speech/"):
		return true
	case s == "internal/liveactivity" || strings.HasPrefix(s, "internal/liveactivity/"):
		return true
	case s == "internal/mobilekeepalive" || strings.HasPrefix(s, "internal/mobilekeepalive/"):
		return true
	case s == "internal/mobilevoice" || strings.HasPrefix(s, "internal/mobilevoice/"):
		return true
	case strings.Contains(s, "/swift/") || strings.Contains(s, "/rust/") || strings.Contains(s, "/zig/") || strings.HasSuffix(s, "_native.go"):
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

// MatchesServerDomain reports whether rel modifies any Go or native source file
// that participates in the ./cmd/kong server binary build closure.
func MatchesServerDomain(rel string) bool {
	s := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
	if s == "go.mod" || s == "go.sum" {
		return true
	}
	if strings.HasPrefix(s, "locales/") && strings.HasSuffix(s, ".json") {
		return false
	}
	dir := path.Dir(s)
	if dir == "." || dir == "" {
		return false
	}
	if archlint.IsServerDomainPackage(dir) {
		return true
	}
	// Native Swift/Rust subtrees nested inside a server package (e.g. internal/irohp2p/rust/...).
	for cur := path.Dir(dir); cur != "." && cur != "/" && cur != ""; cur = path.Dir(cur) {
		if archlint.IsServerDomainPackage(cur) {
			return true
		}
	}
	return false
}

type stackEntry struct {
	data []byte
	sha  string
	mode uint32
}

func applyDeltasToTree(stateDir string, tree map[string]stackEntry, deltas []kongproto.FileDelta, label string) error {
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

func baselineTree(base *kongproto.Baseline) map[string]stackEntry {
	tree := make(map[string]stackEntry, len(base.Files))
	for rel, entry := range base.Files {
		tree[rel] = stackEntry{sha: entry.SHA256, mode: entry.Mode}
	}
	return tree
}

func computeStackedTree(stateDir string, base *kongproto.Baseline, features []kongproto.FeaturePatch, includeDisabledID string) (map[string]stackEntry, error) {
	tree := baselineTree(base)
	wv, err := workshopslot.ActiveWorkingVersion(stateDir)
	if err != nil {
		return nil, err
	}
	if wv != nil && len(wv.Files) > 0 {
		if err := applyDeltasToTree(stateDir, tree, wv.Files, wv.Name); err != nil {
			return nil, err
		}
	}

	for _, fp := range features {
		active := (fp.Enabled && fp.Status == kongproto.FeatureStatusActive) || fp.ID == includeDisabledID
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
	repo := workshopslot.RepoDir(stateDir)
	if err := workshopslot.EnsurePrivateDir(repo); err != nil {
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
		if err := workshopslot.WriteBytesAtomicNoSync(dst, ent.data, perm); err != nil {
			return err
		}
	}
	return nil
}

// MaterializeRepo deterministically syncs <StateDir>/creation/repo with Baseline + active base version + enabled patches.
func MaterializeRepo(stateDir string) error {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return err
	}
	features, err := workshopslot.ListFeatures(stateDir)
	if err != nil {
		return err
	}
	tree, err := computeStackedTree(stateDir, base, features, "")
	if err != nil {
		return err
	}
	return materializeTreeToRepo(stateDir, tree)
}

func diffTreeAgainstRepo(stateDir string, expected map[string]stackEntry) ([]kongproto.FileDelta, error) {
	repo := workshopslot.RepoDir(stateDir)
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

	var deltas []kongproto.FileDelta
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
		deltas = append(deltas, kongproto.FileDelta{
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
func WorktreeDiff(stateDir string) ([]kongproto.FileDelta, error) {
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return nil, err
	}
	features, err := workshopslot.ListFeatures(stateDir)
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
	base, err := workshopslot.LoadActiveBaseline(stateDir)
	if err != nil {
		return false, err
	}
	features, err := workshopslot.ListFeatures(stateDir)
	if err != nil {
		return false, err
	}
	expected, err := computeStackedTree(stateDir, base, features, "")
	if err != nil {
		return false, err
	}

	repo := workshopslot.RepoDir(stateDir)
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
