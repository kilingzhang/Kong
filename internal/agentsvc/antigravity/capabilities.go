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
	caps := agentproto.DefaultCapabilitiesForEngine(agentsvc.EngineAntigravity)
	if d != nil && d.svc != nil {
		caps.SupportsNonDestructiveSteer = d.svc.AntigravitySupportsNonDestructiveSteer()
		caps.SupportsManualCompact = d.svc.AntigravitySupportsManualCompact()
	}
	return caps
}

func (d *Driver) Status(ctx context.Context, _ agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	return agentsvc.BuildAntigravityProviderStatusSnapshot(d.svc.AntigravityStatus(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, _ agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.RefreshAntigravityModels(ctx)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	return d.ConfigureAuth(ctx, raw)
}

func (d *Driver) BinaryStatus(ctx context.Context) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.AntigravityBinaryStatus(ctx), nil
}

func (d *Driver) ConfigureBinary(ctx context.Context, cfg agentsvc.ProviderBinaryConfig) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.ConfigureAntigravityBinary(ctx, cfg)
}

func (d *Driver) CheckBinaryUpdates(ctx context.Context) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CheckAntigravityBinaryUpdates(ctx)
}

func (d *Driver) AutoCheckBinary(ctx context.Context, force bool) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.MaybeAutoCheckAntigravityBinary(ctx, force)
}

func (d *Driver) StartBinaryInstall(ctx context.Context, opts agentsvc.ProviderInstallOptions) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryInstall(ctx, opts)
}

func (d *Driver) StartBinaryUpdate(ctx context.Context) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.StartAntigravityBinaryUpdate(ctx)
}

func (d *Driver) CancelBinaryOp(ctx context.Context, operationID string) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.CancelAntigravityBinaryInstall(ctx, operationID)
}

func (d *Driver) UninstallBinary(ctx context.Context) (agentsvc.ProviderBinaryState, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderBinaryState{}, errors.New("antigravity service unavailable")
	}
	return d.svc.UninstallCLIRuntime(ctx, agentsvc.EngineAntigravity)
}

func (d *Driver) ConfigureAuth(ctx context.Context, raw json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	var cfg agentsvc.AntigravityAuthConfig
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return agentsvc.ProviderStatusSnapshot{}, err
		}
	}
	st, err := d.svc.ConfigureAntigravityAuth(ctx, cfg)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) StartLogin(ctx context.Context, _ string) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.StartAntigravityLogin(ctx)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) SubmitAuthCallback(ctx context.Context, callbackURL string) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.SubmitAntigravityAuthCallback(ctx, callbackURL)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) CancelLogin(ctx context.Context) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.CancelAntigravityLogin(ctx)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) Logout(ctx context.Context, _ string) (agentsvc.ProviderStatusSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, errors.New("antigravity service unavailable")
	}
	st, err := d.svc.LogoutAntigravity(ctx)
	return agentsvc.BuildAntigravityProviderStatusSnapshot(st), err
}

func (d *Driver) ListExternalThreads(ctx context.Context, projectID string, includeArchived bool) ([]agentsvc.ExternalThreadCandidate, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.ListExternalAntigravityThreads(ctx, projectID, includeArchived)
}

func (d *Driver) SyncExternalThreads(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, agentsvc.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return 0, agentsvc.IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.SyncExternalAntigravityThreadsSelected(ctx, projectID, includeArchived, threadIDs)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project, _ []agentsvc.KnownTurnFingerprint) (agentsvc.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HydrateResult{}, errors.New("antigravity service unavailable")
	}
	return d.svc.HydrateAntigravityDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(_ context.Context, sess agentsvc.Session, _ agentsvc.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HistorySnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.LoadAntigravityDriverTurns(sess), nil
}

func (d *Driver) ForkSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, opts agentsvc.ForkSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.Session{}, agentsvc.IndexSnapshot{}, errors.New("antigravity service unavailable")
	}
	return d.svc.ForkAntigravityDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) SampleHandoff(ctx context.Context, req agentsvc.ProviderHandoffRequest) (string, error) {
	if d == nil || d.svc == nil {
		return "", errors.New("antigravity service unavailable")
	}
	return d.svc.SampleAntigravityDriverHandoff(ctx, req)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project) error {
	if d == nil || d.svc == nil || !d.svc.AntigravitySupportsManualCompact() {
		return errors.New("Antigravity manages conversation context automatically")
	}
	_, _, err := d.svc.StartTurnWithOptions(ctx, sess.ID, "/compact", agentsvc.TurnOptions{SkipTranslation: true})
	return err
}

func (d *Driver) InterruptSession(ctx context.Context, sess agentsvc.Session) error {
	if d == nil || d.svc == nil {
		return nil
	}
	return d.svc.InterruptAntigravityDriverTurn(ctx, sess)
}

func (d *Driver) ListModels(ctx context.Context, _ string) ([]agentsvc.ModelOption, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	st := d.svc.AntigravityStatus(ctx)
	return agentsvc.CloneModelOptions(st.Models), nil
}

func (d *Driver) ListSkills(_ context.Context, cwd string) ([]agentsvc.SkillMeta, error) {
	if d == nil || d.svc == nil {
		return nil, errors.New("antigravity service unavailable")
	}
	return d.svc.ListAntigravityDriverSkills(cwd), nil
}

func (d *Driver) RuntimeModeLimits(_ context.Context, instanceID, cwd string) (agentsvc.RuntimeModeLimitsResponse, error) {
	if d == nil || d.svc == nil {
		return agentsvc.RuntimeModeLimitsResponse{}, errors.New("antigravity service unavailable")
	}
	return agentsvc.RuntimeModeLimitsResponse{
		Driver:         agentsvc.EngineAntigravity,
		InstanceID:     strings.TrimSpace(instanceID),
		Cwd:            strings.TrimSpace(cwd),
		SupportedModes: d.svc.AntigravitySupportedRuntimeModes(),
	}, nil
}
