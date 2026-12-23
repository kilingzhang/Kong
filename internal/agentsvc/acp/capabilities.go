//go:build !ios && !android

package acp

import (
	"context"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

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
