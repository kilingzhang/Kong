//go:build !ios && !android

package acp

import (
	"context"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

var _ agentsvc.SessionRollbackDriver = (*Driver)(nil)

// Capabilities reports runtime capabilities for standard ACP stdio backends.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{
		SupportsInSessionModelSwitch: true,
		SupportsDynamicMCP:           true,
	}
}

// HasCustomTransportFactory reports whether this ACP driver was constructed with a test
// TransportFactory override.
func (d *Driver) HasCustomTransportFactory() bool {
	return d != nil && d.factory != nil
}

func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateLocalSession(ctx, sess, agentsvc.LocalHistoryNamespaceACP)
}

func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadLocalHistorySnapshot(agentsvc.LocalHistoryNamespaceACP, sess, ""), nil
}

func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d == nil || d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ForkLocalHistorySession(ctx, sess, proj, agentsvc.LocalHistoryNamespaceACP, opts, d.svc.NativeDriverForkFn(sess, proj, true, agentproto.DriverACP))
}

func (d *Driver) RollbackSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, numTurns uint32) (agentproto.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.RollbackLocalHistorySession(ctx, sess, agentsvc.LocalHistoryNamespaceACP, numTurns)
}

func (d *Driver) RevertSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, beforeTurnID string) (agentproto.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.RevertLocalHistorySession(ctx, sess, agentsvc.LocalHistoryNamespaceACP, "ACP", beforeTurnID)
}

func (d *Driver) RewindNativeThread(_ context.Context, _ agentproto.Session, _ agentproto.Project, _ string, _ uint32) bool {
	return false
}
