//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"

	"kong/internal/agentsvc"
)

// Capabilities declares Codex runtime capabilities so core session orchestration never switches on engine names.
func (d *Driver) Capabilities() agentsvc.ProviderCapabilities {
	return agentsvc.ProviderCapabilities{
		SupportsNonDestructiveSteer:  true,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
		SupportsNativeFork:           true,
		SupportsManualCompact:        true,
		DriverManagedTurnLifecycle:   d != nil && d.svc != nil,
	}
}

func (d *Driver) Status(ctx context.Context, opts agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if opts.Cached {
		return agentsvc.BuildCodexProviderStatusSnapshot(d.svc.CachedStatus(ctx)), nil
	}
	return agentsvc.BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, _ agentsvc.ProviderStatusOptions) (agentsvc.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return agentsvc.BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *Driver) Configure(_ context.Context, _ json.RawMessage) (agentsvc.ProviderStatusSnapshot, error) {
	return agentsvc.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) BinaryStatus(ctx context.Context) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CodexBinaryStatus(ctx), nil
}

func (d *Driver) ConfigureBinary(ctx context.Context, cfg agentsvc.CodexBinaryConfig) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ConfigureCodexBinary(ctx, cfg)
}

func (d *Driver) CheckBinaryUpdates(ctx context.Context) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CheckCodexBinaryUpdates(ctx)
}

func (d *Driver) AutoCheckBinary(ctx context.Context, force bool) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.MaybeAutoCheckCodexBinary(ctx, force)
}

func (d *Driver) StartBinaryInstall(ctx context.Context, opts agentsvc.CodexInstallOptions) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.StartCodexBinaryInstall(ctx, opts)
}

func (d *Driver) StartBinaryUpdate(ctx context.Context) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.StartCodexBinaryUpdate(ctx)
}

func (d *Driver) CancelBinaryOp(ctx context.Context, operationID string) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CancelCodexBinaryInstall(ctx, operationID)
}

func (d *Driver) UninstallBinary(ctx context.Context) (agentsvc.CodexBinaryState, error) {
	if d.svc == nil {
		return agentsvc.CodexBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.UninstallCLIRuntime(ctx, agentsvc.EngineCodex)
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, known []agentsvc.KnownTurnFingerprint) (agentsvc.HydrateResult, error) {
	if d.svc == nil {
		return agentsvc.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateCodexDriverSession(ctx, sess, proj, known)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, opts agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadCodexDriverTurns(ctx, sess, proj, opts)
}

func (d *Driver) ForkSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, opts agentsvc.ForkSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error) {
	if d.svc == nil {
		return agentsvc.Session{}, agentsvc.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ForkCodexDriverSession(ctx, sess, proj, opts)
}

func (d *Driver) SampleHandoff(ctx context.Context, req agentsvc.ProviderHandoffRequest) (string, error) {
	if d.svc == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return d.svc.SampleCodexDriverHandoff(ctx, req)
}

func (d *Driver) CompactSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project) error {
	if d.svc == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CompactCodexDriverSession(ctx, sess, proj)
}

func (d *Driver) InterruptSession(ctx context.Context, sess agentsvc.Session) error {
	if d.svc == nil {
		return nil
	}
	return d.svc.InterruptCodexDriverTurn(ctx, sess.ID)
}
