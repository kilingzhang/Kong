//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
)

func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	return d.currentCapabilities()
}

func (d *Driver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (agentproto.RuntimeModeLimitsResponse, error) {
	return agentproto.RuntimeModeLimitsResponse{
		Driver:         agentproto.EngineAntigravity,
		InstanceID:     strings.TrimSpace(instanceID),
		Cwd:            strings.TrimSpace(cwd),
		SupportedModes: d.antigravitySupportedRuntimeModes(),
	}, nil
}

func (d *Driver) Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if opts.RefreshModels || opts.Force {
		return d.RefreshStatus(ctx, opts)
	}
	return agentproto.BuildAntigravityProviderStatusSnapshot(d.antigravityStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	_ = opts
	st, err := d.refreshModels(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Configure(ctx context.Context, rawCfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.ConfigureAuth(ctx, rawCfg)
}

func (d *Driver) BinaryStatus(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.binaryStatus(ctx), nil
}

func (d *Driver) ConfigureBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	return d.configureBinary(ctx, cfg)
}

func (d *Driver) CheckBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.checkBinaryUpdates(ctx)
}

func (d *Driver) AutoCheckBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	return d.autoCheckBinary(ctx, force)
}

func (d *Driver) StartBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	return d.startBinaryInstall(ctx, opts)
}

func (d *Driver) StartBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.startBinaryUpdate(ctx)
}

func (d *Driver) CancelBinaryOp(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	return d.cancelBinaryInstall(ctx, operationID)
}

func (d *Driver) UninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	return d.uninstallBinary(ctx)
}

func (d *Driver) ConfigureAuth(ctx context.Context, rawCfg json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	var cfg agentproto.AntigravityAuthConfig
	if len(rawCfg) > 0 {
		if err := json.Unmarshal(rawCfg, &cfg); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.configureAuth(ctx, cfg)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) StartLogin(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	st, err := d.startLogin(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) SubmitAuthCallback(ctx context.Context, callbackURL string) (agentproto.ProviderStatusSnapshot, error) {
	st, err := d.SubmitAntigravityAuthCallback(ctx, callbackURL)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) CancelLogin(ctx context.Context) (agentproto.ProviderStatusSnapshot, error) {
	st, err := d.cancelLogin(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Logout(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	st, err := d.logout(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	return d.listExternalThreads(ctx, projectID, includeArchived)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	return d.syncExternalThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	return d.hydrateAntigravitySession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	return d.loadAntigravityPersistedHistory(sess), nil
}

func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return d.forkAntigravitySession(ctx, sess, proj, opts)
}

func (d *Driver) RollbackSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, numTurns uint32) (agentproto.HydrateResult, error) {
	return d.rollbackAntigravitySession(ctx, sess, numTurns)
}

func (d *Driver) RevertSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, beforeTurnID string) (agentproto.HydrateResult, error) {
	return d.revertAntigravitySession(ctx, sess, beforeTurnID)
}

func (d *Driver) RewindNativeThread(_ context.Context, _ agentproto.Session, _ agentproto.Project, _ string, _ uint32) bool {
	return false
}

func (d *Driver) SampleHandoff(ctx context.Context, req agentsvc.ProviderHandoffRequest) (string, error) {
	return d.sampleThreadHandoff(ctx, req.Session, req.Project, strings.TrimSpace(req.Binding.NativeThreadID), req.Prompt)
}

func (d *Driver) InterruptSession(ctx context.Context, sess agentproto.Session) error {
	return d.interruptAntigravityTurn(ctx, sess)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project) error {
	if d == nil || d.svc == nil || !d.antigravitySupportsManualCompact() {
		return errors.New("Antigravity manages conversation context automatically")
	}
	_, _, err := d.svc.StartTurnWithOptions(ctx, sess.ID, "/compact", agentproto.TurnOptions{SkipTranslation: true})
	return err
}

func (d *Driver) ListModels(ctx context.Context, _ string) ([]agentproto.ModelOption, error) {
	st := d.antigravityStatus(ctx)
	return agentproto.CloneModelOptions(st.Models), nil
}

func (d *Driver) ListSkills(_ context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	if d.svc == nil {
		return nil, nil
	}
	return d.svc.ListLocalAndAntigravitySkills(cwd), nil
}
