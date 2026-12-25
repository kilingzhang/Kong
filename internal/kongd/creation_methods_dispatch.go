//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/creation"
	"kong/internal/kongproto"
	"kong/internal/silence"
	"kong/internal/workshopslot"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// creationBuildSilence is how long a build may go without a step or a line of
// output before it counts as hung.
const creationBuildSilence = 15 * time.Minute

func (s *Server) startCreationBuildAsync(title, promptSummary, featureID, testPkg string, skipTests bool) (kongproto.StatusSnapshot, *kongproto.APIError) {
	s.creation.mu.Lock()
	if s.creation.buildRunning {
		s.creation.mu.Unlock()
		return kongproto.StatusSnapshot{}, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "a creation build is already in progress")
	}
	b := s.loadBundleInfoLocked()
	bCtx, heard, cancel := silence.Watch(context.Background(), creationBuildSilence)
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
				heard()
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
						trimmed := strings.TrimSpace(citation.PromptDisplayText(sess.Title))
						switch trimmed {
						case "", "创造模式", "Creation Mode", agentproto.CreationProjectName:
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

func (s *Server) dispatchCreationMethod(ctx context.Context, p kongproto.Principal, method string, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	isLocalOwner := sameUserManagement(p) || p.Transport == "internal"
	if method != "creation.status" && !isLocalOwner {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Creation Mode mutations require a same-user Unix peer.")
	}
	switch method {
	case "creation.status":
		return s.handleCreationStatus(ctx, isLocalOwner, payload)
	case "creation.open_session":
		return s.handleCreationOpenSession(ctx, payload)
	case "creation.source.setup":
		return s.handleCreationSourceSetup(payload)
	case "creation.toolchain.setup":
		return s.handleCreationToolchainSetup(payload)
	case "creation.build":
		return s.handleCreationBuild(ctx, payload)
	case "creation.feature.toggle":
		return s.handleCreationFeatureToggle(payload)
	case "creation.version.save":
		return s.handleCreationVersionSave(payload)
	case "creation.version.rename":
		return s.handleCreationVersionRename(payload)
	case "creation.version.delete":
		return s.handleCreationVersionDelete(payload)
	case "creation.version.checkout":
		return s.handleCreationVersionCheckout(ctx, payload)
	case "creation.version.stage_activate":
		return s.handleCreationVersionStageActivate(ctx, payload)
	case "creation.feature.export_patch":
		return s.handleCreationFeatureExportPatch(payload)
	case "creation.migration.adapt":
		return s.handleCreationMigrationAdapt(ctx, payload)
	default:
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, fmt.Sprintf("unknown method %q", method))
	}
}

func (s *Server) handleCreationStatus(ctx context.Context, isLocalOwner bool, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if len(payload) > 0 && string(payload) != "{}" && !isLocalOwner {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Updating creation bundle metadata requires a same-user Unix peer.")
	}
	if !s.creationModeEnabled() {
		return marshalResp(s.buildCreationStatus())
	}
	var in creationBundleInfo
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.status payload")
		}
		_, _ = s.updateCreationBundleInfo(in)
	}
	if isLocalOwner {
		s.maybeRunUpgradeMigration()
	}
	s.refreshWorktreeDirtyBounded(ctx, 300*time.Millisecond)
	snap := s.maybeBroadcastCreationChanged()
	return marshalResp(snap)
}

func (s *Server) handleCreationOpenSession(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		creationBundleInfo
		Title     string `json:"title"`
		New       bool   `json:"new_session"`
		CreateNew bool   `json:"create_new"`
	}
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.open_session payload")
		}
		_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
	}
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "codex service unavailable")
	}
	if _, err := s.ensureCreationRepoOpenReady(ctx); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	title := strings.TrimSpace(in.Title)
	proj, sess, idx, err := s.agent.EnsureCreationSession(agentproto.CreationProjectName, workshopslot.RepoDir(s.cfg.StateDir), title, in.New || in.CreateNew)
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
}

func (s *Server) handleCreationSourceSetup(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		creationBundleInfo
		Force bool `json:"force"`
	}
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.source.setup payload")
		}
		_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
	}
	s.creation.mu.Lock()
	if s.creation.install.sourceInstalling {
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
	srcCtx, cancel := context.WithCancel(context.Background())
	s.creation.install.sourceInstalling = true
	s.creation.install.sourceStage = "starting"
	s.creation.install.sourceProgress = 0
	s.creation.install.sourceError = ""
	s.creation.install.sourceCancel = cancel
	s.creation.mu.Unlock()

	snap := s.maybeBroadcastCreationChanged()
	go func() {
		defer cancel()
		lastPush := time.Time{}
		lastPct := -1
		_, err := s.ensureCreationSourceSync(srcCtx, in.Force, func(stage string, frac float64, _ string) {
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
		s.creation.install.sourceCancel = nil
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
	}()
	return marshalResp(map[string]any{
		"started": true,
		"status":  snap,
	})
}

func (s *Server) handleCreationToolchainSetup(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in creationBundleInfo
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.toolchain.setup payload")
		}
		_, _ = s.updateCreationBundleInfo(in)
	}
	s.creation.mu.Lock()
	if s.creation.install.toolchainInstalling {
		s.creation.mu.Unlock()
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "toolchain installation is already in progress")
	}
	tcCtx, cancel := context.WithCancel(context.Background())
	s.creation.install.toolchainInstalling = true
	s.creation.install.toolchainStage = "starting"
	s.creation.install.toolchainProgress = 0
	s.creation.install.toolchainError = ""
	s.creation.install.toolchainCancel = cancel
	b := s.loadBundleInfoLocked()
	needSource := false
	if _, err := os.Stat(filepath.Join(workshopslot.RepoDir(s.cfg.StateDir), "go.mod")); err != nil {
		needSource = true
	} else if curSnap := s.buildCreationStatusLocked(); curSnap.SourceUpdateNeeded {
		needSource = true
	}
	canBootstrapSource := needSource && (hasLocalCreationArchive(b) || strings.TrimSpace(b.SourceURL) != "" || strings.TrimSpace(os.Getenv("KONG_CREATION_SOURCE_URL")) != "" || strings.TrimSpace(b.BundleArchiveSHA256) != "")
	s.creation.mu.Unlock()

	snap := s.maybeBroadcastCreationChanged()
	go s.runCreationToolchainSetupWorker(tcCtx, cancel, canBootstrapSource)
	return marshalResp(map[string]any{
		"started": true,
		"status":  snap,
	})
}

func (s *Server) runCreationToolchainSetupWorker(tcCtx context.Context, cancel context.CancelFunc, canBootstrapSource bool) {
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
			stageChanged := s.creation.install.toolchainStage != stage
			s.creation.install.toolchainStage = stage
			s.creation.install.toolchainProgress = scaled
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
			stageChanged := s.creation.install.toolchainStage != stage
			s.creation.install.toolchainStage = stage
			s.creation.install.toolchainProgress = scaled
			s.creation.mu.Unlock()
			if stageChanged || (pct != lastPct && time.Since(lastPush) >= 250*time.Millisecond) {
				lastPush = time.Now()
				lastPct = pct
				s.maybeBroadcastCreationChanged()
			}
		})
	}
	s.creation.mu.Lock()
	s.creation.install.toolchainInstalling = false
	s.creation.install.toolchainCancel = nil
	if err != nil {
		s.creation.install.toolchainStage = "failed"
		s.creation.install.toolchainError = err.Error()
	} else {
		s.creation.install.toolchainStage = "ready"
		s.creation.install.toolchainProgress = 1
		s.creation.install.toolchainError = ""
	}
	s.creation.mu.Unlock()
	s.maybeBroadcastCreationChanged()
}

func (s *Server) handleCreationBuild(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		Title         string `json:"title"`
		PromptSummary string `json:"prompt_summary"`
		FeatureID     string `json:"feature_id"`
		TestPkg       string `json:"test_pkg"`
		SkipTests     bool   `json:"skip_tests"`
	}
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.build payload")
		}
	}
	if _, err := s.ensureCreationRepoBootstrapped(ctx); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	snap, apiErr := s.startCreationBuildAsync(in.Title, in.PromptSummary, in.FeatureID, in.TestPkg, in.SkipTests)
	if apiErr != nil {
		return nil, apiErr
	}
	return marshalResp(map[string]any{
		"started": true,
		"status":  snap,
	})
}

func (s *Server) handleCreationFeatureToggle(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		FeatureID string `json:"feature_id"`
		Enabled   bool   `json:"enabled"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "feature_id is required")
	}
	fp, err := creation.ToggleFeature(s.cfg.StateDir, strings.TrimSpace(in.FeatureID), in.Enabled)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	_ = os.RemoveAll(workshopslot.SlotDir(s.cfg.StateDir, kongproto.SlotPending))
	s.refreshWorktreeDirty()
	snap := s.maybeBroadcastCreationChanged()
	allDisabled := true
	for _, item := range snap.Features {
		if item.Enabled && item.Status == kongproto.FeatureStatusActive {
			allDisabled = false
			break
		}
	}
	return marshalResp(map[string]any{
		"feature":      fp,
		"all_disabled": allDisabled,
		"status":       snap,
	})
}

func (s *Server) handleCreationVersionSave(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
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
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.version.save payload")
		}
	}
	saved, err := workshopslot.SaveVersion(s.cfg.StateDir, kongproto.SaveVersionRequest{
		Name:          in.Name,
		Description:   in.Description,
		SourceSlot:    in.SourceSlot,
		NameIsDefault: in.NameIsDefault,
		ForceNew:      in.ForceNew,
		SetWorking:    in.SetWorking,
	})
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	if activeState, aErr := workshopslot.ReadActiveSlotState(s.cfg.StateDir); aErr == nil &&
		(activeState.ActiveSlot == kongproto.SlotA || activeState.ActiveSlot == kongproto.SlotB) &&
		(in.SourceSlot == activeState.ActiveSlot || (saved.BuildID != "" && activeState.BuildID == saved.BuildID)) {
		_ = workshopslot.SetActiveSlotWithVersion(s.cfg.StateDir, activeState.ActiveSlot, activeState.Reason, activeState.BuildID, saved.ID)
	}
	snap := s.maybeBroadcastCreationChanged()
	return marshalResp(map[string]any{
		"version": saved,
		"status":  snap,
	})
}

func (s *Server) handleCreationVersionRename(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		VersionID string `json:"version_id"`
		Name      string `json:"name"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" || strings.TrimSpace(in.Name) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "version_id and name are required")
	}
	v, err := workshopslot.RenameSavedVersion(s.cfg.StateDir, in.VersionID, in.Name)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	snap := s.maybeBroadcastCreationChanged()
	return marshalResp(map[string]any{
		"version": v,
		"status":  snap,
	})
}

func (s *Server) handleCreationVersionDelete(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		VersionID string `json:"version_id"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "version_id is required")
	}
	if err := workshopslot.DeleteSavedVersion(s.cfg.StateDir, in.VersionID); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	s.refreshWorktreeDirty()
	snap := s.maybeBroadcastCreationChanged()
	return marshalResp(map[string]any{
		"status": snap,
	})
}

func (s *Server) handleCreationVersionCheckout(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		creationBundleInfo
		VersionID   string `json:"version_id"`
		OpenSession bool   `json:"open_session"`
		Title       string `json:"title"`
	}
	if len(payload) > 0 && string(payload) != "{}" {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "invalid creation.version.checkout payload")
		}
		_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
	}
	s.creation.mu.Lock()
	running := s.creation.buildRunning
	s.creation.mu.Unlock()
	if running {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "cannot switch workspace version while a build is in progress")
	}
	if _, err := workshopslot.LoadActiveBaseline(s.cfg.StateDir); err != nil {
		if _, bErr := s.ensureCreationRepoOpenReady(ctx); bErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, bErr.Error())
		}
	}
	ver, err := creation.CheckoutSavedVersion(s.cfg.StateDir, in.VersionID)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	s.creation.mu.Lock()
	s.creation.buildError = ""
	s.creation.buildStage = ""
	s.creation.buildProgress = 0
	s.creation.mu.Unlock()

	var proj *agentproto.Project
	var sess *agentproto.Session
	var idx *agentproto.IndexSnapshot
	if in.OpenSession && s.agent != nil {
		title := strings.TrimSpace(in.Title)
		p, ss, ix, sErr := s.agent.EnsureCreationSession(agentproto.CreationProjectName, workshopslot.RepoDir(s.cfg.StateDir), title, false)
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
}

func (s *Server) handleCreationVersionStageActivate(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		creationBundleInfo
		VersionID string `json:"version_id"`
		TestPkg   string `json:"test_pkg"`
		SkipTests bool   `json:"skip_tests"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.VersionID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "version_id is required")
	}
	_, _ = s.updateCreationBundleInfo(in.creationBundleInfo)
	s.creation.mu.Lock()
	running := s.creation.buildRunning
	b := s.loadBundleInfoLocked()
	s.creation.mu.Unlock()
	if running {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, "a creation build is already in progress")
	}
	receipt, needsRebuild, err := creation.StageSavedVersionToPending(s.cfg.StateDir, in.VersionID, b.BundleVersion, b.BundleSrcSHA256)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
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
	if _, err := workshopslot.LoadActiveBaseline(s.cfg.StateDir); err != nil {
		if _, bErr := s.ensureCreationRepoBootstrapped(ctx); bErr != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, bErr.Error())
		}
	}
	checkedOut, err := creation.CheckoutSavedVersion(s.cfg.StateDir, in.VersionID)
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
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
}

func (s *Server) handleCreationFeatureExportPatch(payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		FeatureID string `json:"feature_id"`
		DestDir   string `json:"dest_dir"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "feature_id is required")
	}
	res, err := creation.ExportContributionBundle(s.cfg.StateDir, strings.TrimSpace(in.FeatureID), strings.TrimSpace(in.DestDir))
	if err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	return marshalResp(res)
}

func (s *Server) handleCreationMigrationAdapt(ctx context.Context, payload json.RawMessage) (json.RawMessage, *kongproto.APIError) {
	if apiErr := s.requireCreationMode(); apiErr != nil {
		return nil, apiErr
	}
	var in struct {
		FeatureID string `json:"feature_id"`
		AutoSend  bool   `json:"auto_send"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.FeatureID) == "" {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "feature_id is required")
	}
	var fp kongproto.FeaturePatch
	if err := workshopslot.ReadJSONFile(workshopslot.FeaturePath(s.cfg.StateDir, strings.TrimSpace(in.FeatureID)), &fp); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, fmt.Sprintf("feature %q not found", in.FeatureID))
	}
	if s.agent == nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "codex service unavailable")
	}
	if _, err := s.ensureCreationRepoBootstrapped(ctx); err != nil {
		return nil, kongproto.NewAPIError(kongproto.ErrCodeConflict, 409, err.Error())
	}
	proj, sess, idx, err := s.agent.EnsureCreationSession(agentproto.CreationProjectName, workshopslot.RepoDir(s.cfg.StateDir), agentproto.CreationProjectName, false)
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
}

func (s *Server) findCreationSession() (agentproto.Session, agentproto.Project, bool) {
	if s.agent == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	idx := s.agent.Index()
	projMap := make(map[string]agentproto.Project, len(idx.Projects))
	for _, p := range idx.Projects {
		projMap[p.ID] = p
	}
	for _, sess := range idx.Sessions {
		if sess.IsCreation() {
			return sess, projMap[sess.ProjectID], true
		}
	}
	return agentproto.Session{}, agentproto.Project{}, false
}
