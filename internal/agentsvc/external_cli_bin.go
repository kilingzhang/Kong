//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"os"
	"regexp"
	"runtime"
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
	Config        agentproto.ProviderBinaryConfig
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
	Config              agentproto.ProviderBinaryConfig `json:"config"`
	CachedLatestVersion string                          `json:"cached_latest_version,omitempty"`
	LastCheckedAt       int64                           `json:"last_checked_at,omitempty"`
}

type persistedExternalCLIsDoc struct {
	UpdatePolicy       string                            `json:"update_policy,omitempty"`
	CheckIntervalHours float64                           `json:"check_interval_hours,omitempty"`
	Runtimes           map[string]persistedExtCLIRuntime `json:"runtimes,omitempty"`
	ProbeCache         map[string]binmgr.ProbeRecord     `json:"probe_cache,omitempty"`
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
	case agentproto.EngineClaude:
		return externalCLISpec{
			Driver:       agentproto.EngineClaude,
			ExeName:      "claude" + exeSuffix,
			MiseTool:     "claude",
			DefaultPkg:   "@anthropic-ai/claude-code",
			NativeUpdate: []string{"update"},
		}, true
	case agentproto.EngineOpenCode:
		return externalCLISpec{
			Driver:       agentproto.EngineOpenCode,
			ExeName:      "opencode" + exeSuffix,
			MiseTool:     "opencode",
			DefaultPkg:   "@opencode/cli",
			NativeUpdate: []string{"upgrade", "--method", "curl"},
		}, true
	case agentproto.EngineGrok:
		return externalCLISpec{
			Driver:       agentproto.EngineGrok,
			ExeName:      "grok" + exeSuffix,
			MiseTool:     "grok",
			DefaultPkg:   "@xai-official/grok",
			NativeUpdate: []string{"update"},
		}, true
	case agentproto.EnginePi:
		return externalCLISpec{
			Driver:       agentproto.EnginePi,
			ExeName:      "pi" + exeSuffix,
			MiseTool:     "pi",
			DefaultPkg:   "@earendil-works/pi-coding-agent",
			NativeUpdate: []string{"update", "--self"},
		}, true
	case agentproto.EngineCursor:
		return externalCLISpec{
			Driver:       agentproto.EngineCursor,
			ExeName:      "cursor-agent" + exeSuffix,
			MiseTool:     "",
			DefaultPkg:   "",
			NativeUpdate: []string{"update"},
		}, true
	case agentproto.EngineKimi:
		return externalCLISpec{
			Driver:       agentproto.EngineKimi,
			ExeName:      "kimi" + exeSuffix,
			MiseTool:     "",
			DefaultPkg:   "",
			NativeUpdate: []string{"upgrade"},
		}, true
	default:
		return externalCLISpec{}, false
	}
}

const externalCLIsConfigKey = "external_clis"

func (s *Service) initExternalCLIManager() {
	s.extCLI.mu.Lock()
	s.extCLI.updatePolicy = agentproto.BinaryUpdatePolicyCheck
	s.extCLI.checkIntervalHrs = agentproto.DefaultBinaryCheckIntervalHours
	for _, drv := range agentproto.ExternalCLIDrivers {
		s.extCLI.runtimes[drv] = &extCLIRuntimeEntry{
			Config: normalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeAuto}),
			Phase:  agentproto.BinaryPhaseIdle,
		}
	}

	var loadedProbes map[string]binmgr.ProbeRecord
	var doc persistedExternalCLIsDoc
	if s.readConfigJSON(externalCLIsConfigKey, &doc) {
		normShared := normalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{
			UpdatePolicy:       doc.UpdatePolicy,
			CheckIntervalHours: doc.CheckIntervalHours,
		})
		s.extCLI.updatePolicy = normShared.UpdatePolicy
		s.extCLI.checkIntervalHrs = normShared.CheckIntervalHours
		for _, drv := range agentproto.ExternalCLIDrivers {
			if saved, ok := doc.Runtimes[drv]; ok {
				cfg := normalizeProviderBinaryConfig(saved.Config)
				if cfg.Mode == agentproto.BinaryModeManaged {
					cfg.Mode = agentproto.BinaryModeAuto
				}
				cfg.UpdatePolicy = s.extCLI.updatePolicy
				cfg.CheckIntervalHours = s.extCLI.checkIntervalHrs
				s.extCLI.runtimes[drv] = &extCLIRuntimeEntry{
					Config:        cfg,
					CachedLatest:  strings.TrimSpace(saved.CachedLatestVersion),
					LastCheckedAt: saved.LastCheckedAt,
					Phase:         agentproto.BinaryPhaseIdle,
				}
			}
		}
		loadedProbes = doc.ProbeCache
	}
	s.extCLI.mu.Unlock()

	s.extCLI.probes.Import(loadedProbes)

	s.extCLI.mu.Lock()
	s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleBoot)
	s.extCLI.mu.Unlock()
}

func (s *Service) closeExternalCLIManager() {
	s.extCLI.mu.Lock()
	timer := s.extCLI.autoTimer
	s.extCLI.autoTimer = nil
	var cancels []context.CancelFunc
	for _, rt := range s.extCLI.runtimes {
		if rt.OpCancel != nil {
			cancels = append(cancels, rt.OpCancel)
			rt.OpCancel = nil
		}
	}
	s.extCLI.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	for _, fn := range cancels {
		fn()
	}
}

func (s *Service) effectiveNPMRegistryURL() string {
	if s.extCLI.npmRegistryURL != "" {
		return strings.TrimRight(s.extCLI.npmRegistryURL, "/")
	}
	if env := strings.TrimSpace(os.Getenv("KONG_NPM_REGISTRY_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultNPMRegistryURL
}

func (s *Service) effectiveClaudeReleasesURL() string {
	if s.extCLI.claudeReleasesURL != "" {
		return strings.TrimRight(s.extCLI.claudeReleasesURL, "/")
	}
	if env := strings.TrimSpace(os.Getenv("KONG_CLAUDE_RELEASES_URL")); env != "" {
		return strings.TrimRight(env, "/")
	}
	return defaultClaudeReleasesURL
}

func (s *Service) saveExternalCLIConfigLocked() error {
	probes := s.extCLI.probes.Export()
	runtimes := make(map[string]persistedExtCLIRuntime, len(s.extCLI.runtimes))
	for drv, rt := range s.extCLI.runtimes {
		runtimes[drv] = persistedExtCLIRuntime{
			Config:              rt.Config,
			CachedLatestVersion: rt.CachedLatest,
			LastCheckedAt:       rt.LastCheckedAt,
		}
	}
	doc := persistedExternalCLIsDoc{
		UpdatePolicy:       s.extCLI.updatePolicy,
		CheckIntervalHours: s.extCLI.checkIntervalHrs,
		Runtimes:           runtimes,
		ProbeCache:         probes,
	}
	return s.writeConfigJSON(externalCLIsConfigKey, doc)
}

func (s *Service) customExternalFeedOverrideLocked() string {
	if s.extCLI.npmRegistryURL != "" || s.extCLI.claudeReleasesURL != "" {
		return "custom"
	}
	if os.Getenv("KONG_NPM_REGISTRY_URL") != "" || os.Getenv("KONG_CLAUDE_RELEASES_URL") != "" {
		return "custom"
	}
	return ""
}

func (s *Service) shouldScheduleExternalCLIAutoCheckLocked() bool {
	sharedCfg := agentproto.ProviderBinaryConfig{
		UpdatePolicy:       s.extCLI.updatePolicy,
		CheckIntervalHours: s.extCLI.checkIntervalHrs,
	}
	return shouldRunBackgroundBinaryChecks(sharedCfg, s.customExternalFeedOverrideLocked())
}

func (s *Service) earliestExternalCLILastCheckedLocked() int64 {
	var latest int64
	for _, drv := range agentproto.ExternalCLIDrivers {
		if rt := s.extCLI.runtimes[drv]; rt != nil && rt.LastCheckedAt > latest {
			latest = rt.LastCheckedAt
		}
	}
	return latest
}

func (s *Service) rescheduleExternalCLIAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.extCLI.autoTimer != nil {
		s.extCLI.autoTimer.Stop()
		s.extCLI.autoTimer = nil
	}
	if s.closed.Load() || !s.shouldScheduleExternalCLIAutoCheckLocked() {
		return
	}
	sharedCfg := agentproto.ProviderBinaryConfig{
		UpdatePolicy:       s.extCLI.updatePolicy,
		CheckIntervalHours: s.extCLI.checkIntervalHrs,
	}
	interval := s.effectiveBinaryCheckInterval(sharedCfg)
	delay := computeBinaryAutoDelay(mode, s.earliestExternalCLILastCheckedLocked(), interval, 12*time.Second, s.envProbes.binaryAutoCheckStartupDelay)
	s.extCLI.autoTimer = time.AfterFunc(delay, s.runScheduledExternalCLIAutoCheck)
}

func (s *Service) runScheduledExternalCLIAutoCheck() {
	s.extCLI.mu.Lock()
	if s.closed.Load() || !s.shouldScheduleExternalCLIAutoCheckLocked() {
		s.extCLI.autoTimer = nil
		s.extCLI.mu.Unlock()
		return
	}
	s.extCLI.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	_ = s.MaybeAutoCheckExternalCLIBinaries(ctx, true)

	s.extCLI.mu.Lock()
	if !s.closed.Load() {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.extCLI.mu.Unlock()
}

// ExternalCLIRuntimesStatus returns the current resolved status of all managed external CLIs without network probes.
func (s *Service) ExternalCLIRuntimesStatus(ctx context.Context) map[string]agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	out := make(map[string]agentproto.ProviderBinaryState, len(agentproto.ExternalCLIDrivers))
	s.extCLI.mu.Lock()
	for _, drv := range agentproto.ExternalCLIDrivers {
		out[drv] = s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	}
	s.extCLI.mu.Unlock()
	return out
}

// ExternalCLIBinaryStatus returns the current resolved status for one external CLI driver.
func (s *Service) ExternalCLIBinaryStatus(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLI.mu.Lock()
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()
	return st, nil
}

// ConfigureExternalCLISharedPolicy updates UpdatePolicy and CheckIntervalHours across all external CLI runtimes.
func (s *Service) ConfigureExternalCLISharedPolicy(ctx context.Context, policy string, intervalHours float64) map[string]agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	norm := normalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{
		UpdatePolicy:       policy,
		CheckIntervalHours: intervalHours,
	})

	s.extCLI.mu.Lock()
	scheduleChanged := s.extCLI.updatePolicy != norm.UpdatePolicy || s.extCLI.checkIntervalHrs != norm.CheckIntervalHours
	promotedToAuto := s.extCLI.updatePolicy != agentproto.BinaryUpdatePolicyAuto && norm.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto
	s.extCLI.updatePolicy = norm.UpdatePolicy
	s.extCLI.checkIntervalHrs = norm.CheckIntervalHours
	for _, rt := range s.extCLI.runtimes {
		rt.Config.UpdatePolicy = norm.UpdatePolicy
		rt.Config.CheckIntervalHours = norm.CheckIntervalHours
		rt.Config.AutoUpdateEngines = norm.AutoUpdateEngines
	}
	_ = s.saveExternalCLIConfigLocked()
	if scheduleChanged {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	s.extCLI.mu.Unlock()

	states := s.ExternalCLIRuntimesStatus(ctx)
	for _, drv := range agentproto.ExternalCLIDrivers {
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
func (s *Service) ConfigureExternalCLIBinary(ctx context.Context, driver string, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeProviderBinaryConfig(cfg)
	if nextCfg.Mode == agentproto.BinaryModeManaged {
		nextCfg.Mode = agentproto.BinaryModeAuto
	}

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	prevMode := rt.Config.Mode
	prevPath := rt.Config.CustomBinaryPath
	scheduleChanged := s.extCLI.updatePolicy != nextCfg.UpdatePolicy || s.extCLI.checkIntervalHrs != nextCfg.CheckIntervalHours
	s.extCLI.updatePolicy = nextCfg.UpdatePolicy
	s.extCLI.checkIntervalHrs = nextCfg.CheckIntervalHours
	rt.Config = nextCfg
	binChanged := prevMode != nextCfg.Mode || prevPath != nextCfg.CustomBinaryPath
	for _, other := range s.extCLI.runtimes {
		other.Config.UpdatePolicy = nextCfg.UpdatePolicy
		other.Config.CheckIntervalHours = nextCfg.CheckIntervalHours
		other.Config.AutoUpdateEngines = nextCfg.AutoUpdateEngines
	}
	if binChanged && rt.Phase == agentproto.BinaryPhaseFailed {
		rt.Phase = agentproto.BinaryPhaseIdle
		rt.ErrorKind = ""
		rt.ErrorDetail = ""
	}
	if err := s.saveExternalCLIConfigLocked(); err != nil {
		baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, err
	}
	if scheduleChanged {
		s.rescheduleExternalCLIAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	if binChanged {
		s.NotifyExternalCLIBinaryChanged(drv)
	}
	s.maybeBroadcastExternalCLIState(st)
	return st, nil
}

// MaybeAutoCheckExternalCLIBinaries runs overdue update checks (and idle updates when policy=="auto")
// ONLY for external CLIs that are currently installed on the host.
func (s *Service) MaybeAutoCheckExternalCLIBinaries(ctx context.Context, force bool) map[string]agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	s.extCLI.mu.Lock()
	policy := s.extCLI.updatePolicy
	interval := s.effectiveBinaryCheckInterval(agentproto.ProviderBinaryConfig{
		UpdatePolicy:       policy,
		CheckIntervalHours: s.extCLI.checkIntervalHrs,
	})
	s.extCLI.mu.Unlock()

	states := s.ExternalCLIRuntimesStatus(ctx)
	if policy == agentproto.BinaryUpdatePolicyManual {
		return states
	}

	for _, drv := range agentproto.ExternalCLIDrivers {
		cur := states[drv]
		if !cur.Installed || isBinaryPhaseActive(cur.Phase) {
			continue
		}
		overdue := force || cur.LastCheckedAt <= 0 || time.Since(time.UnixMilli(cur.LastCheckedAt)) >= interval
		if !overdue {
			if policy == agentproto.BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 {
				if upSt, err := s.StartExternalCLIBinaryUpdate(ctx, drv); err == nil {
					states[drv] = upSt
				}
			}
			continue
		}
		checked, err := s.CheckExternalCLIBinaryUpdates(ctx, drv)
		if err == nil {
			states[drv] = checked
			if policy == agentproto.BinaryUpdatePolicyAuto && checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
				if upSt, uErr := s.StartExternalCLIBinaryUpdate(ctx, drv); uErr == nil {
					states[drv] = upSt
				}
			}
		}
	}
	return states
}

// CheckExternalCLIBinaryUpdates queries the upstream channel or package manager for the newest release of driver.
func (s *Service) CheckExternalCLIBinaryUpdates(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("already_running", "Another CLI operation is already in progress.", nil)
	}
	rt.Phase = agentproto.BinaryPhaseChecking
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	rt.ProgressLine = ""
	checkingSt := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	cfg := rt.Config
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(checkingSt)

	cand := s.resolveExternalCLICandidate(ctx, drv, cfg, baseEnv, mergedPath)
	latest, checkErr := s.lookupExternalCLILatestVersion(ctx, drv, cand, baseEnv, mergedPath)

	s.extCLI.mu.Lock()
	if checkErr != nil {
		rt.Phase = agentproto.BinaryPhaseFailed
		rt.ErrorKind = "check_failed"
		rt.ErrorDetail = checkErr.Error()
	} else {
		rt.Phase = agentproto.BinaryPhaseIdle
		rt.ErrorKind = ""
		rt.ErrorDetail = ""
		if latest != "" {
			rt.CachedLatest = latest
		}
		rt.LastCheckedAt = time.Now().UnixMilli()
		_ = s.saveExternalCLIConfigLocked()
	}
	finalSt := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(finalSt)
	if checkErr != nil {
		return finalSt, newBinaryOpError("check_failed", checkErr.Error(), checkErr)
	}
	return finalSt, nil
}

// StartExternalCLIBinaryInstall runs the official installer or global package manager install for driver.
func (s *Service) StartExternalCLIBinaryInstall(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, nil
	}
	binPath, args, desc, runEnv, ok := s.resolveExternalCLIInstallCommand(drv, baseEnv, mergedPath)
	if !ok {
		rt.Phase = agentproto.BinaryPhaseFailed
		rt.ErrorKind = "install_unavailable"
		rt.ErrorDetail = desc
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		s.maybeBroadcastExternalCLIState(st)
		return st, newBinaryOpError("install_unavailable", desc, nil)
	}

	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), externalCLIUpdateTimeout)
	rt.OpCancel = opCancel
	rt.OperationID = opID
	rt.Phase = agentproto.BinaryPhaseUpdating
	rt.TargetVersion = rt.CachedLatest
	rt.ProgressLine = desc
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	go s.runExternalCLIWorker(opCtx, externalCLIWorkerSpec{
		drv: drv, opID: opID, binPath: binPath, args: args, desc: desc, env: runEnv, requireInstalledAfter: true,
	})
	return st, nil
}

// StartExternalCLIBinaryUpdate runs the detected package-manager or built-in updater for driver.
func (s *Service) StartExternalCLIBinaryUpdate(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if isBinaryPhaseActive(rt.Phase) {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, nil
	}
	cand := s.resolveExternalCLICandidate(ctx, drv, rt.Config, baseEnv, mergedPath)
	if !cand.Valid {
		s.extCLI.mu.Unlock()
		return s.StartExternalCLIBinaryInstall(ctx, drv)
	}
	if cand.UpdateBin == "" || len(cand.UpdateArgs) == 0 {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("custom_not_updatable", "This installation cannot be updated automatically.", nil)
	}

	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), externalCLIUpdateTimeout)
	rt.OpCancel = opCancel
	rt.OperationID = opID
	rt.Phase = agentproto.BinaryPhaseUpdating
	rt.TargetVersion = rt.CachedLatest
	rt.ProgressLine = cand.UpdateCommand
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	runEnv := baseEnv
	if len(cand.UpdateEnv) > 0 {
		runEnv = cand.UpdateEnv
	}
	updateArgs := append([]string(nil), cand.UpdateArgs...)
	updateCmd := cand.UpdateCommand
	// Work around pnpm 11 `minimumReleaseAge` silently no-oping `@latest` by pinning the exact version when known.
	if cand.Source == agentproto.BinarySourcePnpm && rt.CachedLatest != "" && len(updateArgs) > 0 {
		last := updateArgs[len(updateArgs)-1]
		if strings.HasSuffix(last, "@latest") {
			pinned := strings.TrimSuffix(last, "@latest") + "@" + rt.CachedLatest
			updateArgs[len(updateArgs)-1] = pinned
			updateCmd = strings.Replace(updateCmd, last, pinned, 1)
		}
	}
	go s.runExternalCLIWorker(opCtx, externalCLIWorkerSpec{
		drv: drv, opID: opID, binPath: cand.UpdateBin, args: updateArgs, desc: updateCmd, env: runEnv,
	})
	return st, nil
}

// CancelExternalCLIBinaryOp cancels an in-flight install or update operation for driver.
func (s *Service) CancelExternalCLIBinaryOp(ctx context.Context, driver, operationID string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if !isBinaryPhaseActive(rt.Phase) {
		curID := rt.OperationID
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This operation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && rt.OperationID != operationID {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This operation is no longer current.", nil)
	}
	cancel := rt.OpCancel
	rt.OpCancel = nil
	rt.Phase = agentproto.BinaryPhaseCancelled
	rt.ProgressLine = ""
	rt.ErrorKind = "cancelled"
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.maybeBroadcastExternalCLIState(st)
	return st, nil
}

type externalCLIWorkerSpec struct {
	drv                   string
	opID                  string
	binPath               string
	args                  []string
	desc                  string
	env                   []string
	requireInstalledAfter bool
}

func (s *Service) runExternalCLIWorker(opCtx context.Context, spec externalCLIWorkerSpec) {
	drv, opID, binPath, args, desc, env, requireInstalledAfter := spec.drv, spec.opID, spec.binPath, spec.args, spec.desc, spec.env, spec.requireInstalledAfter
	defer func() {
		s.extCLI.mu.Lock()
		if rt := s.extCLI.runtimes[drv]; rt != nil && rt.OperationID == opID {
			rt.OpCancel = nil
		}
		s.extCLI.mu.Unlock()
	}()

	if err := runStreamingCLICommand(streamingCLICommandOpts{
		Ctx:             opCtx,
		BinPath:         binPath,
		Args:            args,
		Env:             env,
		CloseStdin:      true,
		SplitCR:         true,
		PreferErrorLine: true,
		Throttle:        agentProgressThrottle,
		OnProgress: func(line string) {
			s.setExternalCLIPhase(drv, opID, agentproto.BinaryPhaseUpdating, line)
		},
	}); err != nil {
		s.finishExternalCLIWorkerErr(opCtx, drv, opID, desc, err)
		return
	}

	s.invalidateAllExtCLIProbeCache()
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == agentproto.BinaryPhaseCancelled {
		s.extCLI.mu.Unlock()
		return
	}
	cand := s.resolveExternalCLICandidate(bgCtx, drv, rt.Config, baseEnv, mergedPath)
	if requireInstalledAfter && !cand.Valid {
		rt.Phase = agentproto.BinaryPhaseFailed
		rt.ProgressLine = ""
		rt.ErrorKind = "verify_failed"
		rt.ErrorDetail = fmt.Sprintf("%s finished, but the CLI executable was not found on PATH.", desc)
		st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		s.maybeBroadcastExternalCLIState(st)
		return
	}
	if cand.Valid && rt.TargetVersion != "" && cand.VersionRaw != "" && compareSemverStrings(cand.VersionRaw, rt.TargetVersion) < 0 {
		rt.Phase = agentproto.BinaryPhaseFailed
		rt.ProgressLine = ""
		rt.ErrorKind = "verify_failed"
		rt.ErrorDetail = fmt.Sprintf("%s finished, but the installed version is still %s (expected %s). The package registry may not have the target version yet.", desc, cand.VersionRaw, rt.TargetVersion)
		st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		s.maybeBroadcastExternalCLIState(st)
		return
	}
	rt.Phase = agentproto.BinaryPhaseSucceeded
	rt.ProgressLine = ""
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	if cand.VersionRaw != "" && (rt.CachedLatest == "" || compareSemverStrings(cand.VersionRaw, rt.CachedLatest) >= 0) {
		rt.CachedLatest = cand.VersionRaw
	}
	_ = s.saveExternalCLIConfigLocked()
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
}

func (s *Service) setExternalCLIPhase(drv, opID, phase, progressLine string) {
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)
	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == agentproto.BinaryPhaseCancelled {
		s.extCLI.mu.Unlock()
		return
	}
	rt.Phase = phase
	rt.ProgressLine = progressLine
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()
	s.maybeBroadcastExternalCLIState(st)
}

func (s *Service) finishExternalCLIWorkerErr(opCtx context.Context, drv, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	bgCtx := context.Background()
	baseEnv, mergedPath := s.buildBaseEnvironment(bgCtx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if rt == nil || rt.OperationID != opID || rt.Phase == agentproto.BinaryPhaseCancelled {
		s.extCLI.mu.Unlock()
		return
	}
	if errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled) {
		rt.Phase = agentproto.BinaryPhaseCancelled
		rt.ProgressLine = ""
		rt.ErrorKind = "cancelled"
		rt.ErrorDetail = ""
	} else {
		rt.Phase = agentproto.BinaryPhaseFailed
		rt.ProgressLine = ""
		rt.ErrorKind = "update_command_failed"
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			rt.ErrorDetail = fmt.Sprintf("%s timed out after 30 minutes.", desc)
		} else {
			rt.ErrorDetail = fmt.Sprintf("%s failed: %v", desc, err)
		}
	}
	st := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()
	s.maybeBroadcastExternalCLIState(st)
}

type extResolvedCandidate struct {
	Valid          bool
	ExecutablePath string
	RealPath       string
	Source         string
	Version        agentproto.Semver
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
