//go:build !ios && !android

package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

func (d *Driver) uninstallBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	st := d.binaryStatus(ctx)
	if st.Source == agentproto.BinarySourceManaged && st.CanRemoveManaged {
		return d.uninstallManagedBinary(ctx)
	}
	if st.CanRemove {
		if st.ActiveSessionCount > 0 {
			return st, agentsvc.NewBinaryOpError("active_sessions", "Stop active Antigravity sessions before uninstalling.", nil)
		}
		d.agy.bin.mu.Lock()
		if d.isAgyPhaseActiveLocked() {
			busy := d.buildAntigravityBinaryStateLocked(ctx)
			d.agy.bin.mu.Unlock()
			return busy, agentsvc.NewBinaryOpError("remove_busy", "Finish or cancel the active Antigravity operation before uninstalling.", nil)
		}
		d.agy.bin.phase = agentproto.BinaryPhaseRemoving
		d.agy.bin.errorKind = ""
		d.agy.bin.errorDetail = ""
		d.agy.bin.progressLine = st.RemoveCommand
		d.agy.bin.mu.Unlock()
		d.broadcastCurrentAntigravityBinaryState(ctx)
		return d.svc.ExecuteResolvedRemoval(ctx, st,
			func() { d.invalidateAllAgyProbeCache() },
			func() agentproto.ProviderBinaryState { return d.binaryStatus(ctx) },
			func() {
				d.agy.bin.mu.Lock()
				d.agy.bin.phase = agentproto.BinaryPhaseIdle
				d.agy.bin.progressLine = ""
				d.agy.bin.errorKind = ""
				d.agy.bin.errorDetail = ""
				d.agy.bin.mu.Unlock()
			},
			func(detail string) {
				d.agy.bin.mu.Lock()
				d.agy.bin.phase = agentproto.BinaryPhaseFailed
				d.agy.bin.errorKind = "remove_failed"
				d.agy.bin.errorDetail = detail
				d.agy.bin.mu.Unlock()
			},
			d.maybeBroadcastAntigravityBinaryState,
		)
	}
	if st.CanRemoveManaged {
		return d.uninstallManagedBinary(ctx)
	}
	return st, agentsvc.NewBinaryOpError("remove_unavailable", "This Antigravity installation cannot be removed automatically.", nil)
}

func (d *Driver) OnSessionRenamed(context.Context, agentproto.Session, string) {}

func (d *Driver) OnSessionUnarchived(context.Context, agentproto.Session) {}

func (d *Driver) OnSessionArchived(ctx context.Context, sess agentproto.Session) {
	if tid := sess.NativeThreadIDForEngine(agentproto.EngineAntigravity); tid != "" {
		d.cleanupAntigravitySessionRuntime(ctx, sess.ID, tid)
		return
	}
	if sess.EffectiveEngine() == agentproto.EngineAntigravity {
		d.cleanupAntigravitySessionRuntime(ctx, sess.ID, sess.ActiveNativeThreadID())
	}
}

func (d *Driver) OnSessionDeleted(ctx context.Context, sess agentproto.Session) {
	for _, tid := range allAntigravityThreadIDs(sess) {
		d.cleanupAntigravitySessionRuntime(ctx, sess.ID, tid)
	}
}

func allAntigravityThreadIDs(sess agentproto.Session) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(tid string) {
		tid = trimSpace(tid)
		if tid != "" && !seen[tid] {
			seen[tid] = true
			out = append(out, tid)
		}
	}
	if tid := sess.NativeThreadIDForEngine(agentproto.EngineAntigravity); tid != "" {
		add(tid)
	}
	for _, pt := range sess.ProviderThreads {
		if agentproto.NormalizeEngine(pt.Driver) == agentproto.EngineAntigravity || pt.ProviderInstanceID == "acp:antigravity" {
			add(pt.NativeThreadID)
		}
	}
	return out
}
