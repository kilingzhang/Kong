//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// CapabilitiesProvider is optionally implemented by a ProviderDriver to advertise its
// runtime capabilities without hardcoding engine names in core session orchestration.
type CapabilitiesProvider interface {
	Capabilities() ProviderCapabilities
}

// SessionTurnPrepHook is optionally implemented by a ProviderDriver to perform per-turn
// preparation (such as cancelling idle compaction timers or populating ResumeAtTurnID)
// before a ProviderSession is opened or reused.
type SessionTurnPrepHook interface {
	BeforeTurnPrepare(ctx context.Context, sess Session, cfg *ProviderSessionConfig)
}

// StatusProvider is optionally implemented by a ProviderDriver that exposes readiness,
// refresh, and provider-level configuration.
type StatusProvider interface {
	Status(ctx context.Context, opts ProviderStatusOptions) (ProviderStatusSnapshot, error)
	RefreshStatus(ctx context.Context, opts ProviderStatusOptions) (ProviderStatusSnapshot, error)
	Configure(ctx context.Context, cfg json.RawMessage) (ProviderStatusSnapshot, error)
}

// BinaryManagerProvider is optionally implemented by a ProviderDriver that manages
// installing, updating, configuring, and removing its CLI runtime binary.
type BinaryManagerProvider interface {
	BinaryStatus(ctx context.Context) (CodexBinaryState, error)
	ConfigureBinary(ctx context.Context, cfg CodexBinaryConfig) (CodexBinaryState, error)
	CheckBinaryUpdates(ctx context.Context) (CodexBinaryState, error)
	AutoCheckBinary(ctx context.Context, force bool) (CodexBinaryState, error)
	StartBinaryInstall(ctx context.Context, opts CodexInstallOptions) (CodexBinaryState, error)
	StartBinaryUpdate(ctx context.Context) (CodexBinaryState, error)
	CancelBinaryOp(ctx context.Context, operationID string) (CodexBinaryState, error)
	UninstallBinary(ctx context.Context) (CodexBinaryState, error)
}

// AuthProvider is optionally implemented by a ProviderDriver with interactive login/logout flows.
type AuthProvider interface {
	ConfigureAuth(ctx context.Context, cfg json.RawMessage) (ProviderStatusSnapshot, error)
	StartLogin(ctx context.Context, instanceID string) (ProviderStatusSnapshot, error)
	SubmitAuthCallback(ctx context.Context, callbackURL string) (ProviderStatusSnapshot, error)
	CancelLogin(ctx context.Context) (ProviderStatusSnapshot, error)
	Logout(ctx context.Context, instanceID string) (ProviderStatusSnapshot, error)
}

// ExternalSessionProvider is optionally implemented by a ProviderDriver that discovers and
// imports native external CLI conversations into Kong.
type ExternalSessionProvider interface {
	ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error)
	SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error)
}

// HistoryLoadOptions controls persisted turn loading via HistoryProvider.
type HistoryLoadOptions struct {
	AllowSpawn bool
}

// HistorySnapshot carries persisted turns and lightweight metadata returned by HistoryProvider.
type HistorySnapshot struct {
	Turns      []HydrateTurn
	ThreadID   string
	TokenUsage *TokenUsageSnapshot
	TurnDiff   string
}

// HistoryProvider is optionally implemented by a ProviderDriver that supplies native
// session history hydration and persisted turn loading.
type HistoryProvider interface {
	HydrateSession(ctx context.Context, sess Session, proj Project, known []KnownTurnFingerprint) (HydrateResult, error)
	LoadPersistedTurns(ctx context.Context, sess Session, proj Project, opts HistoryLoadOptions) (HistorySnapshot, error)
}

// SessionForkDriver is optionally implemented by a ProviderDriver that forks an existing
// Kong session into a new session linked via Lineage.ForkedFromID.
type SessionForkDriver interface {
	ForkSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error)
}

// ProviderHandoffRequest supplies context for generating a read-only cross-engine handoff summary.
type ProviderHandoffRequest struct {
	Session Session
	Project Project
	Cwd     string
	Binding ProviderThreadBinding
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
	CompactSession(ctx context.Context, sess Session, proj Project) error
}

// SessionInterruptDriver is optionally implemented by a ProviderDriver to interrupt a session
// even when no live ProviderSession handle is cached in Service (e.g. after daemon restart).
type SessionInterruptDriver interface {
	InterruptSession(ctx context.Context, sess Session) error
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
	UpsertInstance(ctx context.Context, raw json.RawMessage) (ProviderStatusSnapshot, error)
	RemoveInstance(ctx context.Context, id string) (ProviderStatusSnapshot, error)
	SelectInstance(ctx context.Context, id string) (ProviderStatusSnapshot, error)
}

// SessionMCPController is optionally implemented by a ProviderDriver that exposes per-session
// MCP server status, reconnect, and OAuth flows.
type SessionMCPController interface {
	MCPServerStatus(ctx context.Context, sessionID string) ([]ClaudeMCPServerStatus, error)
	ReconnectMCPServer(ctx context.Context, sessionID, serverName string) error
	AuthenticateMCPServer(ctx context.Context, sessionID, serverName string) (string, error)
	SubmitMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error
}

// BackgroundTaskController is optionally implemented by a ProviderDriver that supports
// cancelling individual background tasks spawned inside a session.
type BackgroundTaskController interface {
	StopTask(ctx context.Context, sessionID, taskID string) error
}

// PermissionRuleInspector is optionally implemented by a ProviderDriver that reports
// effective session permission rules.
type PermissionRuleInspector interface {
	PermissionRules(ctx context.Context, sessionID string) ([]ClaudePermissionRule, error)
}

// TextGeneratorProvider is optionally implemented by a ProviderDriver supporting one-shot
// stateless text generation.
type TextGeneratorProvider interface {
	GenerateText(ctx context.Context, req ProviderTextGenRequest) (ProviderTextGenResult, error)
}

// SkillsForInstanceProvider is optionally implemented by a ProviderDriver whose skill catalog
// depends on providerInstanceID (such as isolated account config directories).
type SkillsForInstanceProvider interface {
	ListSkillsForInstance(ctx context.Context, instanceID, cwd string) ([]SkillMeta, error)
}

// RuntimeModeLimitsProvider is optionally implemented by a ProviderDriver that reports
// supported permission modes and per-directory mode limits.
type RuntimeModeLimitsProvider interface {
	RuntimeModeLimits(ctx context.Context, instanceID, cwd string) (RuntimeModeLimitsResponse, error)
}

// CapabilitiesForDriver returns the declared ProviderCapabilities for drv, falling back to
// safe minimal defaults when drv does not implement CapabilitiesProvider.
func CapabilitiesForDriver(drv ProviderDriver) ProviderCapabilities {
	if drv == nil {
		return ProviderCapabilities{}
	}
	if cp, ok := drv.(CapabilitiesProvider); ok {
		return cp.Capabilities()
	}
	if strings.EqualFold(strings.TrimSpace(drv.Name()), DriverClaude) {
		return ProviderCapabilities{
			SupportsNonDestructiveSteer:  true,
			SupportsInSessionModelSwitch: true,
			SupportsDynamicMCP:           true,
			SupportsManualCompact:        true,
		}
	}
	return ProviderCapabilities{}
}

// DriverForEngine resolves the registered ProviderDriver handling the logical engine slug.
func (s *Service) DriverForEngine(engine string) (ProviderDriver, bool) {
	eng := NormalizeEngine(engine)
	drvName, instID := DriverAndInstanceForEngine(eng)
	return s.DriverForProfile(ExecutionProfile{
		Driver:             drvName,
		ProviderInstanceID: instID,
	})
}

func (s *Service) loadPersistedHistory(ctx context.Context, sess Session, proj Project, opts HistoryLoadOptions) (HistorySnapshot, bool, error) {
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			snap, err := hp.LoadPersistedTurns(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return snap, true, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		if ns == localHistoryNamespaceAntigravity {
			return s.loadAntigravityPersistedHistory(sess), true, nil
		}
		eng := ""
		if ns == localHistoryNamespaceClaude {
			eng = EngineClaude
		}
		return s.loadLocalHistorySnapshot(ns, sess, eng), true, nil
	}
	return HistorySnapshot{}, false, nil
}

func (s *Service) loadPersistedHistoryForEngine(ctx context.Context, engine string, sess Session, proj Project, opts HistoryLoadOptions) (HistorySnapshot, bool, error) {
	eng := NormalizeEngine(engine)
	if drv, ok := s.DriverForEngine(eng); ok && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			snap, err := hp.LoadPersistedTurns(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return snap, true, err
			}
		}
	}
	if ns, ok := localHistoryNamespaceForEngine(eng); ok {
		if ns == localHistoryNamespaceAntigravity {
			return s.loadAntigravityPersistedHistory(sess), true, nil
		}
		return s.loadLocalHistorySnapshot(ns, sess, eng), true, nil
	}
	return HistorySnapshot{}, false, nil
}

// ProviderStatus returns a unified ProviderStatusSnapshot for driver.
func (s *Service) ProviderStatus(ctx context.Context, driver string, opts ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(StatusProvider); ok {
			return sp.Status(ctx, opts)
		}
	}
	return s.externalProviderStatus(ctx, eng, false)
}

// ProviderRefreshStatus refreshes provider readiness/models for driver.
func (s *Service) ProviderRefreshStatus(ctx context.Context, driver string, opts ProviderStatusOptions) (ProviderStatusSnapshot, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(StatusProvider); ok {
			return sp.RefreshStatus(ctx, opts)
		}
	}
	return s.externalProviderStatus(ctx, eng, true)
}

// ProviderConfigure updates provider-level configuration for driver.
func (s *Service) ProviderConfigure(ctx context.Context, driver string, rawCfg json.RawMessage) (ProviderStatusSnapshot, error) {
	eng := NormalizeEngine(driver)
	drv, ok := s.DriverForEngine(eng)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	sp, ok := drv.(StatusProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return sp.Configure(ctx, rawCfg)
}

func (s *Service) externalProviderStatus(ctx context.Context, eng string, refresh bool) (ProviderStatusSnapshot, error) {
	bin, err := s.ExternalCLIBinaryStatus(ctx, eng)
	if err != nil {
		return ProviderStatusSnapshot{}, err
	}
	models, _ := s.ExternalEngineModels(ctx, eng, refresh)
	return BuildExternalProviderStatusSnapshot(eng, bin, models), nil
}

// ProviderModels lists or refreshes available models for driver/instanceID.
func (s *Service) ProviderModels(ctx context.Context, driver, instanceID string, refresh bool) ([]ModelOption, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if refresh {
			if sp, ok := drv.(StatusProvider); ok {
				snap, err := sp.RefreshStatus(ctx, ProviderStatusOptions{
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
	return s.ExternalEngineModels(ctx, eng, refresh)
}

// ProviderSkills lists skills for driver/instanceID and cwd.
func (s *Service) ProviderSkills(ctx context.Context, driver, instanceID, cwd string) ([]SkillMeta, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if sp, ok := drv.(SkillsForInstanceProvider); ok {
			return sp.ListSkillsForInstance(ctx, instanceID, cwd)
		}
		skills, err := drv.ListSkills(ctx, cwd)
		if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
			return skills, err
		}
	}
	if eng == EngineClaude {
		return s.ListClaudeSkillsForInstance(ctx, instanceID, cwd)
	}
	return s.ListUniversalSkills(ctx, cwd)
}

// ProviderRuntimeModeLimits reports supported runtime modes and per-directory mode limits for a provider.
func (s *Service) ProviderRuntimeModeLimits(ctx context.Context, driver, instanceID, cwd string) (RuntimeModeLimitsResponse, error) {
	eng := NormalizeEngine(driver)
	cleanCwd := strings.TrimSpace(cwd)
	cleanInst := strings.TrimSpace(instanceID)
	if drv, ok := s.DriverForEngine(eng); ok {
		if lp, ok := drv.(RuntimeModeLimitsProvider); ok {
			return lp.RuntimeModeLimits(ctx, cleanInst, cleanCwd)
		}
	}
	switch eng {
	case EngineClaude:
		return RuntimeModeLimitsResponse{
			Driver:     eng,
			InstanceID: cleanInst,
			Cwd:        cleanCwd,
			SupportedModes: []string{
				RuntimeModeFullAccess,
				RuntimeModeAuto,
				RuntimeModeWorkspaceWrite,
				RuntimeModeReadOnly,
			},
		}, nil
	case EngineAntigravity:
		return RuntimeModeLimitsResponse{
			Driver:         eng,
			InstanceID:     cleanInst,
			Cwd:            cleanCwd,
			SupportedModes: s.antigravitySupportedRuntimeModes(),
		}, nil
	default:
		return RuntimeModeLimitsResponse{
			Driver:     eng,
			InstanceID: cleanInst,
			Cwd:        cleanCwd,
			SupportedModes: []string{
				RuntimeModeFullAccess,
				RuntimeModeWorkspaceWrite,
				RuntimeModeReadOnly,
			},
		}, nil
	}
}

// ProviderBinaryList returns binary statuses for all supported managed/external CLI runtimes.
func (s *Service) ProviderBinaryList(ctx context.Context) map[string]CodexBinaryState {
	out := s.ExternalCLIRuntimesStatus(ctx)
	if out == nil {
		out = make(map[string]CodexBinaryState)
	}
	for _, eng := range []string{EngineCodex, EngineAntigravity} {
		if st, err := s.ProviderBinaryStatus(ctx, eng); err == nil {
			out[eng] = st
		}
	}
	return out
}

// ProviderBinaryStatus returns the binary state for driver.
func (s *Service) ProviderBinaryStatus(ctx context.Context, driver string) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.BinaryStatus(ctx)
		}
	}
	return s.ExternalCLIBinaryStatus(ctx, eng)
}

// ProviderBinaryConfigure updates binary configuration for driver (or "*" for shared external CLI policy).
func (s *Service) ProviderBinaryConfigure(ctx context.Context, driver string, cfg CodexBinaryConfig, sharedPolicy string, sharedHours float64) (any, error) {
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
	eng := NormalizeEngine(trimmed)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.ConfigureBinary(ctx, cfg)
		}
	}
	return s.ConfigureExternalCLIBinary(ctx, eng, cfg)
}

// ProviderBinaryCheckUpdates checks for binary updates for driver.
func (s *Service) ProviderBinaryCheckUpdates(ctx context.Context, driver string) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.CheckBinaryUpdates(ctx)
		}
	}
	return s.CheckExternalCLIBinaryUpdates(ctx, eng)
}

// ProviderBinaryAutoCheck triggers scheduled update checks for one driver or all ("*" / "").
func (s *Service) ProviderBinaryAutoCheck(ctx context.Context, driver string, force bool) (any, error) {
	trimmed := strings.TrimSpace(driver)
	if trimmed == "" || trimmed == "*" {
		out := s.MaybeAutoCheckExternalCLIBinaries(ctx, force)
		if out == nil {
			out = make(map[string]CodexBinaryState)
		}
		for _, eng := range []string{EngineCodex, EngineAntigravity} {
			if drv, ok := s.DriverForEngine(eng); ok {
				if bm, ok := drv.(BinaryManagerProvider); ok {
					if st, err := bm.AutoCheckBinary(ctx, force); err == nil {
						out[eng] = st
					}
				}
			}
		}
		return out, nil
	}
	eng := NormalizeEngine(trimmed)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.AutoCheckBinary(ctx, force)
		}
	}
	m := s.MaybeAutoCheckExternalCLIBinaries(ctx, force)
	if st, ok := m[eng]; ok {
		return st, nil
	}
	return s.ExternalCLIBinaryStatus(ctx, eng)
}

// ProviderBinaryInstall starts installing the CLI binary for driver.
func (s *Service) ProviderBinaryInstall(ctx context.Context, driver string, opts CodexInstallOptions) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.StartBinaryInstall(ctx, opts)
		}
	}
	return s.StartExternalCLIBinaryInstall(ctx, eng)
}

// ProviderBinaryUpdate starts updating the CLI binary for driver.
func (s *Service) ProviderBinaryUpdate(ctx context.Context, driver string) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.StartBinaryUpdate(ctx)
		}
	}
	return s.StartExternalCLIBinaryUpdate(ctx, eng)
}

// ProviderBinaryCancel cancels an in-flight binary install/update operation for driver.
func (s *Service) ProviderBinaryCancel(ctx context.Context, driver, operationID string) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.CancelBinaryOp(ctx, operationID)
		}
	}
	return s.CancelExternalCLIBinaryOp(ctx, eng, operationID)
}

// ProviderBinaryUninstall uninstalls the CLI binary for driver.
func (s *Service) ProviderBinaryUninstall(ctx context.Context, driver string) (CodexBinaryState, error) {
	eng := NormalizeEngine(driver)
	if drv, ok := s.DriverForEngine(eng); ok {
		if bm, ok := drv.(BinaryManagerProvider); ok {
			return bm.UninstallBinary(ctx)
		}
	}
	return s.UninstallCLIRuntime(ctx, eng)
}

// ProviderAuthConfigure updates authentication configuration for driver.
func (s *Service) ProviderAuthConfigure(ctx context.Context, driver string, rawCfg json.RawMessage) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.ConfigureAuth(ctx, rawCfg)
}

// ProviderAuthLogin begins interactive login for driver/instanceID.
func (s *Service) ProviderAuthLogin(ctx context.Context, driver, instanceID string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.StartLogin(ctx, instanceID)
}

// ProviderAuthCallback completes an interactive OAuth callback for driver.
func (s *Service) ProviderAuthCallback(ctx context.Context, driver, callbackURL string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.SubmitAuthCallback(ctx, callbackURL)
}

// ProviderAuthCancel cancels an in-flight interactive login flow for driver.
func (s *Service) ProviderAuthCancel(ctx context.Context, driver string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.CancelLogin(ctx)
}

// ProviderAuthLogout logs out driver/instanceID.
func (s *Service) ProviderAuthLogout(ctx context.Context, driver, instanceID string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	ap, ok := drv.(AuthProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return ap.Logout(ctx, instanceID)
}

// ProviderExternalSessionsList lists external native sessions for driver.
func (s *Service) ProviderExternalSessionsList(ctx context.Context, driver, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error) {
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
func (s *Service) ProviderExternalSessionsSync(ctx context.Context, driver, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return 0, IndexSnapshot{}, ErrUnsupportedCapability
	}
	ep, ok := drv.(ExternalSessionProvider)
	if !ok {
		return 0, IndexSnapshot{}, ErrUnsupportedCapability
	}
	return ep.SyncExternalThreads(ctx, projectID, includeArchived, threadIDs)
}

// ProviderInstancesUpsert creates or updates a provider account instance.
func (s *Service) ProviderInstancesUpsert(ctx context.Context, driver string, raw json.RawMessage) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.UpsertInstance(ctx, raw)
}

// ProviderInstancesRemove deletes a provider account instance.
func (s *Service) ProviderInstancesRemove(ctx context.Context, driver, id string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.RemoveInstance(ctx, id)
}

// ProviderInstancesSelect activates a provider account instance.
func (s *Service) ProviderInstancesSelect(ctx context.Context, driver, id string) (ProviderStatusSnapshot, error) {
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	im, ok := drv.(InstanceManagerProvider)
	if !ok {
		return ProviderStatusSnapshot{}, ErrUnsupportedCapability
	}
	return im.SelectInstance(ctx, id)
}

// ProviderMCPStatus returns session-scoped MCP server statuses.
func (s *Service) ProviderMCPStatus(ctx context.Context, driver, sessionID string) ([]ClaudeMCPServerStatus, error) {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	mc, ok := drv.(SessionMCPController)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	return mc.MCPServerStatus(ctx, sessionID)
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

// ProviderPermissionsList returns effective permission rules for a session.
func (s *Service) ProviderPermissionsList(ctx context.Context, driver, sessionID string) ([]ClaudePermissionRule, error) {
	drv, ok := s.driverForSessionOrName(driver, sessionID)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	pi, ok := drv.(PermissionRuleInspector)
	if !ok {
		return nil, ErrUnsupportedCapability
	}
	return pi.PermissionRules(ctx, sessionID)
}

// ProviderTextGenerate runs stateless one-shot text generation through a capable driver.
func (s *Service) ProviderTextGenerate(ctx context.Context, driver string, req ProviderTextGenRequest) (ProviderTextGenResult, error) {
	if strings.TrimSpace(driver) == "" {
		driver = EngineClaude
	}
	drv, ok := s.DriverForEngine(driver)
	if !ok {
		return ProviderTextGenResult{}, ErrUnsupportedCapability
	}
	tg, ok := drv.(TextGeneratorProvider)
	if !ok {
		return ProviderTextGenResult{}, ErrUnsupportedCapability
	}
	return tg.GenerateText(ctx, req)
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

type managedLifecycleTurnInput struct {
	ps                  ProviderSession
	sess                Session
	prompt              string
	opts                TurnOptions
	plan                TurnPlan
	effProfile          ExecutionProfile
	handoff             *HandoffBundle
	cleanAttachments    []string
	cleanMedia          []MediaInput
	cleanSkills         []SkillInput
	cleanMentions       []MentionInput
	mcpEndpoint         string
	mcpToken            string
	toolsSig            string
	isScheduledOverride bool
}

func (s *Service) startManagedLifecycleProviderTurn(ctx context.Context, in managedLifecycleTurnInput) (Session, string, error) {
	sessionID := in.sess.ID
	s.beginTurnTracking(sessionID, in.prompt, in.effProfile, in.opts.IsSchedulerTurn, in.opts.resourceDiagnosticID)
	var profOverride *ExecutionProfile
	if in.plan.ProfileOverride != nil {
		cp := in.plan.ProfileOverride.Clone()
		profOverride = &cp
	}
	turnReq := ProviderTurnRequest{
		SessionID:            sessionID,
		Prompt:               in.prompt,
		RawPrompt:            in.prompt,
		TitleSeed:            firstNonEmptyString(in.opts.TitleSeed, in.opts.titleSeed),
		Model:                in.effProfile.Model,
		Effort:               in.effProfile.Effort,
		ServiceTier:          firstNonEmptyString(in.effProfile.ServiceTier, in.opts.ServiceTier),
		ContextWindow:        firstNonEmptyString(in.opts.ContextWindow, in.effProfile.ContextWindow),
		AlwaysThinking:       firstNonNilBool(in.opts.AlwaysThinking, in.effProfile.AlwaysThinking),
		Ultracode:            in.opts.Ultracode || in.effProfile.Ultracode,
		RuntimeMode:          NormalizeRuntimeMode(firstNonEmptyString(in.opts.RuntimeMode, in.sess.RuntimeMode)),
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
		ResourceDiagnosticID: in.opts.resourceDiagnosticID,
		MCPEndpointURL:       in.mcpEndpoint,
		MCPBearerToken:       in.mcpToken,
		ToolsSignature:       in.toolsSig,
	}
	turnID, startErr := in.ps.StartTurn(ctx, turnReq)
	if startErr != nil {
		return Session{}, "", startErr
	}
	updatedSess := in.sess
	if latest, _, found := s.store.FindSession(sessionID); found {
		updatedSess = latest
	}
	updatedSess.PendingCount = s.pendingCountForSession(sessionID)
	return updatedSess, turnID, nil
}
