package creation

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func planGate1Tests(repo string, changedFiles []string, explicitPkgSpec string) gate1TestPlan {
	if spec := strings.TrimSpace(explicitPkgSpec); spec != "" {
		return gate1TestPlan{
			explicit: true,
			packages: strings.Fields(spec),
		}
	}
	if len(changedFiles) == 0 {
		return gate1TestPlan{
			skip:    true,
			summary: "No modified files relative to baseline; static checks passed.",
		}
	}

	pkgSet := make(map[string]struct{})
	needRoot := false
	rootPatterns := make(map[string]struct{})
	addRootSmoke := func() {
		rootPatterns["TestI18n.*"] = struct{}{}
	}
	addLocalePatterns := func() {
		rootPatterns["TestI18n.*"] = struct{}{}
		rootPatterns["TestLocale.*"] = struct{}{}
		rootPatterns["TestCatalog.*"] = struct{}{}
		rootPatterns["TestShortcut.*"] = struct{}{}
	}

	const maxRootTests = 24
	exactNames := make([]string, 0, 8)
	exactSeen := make(map[string]struct{})

	for _, rawRel := range changedFiles {
		rel := filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(rawRel), "./"))
		if rel == "" {
			continue
		}
		switch {
		case strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/"):
			if pkg, ok := nearestGoPackageWithTests(repo, rel); ok {
				pkgSet[pkg] = struct{}{}
			}
		case strings.HasPrefix(rel, "locales/") || strings.HasPrefix(rel, "resources/"):
			needRoot = true
			addLocalePatterns()
		case !strings.Contains(rel, "/") && strings.HasSuffix(rel, ".go"):
			needRoot = true
			addRootSmoke()
			for _, testFile := range matchRootTestFiles(repo, rel) {
				for _, fn := range collectTestFuncNames(testFile) {
					if _, dup := exactSeen[fn]; !dup {
						exactSeen[fn] = struct{}{}
						exactNames = append(exactNames, fn)
					}
				}
			}
		default:
			needRoot = true
			addRootSmoke()
		}
	}

	sort.Strings(exactNames)
	if len(exactNames) > maxRootTests {
		exactNames = exactNames[:maxRootTests]
	}
	for _, fn := range exactNames {
		rootPatterns[fn] = struct{}{}
	}

	pkgs := make([]string, 0, len(pkgSet))
	for pkg := range pkgSet {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	var rootRegex string
	if needRoot {
		if len(rootPatterns) == 0 {
			addRootSmoke()
		}
		pats := make([]string, 0, len(rootPatterns))
		for p := range rootPatterns {
			pats = append(pats, p)
		}
		sort.Strings(pats)
		rootRegex = "^(" + strings.Join(pats, "|") + ")$"
	}

	if len(pkgs) == 0 && !needRoot {
		return gate1TestPlan{
			skip:    true,
			summary: "Modified packages contain no Go tests; static checks passed.",
		}
	}

	return gate1TestPlan{
		packages:  pkgs,
		rootRegex: rootRegex,
	}
}

func isBuildVerbosePkgLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	if strings.ContainsAny(trimmed, " \t:()") {
		return false
	}
	return trimmed == "kong" || strings.Contains(trimmed, "/") || !strings.Contains(trimmed, ".")
}

// RunVerifyAndBuild executes Gate 0 (protected boundary), Gate 1 (i18n/generate/vet/test),
// and Gate 2 (CLT-free libKongCore.dylib + conditional kong) into builds/pending/.
func RunVerifyAndBuild(ctx context.Context, cfg VerifyBuildConfig) (*kongproto.GateReceipt, string, error) {
	r := &verifyBuildRunner{cfg: cfg}
	repo := workshopslot.RepoDir(cfg.StateDir)
	if _, err := os.Stat(filepath.Join(repo, "go.mod")); err != nil {
		return nil, "", fmt.Errorf("creation repo not bootstrapped: %w", err)
	}
	r.repo = repo
	r.buildID = strings.TrimSpace(cfg.BuildID)
	if r.buildID == "" {
		r.buildID = fmt.Sprintf("sd-%s-%s", time.Now().UTC().Format("20060102-150405"), workshopslot.RandomHex8())
	}
	defer func() {
		persistBuildLog(cfg.StateDir, r.buildID, r.logSnapshot())
	}()

	changedFiles, serverChanged, step0, err := r.runGate0Boundary()
	if err != nil {
		return nil, r.logSnapshot(), err
	}
	steps := []kongproto.GateStepStatus{step0}

	tc := ResolveToolchain(cfg.StateDir)
	if !tc.Ready && os.Getenv("KONG_CREATION_ALLOW_HOST_GO") == "1" {
		if hostGo, gErr := exec.LookPath("go"); gErr == nil {
			tc.GoBin = hostGo
		}
	}
	if tc.GoBin == "" {
		return nil, r.logSnapshot(), errors.New("portable Go toolchain is not installed")
	}

	step1, err := r.runGate1StaticAndTests(ctx, tc, changedFiles)
	if err != nil {
		return nil, r.logSnapshot(), err
	}
	steps = append(steps, step1)

	art, step2, err := r.runGate2BuildArtifacts(ctx, tc, serverChanged)
	if err != nil {
		return nil, r.logSnapshot(), err
	}
	steps = append(steps, step2)

	receipt := &kongproto.GateReceipt{
		V:             1,
		BuildID:       r.buildID,
		BaseVersion:   art.baseVer,
		SrcSHA256:     art.srcSHA,
		DylibSHA256:   art.dylibSHA,
		DylibCDHash:   art.dylibCDHash,
		ServerSHA:     art.serverSHA,
		ServerChanged: serverChanged,
		BundleID:      cfg.BundleID,
		TeamID:        cfg.TeamID,
		ChangedFiles:  changedFiles,
		Steps:         steps,
		BuiltAt:       time.Now().UTC().Format(time.RFC3339),
	}
	if err := workshopslot.WriteJSONAtomic(filepath.Join(art.pendingDir, "receipt.json"), receipt); err != nil {
		return nil, r.logSnapshot(), err
	}
	if baseDeltas, dErr := DiffWorktreeAgainstBaseline(cfg.StateDir); dErr == nil {
		_ = workshopslot.WriteJSONAtomic(workshopslot.SlotSourceDeltasPath(cfg.StateDir, kongproto.SlotPending), baseDeltas)
	}
	r.emitProgress(art.finalStage, 1.0, r.buildID, fmt.Sprintf("== Verification & build complete (%s) ==", r.buildID))
	return receipt, r.logSnapshot(), nil
}

const (
	maxPersistedBuildLogBytes  = 1 << 20
	maxPersistedBuildLogFiles  = 20
	persistedBuildLogRetention = 7 * 24 * time.Hour
)

// persistBuildLog writes the current build log under diagnostics/builds so a
// failed Gate survives an app restart and can be attached to a diagnostic
// bundle. The newest 20 files and 7 days are retained.
func persistBuildLog(stateDir, buildID, logText string) {
	text := strings.TrimSpace(logText)
	if text == "" {
		return
	}
	if len(text) > maxPersistedBuildLogBytes {
		text = "...\n" + text[len(text)-maxPersistedBuildLogBytes:]
	}
	dir := filepath.Join(stateDir, "diagnostics", "builds")
	if err := workshopslot.EnsurePrivateDir(dir); err != nil {
		return
	}
	path := filepath.Join(dir, workshopslot.SanitizeComponent(buildID)+".log")
	_ = workshopslot.WriteBytesAtomic(path, []byte(text+"\n"), 0600)
	pruneBuildLogs(dir, time.Now())
}

func pruneBuildLogs(dir string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type buildLogFile struct {
		path    string
		modTime time.Time
	}
	files := make([]buildLogFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, buildLogFile{path: filepath.Join(dir, entry.Name()), modTime: info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})
	cutoff := now.Add(-persistedBuildLogRetention)
	for i, file := range files {
		if i >= maxPersistedBuildLogFiles || file.modTime.Before(cutoff) {
			_ = os.Remove(file.path)
		}
	}
}
