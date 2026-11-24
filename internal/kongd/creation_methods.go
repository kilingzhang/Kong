//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/creation"
)

type creationBundleInfo struct {
	ActiveSlot            string `json:"active_slot,omitempty"`
	CoreBuildID           string `json:"core_build_id,omitempty"`
	BundleContentsDir     string `json:"bundle_contents_dir,omitempty"`
	ArchivePath           string `json:"archive_path,omitempty"`
	HelpersDir            string `json:"helpers_dir,omitempty"`
	BundleVersion         string `json:"bundle_version,omitempty"`
	BundleSrcSHA256       string `json:"bundle_src_sha256,omitempty"`
	BundleArchiveSHA256   string `json:"bundle_archive_sha256,omitempty"`
	SourceURL             string `json:"source_url,omitempty"`
	BundleID              string `json:"bundle_id,omitempty"`
	TeamID                string `json:"team_id,omitempty"`
	UpgradeFallbackReason string `json:"upgrade_fallback_reason,omitempty"`
	UpgradedFromSlot      string `json:"upgraded_from_slot,omitempty"`
	WithE2E               bool   `json:"with_e2e,omitempty"`
}

type creationRuntime struct {
	mu                  sync.Mutex
	sourceOpMu          sync.Mutex
	dirtyOpMu           sync.Mutex
	loaded              bool
	bundle              creationBundleInfo
	sourceInstalling    bool
	sourceStage         string
	sourceProgress      float64
	sourceError         string
	sourceCancel        context.CancelFunc
	toolchainInstalling bool
	toolchainStage      string
	toolchainProgress   float64
	toolchainError      string
	toolchainCancel     context.CancelFunc
	buildRunning        bool
	buildStage          string
	buildProgress       float64
	buildDetail         string
	buildError          string
	buildLog            string
	buildCancel         context.CancelFunc
	worktreeDirty       bool
	dirtyChecking       bool
	dirtyWaitCh         chan struct{}
	lastBroadcastJSON   string
	migratedKey         string
}

func fileExistsRegular(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (s *Server) bundleInfoPath() string {
	return filepath.Join(creation.RootDir(s.cfg.StateDir), "bundle_info.json")
}

func (s *Server) loadBundleInfoLocked() creationBundleInfo {
	if !s.creation.loaded {
		s.creation.loaded = true
		var stored creationBundleInfo
		if err := creation.ReadJSONFile(s.bundleInfoPath(), &stored); err == nil {
			s.creation.bundle = stored
		}
	}
	b := s.creation.bundle
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_ARCHIVE_PATH")); v != "" && b.ArchivePath == "" {
		b.ArchivePath = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_HELPERS_DIR")); v != "" && b.HelpersDir == "" {
		b.HelpersDir = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_VERSION")); v != "" && b.BundleVersion == "" {
		b.BundleVersion = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_SRC_SHA")); v != "" && b.BundleSrcSHA256 == "" {
		b.BundleSrcSHA256 = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_ARCHIVE_SHA")); v != "" && b.BundleArchiveSHA256 == "" {
		b.BundleArchiveSHA256 = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL")); v != "" && b.SourceURL == "" {
		b.SourceURL = v
	}
	if v := strings.TrimSpace(os.Getenv("KONG_CREATION_BUNDLE_ID")); v != "" && b.BundleID == "" {
		b.BundleID = v
	}
	if b.BundleContentsDir != "" {
		if b.ArchivePath == "" {
			cand := filepath.Join(b.BundleContentsDir, "Resources", "src.tar.zst")
			if fileExistsRegular(cand) {
				b.ArchivePath = cand
			}
		}
		if b.HelpersDir == "" {
			b.HelpersDir = filepath.Join(b.BundleContentsDir, "Helpers")
		}
	}
	if b.BundleVersion == "" {
		b.BundleVersion = Version
	}
	if b.BundleID == "" {
		b.BundleID = "app.kong"
	}
	return b
}

func (s *Server) updateCreationBundleInfo(in creationBundleInfo) (creationBundleInfo, bool) {
	s.creation.mu.Lock()
	_ = s.loadBundleInfoLocked()
	cur := s.creation.bundle
	prevContentsDir := cur.BundleContentsDir
	changed := false
	setStr := func(dst *string, val string) {
		val = strings.TrimSpace(val)
		if val != "" && *dst != val {
			*dst = val
			changed = true
		}
	}
	setStr(&cur.ActiveSlot, in.ActiveSlot)
	setStr(&cur.CoreBuildID, in.CoreBuildID)
	setStr(&cur.BundleContentsDir, in.BundleContentsDir)
	setStr(&cur.ArchivePath, in.ArchivePath)
	setStr(&cur.HelpersDir, in.HelpersDir)
	setStr(&cur.BundleVersion, in.BundleVersion)
	setStr(&cur.BundleSrcSHA256, in.BundleSrcSHA256)
	setStr(&cur.BundleArchiveSHA256, in.BundleArchiveSHA256)
	setStr(&cur.SourceURL, in.SourceURL)
	setStr(&cur.BundleID, in.BundleID)
	setStr(&cur.TeamID, in.TeamID)
	if in.WithE2E && !cur.WithE2E {
		cur.WithE2E = true
		changed = true
	}
	contentsMoved := cur.BundleContentsDir != "" && prevContentsDir != cur.BundleContentsDir
	if cur.BundleContentsDir != "" {
		if strings.TrimSpace(in.ArchivePath) == "" {
			cand := filepath.Join(cur.BundleContentsDir, "Resources", "src.tar.zst")
			if fileExistsRegular(cand) {
				if cur.ArchivePath != cand {
					cur.ArchivePath = cand
					changed = true
				}
			} else if cur.ArchivePath != "" && !fileExistsRegular(cur.ArchivePath) &&
				(strings.HasPrefix(cur.ArchivePath, cur.BundleContentsDir) || (prevContentsDir != "" && strings.HasPrefix(cur.ArchivePath, prevContentsDir))) {
				cur.ArchivePath = ""
				changed = true
			}
		}
		if strings.TrimSpace(in.HelpersDir) == "" && (cur.HelpersDir == "" || contentsMoved) {
			cur.HelpersDir = filepath.Join(cur.BundleContentsDir, "Helpers")
			changed = true
		}
	}
	if in.UpgradeFallbackReason != "" && cur.UpgradeFallbackReason != in.UpgradeFallbackReason {
		cur.UpgradeFallbackReason = in.UpgradeFallbackReason
		changed = true
	}
	if in.UpgradedFromSlot != "" && cur.UpgradedFromSlot != in.UpgradedFromSlot {
		cur.UpgradedFromSlot = in.UpgradedFromSlot
		changed = true
	}
	if in.ActiveSlot != "" && in.ActiveSlot != creation.SlotFactory && cur.UpgradeFallbackReason != "" {
		cur.UpgradeFallbackReason = ""
		cur.UpgradedFromSlot = ""
		changed = true
	}
	s.creation.bundle = cur
	if changed {
		_ = creation.WriteJSONAtomic(s.bundleInfoPath(), cur)
	}
	eff := s.loadBundleInfoLocked()
	s.creation.mu.Unlock()
	return eff, changed
}

func hasLocalCreationArchive(b creationBundleInfo) bool {
	if strings.TrimSpace(os.Getenv("KONG_CREATION_ARCHIVE_PATH")) != "" {
		return true
	}
	return fileExistsRegular(b.ArchivePath)
}

func (s *Server) maybeRunUpgradeMigration() {
	s.creation.mu.Lock()
	b := s.loadBundleInfoLocked()
	migKey := b.BundleVersion + ":" + b.BundleSrcSHA256
	if s.creation.migratedKey == migKey || b.BundleVersion == "" || b.ArchivePath == "" {
		s.creation.mu.Unlock()
		return
	}
	s.creation.mu.Unlock()

	if !fileExistsRegular(b.ArchivePath) {
		return
	}
	base, err := creation.LoadActiveBaseline(s.cfg.StateDir)
	if err != nil {
		// No existing baseline yet; migration only applies on upgrades after prior bootstrap.
		return
	}
	sameVer := base.Version == b.BundleVersion
	sameSHA := b.BundleSrcSHA256 == "" || strings.EqualFold(base.SrcSHA256, b.BundleSrcSHA256)
	if sameVer && sameSHA {
		s.creation.mu.Lock()
		s.creation.migratedKey = migKey
		s.creation.mu.Unlock()
		return
	}
	if _, _, bErr := creation.BootstrapBaselineFromArchive(s.cfg.StateDir, b.BundleVersion, b.BundleSrcSHA256, b.ArchivePath); bErr == nil {
		s.creation.mu.Lock()
		s.creation.migratedKey = migKey
		s.creation.mu.Unlock()
	}
}

func (s *Server) ensureCreationSourceSync(ctx context.Context, force bool, onProgress func(stage string, frac float64, detail string)) (creationBundleInfo, error) {
	s.creation.sourceOpMu.Lock()
	defer s.creation.sourceOpMu.Unlock()

	b, _ := s.updateCreationBundleInfo(creationBundleInfo{})
	ver := b.BundleVersion
	if ver == "" {
		ver = Version
	}
	if _, _, err := creation.EnsureSourceBaseline(ctx, creation.SourceBootstrapOptions{
		StateDir:           s.cfg.StateDir,
		BundleID:           b.BundleID,
		BundleVersion:      ver,
		ExpectedSrcSHA:     b.BundleSrcSHA256,
		ExpectedArchiveSHA: b.BundleArchiveSHA256,
		ArchivePath:        b.ArchivePath,
		SourceURL:          b.SourceURL,
		Force:              force,
		OnProgress:         onProgress,
	}); err != nil {
		return b, err
	}
	s.creation.mu.Lock()
	s.creation.migratedKey = b.BundleVersion + ":" + b.BundleSrcSHA256
	s.creation.sourceError = ""
	s.creation.mu.Unlock()
	return b, nil
}

func (s *Server) ensureCreationSourceWithBroadcast(ctx context.Context, force bool) (creationBundleInfo, error) {
	s.creation.mu.Lock()
	s.creation.sourceInstalling = true
	s.creation.sourceStage = "starting"
	s.creation.sourceProgress = 0
	s.creation.sourceError = ""
	s.creation.mu.Unlock()
	s.maybeBroadcastCreationChanged()

	lastPush := time.Time{}
	lastPct := -1
	b, err := s.ensureCreationSourceSync(ctx, force, func(stage string, frac float64, _ string) {
		pct := int(math.Round(frac * 100))
		s.creation.mu.Lock()
		stageChanged := s.creation.sourceStage != stage
		s.creation.sourceStage = stage
		s.creation.sourceProgress = frac
		s.creation.mu.Unlock()
		if stageChanged || (pct != lastPct && time.Since(lastPush) >= 200*time.Millisecond) {
			lastPush = time.Now()
			lastPct = pct
			s.maybeBroadcastCreationChanged()
		}
	})

	s.creation.mu.Lock()
	s.creation.sourceInstalling = false
	if err != nil {
		s.creation.sourceStage = "failed"
		s.creation.sourceError = err.Error()
	} else {
		s.creation.sourceStage = "ready"
		s.creation.sourceProgress = 1
		s.creation.sourceError = ""
	}
	s.creation.mu.Unlock()
	s.maybeBroadcastCreationChanged()
	return b, err
}

func (s *Server) ensureCreationRepoOpenReady(ctx context.Context) (creationBundleInfo, error) {
	b, _ := s.updateCreationBundleInfo(creationBundleInfo{})
	if hasLocalCreationArchive(b) {
		return s.ensureCreationSourceSync(ctx, false, nil)
	}
	repoDir := creation.RepoDir(s.cfg.StateDir)
	if err := creation.EnsurePrivateDir(repoDir); err != nil {
		return b, err
	}
	return b, nil
}

func (s *Server) ensureCreationRepoBootstrapped(ctx context.Context) (creationBundleInfo, error) {
	return s.ensureCreationSourceWithBroadcast(ctx, false)
}

func (s *Server) ensureSessionWorkspaceReady(ctx context.Context, sessionID string) error {
	if s.agent == nil || strings.TrimSpace(sessionID) == "" {
		return nil
	}
	sess, _, ok := s.agent.FindSession(sessionID)
	if !ok {
		return nil
	}
	if !sess.IsCreation() {
		if strings.TrimSpace(sess.WorktreePath) != "" {
			_, err := s.agent.RestoreMissingWorktree(ctx, sessionID)
			return err
		}
		return nil
	}
	repoGoMod := filepath.Join(creation.RepoDir(s.cfg.StateDir), "go.mod")
	if _, err := os.Stat(repoGoMod); err == nil {
		return nil
	}
	dlCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	_, err := s.ensureCreationSourceWithBroadcast(dlCtx, false)
	return err
}

func (s *Server) refreshWorktreeDirty() bool {
	s.creation.dirtyOpMu.Lock()
	defer s.creation.dirtyOpMu.Unlock()

	s.creation.mu.Lock()
	running := s.creation.buildRunning
	s.creation.mu.Unlock()
	if running {
		return false
	}
	dirty := false
	if _, err := os.Stat(filepath.Join(creation.RepoDir(s.cfg.StateDir), "go.mod")); err == nil {
		d, dErr := creation.IsWorktreeDirty(s.cfg.StateDir)
		dirty = dErr == nil && d
	}
	s.creation.mu.Lock()
	changed := s.creation.worktreeDirty != dirty
	s.creation.worktreeDirty = dirty
	s.creation.mu.Unlock()
	return changed
}

// refreshWorktreeDirtyAsync coalesces concurrent status checks and pushes
// creation_changed if the background check finishes after the caller stops waiting.
func (s *Server) refreshWorktreeDirtyAsync() <-chan struct{} {
	s.creation.mu.Lock()
	if s.creation.buildRunning {
		s.creation.mu.Unlock()
		return nil
	}
	if s.creation.dirtyChecking {
		ch := s.creation.dirtyWaitCh
		s.creation.mu.Unlock()
		return ch
	}
	ch := make(chan struct{})
	s.creation.dirtyChecking = true
	s.creation.dirtyWaitCh = ch
	s.creation.mu.Unlock()

	go func() {
		defer func() {
			s.creation.mu.Lock()
			s.creation.dirtyChecking = false
			s.creation.dirtyWaitCh = nil
			s.creation.mu.Unlock()
			close(ch)
		}()
		if s.refreshWorktreeDirty() {
			s.maybeBroadcastCreationChanged()
		}
	}()
	return ch
}

func (s *Server) refreshWorktreeDirtyBounded(ctx context.Context, maxWait time.Duration) {
	ch := s.refreshWorktreeDirtyAsync()
	if ch == nil {
		return
	}
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	case <-ctx.Done():
	}
}

func (s *Server) buildCreationStatus() creation.StatusSnapshot {
	s.creation.mu.Lock()
	defer s.creation.mu.Unlock()
	return s.buildCreationStatusLocked()
}

func (s *Server) buildCreationStatusLocked() creation.StatusSnapshot {
	b := s.loadBundleInfoLocked()
	srcInstalling := s.creation.sourceInstalling
	srcStage := s.creation.sourceStage
	srcProgress := s.creation.sourceProgress
	srcErr := s.creation.sourceError
	tcInstalling := s.creation.toolchainInstalling
	tcStage := s.creation.toolchainStage
	tcProgress := s.creation.toolchainProgress
	tcErr := s.creation.toolchainError
	bRunning := s.creation.buildRunning
	bStage := s.creation.buildStage
	bProgress := s.creation.buildProgress
	bDetail := s.creation.buildDetail
	bErr := s.creation.buildError
	bLog := s.creation.buildLog

	activeState, _ := creation.ReadActiveSlotState(s.cfg.StateDir)
	activeSlot := b.ActiveSlot
	if activeSlot == "" {
		activeSlot = activeState.ActiveSlot
	}
	if activeSlot == "" {
		activeSlot = creation.SlotFactory
	}

	upgradeReason := b.UpgradeFallbackReason
	upgradedFrom := b.UpgradedFromSlot
	if upgradedFrom == "" && activeState.UpgradedFromSlot != "" && activeSlot == creation.SlotFactory {
		upgradedFrom = activeState.UpgradedFromSlot
	}

	repoDir := creation.RepoDir(s.cfg.StateDir)
	_, repoErr := os.Stat(filepath.Join(repoDir, "go.mod"))
	repoReady := repoErr == nil
	tc := creation.ResolveToolchain(s.cfg.StateDir)

	var baselineVer, baselineSHA string
	if base, err := creation.LoadActiveBaseline(s.cfg.StateDir); err == nil {
		baselineVer = base.Version
		baselineSHA = base.SrcSHA256
	}
	sourceUpdateNeeded := false
	if repoReady && baselineSHA != "" && b.BundleSrcSHA256 != "" && !strings.EqualFold(baselineSHA, b.BundleSrcSHA256) {
		sourceUpdateNeeded = true
	} else if repoReady && baselineVer != "" && b.BundleVersion != "" && baselineVer != b.BundleVersion {
		sourceUpdateNeeded = true
	}

	features, _ := creation.ListFeatures(s.cfg.StateDir)
	needsAdapt := 0
	for _, fp := range features {
		if fp.Status == creation.FeatureStatusNeedsAdaptation {
			needsAdapt++
		}
	}

	var pendingReady bool
	var pendingServerChanged bool
	var lastReceipt *creation.GateReceipt
	if rec, err := creation.PendingReceipt(s.cfg.StateDir); err == nil && rec != nil {
		pendingReady = true
		pendingServerChanged = rec.ServerChanged
		lastReceipt = rec
	}

	coreBuildID := b.CoreBuildID
	if coreBuildID == "" {
		coreBuildID = activeState.BuildID
	}
	if coreBuildID == "" && activeSlot == creation.SlotFactory {
		coreBuildID = "factory"
	}

	versions, verIdx, _ := creation.ListSavedVersions(s.cfg.StateDir, b.BundleVersion, b.BundleSrcSHA256)
	var activeVerID, activeVerName string
	if activeSlot != creation.SlotFactory {
		if activeState.VersionID != "" {
			for _, v := range versions {
				if v.ID == activeState.VersionID {
					activeVerID, activeVerName = v.ID, v.Name
					break
				}
			}
		}
		if activeVerID == "" && coreBuildID != "" && coreBuildID != "factory" {
			for _, v := range versions {
				if v.BuildID == coreBuildID {
					activeVerID, activeVerName = v.ID, v.Name
					break
				}
			}
		}
	}
	var workingVerID, workingVerName string
	if strings.TrimSpace(verIdx.WorkingVersionID) != "" {
		for _, v := range versions {
			if v.ID == verIdx.WorkingVersionID {
				workingVerID, workingVerName = v.ID, v.Name
				break
			}
		}
	}

	return creation.StatusSnapshot{
		ActiveSlot:            activeSlot,
		CoreBuildID:           coreBuildID,
		ActiveVersionID:       activeVerID,
		ActiveVersionName:     activeVerName,
		WorkingVersionID:      workingVerID,
		WorkingVersionName:    workingVerName,
		WorktreeDirty:         s.creation.worktreeDirty,
		BundleVersion:         b.BundleVersion,
		BundleSrcSHA256:       b.BundleSrcSHA256,
		BundleArchiveSHA256:   b.BundleArchiveSHA256,
		BaselineVersion:       baselineVer,
		BaselineSHA256:        baselineSHA,
		SourceURL:             b.SourceURL,
		SourceUpdateNeeded:    sourceUpdateNeeded,
		SourceInstalling:      srcInstalling,
		SourceStage:           srcStage,
		SourceProgress:        srcProgress,
		SourceError:           srcErr,
		RepoReady:             repoReady,
		RepoDir:               repoDir,
		ToolchainReady:        tc.Ready,
		ToolchainInstalling:   tcInstalling,
		ToolchainStage:        tcStage,
		ToolchainProgress:     tcProgress,
		ToolchainError:        tcErr,
		BuildRunning:          bRunning,
		BuildStage:            bStage,
		BuildProgress:         bProgress,
		BuildDetail:           bDetail,
		BuildError:            bErr,
		BuildLog:              bLog,
		PendingReady:          pendingReady,
		PendingServerChanged:  pendingServerChanged,
		LastReceipt:           lastReceipt,
		UpgradeFallbackReason: upgradeReason,
		UpgradedFromSlot:      upgradedFrom,
		NeedsAdaptationCount:  needsAdapt,
		Features:              features,
		Versions:              versions,
	}
}

func (s *Server) maybeBroadcastCreationChanged() creation.StatusSnapshot {
	snap := s.buildCreationStatus()
	raw, err := json.Marshal(snap)
	if err != nil {
		return snap
	}
	s.creation.mu.Lock()
	if string(raw) == s.creation.lastBroadcastJSON {
		s.creation.mu.Unlock()
		return snap
	}
	s.creation.lastBroadcastJSON = string(raw)
	s.creation.mu.Unlock()

	s.mu.Lock()
	s.broadcastAllLocked("creation_changed", snap)
	s.mu.Unlock()
	return snap
}

func (s *Server) shutdownCreation() {
	s.creation.mu.Lock()
	srcCancel := s.creation.sourceCancel
	tcCancel := s.creation.toolchainCancel
	bCancel := s.creation.buildCancel
	s.creation.sourceCancel = nil
	s.creation.toolchainCancel = nil
	s.creation.buildCancel = nil
	s.creation.mu.Unlock()
	if srcCancel != nil {
		srcCancel()
	}
	if tcCancel != nil {
		tcCancel()
	}
	if bCancel != nil {
		bCancel()
	}
}

func (s *Server) handleAgentSessionEventForCreation(ev agentsvc.SessionEvent) {
	if s.agent == nil || ev.SessionID == "" {
		return
	}
	switch ev.Type {
	case "turn.completed", "turn.failed", "turn.interrupted", "session.settled":
		sess, _, ok := s.agent.FindSession(ev.SessionID)
		if ok && sess.IsCreation() {
			go func() {
				s.refreshWorktreeDirty()
				s.maybeBroadcastCreationChanged()
			}()
		}
	}
}

func (s *Server) startCreationBuildAsync(title, promptSummary, featureID, testPkg string, skipTests bool) (creation.StatusSnapshot, *APIError) {
	s.creation.mu.Lock()
	if s.creation.buildRunning {
		s.creation.mu.Unlock()
		return creation.StatusSnapshot{}, NewAPIError(ErrCodeConflict, 409, "a creation build is already in progress")
	}
	b := s.loadBundleInfoLocked()
	bCtx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	s.creation.buildRunning = true
	s.creation.buildStage = "gate0_boundary"
	s.creation.buildProgress = 0.02
	s.creation.buildDetail = ""
	s.creation.buildError = ""
	s.creation.buildLog = ""
	s.creation.buildCancel = cancel
	s.creation.mu.Unlock()

	snap := s.maybeBroadcastCreationChanged()
	go func() {
		defer cancel()
		var logAccum strings.Builder
		lastStage := ""
		lastPct := -1
		lastPush := time.Time{}

		cfg := creation.VerifyBuildConfig{
			StateDir:      s.cfg.StateDir,
			BundleVersion: b.BundleVersion,
			BundleSrcSHA:  b.BundleSrcSHA256,
			BundleID:      b.BundleID,
			TeamID:        b.TeamID,
			HelpersDir:    b.HelpersDir,
			TestPkgSpec:   strings.TrimSpace(testPkg),
			SkipGate1Test: skipTests,
			WithE2E:       b.WithE2E,
			OnProgress: func(stage string, progress float64, detail string, logChunk string) {
				s.creation.mu.Lock()
				if logChunk != "" {
					logAccum.WriteString(logChunk)
					if !strings.HasSuffix(logChunk, "\n") {
						logAccum.WriteByte('\n')
					}
					rawLog := logAccum.String()
					const maxBuildLogBytes = 32 * 1024
					if len(rawLog) > maxBuildLogBytes {
						rawLog = "...\n" + rawLog[len(rawLog)-maxBuildLogBytes:]
					}
					s.creation.buildLog = rawLog
				}
				stageChanged := stage != "" && stage != lastStage
				if stage != "" {
					s.creation.buildStage = stage
					lastStage = stage
				}
				if progress > s.creation.buildProgress {
					if progress > 1 {
						progress = 1
					}
					s.creation.buildProgress = progress
				}
				if detail != "" {
					s.creation.buildDetail = detail
				}
				curPct := int(math.Round(s.creation.buildProgress * 100))
				s.creation.mu.Unlock()

				now := time.Now()
				pctChanged := curPct != lastPct
				if stageChanged || (pctChanged && now.Sub(lastPush) >= 120*time.Millisecond) || now.Sub(lastPush) >= 250*time.Millisecond {
					lastPush = now
					lastPct = curPct
					s.maybeBroadcastCreationChanged()
				}
			},
		}

		receipt, fullLog, buildErr := creation.RunVerifyAndBuild(bCtx, cfg)
		if buildErr == nil && receipt != nil {
			if featureID != "" {
				if _, aErr := creation.MarkFeatureAdapted(s.cfg.StateDir, featureID, receipt); aErr != nil {
					buildErr = fmt.Errorf("record adapted feature: %w", aErr)
				}
			} else if deltas, dErr := creation.WorktreeDiff(s.cfg.StateDir); dErr == nil && len(deltas) > 0 {
				recTitle := strings.TrimSpace(title)
				summary := strings.TrimSpace(promptSummary)
				if recTitle == "" && s.agent != nil {
					if sess, _, ok := s.findCreationSession(); ok {
						trimmed := strings.TrimSpace(sess.Title)
						switch trimmed {
						case "", "创造模式", "Creation Mode", agentsvc.CreationProjectName:
						default:
							recTitle = trimmed
						}
					}
				}
				if recTitle == "" {
					recTitle = fmt.Sprintf("Workshop Item %s", receipt.BuildID)
				}
				if _, rErr := creation.RecordFeatureFromWorktree(s.cfg.StateDir, creation.RecordFeatureRequest{
					Title:         recTitle,
					PromptSummary: summary,
					Receipt:       receipt,
				}); rErr != nil {
					buildErr = fmt.Errorf("record feature patch: %w", rErr)
				}
			}
		}

		s.creation.mu.Lock()
		s.creation.buildRunning = false
		s.creation.buildCancel = nil
		s.creation.buildDetail = ""
		if fullLog != "" {
			const maxBuildLogBytes = 32 * 1024
			if len(fullLog) > maxBuildLogBytes {
				fullLog = "...\n" + fullLog[len(fullLog)-maxBuildLogBytes:]
			}
			s.creation.buildLog = fullLog
		}
		if buildErr != nil {
			s.creation.buildStage = "failed"
			s.creation.buildError = buildErr.Error()
		} else {
			s.creation.buildStage = "pending_ready"
			s.creation.buildProgress = 1
			s.creation.buildError = ""
		}
		s.creation.mu.Unlock()
		s.refreshWorktreeDirty()
		s.maybeBroadcastCreationChanged()
	}()
	return snap, nil
}

func (s *Server) dispatchCreationMethod(ctx context.Context, p Principal, method string, payload json.RawMessage) (json.RawMessage, *APIError) {
	isLocalOwner := sameUserManagement(p) || p.Transport == "internal"
	if method != "creation.status" && !isLocalOwner {
		return nil, NewAPIError(ErrCodeRefused, 403, "Creation Mode mutations require a same-user Unix peer.")
	}
	switch method {
	case "creation.status":
		var in creationBundleInfo
		if len(payload) > 0 && string(payload) != "{}" {
			if !isLocalOwner {
				return nil, NewAPIError(ErrCodeRefused, 403, "Updating creation bundle metadata requires a same-user Unix peer.")
			}
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.status payload")
			}
			_, _ = s.updateCreationBundleInfo(in)
		}
		if isLocalOwner {
			s.maybeRunUpgradeMigration()
		}
		s.refreshWorktreeDirtyBounded(ctx, 300*time.Millisecond)
		snap := s.maybeBroadcastCreationChanged()
		return marshalResp(snap)

	case "creation.open_session":
		var in struct {
			creationBundleInfo
			Title     string `json:"title"`
			New       bool   `json:"new_session"`
			CreateNew bool   `json:"create_new"`
		}
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.open_session payload")
			}
			_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
		}
		if s.agent == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "codex service unavailable")
		}
		if _, err := s.ensureCreationRepoOpenReady(ctx); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		title := strings.TrimSpace(in.Title)
		proj, sess, idx, err := s.agent.EnsureCreationSession(agentsvc.CreationProjectName, creation.RepoDir(s.cfg.StateDir), title, in.New || in.CreateNew)
		if err != nil {
			return nil, mapAgentError(err)
		}
		s.refreshWorktreeDirty()
		snap := s.maybeBroadcastCreationChanged()
		return marshalResp(map[string]any{
			"project": proj,
			"session": sess,
			"index":   idx,
			"status":  snap,
		})

	case "creation.source.setup":
		var in struct {
			creationBundleInfo
			Force bool `json:"force"`
		}
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.source.setup payload")
			}
			_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
		}
		s.creation.mu.Lock()
		if s.creation.sourceInstalling {
			s.creation.mu.Unlock()
			return marshalResp(map[string]any{
				"started": false,
				"status":  s.buildCreationStatus(),
			})
		}
		curSnap := s.buildCreationStatusLocked()
		if !in.Force && curSnap.RepoReady && !curSnap.SourceUpdateNeeded {
			s.creation.mu.Unlock()
			return marshalResp(map[string]any{
				"started": false,
				"status":  curSnap,
			})
		}
		srcCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		s.creation.sourceInstalling = true
		s.creation.sourceStage = "starting"
		s.creation.sourceProgress = 0
		s.creation.sourceError = ""
		s.creation.sourceCancel = cancel
		s.creation.mu.Unlock()

		snap := s.maybeBroadcastCreationChanged()
		go func() {
			defer cancel()
			lastPush := time.Time{}
			lastPct := -1
			_, err := s.ensureCreationSourceSync(srcCtx, in.Force, func(stage string, frac float64, _ string) {
				pct := int(math.Round(frac * 100))
				s.creation.mu.Lock()
				stageChanged := s.creation.sourceStage != stage
				s.creation.sourceStage = stage
				s.creation.sourceProgress = frac
				s.creation.mu.Unlock()
				if stageChanged || (pct != lastPct && time.Since(lastPush) >= 200*time.Millisecond) {
					lastPush = time.Now()
					lastPct = pct
					s.maybeBroadcastCreationChanged()
				}
			})
			s.creation.mu.Lock()
			s.creation.sourceInstalling = false
			s.creation.sourceCancel = nil
			if err != nil {
				s.creation.sourceStage = "failed"
				s.creation.sourceError = err.Error()
			} else {
				s.creation.sourceStage = "ready"
				s.creation.sourceProgress = 1
				s.creation.sourceError = ""
			}
			s.creation.mu.Unlock()
			s.maybeBroadcastCreationChanged()
		}()
		return marshalResp(map[string]any{
			"started": true,
			"status":  snap,
		})

	case "creation.toolchain.setup":
		var in creationBundleInfo
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.toolchain.setup payload")
			}
			_, _ = s.updateCreationBundleInfo(in)
		}
		s.creation.mu.Lock()
		if s.creation.toolchainInstalling {
			s.creation.mu.Unlock()
			return nil, NewAPIError(ErrCodeConflict, 409, "toolchain installation is already in progress")
		}
		tcCtx, cancel := context.WithCancel(context.Background())
		s.creation.toolchainInstalling = true
		s.creation.toolchainStage = "starting"
		s.creation.toolchainProgress = 0
		s.creation.toolchainError = ""
		s.creation.toolchainCancel = cancel
		b := s.loadBundleInfoLocked()
		needSource := false
		if _, err := os.Stat(filepath.Join(creation.RepoDir(s.cfg.StateDir), "go.mod")); err != nil {
			needSource = true
		} else if curSnap := s.buildCreationStatusLocked(); curSnap.SourceUpdateNeeded {
			needSource = true
		}
		canBootstrapSource := needSource && (hasLocalCreationArchive(b) || strings.TrimSpace(b.SourceURL) != "" || strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL")) != "" || strings.TrimSpace(b.BundleArchiveSHA256) != "")
		s.creation.mu.Unlock()

		snap := s.maybeBroadcastCreationChanged()
		go func() {
			defer cancel()
			lastPush := time.Time{}
			lastPct := -1
			tcOffset := 0.0
			tcScale := 1.0
			var err error
			if canBootstrapSource {
				tcOffset = 0.20
				tcScale = 0.80
				_, err = s.ensureCreationSourceSync(tcCtx, false, func(stage string, frac float64, _ string) {
					scaled := 0.20 * frac
					pct := int(math.Round(scaled * 100))
					s.creation.mu.Lock()
					stageChanged := s.creation.toolchainStage != stage
					s.creation.toolchainStage = stage
					s.creation.toolchainProgress = scaled
					s.creation.mu.Unlock()
					if stageChanged || (pct != lastPct && time.Since(lastPush) >= 200*time.Millisecond) {
						lastPush = time.Now()
						lastPct = pct
						s.maybeBroadcastCreationChanged()
					}
				})
			}
			if err == nil {
				_, err = creation.EnsureToolchain(tcCtx, s.cfg.StateDir, func(stage string, frac float64) {
					scaled := tcOffset + tcScale*frac
					pct := int(math.Round(scaled * 100))
					s.creation.mu.Lock()
					stageChanged := s.creation.toolchainStage != stage
					s.creation.toolchainStage = stage
					s.creation.toolchainProgress = scaled
					s.creation.mu.Unlock()
					if stageChanged || (pct != lastPct && time.Since(lastPush) >= 250*time.Millisecond) {
						lastPush = time.Now()
						lastPct = pct
						s.maybeBroadcastCreationChanged()
					}
				})
			}
			s.creation.mu.Lock()
			s.creation.toolchainInstalling = false
			s.creation.toolchainCancel = nil
			if err != nil {
				s.creation.toolchainStage = "failed"
				s.creation.toolchainError = err.Error()
			} else {
				s.creation.toolchainStage = "ready"
				s.creation.toolchainProgress = 1
				s.creation.toolchainError = ""
			}
			s.creation.mu.Unlock()
			s.maybeBroadcastCreationChanged()
		}()
		return marshalResp(map[string]any{
			"started": true,
			"status":  snap,
		})

	case "creation.build":
		var in struct {
			Title         string `json:"title"`
			PromptSummary string `json:"prompt_summary"`
			FeatureID     string `json:"feature_id"`
			TestPkg       string `json:"test_pkg"`
			SkipTests     bool   `json:"skip_tests"`
		}
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.build payload")
			}
		}
		if _, err := s.ensureCreationRepoBootstrapped(ctx); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		snap, apiErr := s.startCreationBuildAsync(in.Title, in.PromptSummary, in.FeatureID, in.TestPkg, in.SkipTests)
		if apiErr != nil {
			return nil, apiErr
		}
		return marshalResp(map[string]any{
			"started": true,
			"status":  snap,
		})

	case "creation.feature.toggle":
		var in struct {
			FeatureID string `json:"feature_id"`
			Enabled   bool   `json:"enabled"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "feature_id is required")
		}
		fp, err := creation.ToggleFeature(s.cfg.StateDir, strings.TrimSpace(in.FeatureID), in.Enabled)
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		_ = os.RemoveAll(creation.SlotDir(s.cfg.StateDir, creation.SlotPending))
		s.refreshWorktreeDirty()
		snap := s.maybeBroadcastCreationChanged()
		allDisabled := true
		for _, item := range snap.Features {
			if item.Enabled && item.Status == creation.FeatureStatusActive {
				allDisabled = false
				break
			}
		}
		return marshalResp(map[string]any{
			"feature":      fp,
			"all_disabled": allDisabled,
			"status":       snap,
		})

	case "creation.version.save":
		var in struct {
			Name          string `json:"name"`
			Description   string `json:"description"`
			SourceSlot    string `json:"source_slot"`
			NameIsDefault bool   `json:"name_is_default"`
			ForceNew      bool   `json:"force_new"`
			SetWorking    bool   `json:"set_working"`
		}
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.version.save payload")
			}
		}
		saved, err := creation.SaveVersion(s.cfg.StateDir, creation.SaveVersionRequest{
			Name:          in.Name,
			Description:   in.Description,
			SourceSlot:    in.SourceSlot,
			NameIsDefault: in.NameIsDefault,
			ForceNew:      in.ForceNew,
			SetWorking:    in.SetWorking,
		})
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		if activeState, aErr := creation.ReadActiveSlotState(s.cfg.StateDir); aErr == nil &&
			(activeState.ActiveSlot == creation.SlotA || activeState.ActiveSlot == creation.SlotB) &&
			(in.SourceSlot == activeState.ActiveSlot || (saved.BuildID != "" && activeState.BuildID == saved.BuildID)) {
			_ = creation.SetActiveSlotWithVersion(s.cfg.StateDir, activeState.ActiveSlot, activeState.Reason, activeState.BuildID, saved.ID)
		}
		snap := s.maybeBroadcastCreationChanged()
		return marshalResp(map[string]any{
			"version": saved,
			"status":  snap,
		})

	case "creation.version.rename":
		var in struct {
			VersionID string `json:"version_id"`
			Name      string `json:"name"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" || strings.TrimSpace(in.Name) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "version_id and name are required")
		}
		v, err := creation.RenameSavedVersion(s.cfg.StateDir, in.VersionID, in.Name)
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		snap := s.maybeBroadcastCreationChanged()
		return marshalResp(map[string]any{
			"version": v,
			"status":  snap,
		})

	case "creation.version.delete":
		var in struct {
			VersionID string `json:"version_id"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "version_id is required")
		}
		if err := creation.DeleteSavedVersion(s.cfg.StateDir, in.VersionID); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		s.refreshWorktreeDirty()
		snap := s.maybeBroadcastCreationChanged()
		return marshalResp(map[string]any{
			"status": snap,
		})

	case "creation.version.checkout":
		var in struct {
			creationBundleInfo
			VersionID   string `json:"version_id"`
			OpenSession bool   `json:"open_session"`
			Title       string `json:"title"`
		}
		if len(payload) > 0 && string(payload) != "{}" {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, NewAPIError(ErrCodeBadRequest, 400, "invalid creation.version.checkout payload")
			}
			_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
		}
		s.creation.mu.Lock()
		running := s.creation.buildRunning
		s.creation.mu.Unlock()
		if running {
			return nil, NewAPIError(ErrCodeConflict, 409, "cannot switch workspace version while a build is in progress")
		}
		if _, err := creation.LoadActiveBaseline(s.cfg.StateDir); err != nil {
			if _, bErr := s.ensureCreationRepoOpenReady(ctx); bErr != nil {
				return nil, NewAPIError(ErrCodeConflict, 409, bErr.Error())
			}
		}
		ver, err := creation.CheckoutSavedVersion(s.cfg.StateDir, in.VersionID)
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		s.creation.mu.Lock()
		s.creation.buildError = ""
		s.creation.buildStage = ""
		s.creation.buildProgress = 0
		s.creation.mu.Unlock()

		var proj *agentsvc.Project
		var sess *agentsvc.Session
		var idx *agentsvc.IndexSnapshot
		if in.OpenSession && s.agent != nil {
			title := strings.TrimSpace(in.Title)
			p, ss, ix, sErr := s.agent.EnsureCreationSession(agentsvc.CreationProjectName, creation.RepoDir(s.cfg.StateDir), title, false)
			if sErr != nil {
				return nil, mapAgentError(sErr)
			}
			proj, sess, idx = &p, &ss, &ix
		}
		s.refreshWorktreeDirty()
		snap := s.maybeBroadcastCreationChanged()
		resp := map[string]any{
			"version": ver,
			"status":  snap,
		}
		if proj != nil {
			resp["project"] = proj
		}
		if sess != nil {
			resp["session"] = sess
		}
		if idx != nil {
			resp["index"] = idx
		}
		return marshalResp(resp)

	case "creation.version.stage_activate":
		var in struct {
			creationBundleInfo
			VersionID string `json:"version_id"`
			TestPkg   string `json:"test_pkg"`
			SkipTests bool   `json:"skip_tests"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "version_id is required")
		}
		_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
		s.creation.mu.Lock()
		running := s.creation.buildRunning
		b := s.loadBundleInfoLocked()
		s.creation.mu.Unlock()
		if running {
			return nil, NewAPIError(ErrCodeConflict, 409, "a creation build is already in progress")
		}
		receipt, needsRebuild, err := creation.StageSavedVersionToPending(s.cfg.StateDir, in.VersionID, b.BundleVersion, b.BundleSrcSHA256)
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		if !needsRebuild && receipt != nil {
			snap := s.maybeBroadcastCreationChanged()
			return marshalResp(map[string]any{
				"ready_for_hotswap": true,
				"rebuilding":        false,
				"server_changed":    receipt.ServerChanged,
				"build_id":          receipt.BuildID,
				"version_id":        strings.TrimSpace(in.VersionID),
				"status":            snap,
			})
		}
		if _, err := creation.LoadActiveBaseline(s.cfg.StateDir); err != nil {
			if _, bErr := s.ensureCreationRepoBootstrapped(ctx); bErr != nil {
				return nil, NewAPIError(ErrCodeConflict, 409, bErr.Error())
			}
		}
		checkedOut, err := creation.CheckoutSavedVersion(s.cfg.StateDir, in.VersionID)
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		s.refreshWorktreeDirty()
		title := ""
		if checkedOut != nil {
			title = checkedOut.Name
		}
		snap, apiErr := s.startCreationBuildAsync(title, "", "", in.TestPkg, in.SkipTests)
		if apiErr != nil {
			return nil, apiErr
		}
		return marshalResp(map[string]any{
			"ready_for_hotswap": false,
			"rebuilding":        true,
			"version_id":        strings.TrimSpace(in.VersionID),
			"status":            snap,
		})

	case "creation.feature.export_patch":
		var in struct {
			FeatureID string `json:"feature_id"`
			DestDir   string `json:"dest_dir"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "feature_id is required")
		}
		res, err := creation.ExportContributionBundle(s.cfg.StateDir, strings.TrimSpace(in.FeatureID), strings.TrimSpace(in.DestDir))
		if err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		return marshalResp(res)

	case "creation.migration.adapt":
		var in struct {
			FeatureID string `json:"feature_id"`
			AutoSend  bool   `json:"auto_send"`
		}
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
			return nil, NewAPIError(ErrCodeBadRequest, 400, "feature_id is required")
		}
		var fp creation.FeaturePatch
		if err := creation.ReadJSONFile(creation.FeaturePath(s.cfg.StateDir, strings.TrimSpace(in.FeatureID)), &fp); err != nil {
			return nil, NewAPIError(ErrCodeNotFound, 404, fmt.Sprintf("feature %q not found", in.FeatureID))
		}
		if s.agent == nil {
			return nil, NewAPIError(ErrCodeInternal, 500, "codex service unavailable")
		}
		if _, err := s.ensureCreationRepoBootstrapped(ctx); err != nil {
			return nil, NewAPIError(ErrCodeConflict, 409, err.Error())
		}
		proj, sess, idx, err := s.agent.EnsureCreationSession(agentsvc.CreationProjectName, creation.RepoDir(s.cfg.StateDir), agentsvc.CreationProjectName, false)
		if err != nil {
			return nil, mapAgentError(err)
		}
		prompt := creation.BuildAdaptationPrompt(s.cfg.StateDir, fp)
		if in.AutoSend {
			if _, _, err := s.agent.StartTurn(ctx, sess.ID, prompt, "", ""); err != nil {
				return nil, mapAgentError(err)
			}
		}
		return marshalResp(map[string]any{
			"project": proj,
			"session": sess,
			"index":   idx,
			"feature": fp,
			"prompt":  prompt,
		})

	default:
		return nil, NewAPIError(ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
	}
}

func (s *Server) findCreationSession() (agentsvc.Session, agentsvc.Project, bool) {
	if s.agent == nil {
		return agentsvc.Session{}, agentsvc.Project{}, false
	}
	idx := s.agent.Index()
	projMap := make(map[string]agentsvc.Project, len(idx.Projects))
	for _, p := range idx.Projects {
		projMap[p.ID] = p
	}
	for _, sess := range idx.Sessions {
		if sess.IsCreation() {
			return sess, projMap[sess.ProjectID], true
		}
	}
	return agentsvc.Session{}, agentsvc.Project{}, false
}
