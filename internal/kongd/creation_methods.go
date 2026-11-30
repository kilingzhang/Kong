//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/creation"
	"kong/internal/kongproto"
	"kong/internal/workshopslot"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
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
	mu                sync.Mutex
	install           creationInstallState
	dirtyOpMu         sync.Mutex
	loaded            bool
	bundle            creationBundleInfo
	buildRunning      bool
	buildStage        string
	buildProgress     float64
	buildDetail       string
	buildError        string
	buildLog          string
	buildCancel       context.CancelFunc
	worktreeDirty     bool
	dirtyChecking     bool
	dirtyWaitCh       chan struct{}
	lastBroadcastJSON string
	migratedKey       string
}

type creationInstallState struct {
	sourceOpMu          sync.Mutex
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
}

func fileExistsRegular(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (s *Server) bundleInfoPath() string {
	return filepath.Join(workshopslot.RootDir(s.cfg.StateDir), "bundle_info.json")
}

func (s *Server) loadBundleInfoLocked() creationBundleInfo {
	if !s.creation.loaded {
		s.creation.loaded = true
		var stored creationBundleInfo
		if err := workshopslot.ReadJSONFile(s.bundleInfoPath(), &stored); err == nil {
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
		b.BundleVersion = kongproto.Version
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
	if in.ActiveSlot != "" && in.ActiveSlot != kongproto.SlotFactory && cur.UpgradeFallbackReason != "" {
		cur.UpgradeFallbackReason = ""
		cur.UpgradedFromSlot = ""
		changed = true
	}
	s.creation.bundle = cur
	if changed {
		_ = workshopslot.WriteJSONAtomic(s.bundleInfoPath(), cur)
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
	base, err := workshopslot.LoadActiveBaseline(s.cfg.StateDir)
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
	s.creation.install.sourceOpMu.Lock()
	defer s.creation.install.sourceOpMu.Unlock()

	b, _ := s.updateCreationBundleInfo(creationBundleInfo{})
	ver := b.BundleVersion
	if ver == "" {
		ver = kongproto.Version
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
	s.creation.install.sourceError = ""
	s.creation.mu.Unlock()
	return b, nil
}

func (s *Server) ensureCreationSourceWithBroadcast(ctx context.Context, force bool) (creationBundleInfo, error) {
	s.creation.mu.Lock()
	s.creation.install.sourceInstalling = true
	s.creation.install.sourceStage = "starting"
	s.creation.install.sourceProgress = 0
	s.creation.install.sourceError = ""
	s.creation.mu.Unlock()
	s.maybeBroadcastCreationChanged()

	lastPush := time.Time{}
	lastPct := -1
	b, err := s.ensureCreationSourceSync(ctx, force, func(stage string, frac float64, _ string) {
		pct := int(math.Round(frac * 100))
		s.creation.mu.Lock()
		stageChanged := s.creation.install.sourceStage != stage
		s.creation.install.sourceStage = stage
		s.creation.install.sourceProgress = frac
		s.creation.mu.Unlock()
		if stageChanged || (pct != lastPct && time.Since(lastPush) >= 200*time.Millisecond) {
			lastPush = time.Now()
			lastPct = pct
			s.maybeBroadcastCreationChanged()
		}
	})

	s.creation.mu.Lock()
	s.creation.install.sourceInstalling = false
	if err != nil {
		s.creation.install.sourceStage = "failed"
		s.creation.install.sourceError = err.Error()
	} else {
		s.creation.install.sourceStage = "ready"
		s.creation.install.sourceProgress = 1
		s.creation.install.sourceError = ""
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
	repoDir := workshopslot.RepoDir(s.cfg.StateDir)
	if err := workshopslot.EnsurePrivateDir(repoDir); err != nil {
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
	repoGoMod := filepath.Join(workshopslot.RepoDir(s.cfg.StateDir), "go.mod")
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
	if _, err := os.Stat(filepath.Join(workshopslot.RepoDir(s.cfg.StateDir), "go.mod")); err == nil {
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

func (s *Server) buildCreationStatus() kongproto.StatusSnapshot {
	s.creation.mu.Lock()
	defer s.creation.mu.Unlock()
	return s.buildCreationStatusLocked()
}

func (s *Server) buildCreationStatusLocked() kongproto.StatusSnapshot {
	b := s.loadBundleInfoLocked()
	srcInstalling := s.creation.install.sourceInstalling
	srcStage := s.creation.install.sourceStage
	srcProgress := s.creation.install.sourceProgress
	srcErr := s.creation.install.sourceError
	tcInstalling := s.creation.install.toolchainInstalling
	tcStage := s.creation.install.toolchainStage
	tcProgress := s.creation.install.toolchainProgress
	tcErr := s.creation.install.toolchainError
	bRunning := s.creation.buildRunning
	bStage := s.creation.buildStage
	bProgress := s.creation.buildProgress
	bDetail := s.creation.buildDetail
	bErr := s.creation.buildError
	bLog := s.creation.buildLog

	activeState, _ := workshopslot.ReadActiveSlotState(s.cfg.StateDir)
	activeSlot := b.ActiveSlot
	if activeSlot == "" {
		activeSlot = activeState.ActiveSlot
	}
	if activeSlot == "" {
		activeSlot = kongproto.SlotFactory
	}

	upgradeReason := b.UpgradeFallbackReason
	upgradedFrom := b.UpgradedFromSlot
	if upgradedFrom == "" && activeState.UpgradedFromSlot != "" && activeSlot == kongproto.SlotFactory {
		upgradedFrom = activeState.UpgradedFromSlot
	}

	repoDir := workshopslot.RepoDir(s.cfg.StateDir)
	_, repoErr := os.Stat(filepath.Join(repoDir, "go.mod"))
	repoReady := repoErr == nil
	var tc creation.ResolvedToolchain
	if s.creationModeEnabled() {
		tc = creation.ResolveToolchain(s.cfg.StateDir)
	}

	var baselineVer, baselineSHA string
	if base, err := workshopslot.LoadActiveBaseline(s.cfg.StateDir); err == nil {
		baselineVer = base.Version
		baselineSHA = base.SrcSHA256
	}
	sourceUpdateNeeded := false
	if repoReady && baselineSHA != "" && b.BundleSrcSHA256 != "" && !strings.EqualFold(baselineSHA, b.BundleSrcSHA256) {
		sourceUpdateNeeded = true
	} else if repoReady && baselineVer != "" && b.BundleVersion != "" && baselineVer != b.BundleVersion {
		sourceUpdateNeeded = true
	}

	features, _ := workshopslot.ListFeatures(s.cfg.StateDir)
	needsAdapt := 0
	for _, fp := range features {
		if fp.Status == kongproto.FeatureStatusNeedsAdaptation {
			needsAdapt++
		}
	}

	var pendingReady bool
	var pendingServerChanged bool
	var lastReceipt *kongproto.GateReceipt
	if rec, err := workshopslot.PendingReceipt(s.cfg.StateDir); err == nil && rec != nil {
		pendingReady = true
		pendingServerChanged = rec.ServerChanged
		lastReceipt = rec
	}

	coreBuildID := b.CoreBuildID
	if coreBuildID == "" {
		coreBuildID = activeState.BuildID
	}
	if coreBuildID == "" && activeSlot == kongproto.SlotFactory {
		coreBuildID = "factory"
	}

	versions, verIdx, _ := workshopslot.ListSavedVersions(s.cfg.StateDir, b.BundleVersion, b.BundleSrcSHA256)
	var activeVerID, activeVerName string
	if activeSlot != kongproto.SlotFactory {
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

	return kongproto.StatusSnapshot{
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

func (s *Server) maybeBroadcastCreationChanged() kongproto.StatusSnapshot {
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
	srcCancel := s.creation.install.sourceCancel
	tcCancel := s.creation.install.toolchainCancel
	bCancel := s.creation.buildCancel
	s.creation.install.sourceCancel = nil
	s.creation.install.toolchainCancel = nil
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

func (s *Server) handleAgentSessionEventForCreation(ev agentproto.SessionEvent) {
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
