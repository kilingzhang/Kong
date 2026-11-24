//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	defaultNPMRegistryURL    = "https://registry.npmjs.org"
	defaultClaudeReleasesURL = "https://downloads.claude.ai/claude-code-releases"

	externalCLIUpdateTimeout    = 30 * time.Minute
	externalCLIProbeTimeout     = 5 * time.Second
	externalCLIMaxPersistedKeys = 128
)

var strictPlainSemverRegex = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

type extCLIRuntimeEntry struct {
	Config        CodexBinaryConfig
	CachedLatest  string
	LastCheckedAt int64
	Phase         string
	OperationID   string
	TargetVersion string
	ProgressLine  string
	ErrorKind     string
	ErrorDetail   string
	OpCancel      context.CancelFunc
}

type persistedExtCLIRuntime struct {
	Config              CodexBinaryConfig `json:"config"`
	CachedLatestVersion string            `json:"cached_latest_version,omitempty"`
	LastCheckedAt       int64             `json:"last_checked_at,omitempty"`
}

type persistedExternalCLIsDoc struct {
	UpdatePolicy       string                            `json:"update_policy,omitempty"`
	CheckIntervalHours float64                           `json:"check_interval_hours,omitempty"`
	Runtimes           map[string]persistedExtCLIRuntime `json:"runtimes,omitempty"`
	ProbeCache         map[string]persistedAgyProbe      `json:"probe_cache,omitempty"`
}

type externalCLISpec struct {
	Driver       string
	ExeName      string
	MiseTool     string
	DefaultPkg   string
	NativeUpdate []string
}

func externalCLISpecFor(driver string) (externalCLISpec, bool) {
	exeSuffix := ""
	if runtime.GOOS == "windows" {
		exeSuffix = ".exe"
	}
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case EngineClaude:
		return externalCLISpec{
			Driver:       EngineClaude,
			ExeName:      "claude" + exeSuffix,
			MiseTool:     "claude",
			DefaultPkg:   "@anthropic-ai/claude-code",
			NativeUpdate: []string{"update"},
		}, true
	case EngineOpenCode:
		return externalCLISpec{
			Driver:       EngineOpenCode,
			ExeName:      "opencode" + exeSuffix,
			MiseTool:     "opencode",
			DefaultPkg:   "@opencode/cli",
			NativeUpdate: []string{"upgrade", "--method", "curl"},
		}, true
	case EngineGrok:
		return externalCLISpec{
			Driver:       EngineGrok,
			ExeName:      "grok" + exeSuffix,
			MiseTool:     "grok",
			DefaultPkg:   "@xai-official/grok",
			NativeUpdate: []string{"update"},
		}, true
	case EnginePi:
		return externalCLISpec{
			Driver:       EnginePi,
			ExeName:      "pi" + exeSuffix,
			MiseTool:     "pi",
			DefaultPkg:   "@earendil-works/pi-coding-agent",
			NativeUpdate: []string{"update", "--self"},
		}, true
	case EngineCursor:
		return externalCLISpec{
			Driver:       EngineCursor,
			ExeName:      "cursor-agent" + exeSuffix,
			MiseTool:     "",
			DefaultPkg:   "",
			NativeUpdate: []string{"update"},
		}, true
	case EngineKimi:
		return externalCLISpec{
			Driver:       EngineKimi,
			ExeName:      "kimi" + exeSuffix,
			MiseTool:     "",
			DefaultPkg:   "",
			NativeUpdate: []string{"upgrade"},
		}, true
	default:
		return externalCLISpec{}, false
	}
}

func (s *Service) externalCLIConfigFilePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "external-clis.json")
}

func (s *Service) effectiveNPMRegistryURL() string {
	if s.npmRegistryURL != "" {
		return strings.TrimRight(s.npmRegistryURL, "/")
	}
	if env := strings.TrimSpace(os.Getenv("KONG_NPM_REGISTRY_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultNPMRegistryURL
}

func (s *Service) effectiveClaudeReleasesURL() string {
	if s.claudeReleasesURL != "" {
		return strings.TrimRight(s.claudeReleasesURL, "/")
	}
	if env := strings.TrimSpace(os.Getenv("KONG_CLAUDE_RELEASES_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultClaudeReleasesURL
}

func (s *Service) initExternalCLIManager() {
	s.extCLIMu.Lock()
	s.extCLIUpdatePolicy = BinaryUpdatePolicyCheck
	s.extCLICheckIntervalHrs = DefaultBinaryCheckIntervalHours
	for _, drv := range ExternalCLIDrivers {
		s.extCLIRuntimes[drv] = &extCLIRuntimeEntry{
			Config: normalizeCodexBinaryConfig(CodexBinaryConfig{Mode: BinaryModeAuto}),
			Phase:  BinaryPhaseIdle,
		}
	}

	var loadedProbes map[string]persistedAgyProbe
	if path := s.externalCLIConfigFilePath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var doc persistedExternalCLIsDoc
			if json.Unmarshal(data, &doc) == nil {
				normShared := normalizeCodexBinaryConfig(CodexBinaryConfig{
					UpdatePolicy:       doc.UpdatePolicy,
					CheckIntervalHours: doc.CheckIntervalHours,
				})
				s.extCLIUpdatePolicy = normShared.UpdatePolicy
				s.extCLICheckIntervalHrs = normShared.CheckIntervalHours
				for _, drv := range ExternalCLIDrivers {
					if saved, ok := doc.Runtimes[drv]; ok {
						cfg := normalizeCodexBinaryConfig(saved.Config)
						if cfg.Mode == BinaryModeManaged {
							cfg.Mode = BinaryModeAuto
						}
						cfg.UpdatePolicy = s.extCLIUpdatePolicy
						cfg.CheckIntervalHours = s.extCLICheckIntervalHrs
						s.extCLIRuntimes[drv] = &extCLIRuntimeEntry{
							Config:        cfg,
							CachedLatest:  strings.TrimSpace(saved.CachedLatestVersion),
							LastCheckedAt: saved.LastCheckedAt,
							Phase:         BinaryPhaseIdle,
						}
					}
				}
				loadedProbes = doc.ProbeCache
			}
		}
	}
	s.extCLIMu.Unlock()

	if len(loadedProbes) > 0 {
		s.extCLIProbeMu.Lock()
		for k, v := range loadedProbes {
			if len(s.extCLIProbeCache) >= externalCLIMaxPersistedKeys {
				break
			}
			s.extCLIProbeCache[k] = v
		}
		s.extCLIProbeMu.Unlock()
	}

	s.extCLIMu.Lock()
	s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleBoot)
	s.extCLIMu.Unlock()
}

func (s *Service) closeExternalCLIManager() {
	s.extCLIMu.Lock()
	timer := s.extCLIAutoTimer
	s.extCLIAutoTimer = nil
	var cancels []context.CancelFunc
	for _, rt := range s.extCLIRuntimes {
		if rt.OpCancel != nil {
			cancels = append(cancels, rt.OpCancel)
			rt.OpCancel = nil
		}
	}
	s.extCLIMu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	for _, fn := range cancels {
		fn()
	}
}

func (s *Service) saveExternalCLIConfigLocked() error {
	path := s.externalCLIConfigFilePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}

	s.extCLIProbeMu.Lock()
	var probes map[string]persistedAgyProbe
	if len(s.extCLIProbeCache) > 0 {
		probes = make(map[string]persistedAgyProbe, len(s.extCLIProbeCache))
		for k, v := range s.extCLIProbeCache {
			probes[k] = v
		}
	}
	s.extCLIProbeMu.Unlock()

	runtimes := make(map[string]persistedExtCLIRuntime, len(s.extCLIRuntimes))
	for drv, rt := range s.extCLIRuntimes {
		runtimes[drv] = persistedExtCLIRuntime{
			Config:              rt.Config,
			CachedLatestVersion: rt.CachedLatest,
			LastCheckedAt:       rt.LastCheckedAt,
		}
	}
	doc := persistedExternalCLIsDoc{
		UpdatePolicy:       s.extCLIUpdatePolicy,
		CheckIntervalHours: s.extCLICheckIntervalHrs,
		Runtimes:           runtimes,
		ProbeCache:         probes,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".ext-clis-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (s *Service) customExternalFeedOverrideLocked() string {
	if s.npmRegistryURL != "" || s.claudeReleasesURL != "" {
		return "custom"
	}
	if os.Getenv("KONG_NPM_REGISTRY_URL") != "" || os.Getenv("KONG_CLAUDE_RELEASES_URL") != "" {
		return "custom"
	}
	return ""
}

func (s *Service) shouldScheduleExternalCLIAutoCheckLocked() bool {
	sharedCfg := CodexBinaryConfig{
		UpdatePolicy:       s.extCLIUpdatePolicy,
		CheckIntervalHours: s.extCLICheckIntervalHrs,
	}
	return shouldRunBackgroundBinaryChecks(sharedCfg, s.customExternalFeedOverrideLocked())
}

func (s *Service) earliestExternalCLILastCheckedLocked() int64 {
	var latest int64
	for _, drv := range ExternalCLIDrivers {
		if rt := s.extCLIRuntimes[drv]; rt != nil && rt.LastCheckedAt > latest {
			latest = rt.LastCheckedAt
		}
	}
	return latest
}

func (s *Service) rescheduleExternalCLIAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.extCLIAutoTimer != nil {
		s.extCLIAutoTimer.Stop()
		s.extCLIAutoTimer = nil
	}
	if s.closed || !s.shouldScheduleExternalCLIAutoCheckLocked() {
		return
	}
	sharedCfg := CodexBinaryConfig{
		UpdatePolicy:       s.extCLIUpdatePolicy,
		CheckIntervalHours: s.extCLICheckIntervalHrs,
	}
	interval := s.effectiveBinaryCheckInterval(sharedCfg)
	delay := computeBinaryAutoDelay(mode, s.earliestExternalCLILastCheckedLocked(), interval, 12*time.Second, s.binaryAutoCheckStartupDelay)
	s.extCLIAutoTimer = time.AfterFunc(delay, s.runScheduledExternalCLIAutoCheck)
}

func (s *Service) runScheduledExternalCLIAutoCheck() {
	s.extCLIMu.Lock()
	if s.closed || !s.shouldScheduleExternalCLIAutoCheckLocked() {
		s.extCLIAutoTimer = nil
		s.extCLIMu.Unlock()
		return
	}
	s.extCLIMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	_ = s.MaybeAutoCheckExternalCLIBinaries(ctx, true)

	s.extCLIMu.Lock()
	if !s.closed {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.extCLIMu.Unlock()
}

// ExternalCLIRuntimesStatus returns the current resolved status of all managed external CLIs without network probes.
func (s *Service) ExternalCLIRuntimesStatus(ctx context.Context) map[string]CodexBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	out := make(map[string]CodexBinaryState, len(ExternalCLIDrivers))
	s.extCLIMu.Lock()
	for _, drv := range ExternalCLIDrivers {
		out[drv] = s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	}
	s.extCLIMu.Unlock()
	return out
}

// ExternalCLIBinaryStatus returns the current resolved status for one external CLI driver.
func (s *Service) ExternalCLIBinaryStatus(ctx context.Context, driver string) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLIMu.Lock()
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()
	return st, nil
}

// ConfigureExternalCLISharedPolicy updates UpdatePolicy and CheckIntervalHours across all external CLI runtimes.
func (s *Service) ConfigureExternalCLISharedPolicy(ctx context.Context, policy string, intervalHours float64) map[string]CodexBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := normalizeCodexBinaryConfig(CodexBinaryConfig{
		UpdatePolicy:       policy,
		CheckIntervalHours: intervalHours,
	})

	s.extCLIMu.Lock()
	scheduleChanged := s.extCLIUpdatePolicy != norm.UpdatePolicy || s.extCLICheckIntervalHrs != norm.CheckIntervalHours
	promotedToAuto := s.extCLIUpdatePolicy != BinaryUpdatePolicyAuto && norm.UpdatePolicy == BinaryUpdatePolicyAuto
	s.extCLIUpdatePolicy = norm.UpdatePolicy
	s.extCLICheckIntervalHrs = norm.CheckIntervalHours
	for _, rt := range s.extCLIRuntimes {
		rt.Config.UpdatePolicy = norm.UpdatePolicy
		rt.Config.CheckIntervalHours = norm.CheckIntervalHours
		rt.Config.AutoUpdateEngines = norm.AutoUpdateEngines
	}
	_ = s.saveExternalCLIConfigLocked()
	if scheduleChanged {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	s.extCLIMu.Unlock()

	states := s.ExternalCLIRuntimesStatus(ctx)
	for _, drv := range ExternalCLIDrivers {
		st := states[drv]
		if promotedToAuto && st.Installed && st.UpdateAvailable && st.CanUpdate && st.ActiveSessionCount == 0 && !isBinaryPhaseActive(st.Phase) {
			if upSt, err := s.StartExternalCLIBinaryUpdate(ctx, drv); err == nil {
				states[drv] = upSt
				continue
			}
		}
		s.maybeBroadcastExternalCLIState(st)
	}
	return states
}

// ConfigureExternalCLIBinary updates custom binary path / mode / update policy for one external CLI runtime.
func (s *Service) ConfigureExternalCLIBinary(ctx context.Context, driver string, cfg CodexBinaryConfig) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeCodexBinaryConfig(cfg)
	if nextCfg.Mode == BinaryModeManaged {
		nextCfg.Mode = BinaryModeAuto
	}

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	prevMode := rt.Config.Mode
	prevPath := rt.Config.CustomBinaryPath
	scheduleChanged := s.extCLIUpdatePolicy != nextCfg.UpdatePolicy || s.extCLICheckIntervalHrs != nextCfg.CheckIntervalHours
	s.extCLIUpdatePolicy = nextCfg.UpdatePolicy
	s.extCLICheckIntervalHrs = nextCfg.CheckIntervalHours
	rt.Config = nextCfg
	if drv == EngineClaude && (prevMode != nextCfg.Mode || prevPath != nextCfg.CustomBinaryPath) {
		s.claudeMu.Lock()
		s.cancelClaudeStatusRefreshesLocked()
		s.claudeMu.Unlock()
	}
	for _, other := range s.extCLIRuntimes {
		other.Config.UpdatePolicy = nextCfg.UpdatePolicy
		other.Config.CheckIntervalHours = nextCfg.CheckIntervalHours
		other.Config.AutoUpdateEngines = nextCfg.AutoUpdateEngines
	}
	if (prevMode != nextCfg.Mode || prevPath != nextCfg.CustomBinaryPath) && rt.Phase == BinaryPhaseFailed {
		rt.Phase = BinaryPhaseIdle
		rt.ErrorKind = ""
		rt.ErrorDetail = ""
	}
	if err := s.saveExternalCLIConfigLocked(); err != nil {
		baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, err
	}
	if scheduleChanged {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	return st, nil
}

// MaybeAutoCheckExternalCLIBinaries runs overdue update checks (and idle updates when policy=="auto")
// ONLY for external CLIs that are currently installed on the host.
func (s *Service) MaybeAutoCheckExternalCLIBinaries(ctx context.Context, force bool) map[string]CodexBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	s.extCLIMu.Lock()
	policy := s.extCLIUpdatePolicy
	interval := s.effectiveBinaryCheckInterval(CodexBinaryConfig{
		UpdatePolicy:       policy,
		CheckIntervalHours: s.extCLICheckIntervalHrs,
	})
	s.extCLIMu.Unlock()

	states := s.ExternalCLIRuntimesStatus(ctx)
	if policy == BinaryUpdatePolicyManual {
		return states
	}

	for _, drv := range ExternalCLIDrivers {
		cur := states[drv]
		if !cur.Installed || isBinaryPhaseActive(cur.Phase) {
			continue
		}
		overdue := force || cur.LastCheckedAt <= 0 || time.Since(time.UnixMilli(cur.LastCheckedAt)) >= interval
		if !overdue {
			if policy == BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 {
				if upSt, err := s.StartExternalCLIBinaryUpdate(ctx, drv); err == nil {
					states[drv] = upSt
				}
			}
			continue
		}
		checked, err := s.CheckExternalCLIBinaryUpdates(ctx, drv)
		if err == nil {
			states[drv] = checked
			if policy == BinaryUpdatePolicyAuto && checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
				if upSt, uErr := s.StartExternalCLIBinaryUpdate(ctx, drv); uErr == nil {
					states[drv] = upSt
				}
			}
		}
	}
	return states
}

// CheckExternalCLIBinaryUpdates queries the upstream channel or package manager for the newest release of driver.
func (s *Service) CheckExternalCLIBinaryUpdates(ctx context.Context, driver string) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, newBinaryOpError("already_running", "Another CLI operation is already in progress.", nil)
	}
	rt.Phase = BinaryPhaseChecking
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	rt.ProgressLine = ""
	checkingSt := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	cfg := rt.Config
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(checkingSt)

	cand := s.resolveExternalCLICandidate(ctx, drv, cfg, baseEnv, mergedPath)
	latest, checkErr := s.lookupExternalCLILatestVersion(ctx, drv, cand, baseEnv, mergedPath)

	s.extCLIMu.Lock()
	if checkErr != nil {
		rt.Phase = BinaryPhaseFailed
		rt.ErrorKind = "check_failed"
		rt.ErrorDetail = checkErr.Error()
	} else {
		rt.Phase = BinaryPhaseIdle
		rt.ErrorKind = ""
		rt.ErrorDetail = ""
		if latest != "" {
			rt.CachedLatest = latest
		}
		rt.LastCheckedAt = time.Now().UnixMilli()
		_ = s.saveExternalCLIConfigLocked()
	}
	finalSt := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(finalSt)
	if checkErr != nil {
		return finalSt, newBinaryOpError("check_failed", checkErr.Error(), checkErr)
	}
	return finalSt, nil
}

// StartExternalCLIBinaryInstall runs the official installer or global package manager install for driver.
func (s *Service) StartExternalCLIBinaryInstall(ctx context.Context, driver string) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, nil
	}
	binPath, args, desc, runEnv, ok := s.resolveExternalCLIInstallCommand(drv, baseEnv, mergedPath)
	if !ok {
		rt.Phase = BinaryPhaseFailed
		rt.ErrorKind = "install_unavailable"
		rt.ErrorDetail = desc
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		s.maybeBroadcastExternalCLIState(st)
		return st, newBinaryOpError("install_unavailable", desc, nil)
	}

	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), externalCLIUpdateTimeout)
	rt.OpCancel = opCancel
	rt.OperationID = opID
	rt.Phase = BinaryPhaseUpdating
	rt.TargetVersion = rt.CachedLatest
	rt.ProgressLine = desc
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	go s.runExternalCLIWorker(opCtx, drv, opID, binPath, args, desc, runEnv, true)
	return st, nil
}

// StartExternalCLIBinaryUpdate runs the detected package-manager or built-in updater for driver.
func (s *Service) StartExternalCLIBinaryUpdate(ctx context.Context, driver string) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, nil
	}
	cand := s.resolveExternalCLICandidate(ctx, drv, rt.Config, baseEnv, mergedPath)
	if !cand.Valid {
		s.extCLIMu.Unlock()
		return s.StartExternalCLIBinaryInstall(ctx, drv)
	}
	if cand.UpdateBin == "" || len(cand.UpdateArgs) == 0 {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, newBinaryOpError("custom_not_updatable", "This installation cannot be updated automatically.", nil)
	}

	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), externalCLIUpdateTimeout)
	rt.OpCancel = opCancel
	rt.OperationID = opID
	rt.Phase = BinaryPhaseUpdating
	rt.TargetVersion = rt.CachedLatest
	rt.ProgressLine = cand.UpdateCommand
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	runEnv := baseEnv
	if len(cand.UpdateEnv) > 0 {
		runEnv = cand.UpdateEnv
	}
	updateArgs := append([]string(nil), cand.UpdateArgs...)
	updateCmd := cand.UpdateCommand
	// Work around pnpm 11 `minimumReleaseAge` silently no-oping `@latest` by pinning the exact version when known.
	if cand.Source == BinarySourcePnpm && rt.CachedLatest != "" && len(updateArgs) > 0 {
		last := updateArgs[len(updateArgs)-1]
		if strings.HasSuffix(last, "@latest") {
			pinned := strings.TrimSuffix(last, "@latest") + "@" + rt.CachedLatest
			updateArgs[len(updateArgs)-1] = pinned
			updateCmd = strings.Replace(updateCmd, last, pinned, 1)
		}
	}
	go s.runExternalCLIWorker(opCtx, drv, opID, cand.UpdateBin, updateArgs, updateCmd, runEnv, false)
	return st, nil
}

// CancelExternalCLIBinaryOp cancels an in-flight install or update operation for driver.
func (s *Service) CancelExternalCLIBinaryOp(ctx context.Context, driver, operationID string) (CodexBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !IsExternalCLIDriver(drv) {
		return CodexBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if !isBinaryPhaseActive(rt.Phase) {
		curID := rt.OperationID
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This operation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && rt.OperationID != operationID {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This operation is no longer current.", nil)
	}
	cancel := rt.OpCancel
	rt.OpCancel = nil
	rt.Phase = BinaryPhaseCancelled
	rt.ProgressLine = ""
	rt.ErrorKind = "cancelled"
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.maybeBroadcastExternalCLIState(st)
	return st, nil
}

func (s *Service) runExternalCLIWorker(
	opCtx context.Context,
	drv string,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
	requireInstalledAfter bool,
) {
	defer func() {
		s.extCLIMu.Lock()
		if rt := s.extCLIRuntimes[drv]; rt != nil && rt.OperationID == opID {
			rt.OpCancel = nil
		}
		s.extCLIMu.Unlock()
	}()

	cmd := exec.CommandContext(opCtx, binPath, args...)
	hideCmdWindow(cmd)
	cmd.Env = env
	cmd.Stdin = nil
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		s.finishExternalCLIWorkerErr(opCtx, drv, opID, desc, err)
		return
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		s.finishExternalCLIWorkerErr(opCtx, drv, opID, desc, err)
		return
	}
	if err := cmd.Start(); err != nil {
		s.finishExternalCLIWorkerErr(opCtx, drv, opID, desc, err)
		return
	}

	linesCh := make(chan string, 32)
	scanCR := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16*1024), 128*1024)
		scanner.Split(scanCRLFOrCR)
		for scanner.Scan() {
			line := cleanTerminalProgressLine(scanner.Text())
			if line != "" {
				select {
				case linesCh <- line:
				default:
				}
			}
		}
	}

	doneStreams := make(chan struct{})
	go func() {
		defer close(doneStreams)
		subDone := make(chan struct{}, 2)
		go func() { scanCR(stdoutPipe); subDone <- struct{}{} }()
		go func() { scanCR(stderrPipe); subDone <- struct{}{} }()
		<-subDone
		<-subDone
	}()

	lastLine := ""
	lastErrNamedLine := ""
	lastEmit := time.Time{}
drain:
	for {
		select {
		case line := <-linesCh:
			lastLine = line
			lower := strings.ToLower(line)
			if strings.Contains(lower, "error") || strings.Contains(lower, "fail") {
				lastErrNamedLine = line
			}
			if time.Since(lastEmit) >= agentProgressThrottle {
				lastEmit = time.Now()
				s.setExternalCLIPhase(drv, opID, BinaryPhaseUpdating, line)
			}
		case <-doneStreams:
			break drain
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		reason := lastErrNamedLine
		if reason == "" {
			reason = lastLine
		}
		if reason != "" {
			waitErr = fmt.Errorf("%w (%s)", waitErr, reason)
		}
		s.finishExternalCLIWorkerErr(opCtx, drv, opID, desc, waitErr)
		return
	}

	s.invalidateAllExtCLIProbeCache()
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == BinaryPhaseCancelled {
		s.extCLIMu.Unlock()
		return
	}
	cand := s.resolveExternalCLICandidate(bgCtx, drv, rt.Config, baseEnv, mergedPath)
	if requireInstalledAfter && !cand.Valid {
		rt.Phase = BinaryPhaseFailed
		rt.ProgressLine = ""
		rt.ErrorKind = "verify_failed"
		rt.ErrorDetail = fmt.Sprintf("%s finished, but the CLI executable was not found on PATH.", desc)
		st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
		s.extCLIMu.Unlock()
		s.maybeBroadcastExternalCLIState(st)
		return
	}
	rt.Phase = BinaryPhaseSucceeded
	rt.ProgressLine = ""
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	if cand.VersionRaw != "" && (rt.CachedLatest == "" || compareSemverStrings(cand.VersionRaw, rt.CachedLatest) >= 0) {
		rt.CachedLatest = cand.VersionRaw
	}
	_ = s.saveExternalCLIConfigLocked()
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
}

func scanCRLFOrCR(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i, b := range data {
		if b == '\n' {
			if i > 0 && data[i-1] == '\r' {
				return i + 1, data[:i-1], nil
			}
			return i + 1, data[:i], nil
		}
		if b == '\r' {
			if i+1 < len(data) {
				if data[i+1] == '\n' {
					return i + 2, data[:i], nil
				}
				return i + 1, data[:i], nil
			}
			if !atEOF {
				return 0, nil, nil
			}
			return i + 1, data[:i], nil
		}
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func (s *Service) setExternalCLIPhase(drv, opID, phase, progressLine string) {
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)
	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == BinaryPhaseCancelled {
		s.extCLIMu.Unlock()
		return
	}
	rt.Phase = phase
	rt.ProgressLine = progressLine
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()
	s.maybeBroadcastExternalCLIState(st)
}

func (s *Service) finishExternalCLIWorkerErr(opCtx context.Context, drv, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)

	s.extCLIMu.Lock()
	rt := s.extCLIRuntimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == BinaryPhaseCancelled {
		s.extCLIMu.Unlock()
		return
	}
	if errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled) {
		rt.Phase = BinaryPhaseCancelled
		rt.ProgressLine = ""
		rt.ErrorKind = "cancelled"
		rt.ErrorDetail = ""
	} else {
		rt.Phase = BinaryPhaseFailed
		rt.ProgressLine = ""
		rt.ErrorKind = "update_command_failed"
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			rt.ErrorDetail = fmt.Sprintf("%s timed out after 30 minutes.", desc)
		} else {
			rt.ErrorDetail = fmt.Sprintf("%s failed: %v", desc, err)
		}
	}
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLIMu.Unlock()
	s.maybeBroadcastExternalCLIState(st)
}

type extResolvedCandidate struct {
	Valid          bool
	ExecutablePath string
	RealPath       string
	Source         string
	Version        Semver
	VersionRaw     string
	NPMPackage     string
	HomebrewKind   string
	HomebrewName   string
	HomebrewBin    string
	MiseBin        string
	MiseTool       string
	UpdateCommand  string
	UpdateBin      string
	UpdateArgs     []string
	UpdateEnv      []string
	ErrorKind      string
	ErrorDetail    string
}

func (s *Service) resolveExternalCLICandidate(
	ctx context.Context,
	drv string,
	cfg CodexBinaryConfig,
	baseEnv []string,
	mergedPath string,
) extResolvedCandidate {
	spec, ok := externalCLISpecFor(drv)
	if !ok {
		return extResolvedCandidate{}
	}
	if cfg.Mode == BinaryModeCustom {
		trimmed := strings.TrimSpace(cfg.CustomBinaryPath)
		if trimmed == "" {
			return extResolvedCandidate{
				ErrorKind:   "custom_path_invalid",
				ErrorDetail: "No custom executable path is configured.",
			}
		}
		expanded := expandUserPath(trimmed)
		absPath, err := filepath.Abs(expanded)
		if err != nil || !isExecutableRegularFile(absPath) {
			return extResolvedCandidate{
				ExecutablePath: expanded,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    fmt.Sprintf("Custom executable not found or not executable: %s", trimmed),
			}
		}
		realPath := absPath
		if r, rErr := filepath.EvalSymlinks(absPath); rErr == nil {
			realPath = filepath.Clean(r)
		}
		runEnv := prependPackageEnvDirs(baseEnv, absPath, realPath)
		sv, probeOK := s.probeExternalCLIVersionCached(ctx, absPath, realPath, runEnv)
		if !probeOK || !sv.Known {
			return extResolvedCandidate{
				ExecutablePath: absPath,
				RealPath:       realPath,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid version: %s", trimmed),
			}
		}
		cand := s.populateExternalCLIOwnership(spec, absPath, realPath, sv, baseEnv, mergedPath)
		cand.Source = BinarySourceCustom
		return cand
	}

	exeNames := binaryCandidateNames(spec.ExeName)
	for _, dir := range splitPathList(mergedPath) {
		for _, exeName := range exeNames {
			candPath := filepath.Join(dir, exeName)
			if !isExecutableRegularFile(candPath) {
				continue
			}
			absCand, err := filepath.Abs(candPath)
			if err != nil {
				continue
			}
			absCand = filepath.Clean(absCand)
			realCand := absCand
			if r, rErr := filepath.EvalSymlinks(absCand); rErr == nil {
				realCand = filepath.Clean(r)
			}
			runEnv := prependPackageEnvDirs(baseEnv, absCand, realCand)
			sv, probeOK := s.probeExternalCLIVersionCached(ctx, absCand, realCand, runEnv)
			if !probeOK || !sv.Known {
				continue
			}
			return s.populateExternalCLIOwnership(spec, absCand, realCand, sv, baseEnv, mergedPath)
		}
	}
	return extResolvedCandidate{}
}

func (s *Service) populateExternalCLIOwnership(
	spec externalCLISpec,
	absPath, realPath string,
	sv Semver,
	baseEnv []string,
	mergedPath string,
) extResolvedCandidate {
	npmPkg := spec.DefaultPkg
	miseUpgradeAllowed := true
	if spec.Driver == EngineOpenCode && sv.Known && !sv.AtLeast(2, 0, 0) {
		npmPkg = "opencode-ai"
		miseUpgradeAllowed = false
	}

	cand := extResolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       realPath,
		Source:         BinarySourceSystem,
		Version:        sv,
		VersionRaw:     sv.Raw,
		NPMPackage:     npmPkg,
	}

	normResolved := filepath.ToSlash(strings.ToLower(absPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
	slashReal := filepath.ToSlash(realPath)

	// 1. mise ownership (including custom MISE_DATA_DIR / MISE_INSTALLS_DIR roots)
	isMiseShim := strings.TrimSuffix(filepath.Base(normReal), ".exe") == "mise"
	customMiseMatch := false
	for _, envKey := range []string{"MISE_DATA_DIR", "MISE_INSTALLS_DIR"} {
		if root := strings.TrimSpace(os.Getenv(envKey)); root != "" {
			normRoot := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(root)), "/")) + "/"
			if strings.HasPrefix(normReal, normRoot) || strings.HasPrefix(normResolved, normRoot) {
				customMiseMatch = true
				break
			}
		}
	}
	looksMise := isMiseShim || customMiseMatch ||
		(strings.Contains(normReal, "/mise/installs/") && !strings.Contains(normReal, "/mise/installs/node/")) ||
		strings.Contains(normResolved, "/mise/shims/") ||
		strings.Contains(normResolved, "/mise/command-wrappers/")
	if looksMise {
		cand.Source = BinarySourceMise
		if miseUpgradeAllowed && spec.MiseTool != "" {
			miseBin := findCommandNearOrPath("", "mise", mergedPath)
			cand.MiseBin = miseBin
			cand.MiseTool = spec.MiseTool
			cand.UpdateBin = miseBin
			cand.UpdateArgs = []string{"upgrade", spec.MiseTool}
			cand.UpdateCommand = "mise upgrade " + spec.MiseTool
		}
		return cand
	}

	// 2. Read-only Nix store -> manual only
	if strings.HasPrefix(normResolved, "/nix/store/") || strings.HasPrefix(normReal, "/nix/store/") {
		return cand
	}

	// 2b. Windows WinGet & Chocolatey ownership for Claude Code (matching T3 Code maintenanceResolver).
	if spec.Driver == EngineClaude {
		if strings.Contains(normReal, "/winget/packages/anthropic.claudecode") ||
			strings.Contains(normResolved, "/winget/links/claude") ||
			strings.Contains(normReal, "anthropic.claudecode_microsoft.winget") {
			wingetBin := findCommandNearOrPath("", "winget", mergedPath)
			cand.Source = BinarySourceNative
			cand.UpdateBin = wingetBin
			cand.UpdateArgs = []string{"upgrade", "--id", "Anthropic.ClaudeCode", "-e"}
			cand.UpdateCommand = "winget upgrade --id Anthropic.ClaudeCode -e"
			return cand
		}
		if strings.Contains(normResolved, "/chocolatey/bin/claude") || strings.Contains(normReal, "/chocolatey/lib/claude") {
			chocoBin := findCommandNearOrPath("", "choco", mergedPath)
			cand.Source = BinarySourceNative
			cand.UpdateBin = chocoBin
			cand.UpdateArgs = []string{"upgrade", "claude-code", "-y"}
			cand.UpdateCommand = "choco upgrade claude-code -y"
			return cand
		}
	}

	// 3. Official native installer paths for Claude Code and OpenCode (checked before node_modules fallback,
	//    but yielding to proven npm global installs)
	npmPrefix := detectExactNPMGlobalPrefix(realPath, npmPkg)
	if npmPrefix == "" {
		switch spec.Driver {
		case EngineClaude:
			// Match T3 Code ClaudeMaintenance.ts: only classify as official native installer when the
			// real target lives in Claude's native directories (never misclassify ~/.local/bin/claude
			// symlinks pointing to Homebrew/nvm/etc. or custom wrapper scripts).
			if strings.HasSuffix(normResolved, "/.local/bin/claude.exe") ||
				strings.Contains(normReal, "/.local/share/claude/") ||
				strings.Contains(normReal, "/claude/versions/") {
				cand.Source = BinarySourceNative
				cand.UpdateBin = absPath
				cand.UpdateArgs = []string{"update"}
				cand.UpdateCommand = "claude update"
				return cand
			}
		case EngineOpenCode:
			if strings.HasSuffix(normResolved, "/.opencode/bin/opencode") ||
				strings.HasSuffix(normResolved, "/.opencode/bin/opencode.exe") ||
				strings.HasSuffix(normReal, "/.opencode/bin/opencode") ||
				strings.HasSuffix(normReal, "/.opencode/bin/opencode.exe") {
				cand.Source = BinarySourceNative
				cand.UpdateBin = absPath
				cand.UpdateArgs = []string{"upgrade", "--method", "curl"}
				cand.UpdateCommand = "opencode upgrade --method curl"
				if home := extractOpenCodeNativeHome(realPath, absPath); home != "" {
					cand.UpdateEnv = replaceOrSetEnv(baseEnv, "HOME", home)
				}
				return cand
			}
		case EngineCursor:
			if strings.HasSuffix(normResolved, "/.local/bin/cursor-agent") ||
				strings.HasSuffix(normResolved, "/.local/bin/cursor-agent.exe") ||
				strings.Contains(normReal, "/.local/share/cursor-agent/") ||
				strings.Contains(normReal, "/cursor-agent/") {
				cand.Source = BinarySourceNative
				cand.UpdateBin = absPath
				cand.UpdateArgs = []string{"update"}
				cand.UpdateCommand = "cursor-agent update"
				return cand
			}
		case EngineKimi:
			if strings.Contains(normReal, "/uv/tools/kimi-cli/") || strings.HasSuffix(normResolved, "/.local/bin/kimi") {
				cand.Source = BinarySourceNative
				if uvBin := findCommandNearOrPath("", "uv", mergedPath); uvBin != "" {
					cand.UpdateBin = uvBin
					cand.UpdateArgs = []string{"tool", "upgrade", "kimi-cli"}
					cand.UpdateCommand = "uv tool upgrade kimi-cli"
				}
				return cand
			}
		}
	}

	// 4. Grok special handling: Homebrew cask or Grok's own `grok update`
	if spec.Driver == EngineGrok {
		if matches := homebrewKegRegex.FindStringSubmatch(slashReal); len(matches) == 4 && strings.EqualFold(matches[2], "caskroom") {
			prefix, pkgName := matches[1], matches[3]
			brewBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "brew"), "brew", mergedPath)
			cand.Source = BinarySourceHomebrew
			cand.HomebrewKind = "cask"
			cand.HomebrewName = pkgName
			cand.HomebrewBin = brewBin
			cand.UpdateBin = brewBin
			cand.UpdateArgs = []string{"upgrade", "--cask", pkgName}
			cand.UpdateCommand = "brew upgrade --cask " + pkgName
			return cand
		}
		if npmPrefix != "" {
			cand.Source = BinarySourceNpm
		} else {
			cand.Source = BinarySourceNative
		}
		cand.UpdateBin = absPath
		cand.UpdateArgs = []string{"update"}
		cand.UpdateCommand = "grok update"
		grokEnv := removeEnvKey(baseEnv, "npm_config_user_agent")
		grokEnv = replaceOrSetEnv(grokEnv, "npm_config_allow_scripts", npmPkg)
		if grokHome := detectGrokScriptHome(realPath); grokHome != "" {
			grokEnv = replaceOrSetEnv(grokEnv, "GROK_HOME", grokHome)
		}
		cand.UpdateEnv = grokEnv
		return cand
	}

	// 5. Vite+ global
	if strings.Contains(normResolved, "/.vite-plus/bin/") || strings.Contains(normResolved, "/.local/share/vite-plus/bin/") {
		vpBin := findCommandNearOrPath("", "vp", mergedPath)
		cand.Source = BinarySourceVitePlus
		cand.UpdateBin = vpBin
		cand.UpdateArgs = []string{"i", "-g", npmPkg}
		cand.UpdateCommand = "vp i -g " + npmPkg
		return cand
	}

	// 6. Bun global
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		bunBin := findCommandNearOrPath("", "bun", mergedPath)
		cand.Source = BinarySourceBun
		cand.UpdateBin = bunBin
		cand.UpdateArgs = []string{"i", "-g", npmPkg + "@latest"}
		cand.UpdateCommand = "bun i -g " + npmPkg + "@latest"
		return cand
	}

	// 7. pnpm global
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		pnpmBin := findCommandNearOrPath("", "pnpm", mergedPath)
		cand.Source = BinarySourcePnpm
		cand.UpdateBin = pnpmBin
		cand.UpdateArgs = []string{"add", "-g", npmPkg + "@latest"}
		cand.UpdateCommand = "pnpm add -g " + npmPkg + "@latest"
		return cand
	}

	// 8. Yarn global
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		yarnBin := findCommandNearOrPath("", "yarn", mergedPath)
		cand.Source = BinarySourceYarn
		cand.UpdateBin = yarnBin
		cand.UpdateArgs = []string{"global", "add", npmPkg + "@latest"}
		cand.UpdateCommand = "yarn global add " + npmPkg + "@latest"
		return cand
	}

	// 9. Volta shim
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", mergedPath)
		cand.Source = BinarySourceVolta
		cand.UpdateBin = voltaBin
		cand.UpdateArgs = []string{"install", npmPkg + "@latest"}
		cand.UpdateCommand = "volta install " + npmPkg + "@latest"
		return cand
	}

	// 10. npm global (`<prefix>/lib/node_modules/<pkg>/...`)
	if npmPrefix != "" {
		npmBin := findCommandNearOrPath(filepath.Join(npmPrefix, "bin", "npm"), "npm", mergedPath)
		cand.Source = BinarySourceNpm
		cand.UpdateBin = npmBin
		cand.UpdateArgs = []string{"install", "-g", "--prefix", npmPrefix, "--allow-scripts=" + npmPkg, npmPkg + "@latest"}
		cand.UpdateCommand = "npm install -g " + npmPkg + "@latest"
		return cand
	}

	// 11. Homebrew formula or cask
	if matches := homebrewKegRegex.FindStringSubmatch(slashReal); len(matches) == 4 {
		prefix, kind, pkgName := matches[1], strings.ToLower(matches[2]), matches[3]
		brewBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "brew"), "brew", mergedPath)
		cand.Source = BinarySourceHomebrew
		cand.HomebrewBin = brewBin
		cand.HomebrewName = pkgName
		if kind == "caskroom" {
			cand.HomebrewKind = "cask"
			cand.UpdateArgs = []string{"upgrade", "--cask", pkgName}
		} else {
			cand.HomebrewKind = "formula"
			cand.UpdateArgs = []string{"upgrade", pkgName}
		}
		cand.UpdateBin = brewBin
		cand.UpdateCommand = "brew " + strings.Join(cand.UpdateArgs, " ")
		return cand
	}

	// 12. Standalone Pi binary supports `pi update --self` outside foreign node_modules
	if spec.Driver == EnginePi && !strings.Contains(normReal, "/node_modules/") && !strings.Contains(normResolved, "/node_modules/") {
		cand.Source = BinarySourceNative
		cand.UpdateBin = absPath
		cand.UpdateArgs = []string{"update", "--self"}
		cand.UpdateCommand = "pi update --self"
		return cand
	}

	return cand
}

func detectExactNPMGlobalPrefix(realPath, packageName string) string {
	if packageName == "" {
		return ""
	}
	slashReal := filepath.ToSlash(realPath)
	normReal := strings.ToLower(slashReal)
	pkgLower := strings.ToLower(packageName)
	for _, infix := range []string{"/lib/node_modules/", "/node_modules/"} {
		seg := infix + pkgLower + "/"
		idx := strings.LastIndex(normReal, seg)
		if idx < 0 {
			continue
		}
		before := normReal[:idx]
		if strings.Contains(before, "/node_modules/") {
			continue
		}
		if strings.Contains(before, "/mise/installs/") && !strings.Contains(before, "/mise/installs/node/") {
			continue
		}
		if idx == 0 {
			return "/"
		}
		return slashReal[:idx]
	}
	return ""
}

func extractOpenCodeNativeHome(paths ...string) string {
	for _, p := range paths {
		slashed := filepath.ToSlash(p)
		lower := strings.ToLower(slashed)
		for _, suffix := range []string{"/.opencode/bin/opencode", "/.opencode/bin/opencode.exe"} {
			if strings.HasSuffix(lower, suffix) {
				idx := len(slashed) - len(suffix)
				if idx == 0 {
					return "/"
				}
				return slashed[:idx]
			}
		}
	}
	return ""
}

func detectGrokScriptHome(realPath string) string {
	dir := filepath.Dir(realPath)
	dirName := strings.ToLower(filepath.Base(dir))
	base := strings.ToLower(filepath.Base(realPath))
	home := filepath.Dir(dir)
	if dirName == "downloads" && strings.HasPrefix(base, "grok-") {
		return home
	}
	if dirName == "bin" && (base == "grok" || base == "grok.exe") {
		if info, err := os.Stat(filepath.Join(home, "downloads")); err == nil && info.IsDir() {
			return home
		}
	}
	return ""
}

func removeEnvKey(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}

func (s *Service) resolveExternalCLIInstallCommand(drv string, baseEnv []string, mergedPath string) (binPath string, args []string, desc string, runEnv []string, ok bool) {
	if custom, exists := s.extInstallCmds[drv]; exists && len(custom) > 0 {
		return custom[0], custom[1:], strings.Join(custom, " "), baseEnv, true
	}

	npmBin, npmErr := findBinaryInPath(mergedPath, "npm")
	bunBin, bunErr := findBinaryInPath(mergedPath, "bun")
	pnpmBin, pnpmErr := findBinaryInPath(mergedPath, "pnpm")
	pkgInstall := func(pkg string, allowScripts bool) (string, []string, string, []string, bool) {
		if npmErr == nil {
			if runtime.GOOS == "windows" {
				// Fresh Node/npm installs on Windows leave %APPDATA%\npm absent,
				// causing `npm install -g` to fail with ENOENT on lstat.
				if appData := envLookup(baseEnv, "APPDATA"); appData != "" {
					_ = os.MkdirAll(filepath.Join(appData, "npm"), 0o755)
				}
			}
			a := []string{"install", "-g"}
			if allowScripts {
				a = append(a, "--allow-scripts="+pkg)
			}
			a = append(a, pkg+"@latest")
			return npmBin, a, "npm install -g " + pkg + "@latest", baseEnv, true
		}
		if bunErr == nil {
			return bunBin, []string{"i", "-g", pkg + "@latest"}, "bun i -g " + pkg + "@latest", baseEnv, true
		}
		if pnpmErr == nil {
			return pnpmBin, []string{"add", "-g", pkg + "@latest"}, "pnpm add -g " + pkg + "@latest", baseEnv, true
		}
		return "", nil, "Install Node.js (npm, pnpm, or bun) first to install " + pkg + ".", nil, false
	}

	switch drv {
	case EngineClaude:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://claude.ai/install.sh | bash"}, "curl -fsSL https://claude.ai/install.sh | bash", baseEnv, true
			}
		}
		return pkgInstall("@anthropic-ai/claude-code", true)

	case EngineOpenCode:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://opencode.ai/install | bash -s -- --no-modify-path"}, "curl -fsSL https://opencode.ai/install | bash", baseEnv, true
			}
		}
		return pkgInstall("opencode-ai", false)

	case EngineGrok:
		return pkgInstall("@xai-official/grok", true)

	case EnginePi:
		return pkgInstall("@earendil-works/pi-coding-agent", false)

	case EngineCursor:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://cursor.com/install | bash"}, "curl -fsSL https://cursor.com/install | bash", baseEnv, true
			}
		}
		return "", nil, "Install Cursor CLI via https://cursor.com/cli.", nil, false

	case EngineKimi:
		if uvBin, uvErr := findBinaryInPath(mergedPath, "uv"); uvErr == nil {
			return uvBin, []string{"tool", "install", "--python", "3.13", "kimi-cli"}, "uv tool install --python 3.13 kimi-cli", baseEnv, true
		}
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -LsSf https://code.kimi.com/install.sh | bash"}, "curl -LsSf https://code.kimi.com/install.sh | bash", baseEnv, true
			}
		}
		return "", nil, "Install uv or curl first to install kimi-cli.", nil, false

	default:
		return "", nil, "Unsupported CLI driver.", nil, false
	}
}

func (s *Service) lookupExternalCLILatestVersion(
	ctx context.Context,
	drv string,
	cand extResolvedCandidate,
	baseEnv []string,
	mergedPath string,
) (string, error) {
	_ = mergedPath
	spec, ok := externalCLISpecFor(drv)
	if !ok {
		return "", errors.New("unsupported driver")
	}

	// 1. Homebrew install: trust brew's formula/cask version
	if cand.Valid && cand.Source == BinarySourceHomebrew && cand.HomebrewBin != "" && cand.HomebrewName != "" {
		ver, err := s.queryHomebrewLatestVersion(ctx, cand.HomebrewBin, cand.HomebrewName, cand.HomebrewKind == "cask", baseEnv)
		if err == nil && ver != "" {
			return ver, nil
		}
	}

	// 2. mise install: query `mise latest <tool>`
	if cand.Valid && cand.Source == BinarySourceMise && cand.MiseBin != "" && cand.MiseTool != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		cmd := exec.CommandContext(probeCtx, cand.MiseBin, "latest", cand.MiseTool)
		hideCmdWindow(cmd)
		cmd.Env = baseEnv
		cmd.Stdin = nil
		out, err := cmd.Output()
		cancel()
		if err == nil {
			if sv := ParseCodexServerVersion("", strings.TrimSpace(string(out))); sv.Known {
				return sv.Raw, nil
			}
		}
	}

	// 3. Claude Code native install: query official Claude Code release channel (`latest` or `stable`)
	if drv == EngineClaude && (!cand.Valid || cand.Source == BinarySourceNative) {
		ch := readClaudeAutoUpdatesChannel(baseEnv)
		if ver, err := s.fetchClaudeNativeLatestVersion(ctx, ch); err == nil && ver != "" {
			return ver, nil
		} else if cand.Source == BinarySourceNative && err != nil {
			return "", err
		}
	}

	// 4. npm package registry lookup (`@anthropic-ai/claude-code`, `@opencode/cli` / `opencode-ai`, `@xai-official/grok`, `@earendil-works/pi-coding-agent`)
	pkg := cand.NPMPackage
	if pkg == "" {
		pkg = spec.DefaultPkg
	}
	if pkg == "" {
		return "", nil
	}
	ver, err := s.fetchNPMPackageLatestVersion(ctx, pkg)
	if err != nil && drv == EngineOpenCode && pkg == "@opencode/cli" {
		if fbVer, fbErr := s.fetchNPMPackageLatestVersion(ctx, "opencode-ai"); fbErr == nil && fbVer != "" {
			return fbVer, nil
		}
	}
	return ver, err
}

func readClaudeAutoUpdatesChannel(baseEnv []string) string {
	lookupEnv := func(key string) string {
		for i := len(baseEnv) - 1; i >= 0; i-- {
			if k, v, ok := strings.Cut(baseEnv[i], "="); ok && envKeyEquals(k, key) {
				return strings.TrimSpace(v)
			}
		}
		return strings.TrimSpace(os.Getenv(key))
	}
	home := lookupEnv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	claudeDir := lookupEnv("CLAUDE_CONFIG_DIR")
	if claudeDir == "" && home != "" {
		claudeDir = filepath.Join(home, ".claude")
	}
	var managedDirs []string
	switch runtime.GOOS {
	case "darwin":
		managedDirs = []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		pd := lookupEnv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		pf := lookupEnv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		managedDirs = []string{filepath.Join(pd, "ClaudeCode"), filepath.Join(pf, "ClaudeCode")}
	default:
		managedDirs = []string{"/etc/claude-code"}
	}

	var paths []string
	if claudeDir != "" {
		paths = append(paths, filepath.Join(claudeDir, "settings.json"))
	}
	for _, managedDir := range managedDirs {
		paths = append(paths, filepath.Join(managedDir, "managed-settings.json"))
		if entries, err := os.ReadDir(filepath.Join(managedDir, "managed-settings.d")); err == nil {
			var names []string
			for _, e := range entries {
				name := e.Name()
				if !e.IsDir() && strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".") {
					names = append(names, name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				paths = append(paths, filepath.Join(managedDir, "managed-settings.d", name))
			}
		}
	}

	channel := "latest"
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			AutoUpdatesChannel string `json:"autoUpdatesChannel"`
		}
		if unmarshalLenientJSON(data, &doc) == nil {
			switch strings.ToLower(strings.TrimSpace(doc.AutoUpdatesChannel)) {
			case "stable":
				channel = "stable"
			case "latest":
				channel = "latest"
			}
		}
	}
	return channel
}

func (s *Service) fetchClaudeNativeLatestVersion(ctx context.Context, channel string) (string, error) {
	if channel != "stable" {
		channel = "latest"
	}
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	endpoint := s.effectiveClaudeReleasesURL() + "/" + channel
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Claude release feed returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	ver := strings.TrimSpace(string(body))
	if !strictPlainSemverRegex.MatchString(ver) {
		return "", fmt.Errorf("unexpected Claude release version %q", ver)
	}
	return ver, nil
}

func (s *Service) fetchNPMPackageLatestVersion(ctx context.Context, pkgName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	escaped := strings.ReplaceAll(url.PathEscape(pkgName), "%40", "@")
	endpoint := s.effectiveNPMRegistryURL() + "/" + escaped + "/latest"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json, application/json")
	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("npm registry returned HTTP %d for %s", resp.StatusCode, pkgName)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	sv := ParseCodexServerVersion("", strings.TrimSpace(doc.Version))
	if !sv.Known {
		return "", fmt.Errorf("npm registry did not return a valid version for %s", pkgName)
	}
	return sv.Raw, nil
}

func (s *Service) probeExternalCLIVersionCached(ctx context.Context, execPath, realPath string, env []string) (Semver, bool) {
	fpKey, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok {
		return Semver{}, false
	}

	s.extCLIProbeMu.Lock()
	cached, hit := s.extCLIProbeCache[fpKey]
	s.extCLIProbeMu.Unlock()
	if hit {
		sv := ParseCodexServerVersion("", cached.VersionRaw)
		if sv.Known {
			return sv, true
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	timeout := externalCLIProbeTimeout
	if runtime.GOOS == "windows" && timeout < 15*time.Second {
		timeout = 15 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	cmd := exec.CommandContext(probeCtx, execPath, "--version")
	hideCmdWindow(cmd)
	cmd.Stdin = nil
	if len(env) > 0 {
		cmd.Env = replaceOrSetEnv(env, "MISE_OFFLINE", "1")
	} else {
		cmd.Env = replaceOrSetEnv(os.Environ(), "MISE_OFFLINE", "1")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	cancel()
	if runErr != nil {
		return Semver{}, false
	}
	sv := ParseCodexServerVersion("", out.String())
	if !sv.Known {
		return Semver{}, false
	}

	s.extCLIProbeMu.Lock()
	if len(s.extCLIProbeCache) >= externalCLIMaxPersistedKeys {
		clear(s.extCLIProbeCache)
	}
	s.extCLIProbeCache[fpKey] = persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: sv.Raw,
	}
	s.extCLIProbeMu.Unlock()
	return sv, true
}

func (s *Service) invalidateAllExtCLIProbeCache() {
	s.extCLIProbeMu.Lock()
	clear(s.extCLIProbeCache)
	s.extCLIProbeMu.Unlock()
}

func (s *Service) buildExternalCLIStateLocked(ctx context.Context, drv string, baseEnv []string, mergedPath string) CodexBinaryState {
	rt := s.extCLIRuntimes[drv]
	if rt == nil {
		return CodexBinaryState{Driver: drv, Phase: BinaryPhaseIdle}
	}
	cfg := rt.Config
	cfg.UpdatePolicy = s.extCLIUpdatePolicy
	cfg.CheckIntervalHours = s.extCLICheckIntervalHrs

	cand := s.resolveExternalCLICandidate(ctx, drv, cfg, baseEnv, mergedPath)
	_, _, _, _, canInstall := s.resolveExternalCLIInstallCommand(drv, baseEnv, mergedPath)
	removePlan := removalPlanForExternalCLI(drv, cand, baseEnv, mergedPath)

	latestVer := rt.CachedLatest
	updateAvail := false
	if latestVer != "" && cand.Valid && cand.VersionRaw != "" {
		updateAvail = compareSemverStrings(cand.VersionRaw, latestVer) < 0
	}
	canUpdate := cand.Valid && updateAvail && cand.UpdateBin != "" && len(cand.UpdateArgs) > 0

	phase := rt.Phase
	if phase == "" {
		phase = BinaryPhaseIdle
	}

	errKind := rt.ErrorKind
	errDetail := rt.ErrorDetail
	if !cand.Valid && cand.ErrorKind != "" && errKind == "" && !isBinaryPhaseActive(phase) {
		errKind = cand.ErrorKind
		errDetail = cand.ErrorDetail
	}

	compat := "unavailable"
	authStatus := ""
	if cand.Valid {
		compat = "supported"
		if drv != EngineClaude {
			authStatus = detectExternalCLIAuthStatus(drv, baseEnv)
		}
	}

	return CodexBinaryState{
		Driver:             drv,
		Config:             cfg,
		Installed:          cand.Valid,
		ExecutablePath:     cand.ExecutablePath,
		RealExecutablePath: cand.RealPath,
		Source:             cand.Source,
		InstalledVersion:   cand.VersionRaw,
		AuthStatus:         authStatus,
		Compatibility:      compat,
		LatestVersion:      latestVer,
		UpdateAvailable:    updateAvail,
		UpdateCommand:      cand.UpdateCommand,
		CanInstallManaged:  canInstall && cfg.Mode != BinaryModeCustom,
		CanUpdate:          canUpdate,
		CanRemoveManaged:   false,
		CanRemove:          removePlan.valid() && cfg.Mode != BinaryModeCustom,
		RemoveCommand:      removePlan.Command,
		RemoveBin:          removePlan.Bin,
		RemoveArgs:         removePlan.Args,
		RemoveEnv:          removePlan.Env,
		RemovePaths:        removePlan.Paths,
		ActiveSessionCount: s.activeTurnCountForEngine(drv),
		Phase:              phase,
		OperationID:        rt.OperationID,
		TargetVersion:      rt.TargetVersion,
		ProgressLine:       rt.ProgressLine,
		ErrorKind:          errKind,
		ErrorDetail:        errDetail,
		LastCheckedAt:      rt.LastCheckedAt,
	}
}

func (s *Service) maybeBroadcastExternalCLIState(st CodexBinaryState) {
	if s.onExtCLIStateChanged == nil || st.Driver == "" {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)
	s.extCLIMu.Lock()
	if s.extCLILastBroadcast[st.Driver] == encoded {
		s.extCLIMu.Unlock()
		return
	}
	s.extCLILastBroadcast[st.Driver] = encoded
	cb := s.onExtCLIStateChanged
	s.extCLIMu.Unlock()
	cb(st)
	if st.Driver == EngineClaude && (st.Phase == "" || st.Phase == BinaryPhaseIdle) {
		s.claudeMu.Lock()
		changed := s.claudeCachedProbe == nil || s.claudeCachedProbe.Installed != st.Installed || strings.TrimSpace(s.claudeCachedProbe.BinaryPath) != strings.TrimSpace(st.ExecutablePath)
		s.claudeMu.Unlock()
		if changed {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), claudeProbeTimeout)
				defer cancel()
				_, _ = s.RefreshClaudeStatus(ctx, true)
			}()
		}
	}
}
