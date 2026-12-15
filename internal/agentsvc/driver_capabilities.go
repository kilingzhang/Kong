//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// CapabilitiesProvider is optionally implemented by a ProviderDriver to advertise its
// runtime capabilities without hardcoding engine names in core session orchestration.
type CapabilitiesProvider interface {
	Capabilities() agentproto.ProviderCapabilities
}

// SessionTurnPrepHook is optionally implemented by a ProviderDriver to perform per-turn
// preparation (such as cancelling idle compaction timers or populating ResumeAtTurnID)
// before a ProviderSession is opened or reused.
type SessionTurnPrepHook interface {
	BeforeTurnPrepare(ctx context.Context, sess agentproto.Session, cfg *ProviderSessionConfig)
}

// StatusProvider is optionally implemented by a ProviderDriver that exposes readiness,
// refresh, and provider-level configuration.
type StatusProvider interface {
	Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error)
	RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error)
	Configure(ctx context.Context, cfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error)
}

// RuntimeRestarter is optionally implemented by a ProviderDriver that keeps long-lived
// child processes and can restart them on demand so newly saved settings apply without
// waiting for the next natural recycle. Without force, RestartRuntime only restarts when
// no work is in flight and reports deferred=true otherwise; with force it interrupts
// active work.
type RuntimeRestarter interface {
	RestartRuntime(force bool) (restarted bool, deferred bool)
}

// BinaryManagerProvider is optionally implemented by a ProviderDriver that manages
// installing, updating, configuring, and removing its CLI runtime binary.
type BinaryManagerProvider interface {
	BinaryStatus(ctx context.Context) (agentproto.ProviderBinaryState, error)
	ConfigureBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error)
	CheckBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error)
	AutoCheckBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error)
	StartBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error)
	StartBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error)
	CancelBinaryOp(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error)
	UninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error)
}

// AuthProvider is optionally implemented by a ProviderDriver with interactive login/logout flows.
type AuthProvider interface {
	ConfigureAuth(ctx context.Context, cfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error)
	StartLogin(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error)
	SubmitAuthCallback(ctx context.Context, callbackURL string) (agentproto.ProviderStatusSnapshot, error)
	CancelLogin(ctx context.Context) (agentproto.ProviderStatusSnapshot, error)
	Logout(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error)
}

// ExternalSessionProvider is optionally implemented by a ProviderDriver that discovers and
// imports native external CLI conversations into Kong.
type ExternalSessionProvider interface {
	ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error)
	SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error)
}

// HistoryLoadOptions controls persisted turn loading via HistoryProvider.
type HistoryLoadOptions struct {
	AllowSpawn bool
}

// HistorySnapshot carries persisted turns and lightweight metadata returned by HistoryProvider.
type HistorySnapshot struct {
	Turns      []agentproto.HydrateTurn
	ThreadID   string
	TokenUsage *agentproto.TokenUsageSnapshot
	TurnDiff   string
}

// HistoryProvider is optionally implemented by a ProviderDriver that supplies native
// session history hydration and persisted turn loading.
type HistoryProvider interface {
	HydrateSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, known []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error)
	LoadPersistedTurns(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts HistoryLoadOptions) (HistorySnapshot, error)
}

// SessionForkDriver is optionally implemented by a ProviderDriver that forks an existing
// Kong session into a new session linked via Lineage.ForkedFromID.
type SessionForkDriver interface {
	ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error)
}

// ProviderHandoffRequest supplies context for generating a read-only cross-engine handoff summary.
type ProviderHandoffRequest struct {
	Session agentproto.Session
	Project agentproto.Project
	Cwd     string
	Binding agentproto.ProviderThreadBinding
	Prompt  string
}

// HandoffSampler is optionally implemented by a ProviderDriver that supports a native
// side-effect-free handoff sampling pass (e.g. Codex thread/sample or silent ACP prompt).
type HandoffSampler interface {
	SampleHandoff(ctx context.Context, req ProviderHandoffRequest) (string, error)
}

// CompactableDriver is optionally implemented by a ProviderDriver that triggers manual
// context compaction for a session.
type CompactableDriver interface {
	CompactSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error
}

// SessionInterruptDriver is optionally implemented by a ProviderDriver to interrupt a session
// even when no live ProviderSession handle is cached in Service (e.g. after daemon restart).
type SessionInterruptDriver interface {
	InterruptSession(ctx context.Context, sess agentproto.Session) error
}

// CustomTransportACPDriver is implemented by acp.Driver so DriverForProfile can route
// unit tests injecting an explicit ACP TransportFactory for acp:antigravity without
// exposing any production bypass.
type CustomTransportACPDriver interface {
	HasCustomTransportFactory() bool
}

// InstanceManagerProvider is optionally implemented by a ProviderDriver supporting multiple
// isolated account/config instances.
type InstanceManagerProvider interface {
	UpsertInstance(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error)
	RemoveInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error)
	SelectInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error)
}

// SessionMCPController is optionally implemented by a ProviderDriver that exposes per-session
// MCP reconnect and OAuth flows.
type SessionMCPController interface {
	ReconnectMCPServer(ctx context.Context, sessionID, serverName string) error
	AuthenticateMCPServer(ctx context.Context, sessionID, serverName string) (string, error)
	SubmitMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error
}

// BackgroundTaskController is optionally implemented by a ProviderDriver that supports
// cancelling individual background tasks spawned inside a session.
type BackgroundTaskController interface {
	StopTask(ctx context.Context, sessionID, taskID string) error
}

// TextGeneratorProvider is optionally implemented by a ProviderDriver supporting one-shot
// stateless text generation.
type TextGeneratorProvider interface {
	GenerateText(ctx context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error)
}

// SkillsForInstanceProvider is optionally implemented by a ProviderDriver whose skill catalog
// depends on providerInstanceID (such as isolated account config directories).
type SkillsForInstanceProvider interface {
	ListSkillsForInstance(ctx context.Context, instanceID, cwd string) ([]agentproto.SkillMeta, error)
}

// RuntimeModeLimitsProvider is optionally implemented by a ProviderDriver that reports
// supported permission modes and per-directory mode limits.
type RuntimeModeLimitsProvider interface {
	RuntimeModeLimits(ctx context.Context, instanceID, cwd string) (agentproto.RuntimeModeLimitsResponse, error)
}

// HooksProvider is optionally implemented by a ProviderDriver that supports listing,
// trusting, and toggling configured hooks (for example Codex hooks).
type HooksProvider interface {
	ListHooks(ctx context.Context, cwds []string, threadID string) (agentproto.HooksListResult, error)
	TrustHooks(ctx context.Context, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error)
	SetHookEnabled(ctx context.Context, cwds []string, threadID string, key string, enabled bool) (agentproto.HooksListResult, error)
}

// CapabilitiesForDriver returns the declared ProviderCapabilities for drv, falling back to
// safe minimal defaults when drv does not implement CapabilitiesProvider.
func CapabilitiesForDriver(drv ProviderDriver) agentproto.ProviderCapabilities {
	if drv == nil {
		return agentproto.ProviderCapabilities{}
	}
	if cp, ok := drv.(CapabilitiesProvider); ok {
		return cp.Capabilities()
	}
	if strings.EqualFold(strings.TrimSpace(drv.Name()), agentproto.DriverCodex) {
		return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineCodex)
	}
	if strings.EqualFold(strings.TrimSpace(drv.Name()), agentproto.DriverClaude) {
		return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude)
	}
	return agentproto.ProviderCapabilities{}
}

// DriverForEngine resolves the registered ProviderDriver handling the logical engine slug.
func (s *Service) DriverForEngine(engine string) (ProviderDriver, bool) {
	eng := agentproto.NormalizeEngine(engine)
	drvName, instID := agentproto.DriverAndInstanceForEngine(eng)
	return s.DriverForProfile(agentproto.ExecutionProfile{
		Driver:             drvName,
		ProviderInstanceID: instID,
	})
}

// DriverAntigravity registers the first-class Antigravity ProviderDriver on Service.
const DriverAntigravity = agentproto.EngineAntigravity

// hasCustomAntigravityConnFactory reports whether the registered Antigravity driver
// was constructed with a test/custom ACP connection factory.
func (s *Service) hasCustomAntigravityConnFactory() bool {
	if s == nil {
		return false
	}
	if drv, ok := s.Driver(DriverAntigravity); ok && drv != nil {
		if cp, ok := drv.(CustomConnAntigravityDriver); ok {
			return cp.HasCustomConnFactory()
		}
	}
	return false
}

// DriverForProfile resolves the effective ProviderDriver for prof.
// Remote profiles always route to DriverRemote; Antigravity profiles route to
// DriverAntigravity unless a test injected a custom DriverACP without a custom ConnFactory.
func (s *Service) DriverForProfile(prof agentproto.ExecutionProfile) (ProviderDriver, bool) {
	norm := agentproto.NormalizeExecutionProfile(prof)
	if srvID := strings.TrimSpace(norm.ServerID); srvID != "" && !strings.EqualFold(srvID, "local") {
		return s.Driver(agentproto.DriverRemote)
	}
	if agentproto.EngineForProfile(norm) == agentproto.EngineAntigravity {
		if !s.hasCustomAntigravityConnFactory() {
			if acpDrv, ok := s.Driver(agentproto.DriverACP); ok {
				if custom, isACP := acpDrv.(CustomTransportACPDriver); !isACP || custom.HasCustomTransportFactory() {
					return acpDrv, true
				}
			}
		}
		if agyDrv, ok := s.Driver(DriverAntigravity); ok {
			return agyDrv, true
		}
	}
	return s.Driver(norm.Driver)
}

func (s *Service) loadPersistedHistory(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts HistoryLoadOptions) (HistorySnapshot, bool, error) {
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			snap, err := hp.LoadPersistedTurns(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return snap, true, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		eng := ""
		if ns == LocalHistoryNamespaceClaude {
			eng = agentproto.EngineClaude
		}
		return s.loadLocalHistorySnapshot(ns, sess, eng), true, nil
	}
	return HistorySnapshot{}, false, nil
}

func (s *Service) loadPersistedHistoryForEngine(ctx context.Context, engine string, sess agentproto.Session, proj agentproto.Project, opts HistoryLoadOptions) (HistorySnapshot, bool, error) {
	eng := agentproto.NormalizeEngine(engine)
	if isRemoteTargetServerID(sess.UserSelection.ServerID) {
		return s.loadLocalHistorySnapshot(remoteHistoryNamespace(eng), sess, eng), true, nil
	}
	if drv, ok := s.DriverForEngine(eng); ok && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			snap, err := hp.LoadPersistedTurns(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return snap, true, err
			}
		}
	}
	if ns, ok := localHistoryNamespaceForEngine(eng); ok {
		return s.loadLocalHistorySnapshot(ns, sess, eng), true, nil
	}
	return HistorySnapshot{}, false, nil
}

// ProviderStatus returns a unified ProviderStatusSnapshot for driver.
func (s *Service) ProviderStatus(ctx context.Context, driver string, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(StatusProvider); ok {
			return sp.Status(ctx, opts)
		}
	}
	if eng == agentproto.EngineCodex {
		if opts.Cached {
			return agentproto.BuildCodexProviderStatusSnapshot(s.CachedStatus(ctx)), nil
		}
		return agentproto.BuildCodexProviderStatusSnapshot(s.Status(ctx)), nil
	}
	return s.externalProviderStatus(ctx, eng, false)
}

// ProviderRefreshStatus refreshes provider readiness/models for driver.
func (s *Service) ProviderRefreshStatus(ctx context.Context, driver string, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(StatusProvider); ok {
			return sp.RefreshStatus(ctx, opts)
		}
	}
	if eng == agentproto.EngineCodex {
		return agentproto.BuildCodexProviderStatusSnapshot(s.Status(ctx)), nil
	}
	return s.externalProviderStatus(ctx, eng, true)
}

// ProviderConfigure updates provider-level configuration for driver.
func (s *Service) ProviderConfigure(ctx context.Context, driver string, rawCfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	eng := agentproto.NormalizeEngine(driver)
	drv, ok := s.DriverForEngine(eng)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	sp, ok := drv.(StatusProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return sp.Configure(ctx, rawCfg)
}

func (s *Service) externalProviderStatus(ctx context.Context, eng string, refresh bool) (agentproto.ProviderStatusSnapshot, error) {
	bin, err := s.ExternalCLIBinaryStatus(ctx, eng)
	if err != nil {
		return agentproto.ProviderStatusSnapshot{}, err
	}
	models, _ := s.ExternalEngineModels(ctx, eng, refresh)
	return agentproto.BuildExternalProviderStatusSnapshot(eng, bin, models), nil
}

// ProviderModels lists or refreshes available models for driver/instanceID.
func (s *Service) ProviderModels(ctx context.Context, driver, instanceID string, refresh bool) ([]agentproto.ModelOption, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if refresh {
			if sp, ok := drv.(StatusProvider); ok {
				snap, err := sp.RefreshStatus(ctx, agentproto.ProviderStatusOptions{
					InstanceID:    instanceID,
					Force:         true,
					RefreshModels: true,
				})
				if err == nil {
					return snap.Models, nil
				}
				if len(snap.Models) > 0 {
					return snap.Models, nil
				}
				return nil, err
			}
		}
		if models, err := drv.ListModels(ctx, instanceID); err == nil {
			return models, nil
		}
	}
	if eng == agentproto.EngineCodex {
		if refresh {
			return s.Status(ctx).Models, nil
		}
		return s.CachedStatus(ctx).Models, nil
	}
	return s.ExternalEngineModels(ctx, eng, refresh)
}

// ProviderSkills lists skills for driver/instanceID and cwd.
func (s *Service) ProviderSkills(ctx context.Context, driver, instanceID, cwd string) ([]agentproto.SkillMeta, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(SkillsForInstanceProvider); ok {
			return sp.ListSkillsForInstance(ctx, instanceID, cwd)
		}
		skills, err := drv.ListSkills(ctx, cwd)
		if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
			return skills, err
		}
	}
	return s.ListUniversalSkills(ctx, cwd)
}

// ProviderRuntimeModeLimits reports supported runtime modes and per-directory mode limits for a provider.
func (s *Service) ProviderRuntimeModeLimits(ctx context.Context, driver, instanceID, cwd string) (agentproto.RuntimeModeLimitsResponse, error) {
	eng := agentproto.NormalizeEngine(driver)
	cleanCwd := strings.TrimSpace(cwd)
	cleanInst := strings.TrimSpace(instanceID)
	if drv, ok := s.DriverForEngine(eng); ok {
		if lp, ok := drv.(RuntimeModeLimitsProvider); ok {
			return lp.RuntimeModeLimits(ctx, cleanInst, cleanCwd)
		}
	}
	switch eng {
	case agentproto.EngineClaude:
		return agentproto.RuntimeModeLimitsResponse{
			Driver:     eng,
			InstanceID: cleanInst,
			Cwd:        cleanCwd,
			SupportedModes: []string{
				agentproto.RuntimeModeFullAccess,
				agentproto.RuntimeModeAuto,
				agentproto.RuntimeModeWorkspaceWrite,
				agentproto.RuntimeModeReadOnly,
			},
		}, nil
	case agentproto.EngineAntigravity:
		return agentproto.RuntimeModeLimitsResponse{
			Driver:     eng,
			InstanceID: cleanInst,
			Cwd:        cleanCwd,
			SupportedModes: []string{
				agentproto.RuntimeModeFullAccess,
				agentproto.RuntimeModeWorkspaceWrite,
				agentproto.RuntimeModeReadOnly,
			},
		}, nil
	default:
		return agentproto.RuntimeModeLimitsResponse{
			Driver:     eng,
			InstanceID: cleanInst,
			Cwd:        cleanCwd,
			SupportedModes: []string{
				agentproto.RuntimeModeFullAccess,
				agentproto.RuntimeModeWorkspaceWrite,
				agentproto.RuntimeModeReadOnly,
			},
		}, nil
	}
}

// ProviderBinaryList returns binary statuses for all supported managed/external CLI runtimes.
func (s *Service) ProviderBinaryList(ctx context.Context) map[string]agentproto.ProviderBinaryState {
	out := s.ExternalCLIRuntimesStatus(ctx)
	if out == nil {
		out = make(map[string]agentproto.ProviderBinaryState)
	}
	for _, eng := range []string{agentproto.EngineCodex, agentproto.EngineAntigravity} {
		if st, err := s.ProviderBinaryStatus(ctx, eng); err == nil {
			out[eng] = st
		}
	}
	return out
}

// ProviderBinaryStatus returns the binary state for driver.
func (s *Service) ProviderBinaryStatus(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.BinaryStatus(ctx)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.ManagedProviderBinaryStatus(ctx), nil
	}
	return s.ExternalCLIBinaryStatus(ctx, eng)
}

// ProviderBinaryConfigure updates binary configuration for driver (or "*" for shared external CLI policy).
func (s *Service) ProviderBinaryConfigure(ctx context.Context, driver string, cfg agentproto.ProviderBinaryConfig, sharedPolicy string, sharedHours float64) (any, error) {
	trimmed := strings.TrimSpace(driver)
	if trimmed == "" || trimmed == "*" {
		pol := sharedPolicy
		if pol == "" {
			pol = cfg.UpdatePolicy
		}
		hrs := sharedHours
		if hrs <= 0 {
			hrs = cfg.CheckIntervalHours
		}
		return s.ConfigureExternalCLISharedPolicy(ctx, pol, hrs), nil
	}
	eng := agentproto.NormalizeEngine(trimmed)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.ConfigureBinary(ctx, cfg)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.ConfigureManagedProviderBinary(ctx, cfg)
	}
	return s.ConfigureExternalCLIBinary(ctx, eng, cfg)
}

// ProviderBinaryCheckUpdates checks for binary updates for driver.
func (s *Service) ProviderBinaryCheckUpdates(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.CheckBinaryUpdates(ctx)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.CheckManagedProviderBinaryUpdates(ctx)
	}
	return s.CheckExternalCLIBinaryUpdates(ctx, eng)
}

// ProviderBinaryAutoCheck triggers scheduled update checks for one driver or all ("*" / "").
func (s *Service) ProviderBinaryAutoCheck(ctx context.Context, driver string, force bool) (any, error) {
	trimmed := strings.TrimSpace(driver)
	if trimmed == "" || trimmed == "*" {
		out := s.MaybeAutoCheckExternalCLIBinaries(ctx, force)
		if out == nil {
			out = make(map[string]agentproto.ProviderBinaryState)
		}
		for _, eng := range []string{agentproto.EngineCodex, agentproto.EngineAntigravity} {
			if drv, ok := s.DriverForEngine(eng); ok {
				if bm, ok := drv.(BinaryManagerProvider); ok {
					if st, err := bm.AutoCheckBinary(ctx, force); err == nil {
						out[eng] = st
					}
					continue
				}
			}
			if eng == agentproto.EngineCodex {
				if st, err := s.MaybeAutoCheckManagedProviderBinary(ctx, force); err == nil {
					out[eng] = st
				}
			}
		}
		return out, nil
	}
	eng := agentproto.NormalizeEngine(trimmed)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.AutoCheckBinary(ctx, force)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.MaybeAutoCheckManagedProviderBinary(ctx, force)
	}
	m := s.MaybeAutoCheckExternalCLIBinaries(ctx, force)
	if st, ok := m[eng]; ok {
		return st, nil
	}
	return s.ExternalCLIBinaryStatus(ctx, eng)
}

// ProviderBinaryInstall starts installing the CLI binary for driver.
func (s *Service) ProviderBinaryInstall(ctx context.Context, driver string, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.StartBinaryInstall(ctx, opts)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.StartManagedProviderBinaryInstall(ctx, opts)
	}
	return s.StartExternalCLIBinaryInstall(ctx, eng)
}

// ProviderBinaryUpdate starts updating the CLI binary for driver.
func (s *Service) ProviderBinaryUpdate(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.StartBinaryUpdate(ctx)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.StartManagedProviderBinaryUpdate(ctx)
	}
	return s.StartExternalCLIBinaryUpdate(ctx, eng)
}

// ProviderBinaryCancel cancels an in-flight binary install/update operation for driver.
func (s *Service) ProviderBinaryCancel(ctx context.Context, driver, operationID string) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.CancelBinaryOp(ctx, operationID)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.CancelManagedProviderBinaryInstall(ctx, operationID)
	}
	return s.CancelExternalCLIBinaryOp(ctx, eng, operationID)
}

// ProviderBinaryUninstall uninstalls the CLI binary for driver.
func (s *Service) ProviderBinaryUninstall(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	eng := agentproto.NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.UninstallBinary(ctx)
		}
	}
	if eng == agentproto.EngineCodex {
		return s.UninstallManagedProviderBinary(ctx)
	}
	return s.UninstallCLIRuntime(ctx, eng)
}

// ProviderAuthConfigure updates authentication configuration for driver.
// ProviderRestartRuntime restarts driver's long-lived child processes so saved settings
// apply on the next turn, then returns a fresh status snapshot.
func (s *Service) ProviderRestartRuntime(ctx context.Context, driver string, force bool) (agentproto.ProviderRuntimeRestartResponse, error) {
	eng := agentproto.NormalizeEngine(driver)
	drv, ok := s.DriverForEngine(eng)
	if !ok {
		return agentproto.ProviderRuntimeRestartResponse{}, ErrUnsupportedCapability
	}
	rr, ok := drv.(RuntimeRestarter)
	if !ok {
		return agentproto.ProviderRuntimeRestartResponse{}, ErrUnsupportedCapability
	}
	restarted, deferred := rr.RestartRuntime(force)
	result := agentproto.ProviderRuntimeRestartResult{Driver: eng, Restarted: restarted, Deferred: deferred}
	st, err := s.ProviderStatus(ctx, eng, agentproto.ProviderStatusOptions{})
	if err != nil {
		return agentproto.ProviderRuntimeRestartResponse{Result: result}, err
	}
	return agentproto.ProviderRuntimeRestartResponse{Result: result, Status: st}, nil
}

func (s *Service) ProviderAuthConfigure(ctx context.Context, driver string, rawCfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.ConfigureAuth(ctx, rawCfg)
}

// ProviderAuthLogin begins interactive login for driver/instanceID.
func (s *Service) ProviderAuthLogin(ctx context.Context, driver, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.StartLogin(ctx, instanceID)
}

// ProviderAuthCallback completes an interactive OAuth callback for driver.
func (s *Service) ProviderAuthCallback(ctx context.Context, driver, callbackURL string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.SubmitAuthCallback(ctx, callbackURL)
}

// ProviderAuthCancel cancels an in-flight interactive login flow for driver.
func (s *Service) ProviderAuthCancel(ctx context.Context, driver string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.CancelLogin(ctx)
}

// ProviderAuthLogout logs out driver/instanceID.
func (s *Service) ProviderAuthLogout(ctx context.Context, driver, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.Logout(ctx, instanceID)
}

// ProviderExternalSessionsList lists external native sessions for driver.
func (s *Service) ProviderExternalSessionsList(ctx context.Context, driver, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	ep, ok := drv.(ExternalSessionProvider)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	return ep.ListExternalThreads(ctx, projectID, includeArchived)
}

// ProviderExternalSessionsSync imports external native sessions for driver.
func (s *Service) ProviderExternalSessionsSync(ctx context.Context, driver, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return 0, agentproto.IndexSnapshot{}, ErrUnsupportedCapability
	}
	ep, ok := drv.(ExternalSessionProvider)
	if !ok {
		return 0, agentproto.IndexSnapshot{}, ErrUnsupportedCapability
	}
	return ep.SyncExternalThreads(ctx, projectID, includeArchived, threadIDs)
}

// ProviderInstancesUpsert creates or updates a provider account instance.
func (s *Service) ProviderInstancesUpsert(ctx context.Context, driver string, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.UpsertInstance(ctx, raw)
}

// ProviderInstancesRemove deletes a provider account instance.
func (s *Service) ProviderInstancesRemove(ctx context.Context, driver, id string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.RemoveInstance(ctx, id)
}

// ProviderInstancesSelect activates a provider account instance.
func (s *Service) ProviderInstancesSelect(ctx context.Context, driver, id string) (agentproto.ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return agentproto.ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.SelectInstance(ctx, id)
}

// ProviderMCPReconnect reconnects a session-scoped MCP server.
func (s *Service) ProviderMCPReconnect(ctx context.Context, driver, sessionID, serverName string) error {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return ErrUnsupportedCapability
	}
	mc, ok := drv.(SessionMCPController)
	if !ok {
		return ErrUnsupportedCapability
	}
	return mc.ReconnectMCPServer(ctx, sessionID, serverName)
}

// ProviderMCPAuthenticate initiates OAuth for a session-scoped MCP server.
func (s *Service) ProviderMCPAuthenticate(ctx context.Context, driver, sessionID, serverName string) (string, error) {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return "", ErrUnsupportedCapability
	}
	mc, ok := drv.(SessionMCPController)
	if !ok {
		return "", ErrUnsupportedCapability
	}
	return mc.AuthenticateMCPServer(ctx, sessionID, serverName)
}

// ProviderMCPOAuthCallback completes OAuth for a session-scoped MCP server.
func (s *Service) ProviderMCPOAuthCallback(ctx context.Context, driver, sessionID, serverName, callbackURL string) error {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return ErrUnsupportedCapability
	}
	mc, ok := drv.(SessionMCPController)
	if !ok {
		return ErrUnsupportedCapability
	}
	return mc.SubmitMCPOAuthCallback(ctx, sessionID, serverName, callbackURL)
}

// ProviderTaskStop stops a background task spawned by a session.
func (s *Service) ProviderTaskStop(ctx context.Context, driver, sessionID, taskID string) error {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return ErrUnsupportedCapability
	}
	tc, ok := drv.(BackgroundTaskController)
	if !ok {
		return ErrUnsupportedCapability
	}
	return tc.StopTask(ctx, sessionID, taskID)
}

func (s *Service) driverForSessionOrName(driver, sessionID string) (ProviderDriver, bool) {
	if strings.TrimSpace(driver) != "" {
		return s.DriverForEngine(driver)
	}
	if sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID)); ok {
		return s.DriverForProfile(sess.UserSelection)
	}
	return nil, false
}

func (s *Service) resolveHooksContext(driver, sessionID string, cwds []string, threadID string) (ProviderDriver, HooksProvider, []string, string, error) {
	resolvedDriver := strings.TrimSpace(driver)
	resolvedThreadID := strings.TrimSpace(threadID)
	seenCwd := make(map[string]bool, len(cwds))
	resolvedCwds := make([]string, 0, len(cwds)+1)
	for _, raw := range cwds {
		c := strings.TrimSpace(raw)
		if c == "" || seenCwd[c] {
			continue
		}
		seenCwd[c] = true
		resolvedCwds = append(resolvedCwds, c)
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		if sess, proj, ok := s.store.FindSession(sid); ok {
			if resolvedDriver == "" {
				resolvedDriver = sess.EffectiveEngine()
			}
			if resolvedThreadID == "" {
				resolvedThreadID = sess.ActiveNativeThreadID()
			}
			if root := strings.TrimSpace(proj.RootPath); root != "" && !seenCwd[root] {
				seenCwd[root] = true
				resolvedCwds = append(resolvedCwds, root)
			}
		}
	}
	if resolvedDriver == "" {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	drv, ok := s.driverForSessionOrName(resolvedDriver, sessionID)
	if !ok {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	hp, ok := drv.(HooksProvider)
	if !ok {
		return nil, nil, nil, "", ErrUnsupportedCapability
	}
	return drv, hp, resolvedCwds, resolvedThreadID, nil
}

// ProviderHooksList lists configured hooks and trust status for a driver or session.
func (s *Service) ProviderHooksList(ctx context.Context, driver, sessionID string, cwds []string, threadID string) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.ListHooks(ctx, resolvedCwds, resolvedThreadID)
}

// ProviderHooksTrust approves and trusts modified or untrusted hooks for a driver or session.
func (s *Service) ProviderHooksTrust(ctx context.Context, driver, sessionID string, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.TrustHooks(ctx, resolvedCwds, resolvedThreadID, targets, all)
}

// ProviderHooksSetEnabled toggles whether a configurable hook is enabled.
func (s *Service) ProviderHooksSetEnabled(ctx context.Context, driver, sessionID string, cwds []string, threadID, key string, enabled bool) (agentproto.HooksListResult, error) {
	_, hp, resolvedCwds, resolvedThreadID, err := s.resolveHooksContext(driver, sessionID, cwds, threadID)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return hp.SetHookEnabled(ctx, resolvedCwds, resolvedThreadID, key, enabled)
}

type managedLifecycleTurnInput struct {
	ps                  ProviderSession
	sess                agentproto.Session
	prompt              string
	opts                agentproto.TurnOptions
	plan                TurnPlan
	effProfile          agentproto.ExecutionProfile
	handoff             *agentproto.HandoffBundle
	cleanAttachments    []string
	cleanMedia          []agentproto.MediaInput
	cleanSkills         []agentproto.SkillInput
	cleanMentions       []agentproto.MentionInput
	mcpEndpoint         string
	mcpToken            string
	toolsSig            string
	isScheduledOverride bool
	providerModel       string
	forceModel          bool
}

func (s *Service) startManagedLifecycleProviderTurn(ctx context.Context, in managedLifecycleTurnInput) (agentproto.Session, string, error) {
	sessionID := in.sess.ID
	s.beginTurnTracking(sessionID, in.prompt, in.effProfile, in.opts.IsSchedulerTurn, in.isScheduledOverride, in.opts.ResourceDiagnosticID)
	var profOverride *agentproto.ExecutionProfile
	if in.plan.ProfileOverride != nil {
		cp := in.plan.ProfileOverride.Clone()
		profOverride = &cp
	}
	turnReq := ProviderTurnRequest{
		SessionID:            sessionID,
		ClientMessageID:      in.opts.ClientMessageID,
		Prompt:               in.prompt,
		RawPrompt:            in.prompt,
		TitleSeed:            firstNonEmptyString(in.opts.TitleSeed, in.opts.FallbackTitleSeed),
		Model:                in.providerModel,
		ForceModel:           in.forceModel,
		Effort:               in.effProfile.Effort,
		ServiceTier:          firstNonEmptyString(in.effProfile.ServiceTier, in.opts.ServiceTier),
		ContextWindow:        firstNonEmptyString(in.opts.ContextWindow, in.effProfile.ContextWindow),
		AlwaysThinking:       firstNonNilBool(in.opts.AlwaysThinking, in.effProfile.AlwaysThinking),
		Ultracode:            in.opts.Ultracode || in.effProfile.Ultracode,
		RuntimeMode:          agentproto.NormalizeRuntimeMode(firstNonEmptyString(in.opts.RuntimeMode, in.sess.RuntimeMode)),
		RuntimeModeOverride:  in.plan.RuntimeModeOverride,
		DeveloperInstr:       in.effProfile.AppendPrompt,
		AppendPrompt:         in.effProfile.AppendPrompt,
		PromptPrefix:         in.plan.PromptPrefix,
		AppendContext:        slices.Clone(in.plan.AppendContext),
		UserTurnContext:      slices.Clone(in.plan.UserTurnContext),
		Handoff:              in.handoff,
		Attachments:          in.cleanAttachments,
		Media:                in.cleanMedia,
		Skills:               in.cleanSkills,
		Mentions:             in.cleanMentions,
		AllowedTools:         slices.Clone(in.plan.AllowedTools),
		Profile:              in.effProfile.Clone(),
		ProfileOverride:      profOverride,
		IsSchedulerTurn:      in.opts.IsSchedulerTurn,
		IsScheduledOverride:  in.isScheduledOverride,
		ResourceDiagnosticID: in.opts.ResourceDiagnosticID,
		MCPEndpointURL:       in.mcpEndpoint,
		MCPBearerToken:       in.mcpToken,
		ToolsSignature:       in.toolsSig,
	}
	// The provider turn continues after this request returns, so its lifetime
	// must not be tied to the request context. Interrupting the turn is
	// handled explicitly through InterruptTurn.
	turnID, startErr := in.ps.StartTurn(context.WithoutCancel(ctx), turnReq)
	if startErr != nil {
		return agentproto.Session{}, "", startErr
	}
	if !in.isScheduledOverride {
		targetEngine := agentproto.EngineForProfile(in.effProfile)
		if _, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
			if !selectionCommitAllowed(st.EffectiveUserSelection(), in.sess.EffectiveUserSelection(), in.effProfile) {
				return
			}
			resolved := in.effProfile.Clone()
			mergeResolved := func(candidate agentproto.ExecutionProfile) {
				if agentproto.EngineForProfile(candidate) != targetEngine {
					return
				}
				if resolved.Model == "" {
					resolved.Model = candidate.Model
				}
				if resolved.Effort == "" {
					resolved.Effort = candidate.Effort
				}
				if resolved.ServiceTier == "" {
					resolved.ServiceTier = candidate.ServiceTier
				}
				if resolved.ContextWindow == "" {
					resolved.ContextWindow = candidate.ContextWindow
				}
				if resolved.AlwaysThinking == nil {
					resolved.AlwaysThinking = cloneOptionalBool(candidate.AlwaysThinking)
				}
			}
			mergeResolved(st.UserSelection)
			if st.PendingSelection != nil {
				mergeResolved(*st.PendingSelection)
			}
			st.UserSelection = agentproto.NormalizeExecutionProfile(resolved)
			st.PendingSelection = nil
		}); err == nil {
			s.notifyIndexChanged(snap)
		}
	}
	updatedSess := in.sess
	if latest, _, found := s.store.FindSession(sessionID); found {
		updatedSess = latest
	}
	updatedSess.PendingCount = s.pendingCountForSession(sessionID)
	return updatedSess, turnID, nil
}
