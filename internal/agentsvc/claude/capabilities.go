//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentproto"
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
	_ agentsvc.TextGeneratorProvider     = (*Driver)(nil)
	_ agentsvc.SkillsForInstanceProvider = (*Driver)(nil)
)

// Capabilities advertises Claude Code stream-json runtime capabilities.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineClaude)
}

// BeforeTurnPrepare cancels any pending idle compaction timer and fills ResumeAtTurnID
// from persisted Claude history before opening or resuming a session.
func (d *Driver) BeforeTurnPrepare(_ context.Context, sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.svc == nil {
		return
	}
	d.svc.PrepareClaudeTurnOpen(sess.ID, cfg)
}

func (d *Driver) Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if strings.TrimSpace(opts.InstanceID) != "" {
		return agentproto.BuildClaudeProviderStatusSnapshot(opts.InstanceID, d.svc.ClaudeStatusForInstance(ctx, opts.InstanceID)), nil
	}
	return agentproto.BuildClaudeProviderStatusSnapshot("", d.svc.ClaudeStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var (
		st  agentproto.ClaudeStatus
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
	snap := agentproto.BuildClaudeProviderStatusSnapshot(inst, st)
	if err != nil && st.Installed {
		return snap, nil
	}
	return snap, err
}

func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var cfg agentproto.ClaudeConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.ConfigureClaude(ctx, cfg)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.Configure(ctx, raw)
}

func (d *Driver) StartLogin(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.StartClaudeLoginForInstance(ctx, instanceID)
	return agentproto.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) SubmitAuthCallback(_ context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) CancelLogin(ctx context.Context) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.CancelClaudeLogin(ctx)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) Logout(ctx context.Context, instanceID string) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.LogoutClaudeForInstance(ctx, instanceID)
	return agentproto.BuildClaudeProviderStatusSnapshot(instanceID, st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, _ bool) ([]agentproto.ExternalThreadCandidate, error) {
	if d.svc == nil {
		return nil, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ListExternalClaudeThreads(ctx, projectID)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	if d.svc == nil {
		return 0, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.SyncExternalClaudeThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateClaudeDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadClaudeDriverTurns(ctx, sess)
}

func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ForkClaudeDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CompactClaudeDriverSession(ctx, sess)
}

func (d *Driver) UpsertInstance(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	var inst agentproto.ClaudeAccountInstance
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &inst); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.UpsertClaudeInstance(ctx, inst)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) RemoveInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.RemoveClaudeInstance(ctx, id)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
}

func (d *Driver) SelectInstance(ctx context.Context, id string) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	st, err := d.svc.SelectClaudeInstance(ctx, id)
	return agentproto.BuildClaudeProviderStatusSnapshot("", st), err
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

func (d *Driver) ListSkillsForInstance(ctx context.Context, instanceID, cwd string) ([]agentproto.SkillMeta, error) {
	if d.skillCatalogInst != nil {
		return d.skillCatalogInst(ctx, instanceID, cwd)
	}
	if d.skillCatalog != nil {
		return d.skillCatalog(ctx, cwd)
	}
	if d.svc != nil {
		return listDriverSkillsForInstance(d.svc, instanceID, cwd), nil
	}
	return d.ListSkills(ctx, cwd)
}
