//go:build !ios && !android

package pi

import (
	"context"

	"kong/internal/agentsvc"
)

// Capabilities reports runtime capabilities for native Pi RPC sessions.
func (d *Driver) Capabilities() agentsvc.ProviderCapabilities {
	return agentsvc.ProviderCapabilities{
		SupportsNonDestructiveSteer:  false,
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           false,
		SupportsManualCompact:        true,
	}
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project, _ []agentsvc.KnownTurnFingerprint) (agentsvc.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateACPDriverSession(ctx, sess)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentsvc.Session, _ agentsvc.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadACPDriverTurns(ctx, sess)
}

func (d *Driver) ForkSession(ctx context.Context, sess agentsvc.Session, proj agentsvc.Project, opts agentsvc.ForkSessionOptions) (agentsvc.Session, agentsvc.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.Session{}, agentsvc.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ForkACPDriverSession(ctx, sess, proj, opts)
}
