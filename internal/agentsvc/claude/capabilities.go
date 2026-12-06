//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

var (
	_ agentsvc.CapabilitiesProvider      = (*Driver)(nil)
	_ agentsvc.SessionTurnPrepHook       = (*Driver)(nil)
	_ agentsvc.StatusProvider            = (*Driver)(nil)
	_ agentsvc.AuthProvider              = (*Driver)(nil)
	_ agentsvc.ExternalSessionProvider   = (*Driver)(nil)
	_ agentsvc.HistoryProvider           = (*Driver)(nil)
	_ agentsvc.SessionForkDriver         = (*Driver)(nil)
	_ agentsvc.SessionRollbackDriver     = (*Driver)(nil)
	_ agentsvc.CompactableDriver         = (*Driver)(nil)
	_ agentsvc.InstanceManagerProvider   = (*Driver)(nil)
	_ agentsvc.SessionMCPController      = (*Driver)(nil)
	_ agentsvc.BackgroundTaskController  = (*Driver)(nil)
	_ agentsvc.TextGeneratorProvider     = (*Driver)(nil)
	_ agentsvc.SkillsForInstanceProvider = (*Driver)(nil)
	_ agentsvc.CachedUsageLimitsProvider = (*Driver)(nil)
	_ agentsvc.InstanceConfigDirResolver = (*Driver)(nil)
	_ agentsvc.SessionTitleGenerator     = (*Driver)(nil)
	_ agentsvc.ResumeAnchorProvider      = (*Driver)(nil)
	_ agentsvc.ProbeCacheInvalidator     = (*Driver)(nil)
	_ agentsvc.BinaryChangeObserver      = (*Driver)(nil)
	_ agentsvc.TurnSettledObserver       = (*Driver)(nil)
)

// Capabilities advertises Claude Code stream-json runtime capabilities.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude)
}

// BeforeTurnPrepare cancels any pending idle compaction timer, resolves deferred native forks,
// repairs dangling fork thread IDs, and fills ResumeAtTurnID from persisted Claude history
// before opening or resuming a session.
func (d *Driver) BeforeTurnPrepare(_ context.Context, sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.rt == nil {
		return
	}
	d.PrepareClaudeTurnOpen(sess, cfg)
}

func (d *Driver) Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if strings.TrimSpace(opts.InstanceID) != "" {
		return agentproto.BuildClaudeProviderStatusSnapshot(opts.InstanceID, d.ClaudeStatusForInstance(ctx, opts.InstanceID)), nil
	}
	return agentproto.BuildClaudeProviderStatusSnapshot("", d.ClaudeStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var (
		st  agentproto.ClaudeStatus
		err error
	)
	inst := strings.TrimSpace(opts.InstanceID)
	switch {
	case inst != "":
		st, err = d.RefreshClaudeStatusForInstance(ctx, inst, opts.Force || opts.RefreshModels)
	case opts.RefreshModels:
		st, err = d.RefreshClaudeModels(ctx)
	default:
		st, err = d.RefreshClaudeStatus(ctx, opts.Force)
	}
	snap := agentproto.BuildClaudeProviderStatusSnapshot(inst, st)
	if err != nil && st.Installed {
		return snap, nil
	}
	return snap, err
}

func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var cfg agentproto.ClaudeConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.ConfigureClaude(ctx, cfg)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.Configure(ctx, raw)
}

func (d *Driver) StartLogin(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.StartClaudeLoginForInstance(ctx, instanceID)
	return agentproto.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) SubmitAuthCallback(_ context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) CancelLogin(ctx context.Context) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.CancelClaudeLogin(ctx)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) Logout(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.LogoutClaudeForInstance(ctx, instanceID)
	return agentproto.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, _ bool) ([]agentproto.ExternalThreadCandidate, error) {
	if d == nil || d.rt == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return d.ListExternalClaudeThreads(ctx, projectID)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	if d == nil || d.rt == nil {
		return 0, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.SyncExternalClaudeThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d == nil || d.rt == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.HydrateClaudeDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.rt == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.LoadClaudeDriverTurns(ctx, sess)
}

func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.ForkClaudeDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) RollbackSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, numTurns uint32) (agentproto.HydrateResult, error) {
	if d == nil || d.rt == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.rollbackClaudeSession(ctx, sess, numTurns)
}

func (d *Driver) RevertSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, beforeTurnID string) (agentproto.HydrateResult, error) {
	if d == nil || d.rt == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.revertClaudeSession(ctx, sess, beforeTurnID)
}

func (d *Driver) RewindNativeThread(_ context.Context, _ agentproto.Session, _ agentproto.Project, _ string, _ uint32) bool {
	return false
}

func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project) error {
	if d == nil || d.rt == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.CompactClaudeDriverSession(ctx, sess)
}

func (d *Driver) UpsertInstance(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var inst agentproto.ClaudeAccountInstance
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &inst); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.UpsertClaudeInstance(ctx, inst)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) RemoveInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.RemoveClaudeInstance(ctx, id)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) SelectInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.rt == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.SelectClaudeInstance(ctx, id)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) ReconnectMCPServer(ctx context.Context, sessionID, serverName string) error {
	if d == nil || d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.ReconnectClaudeMCPServer(ctx, sessionID, serverName)
}

func (d *Driver) AuthenticateMCPServer(ctx context.Context, sessionID, serverName string) (string, error) {
	if d == nil || d.svc == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return d.AuthenticateClaudeMCPServer(ctx, sessionID, serverName)
}

func (d *Driver) SubmitMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error {
	if d == nil || d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.SubmitClaudeMCPOAuthCallback(ctx, sessionID, serverName, callbackURL)
}

func (d *Driver) StopTask(ctx context.Context, sessionID, taskID string) error {
	if d == nil || d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.StopClaudeTask(ctx, sessionID, taskID)
}

func (d *Driver) ListSkillsForInstance(ctx context.Context, instanceID, cwd string) ([]agentproto.SkillMeta, error) {
	if d != nil && d.skillCatalogInst != nil {
		return d.skillCatalogInst(ctx, instanceID, cwd)
	}
	if d != nil && d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	if d != nil && d.rt != nil {
		return listDriverSkillsForInstance(d, instanceID, cwd), nil
	}
	return d.ListSkills(ctx, cwd)
}

func (d *Driver) CachedUsageLimits() []kongproto.ProviderAccountLimits {
	if d == nil || d.rt == nil {
		return nil
	}
	return d.ClaudeUsageLimitsSnapshots()
}

func (d *Driver) ResolveConfigDirForInstance(instanceID string) string {
	if d == nil || d.rt == nil {
		return ""
	}
	return d.ResolveClaudeConfigDirForInstance(instanceID)
}

func (d *Driver) AllConfigDirs() []string {
	if d == nil || d.rt == nil {
		return nil
	}
	return d.ClaudeConfigDirs()
}

func (d *Driver) GenerateSessionTitle(ctx context.Context, sess agentproto.Session, force bool) (string, error) {
	if d == nil || d.rt == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return d.GenerateClaudeSessionTitle(ctx, sess, force)
}

func (d *Driver) ResolveResumeSessionAt(sess agentproto.Session, keptTurnCount int) string {
	claudeTID := sess.NativeThreadIDForEngine(agentproto.EngineClaude)
	if claudeTID == "" {
		return ""
	}
	cfgDir := d.ResolveConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	return ResolveClaudeResumeSessionAt(cfgDir, claudeTID, keptTurnCount)
}

func (d *Driver) InvalidateProbeCache() {
	if d == nil || d.rt == nil {
		return
	}
	d.invalidateClaudeProbeCacheForExtensions()
}

func (d *Driver) OnExternalCLIBinaryChanged() {
	if d == nil || d.rt == nil {
		return
	}
	d.rt.mu.Lock()
	d.cancelClaudeStatusRefreshesLocked()
	d.rt.mu.Unlock()
}

func (d *Driver) OnExternalCLIBinaryStateChanged(st agentproto.ProviderBinaryState) {
	if d == nil || d.rt == nil {
		return
	}
	if st.Phase == "" || st.Phase == agentproto.BinaryPhaseIdle {
		d.rt.mu.Lock()
		changed := d.rt.cachedProbe == nil || d.rt.cachedProbe.Installed != st.Installed || strings.TrimSpace(d.rt.cachedProbe.BinaryPath) != strings.TrimSpace(st.ExecutablePath)
		d.rt.mu.Unlock()
		if changed {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), claudeProbeTimeout)
				defer cancel()
				_, _ = d.RefreshClaudeStatus(ctx, true)
			}()
		}
	}
}

func (d *Driver) OnTurnSettled(sess agentproto.Session) {
	if d == nil || d.rt == nil {
		return
	}
	d.scheduleClaudeIdleCompactionTimer(sess.ID)
}
