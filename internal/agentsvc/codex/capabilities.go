//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

package codex

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// Capabilities declares Codex runtime capabilities so core session orchestration never switches on engine names.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineCodex)
}

func (d *Driver) Status(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if opts.Cached {
		return agentproto.BuildCodexProviderStatusSnapshot(d.svc.CachedStatus(ctx)), nil
	}
	return agentproto.BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *Driver) RefreshStatus(ctx context.Context, _ agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d.svc == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return agentproto.BuildCodexProviderStatusSnapshot(d.svc.Status(ctx)), nil
}

func (d *Driver) Configure(_ context.Context, _ json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
}

func (d *Driver) BinaryStatus(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ManagedProviderBinaryStatus(ctx), nil
}

func (d *Driver) ConfigureBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.ConfigureManagedProviderBinary(ctx, cfg)
}

func (d *Driver) CheckBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CheckManagedProviderBinaryUpdates(ctx)
}

func (d *Driver) AutoCheckBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.MaybeAutoCheckManagedProviderBinary(ctx, force)
}

func (d *Driver) StartBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.StartManagedProviderBinaryInstall(ctx, opts)
}

func (d *Driver) StartBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.StartManagedProviderBinaryUpdate(ctx)
}

func (d *Driver) CancelBinaryOp(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.CancelManagedProviderBinaryInstall(ctx, operationID)
}

func (d *Driver) UninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if d.svc == nil {
		return agentproto.ProviderBinaryState{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.UninstallCLIRuntime(ctx, agentproto.EngineCodex)
}

// InterruptSession interrupts an active turn for sess across both parent and native subagent descendants.
func (d *Driver) InterruptSession(ctx context.Context, sess agentproto.Session) error {
	if d.svc == nil {
		if reg := d.resolveSessionByIDOrThread(sess.ID, sess.ActiveNativeThreadID()); reg != nil {
			return reg.InterruptTurn(ctx, "")
		}
		return nil
	}
	activeTurn := d.svc.ActiveTurnForSession(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if threadID != "" {
		d.svc.MarkAncestorTurnInterrupted(threadID, activeTurn)
	}
	d.svc.CancelPendingRequestsForSession(sess.ID, "cancelled")
	turnID, queued := d.svc.ActiveOrRequestInterrupt(sess.ID)
	d.svc.InterruptSubagentDescendants(ctx, sess.ID)
	if reg := d.resolveSessionByIDOrThread(sess.ID, threadID); reg != nil {
		reg.clearActiveTurn()
	}
	if queued || threadID == "" || turnID == "" {
		return nil
	}
	proc, _, ok := d.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return nil
	}
	_, err := proc.Client.Turn.Interrupt(ctx, protocol.TurnInterruptParams{
		ThreadID: threadID,
		TurnID:   turnID,
	})
	return err
}

func normalizedTurnStatus(st protocol.TurnStatus) string {
	switch strings.ToLower(strings.TrimSpace(string(st))) {
	case "failed":
		return "failed"
	case "interrupted":
		return "interrupted"
	default:
		return "completed"
	}
}
