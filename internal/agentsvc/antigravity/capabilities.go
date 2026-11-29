//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// Capabilities advertises live Antigravity runtime capabilities.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	caps := agentproto.DefaultCapabilitiesForEngine(agentproto.EngineAntigravity)
	if d != nil && d.svc != nil {
		caps.SupportsNonDestructiveSteer = d.svc.AntigravitySupportsNonDestructiveSteer()
		caps.SupportsManualCompact = d.svc.AntigravitySupportsManualCompact()
	}
	return caps
}

func (d *Driver) Status(ctx context.Context, _ agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	return agentproto.BuildAntigravityProviderStatusSnapshot(d.svc.AntigravityStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, _ agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.RefreshAntigravityModels(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return d.ConfigureAuth(ctx, raw)
}

func (d *Driver) BinaryStatus(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.AntigravityBinaryStatus(ctx), nil
}

func (d *Driver) ConfigureBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.ConfigureAntigravityBinary(ctx, cfg)
}

func (d *Driver) CheckBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CheckAntigravityBinaryUpdates(ctx)
}

func (d *Driver) AutoCheckBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.MaybeAutoCheckAntigravityBinary(ctx, force)
}

func (d *Driver) StartBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryInstall(ctx, opts)
}

func (d *Driver) StartBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryUpdate(ctx)
}

func (d *Driver) CancelBinaryOp(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CancelAntigravityBinaryInstall(ctx, operationID)
}

func (d *Driver) UninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.UninstallCLIRuntime(ctx, agentproto.EngineAntigravity)
}

func (d *Driver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	var cfg agentproto.AntigravityAuthConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.ConfigureAntigravityAuth(ctx, cfg)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) StartLogin(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.StartAntigravityLogin(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) SubmitAuthCallback(ctx context.Context, callbackURL string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.SubmitAntigravityAuthCallback(ctx, callbackURL)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) CancelLogin(ctx context.Context) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.CancelAntigravityLogin(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Logout(ctx context.Context, _ string) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.LogoutAntigravity(ctx)
	return agentproto.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentproto.ExternalThreadCandidate, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.ListExternalAntigravityThreads(ctx, projectID, includeArchived)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentproto.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return 0, agentproto.IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.SyncExternalAntigravityThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentproto.HydrateResult{}, errors.New("antigravity service unavailable")
	}
	return d.svc.HydrateAntigravityDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(_ context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HistorySnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.LoadAntigravityDriverTurns(sess), nil
}

func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.ForkAntigravityDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) SampleHandoff(ctx context.Context, req agentsvc.ProviderHandoffRequest) (string, error) {
	if d == nil || d.svc == nil {
		return "", errors.New("antigravity service unavailable")
	}
	return d.svc.SampleAntigravityDriverHandoff(ctx, req)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project) error {
	if d == nil || d.svc == nil || !d.svc.AntigravitySupportsManualCompact() {
		return errors.New("Antigravity manages conversation context automatically")
	}
	_, _, err := d.svc.StartTurnWithOptions(ctx, sess.ID, "/compact", agentproto.TurnOptions{SkipTranslation: true})
	return err
}

func (d *Driver) InterruptSession(ctx context.Context, sess agentproto.Session) error {
	if d == nil || d.svc == nil {
		return nil
	}
	return d.svc.InterruptAntigravityDriverTurn(ctx, sess)
}

func (d *Driver) ListModels(ctx context.Context, _ string) ([]agentproto.ModelOption, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	st := d.svc.AntigravityStatus(ctx)
	return agentproto.CloneModelOptions(st.Models), nil
}

func (d *Driver) ListSkills(_ context.Context, cwd string) ([]agentproto.SkillMeta, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.ListAntigravityDriverSkills(cwd), nil
}

func (d *Driver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (agentproto.RuntimeModeLimitsResponse, error) {
	if d == nil || d.svc == nil {
		return agentproto.RuntimeModeLimitsResponse{}, errors.New("antigravity service unavailable")
	}
	return agentproto.RuntimeModeLimitsResponse{
		Driver:         agentproto.EngineAntigravity,
		InstanceID:     strings.TrimSpace(instanceID),
		Cwd:            strings.TrimSpace(cwd),
		SupportedModes: d.svc.AntigravitySupportedRuntimeModes(),
	}, nil
}
