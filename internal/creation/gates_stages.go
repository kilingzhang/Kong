package creation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/archlint"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
)

type verifyBuildRunner struct {
	cfg         VerifyBuildConfig
	repo        string
	buildID     string
	emitMu      sync.Mutex
	logBuf      bytes.Buffer
	curProgress float64
	curStage    string
	curDetail   string
}

type gate2BuildArtifacts struct {
	pendingDir  string
	baseVer     string
	srcSHA      string
	dylibSHA    string
	dylibCDHash string
	serverSHA   string
	finalStage  string
}

func (r *verifyBuildRunner) emitProgress(stage string, progress float64, detail string, msg string) {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	if stage != "" {
		r.curStage = stage
	}
	if progress > r.curProgress {
		if progress > 1 {
			progress = 1
		}
		r.curProgress = progress
	}
	if detail != "" {
		r.curDetail = detail
	}
	if msg != "" {
		r.logBuf.WriteString(msg)
		if !strings.HasSuffix(msg, "\n") {
			r.logBuf.WriteByte('\n')
		}
	}
	if r.cfg.OnStage != nil && (msg != "" || (stage != "" && stage == r.curStage)) {
		r.cfg.OnStage(r.curStage, msg)
	}
	if r.cfg.OnProgress != nil {
		r.cfg.OnProgress(r.curStage, r.curProgress, r.curDetail, msg)
	}
}

func (r *verifyBuildRunner) logSnapshot() string {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	return r.logBuf.String()
}

func (r *verifyBuildRunner) legacyEmit(stage, msg string) {
	r.emitProgress(stage, r.curProgress, "", msg)
}

func (r *verifyBuildRunner) runGate0Boundary() ([]string, bool, kongproto.GateStepStatus, error) {
	cfg := r.cfg
	// Gate 0: Diff & protected file boundary check across active stack + uncommitted worktree deltas.
	r.emitProgress("gate0_boundary", 0.03, "", "== Gate 0: Boundary check ==")
	t0 := time.Now()
	deltas, err := WorktreeDiff(cfg.StateDir)
	if err != nil {
		r.emitProgress("gate0_boundary", 0.03, "", err.Error())
		return nil, false, kongproto.GateStepStatus{}, fmt.Errorf("gate 0 boundary check: %w", err)
	}
	seenChanged := make(map[string]struct{}, len(deltas))
	changedFiles := make([]string, 0, len(deltas))
	serverChanged := false
	recordChanged := func(rel string) error {
		if IsForbiddenRepoPath(rel) {
			return fmt.Errorf("protected file modification blocked: %s", rel)
		}
		if MatchesServerDomain(rel) {
			serverChanged = true
		}
		if _, exists := seenChanged[rel]; !exists {
			seenChanged[rel] = struct{}{}
			changedFiles = append(changedFiles, rel)
		}
		return nil
	}
	if wv, wErr := workshopslot.ActiveWorkingVersion(cfg.StateDir); wErr == nil && wv != nil {
		for _, fd := range wv.Files {
			if err := recordChanged(fd.Path); err != nil {
				r.emitProgress("gate0_boundary", 0.05, "", err.Error())
				return nil, false, kongproto.GateStepStatus{}, fmt.Errorf("gate 0 boundary check: %w", err)
			}
		}
	}
	if features, fErr := workshopslot.ListFeatures(cfg.StateDir); fErr == nil {
		for _, fp := range features {
			if !fp.Enabled || fp.Status != kongproto.FeatureStatusActive {
				continue
			}
			for _, fd := range fp.Files {
				if err := recordChanged(fd.Path); err != nil {
					r.emitProgress("gate0_boundary", 0.05, "", err.Error())
					return nil, false, kongproto.GateStepStatus{}, fmt.Errorf("gate 0 boundary check: %w", err)
				}
			}
		}
	}
	for _, d := range deltas {
		if err := recordChanged(d.Path); err != nil {
			r.emitProgress("gate0_boundary", 0.05, "", err.Error())
			return nil, false, kongproto.GateStepStatus{}, fmt.Errorf("gate 0 boundary check: %w", err)
		}
	}
	r.emitProgress("gate0_boundary", 0.10, fmt.Sprintf("%d file(s)", len(changedFiles)), "")
	step := kongproto.GateStepStatus{
		Name:       "gate0_boundary",
		Passed:     true,
		DurationMS: time.Since(t0).Milliseconds(),
		Summary:    fmt.Sprintf("%d modified files", len(changedFiles)),
	}

	return changedFiles, serverChanged, step, nil
}

func (r *verifyBuildRunner) runGate1StaticAndTests(ctx context.Context, tc ResolvedToolchain, changedFiles []string) (kongproto.GateStepStatus, error) {
	cfg, repo := r.cfg, r.repo
	// Gate 1: Static checks (mygo i18n check, generate, vet, archlint) & incremental tests.
	r.emitProgress("gate1_static", 0.12, "mygo", "== Gate 1: i18n, generate & static checks ==")
	t1 := time.Now()
	mygoBin := ensureMygoBin(ctx, cfg.StateDir, repo, cfg.HelpersDir, tc, r.legacyEmit)
	baseEnv := buildCreationEnv(cfg.StateDir, tc, "CGO_ENABLED=0", "CI=true", "CC=false")
	if mygoBin != "" {
		r.emitProgress("gate1_static", 0.16, "i18n", "")
		out, err := runCommandCapture(ctx, repo, baseEnv, mygoBin, "i18n", "check", ".")
		if out != "" {
			r.emitProgress("gate1_static", 0.21, "i18n", out)
		}
		if err != nil {
			return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (i18n check .): %w", err)
		}

		r.emitProgress("gate1_static", 0.23, "locales", "")
		genOut, err := syncLocalesCatalogGen(ctx, cfg.StateDir, repo, mygoBin, tc)
		if genOut != "" {
			r.emitProgress("gate1_static", 0.27, "locales", genOut)
		}
		if err != nil {
			return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (generate .): %w", err)
		}

		r.emitProgress("gate1_static", 0.29, "vet", "")
		vetFrac := 0.29
		out, err = runCommandStream(ctx, repo, baseEnv, func() {
			if vetFrac < 0.35 {
				vetFrac += 0.01
				r.emitProgress("gate1_static", vetFrac, "vet", "")
			}
		}, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				r.emitProgress("gate1_static", vetFrac, "vet", line)
			}
		}, mygoBin, "vet", ".")
		if err != nil {
			if strings.TrimSpace(out) != "" && r.logSnapshot() == "" {
				r.emitProgress("gate1_static", vetFrac, "vet", out)
			}
			return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (vet .): %w", err)
		}
	} else {
		r.emitProgress("gate1_static", 0.24, "vet", "")
		vetFrac := 0.24
		out, err := runCommandStream(ctx, repo, baseEnv, func() {
			if vetFrac < 0.35 {
				vetFrac += 0.015
				r.emitProgress("gate1_static", vetFrac, "vet", "")
			}
		}, func(line string) {
			if strings.TrimSpace(line) != "" {
				r.emitProgress("gate1_static", vetFrac, "vet", line)
			}
		}, tc.GoBin, "vet", "-mod=vendor", "-buildvcs=false", "./...")
		if err != nil {
			if strings.TrimSpace(out) != "" && r.logSnapshot() == "" {
				r.emitProgress("gate1_static", vetFrac, "vet", out)
			}
			return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (go vet): %w", err)
		}
	}

	r.emitProgress("gate1_static", 0.35, "archlint", "")
	archViols, archErr := archlint.CheckRepo(archlint.Options{RootDir: repo})
	if archErr != nil {
		return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (archlint): %w", archErr)
	}
	if len(archViols) > 0 {
		r.emitProgress("gate1_static", 0.35, "archlint", archlint.FormatViolations(archViols))
		return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 (archlint): %d architectural violation(s)", len(archViols))
	}

	if !cfg.SkipGate1Test {
		plan := planGate1Tests(repo, changedFiles, cfg.TestPkgSpec)
		if plan.skip {
			r.emitProgress("gate1_tests", 0.64, "skipped", plan.summary)
		} else {
			doneCount := 0
			testFrac := 0.36
			runTestInvocation := func(desc string, args ...string) error {
				r.emitProgress("gate1_tests", testFrac, desc, desc)
				_, err := runCommandStream(ctx, repo, baseEnv, func() {
					if testFrac < 0.62 {
						testFrac += 0.008
						r.emitProgress("gate1_tests", testFrac, "", "")
					}
				}, func(line string) {
					trimmed := strings.TrimSpace(line)
					if trimmed == "" {
						return
					}
					if !strings.HasPrefix(line, " ") && strings.HasPrefix(line, "=== RUN   ") {
						name := strings.TrimSpace(strings.TrimPrefix(line, "=== RUN   "))
						r.emitProgress("gate1_tests", testFrac, name, "")
						return
					}
					if strings.HasPrefix(line, "=== ") || strings.HasPrefix(line, "    --- PASS:") || strings.HasPrefix(line, "    --- SKIP:") {
						return
					}
					if strings.HasPrefix(line, "--- PASS:") || strings.HasPrefix(line, "--- SKIP:") || strings.HasPrefix(line, "ok  \t") || strings.HasPrefix(line, "ok ") {
						doneCount++
						target := 0.36 + 0.27*(1-1/(1+0.18*float64(doneCount)))
						if target > testFrac {
							testFrac = target
						}
					}
					r.emitProgress("gate1_tests", testFrac, "", line)
				}, tc.GoBin, args...)
				return err
			}

			if plan.explicit {
				args := append([]string{"test", "-mod=vendor", "-buildvcs=false", "-v"}, plan.packages...)
				if err := runTestInvocation("Running Go tests ("+strings.Join(plan.packages, " ")+")...", args...); err != nil {
					return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 tests failed: %w", err)
				}
			} else {
				if len(plan.packages) > 0 {
					args := append([]string{"test", "-mod=vendor", "-buildvcs=false", "-short", "-v"}, plan.packages...)
					if err := runTestInvocation("Running package tests: "+strings.Join(plan.packages, " "), args...); err != nil {
						return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 tests failed: %w", err)
					}
				}
				if plan.rootRegex != "" {
					if err := runTestInvocation("Running targeted root tests...", "test", "-mod=vendor", "-buildvcs=false", "-short", "-v", "-run", plan.rootRegex, "."); err != nil {
						return kongproto.GateStepStatus{}, fmt.Errorf("gate 1 tests failed: %w", err)
					}
				}
			}
			r.emitProgress("gate1_tests", 0.64, "", "")
		}
	} else {
		r.emitProgress("gate1_tests", 0.64, "skipped", "")
	}
	step := kongproto.GateStepStatus{
		Name:       "gate1_verify",
		Passed:     true,
		DurationMS: time.Since(t1).Milliseconds(),
		Summary:    "i18n, vet & tests passed",
	}

	return step, nil
}

func (r *verifyBuildRunner) runGate2BuildArtifacts(ctx context.Context, tc ResolvedToolchain, serverChanged bool) (gate2BuildArtifacts, kongproto.GateStepStatus, error) {
	cfg, repo, buildID := r.cfg, r.repo, r.buildID
	// Gate 2: Build libKongCore.dylib (+ kong if needed) into builds/pending/.
	if tc.ZigBin == "" || !tc.Ready {
		if _, sErr := os.Stat(tc.CCWrap); sErr != nil {
			return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, errors.New("portable Zig + sysroot compiler is not ready")
		}
	}
	buildEnd := 0.94
	if serverChanged {
		buildEnd = 0.88
	}
	r.emitProgress("gate2_build", 0.65, "libKongCore.dylib", "== Gate 2: Building libKongCore.dylib (CLT-free) ==")
	t2 := time.Now()

	pendingDir := workshopslot.SlotDir(cfg.StateDir, kongproto.SlotPending)
	_ = os.RemoveAll(pendingDir)
	if err := workshopslot.EnsurePrivateDir(pendingDir); err != nil {
		return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, err
	}

	baseVer := cfg.BundleVersion
	srcSHA := cfg.BundleSrcSHA
	if base, bErr := workshopslot.LoadActiveBaseline(cfg.StateDir); bErr == nil {
		if baseVer == "" {
			baseVer = base.Version
		}
		if srcSHA == "" {
			srcSHA = base.SrcSHA256
		}
	}

	tags := "kong_core"
	if cfg.WithE2E {
		tags = "kong_core,e2e"
	}
	dylibOut := filepath.Join(pendingDir, "libKongCore.dylib")
	ldFlags := buildCoreLDFlags(repo, buildID, cfg.BundleID, baseVer)
	cgoEnv := buildCreationEnv(cfg.StateDir, tc,
		"CGO_ENABLED=1",
		"GOOS=darwin",
		"GOARCH=arm64",
		"CC="+quoteGoEnvPath(tc.CCWrap),
		"KONG_CREATION_ZIG_BIN="+tc.ZigBin,
	)

	pkgCount := 0
	buildFrac := 0.65
	var buildDiag strings.Builder
	rawBuildOut, err := runCommandStream(ctx, repo, cgoEnv, func() {
		if buildFrac < buildEnd-0.02 {
			buildFrac += 0.008
			r.emitProgress("gate2_build", buildFrac, "", "")
		}
	}, func(line string) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			return
		}
		if isBuildVerbosePkgLine(trimmed) {
			pkgCount++
			target := 0.65 + (buildEnd-0.67)*(1-1/(1+0.025*float64(pkgCount)))
			if target > buildFrac {
				buildFrac = target
			}
			r.emitProgress("gate2_build", buildFrac, trimmed, "")
			return
		}
		buildDiag.WriteString(line)
		buildDiag.WriteByte('\n')
		r.emitProgress("gate2_build", buildFrac, "", line)
	}, tc.GoBin,
		"build", "-v", "-mod=vendor", "-buildmode=c-shared", "-tags", tags, "-buildvcs=false", "-trimpath",
		"-ldflags", ldFlags, "-o", dylibOut, ".")
	if err != nil {
		if buildDiag.Len() == 0 && strings.TrimSpace(rawBuildOut) != "" {
			r.emitProgress("gate2_build", buildFrac, "", rawBuildOut)
		}
		return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, fmt.Errorf("gate 2 build libKongCore.dylib failed: %w", err)
	}
	// Remove C header artifact emitted alongside -buildmode=c-shared.
	_ = os.Remove(filepath.Join(pendingDir, "libKongCore.h"))
	_ = os.Chmod(dylibOut, 0700)
	r.emitProgress("gate2_build", buildEnd, "libKongCore.dylib", "")

	dylibSHA, err := workshopslot.FileSHA256(dylibOut)
	if err != nil {
		return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, err
	}
	dylibCDHash, err := workshopslot.ExtractMachOCDHash(dylibOut)
	if err != nil {
		return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, fmt.Errorf("extract CDHash: %w", err)
	}

	var serverSHA string
	finalStage := "gate2_build"
	if serverChanged {
		finalStage = "gate2_server"
		srvFrac := 0.88
		r.emitProgress("gate2_server", srvFrac, "kong", "Server domain changed; rebuilding pure-Go kong...")
		serverOut := filepath.Join(pendingDir, "kong")
		srvEnv := buildCreationEnv(cfg.StateDir, tc, "CGO_ENABLED=0", "GOOS=darwin", "GOARCH=arm64")
		srvPkgs := 0
		var srvDiag strings.Builder
		sOut, err := runCommandStream(ctx, repo, srvEnv, func() {
			if srvFrac < 0.96 {
				srvFrac += 0.01
				r.emitProgress("gate2_server", srvFrac, "kong", "")
			}
		}, func(line string) {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				return
			}
			if isBuildVerbosePkgLine(trimmed) {
				srvPkgs++
				target := 0.88 + 0.08*(1-1/(1+0.04*float64(srvPkgs)))
				if target > srvFrac {
					srvFrac = target
				}
				r.emitProgress("gate2_server", srvFrac, trimmed, "")
				return
			}
			srvDiag.WriteString(line)
			srvDiag.WriteByte('\n')
			r.emitProgress("gate2_server", srvFrac, "", line)
		}, tc.GoBin,
			"build", "-v", "-mod=vendor", "-buildvcs=false", "-trimpath",
			"-ldflags", "-s -w", "-o", serverOut, "./cmd/kong")
		if err != nil {
			if srvDiag.Len() == 0 && strings.TrimSpace(sOut) != "" {
				r.emitProgress("gate2_server", srvFrac, "", sOut)
			}
			return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, fmt.Errorf("gate 2 build kong failed: %w", err)
		}
		_ = os.Chmod(serverOut, 0700)
		serverSHA, err = workshopslot.FileSHA256(serverOut)
		if err != nil {
			return gate2BuildArtifacts{}, kongproto.GateStepStatus{}, err
		}
	}

	r.emitProgress(finalStage, 0.98, "receipt", "")
	step := kongproto.GateStepStatus{
		Name:       "gate2_build",
		Passed:     true,
		DurationMS: time.Since(t2).Milliseconds(),
		Summary:    "dylib built & linker-signed",
	}

	return gate2BuildArtifacts{
		pendingDir:  pendingDir,
		baseVer:     baseVer,
		srcSHA:      srcSHA,
		dylibSHA:    dylibSHA,
		dylibCDHash: dylibCDHash,
		serverSHA:   serverSHA,
		finalStage:  finalStage,
	}, step, nil
}
