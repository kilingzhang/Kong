//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
)

var (
	_ agentsvc.CapabilitiesProvider      = (*Driver)(nil)
	_ agentsvc.SessionTurnPrepHook       = (*Driver)(nil)
	_ agentsvc.StatusProvider            = (*Driver)(nil)
	_ agentsvc.AuthProvider              = (*Driver)(nil)
	_ agentsvc.ExternalSessionProvider   = (*Driver)(nil)
	_ agentsvc.HistoryProvider           = (*Driver)(nil)
	_ agentsvc.CompactableDriver         = (*Driver)(nil)
	_ agentsvc.InstanceManagerProvider   = (*Driver)(nil)
	_ agentsvc.SessionMCPController      = (*Driver)(nil)
	_ agentsvc.BackgroundTaskController  = (*Driver)(nil)
	_ agentsvc.PermissionRuleInspector   = (*Driver)(nil)
	_ agentsvc.TextGeneratorProvider     = (*Driver)(nil)
	_ agentsvc.SkillsForInstanceProvider = (*Driver)(nil)
)

// Capabilities advertises Claude Code stream-json runtime capabilities.
func (d *Driver) Capabilities() agentsvc.ProviderCapabilities {
	return agentsvc.ProviderCapabilities{
		SupportsNonDestructiveSteer:  true,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           false,
		SupportsManualCompact:        true,
		DriverManagedTurnLifecycle:   false,
	}
}

// BeforeTurnPrepare cancels any pending idle compaction timer and fills ResumeAtTurnID
// from persisted Claude history before opening or resuming a session.
func (d *Driver) BeforeTurnPrepare(_ context.Context, sess agentsvc.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.svc == nil {
		return
	}
	d.svc.PrepareClaudeTurnOpen(sess.ID, cfg)
}

func (d *Driver) Status(ctx context.Context, opts agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if strings.TrimSpace(opts.InstanceID) != "" {
		return agentsvc.BuildClaudeProviderStatusSnapshot(opts.InstanceID, d.svc.ClaudeStatusForInstance(ctx, opts.InstanceID)), nil
	}
	return agentsvc.BuildClaudeProviderStatusSnapshot("", d.svc.ClaudeStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, opts agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var (
		st  agentsvc.ClaudeStatus
		err error
	)
	inst := strings.TrimSpace(opts.InstanceID)
	switch {
	case inst != "":
		st, err = d.svc.RefreshClaudeStatusForInstance(ctx, inst, opts.Force || opts.RefreshModels)
	case opts.RefreshModels:
		st, err = d.svc.RefreshClaudeModels(ctx)
	default:
		st, err = d.svc.RefreshClaudeStatus(ctx, opts.Force)
	}
	snap := agentsvc.BuildClaudeProviderStatusSnapshot(inst, st)
	if err != nil && st.Installed {
		return snap, nil
	}
	return snap, err
}

func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var cfg agentsvc.ClaudeConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return agentsvc.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.ConfigureClaude(ctx, cfg)
	return agentsvc.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	return d.Configure(ctx, raw)
}

func (d *Driver) StartLogin(ctx context.Context, instanceID string) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.StartClaudeLoginForInstance(ctx, instanceID)
	return agentsvc.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) SubmitAuthCallback(_ context.Context, _ string) (agentsvc.ProviderStatusSnapshot, error) {
	return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) CancelLogin(ctx context.Context) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.CancelClaudeLogin(ctx)
	return agentsvc.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) Logout(ctx context.Context, instanceID string) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.LogoutClaudeForInstance(ctx, instanceID)
	return agentsvc.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, _ bool) ([]agentsvc.ExternalThreadCandidate, error) {
	if d.svc == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ListExternalClaudeThreads(ctx, projectID)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentsvc.IndexSnapshot, error) {
	if d.svc == nil {
		return 0, agentsvc.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.SyncExternalClaudeThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project, _ []agentsvc.KnownTurnFingerprint) (agentsvc.HydrateResult, error) {
	if d.svc == nil {
		return agentsvc.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateClaudeDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadClaudeDriverTurns(ctx, sess)
}

func (d *Driver) ForkSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, opts agentsvc.ForkSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error) {
	if d.svc == nil {
		return agentsvc.Session{}, agentsvc.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ForkClaudeDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CompactClaudeDriverSession(ctx, sess)
}

func (d *Driver) UpsertInstance(ctx context.Context, raw json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var inst agentsvc.ClaudeAccountInstance
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &inst); err != nil {
			return agentsvc.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.UpsertClaudeInstance(ctx, inst)
	return agentsvc.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) RemoveInstance(ctx context.Context, id string) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.RemoveClaudeInstance(ctx, id)
	return agentsvc.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) SelectInstance(ctx context.Context, id string) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.SelectClaudeInstance(ctx, id)
	return agentsvc.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) MCPServerStatus(ctx context.Context, sessionID string) ([]agentsvc.ClaudeMCPServerStatus, error) {
	if d.svc == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ClaudeMCPServerStatus(ctx, sessionID)
}

func (d *Driver) ReconnectMCPServer(ctx context.Context, sessionID, serverName string) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ReconnectClaudeMCPServer(ctx, sessionID, serverName)
}

func (d *Driver) AuthenticateMCPServer(ctx context.Context, sessionID, serverName string) (string, error) {
	if d.svc == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return d.svc.AuthenticateClaudeMCPServer(ctx, sessionID, serverName)
}

func (d *Driver) SubmitMCPOAuthCallback(ctx context.Context, sessionID, serverName, callbackURL string) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.SubmitClaudeMCPOAuthCallback(ctx, sessionID, serverName, callbackURL)
}

func (d *Driver) StopTask(ctx context.Context, sessionID, taskID string) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.StopClaudeTask(ctx, sessionID, taskID)
}

func (d *Driver) PermissionRules(ctx context.Context, sessionID string) ([]agentsvc.ClaudePermissionRule, error) {
	if d.svc == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ClaudePermissionRules(ctx, sessionID)
}

func (d *Driver) GenerateText(ctx context.Context, req agentsvc.ProviderTextGenRequest) (agentsvc.ProviderTextGenResult, error) {
	if d.svc == nil {
		return agentsvc.ProviderTextGenResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.GenerateClaudeText(ctx, req)
}

func (d *Driver) ListSkillsForInstance(ctx context.Context, instanceID, cwd string) ([]agentsvc.SkillMeta, error) {
	if d.svc != nil {
		return d.svc.ListClaudeSkillsForInstance(ctx, instanceID, cwd)
	}
	if d.skillCatalogInst != nil {
		return d.skillCatalogInst(ctx, instanceID, cwd)
	}
	return d.ListSkills(ctx, cwd)
}
