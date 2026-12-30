//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"

	"kong/internal/agentproto"
)

// ErrSelectionSwitchRequiresRestart reports that a live provider recognized a
// selection change but cannot apply it inside the active turn. Callers should
// interrupt the turn and restart it with the newest selection.
var ErrSelectionSwitchRequiresRestart = errors.New("selection switch requires provider restart")

// liveProviderSelectionSnapshot captures the managed provider session's current
// selection. Steer handling uses it to decide whether an incoming message also
// changes the model or execution controls.
type liveProviderSelectionSnapshot struct {
	available   bool
	hostManaged bool
	engine      string
	profile     agentproto.ExecutionProfile
	caps        agentproto.ProviderCapabilities
}

func (s *Service) liveProviderSelection(sess agentproto.Session) liveProviderSelectionSnapshot {
	var snap liveProviderSelectionSnapshot
	if s == nil || sess.ID == "" {
		return snap
	}
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sess.ID]
	if managed != nil && managed.ps != nil && managed.ps.Alive() {
		snap.available = true
		snap.hostManaged = usesHostManagedTurnLifecycle(managed.ps)
		driverName := managed.driverName
		providerInstID := managed.providerInstID
		if strings.TrimSpace(driverName) == "" {
			driverName = sess.UserSelection.Driver
		}
		if strings.TrimSpace(providerInstID) == "" {
			providerInstID = sess.UserSelection.ProviderInstanceID
		}
		snap.profile = agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
			Driver:             driverName,
			ProviderInstanceID: providerInstID,
			Model:              managed.model,
			Effort:             managed.effort,
			ServiceTier:        managed.serviceTier,
			ContextWindow:      managed.contextWindow,
			AlwaysThinking:     cloneOptionalBool(managed.alwaysThinking),
			Ultracode:          managed.ultracode,
		})
		snap.caps = managed.caps
	}
	s.providers.providerMu.Unlock()
	if !snap.available {
		return snap
	}
	snap.engine = agentproto.EngineForProfile(snap.profile)
	if snap.caps == (agentproto.ProviderCapabilities{}) {
		if drv, ok := s.DriverForProfile(snap.profile); ok {
			snap.caps = CapabilitiesForDriver(drv)
		}
	}
	return snap
}

// steerTargetSelection resolves the selection a steer request would apply.
// Persisted PendingSelection is the base because it is newer than UserSelection.
func steerTargetSelection(sess agentproto.Session, opts agentproto.StartTurnOptions) agentproto.ExecutionProfile {
	out := sess.EffectiveUserSelection()
	prevEngine := agentproto.EngineForProfile(out)
	if raw := strings.TrimSpace(opts.Engine); raw != "" {
		nextEngine := agentproto.NormalizeEngine(raw)
		drv, inst := agentproto.DriverAndInstanceForEngine(nextEngine)
		if nextEngine != prevEngine {
			out.Driver = drv
			out.ProviderInstanceID = inst
			out.Model = ""
			out.Effort = ""
			out.ServiceTier = ""
			out.ContextWindow = ""
			out.AlwaysThinking = nil
			out.Ultracode = false
		} else if strings.TrimSpace(out.ProviderInstanceID) == "" {
			out.ProviderInstanceID = inst
		}
	}
	if v := strings.TrimSpace(opts.Model); opts.ForceModel || v != "" {
		// ForceModel makes the field authoritative even when it is empty, which
		// selects the provider default instead of inheriting the live model.
		out.Model = v
	}
	if v := strings.TrimSpace(opts.ReasoningEffort); v != "" {
		out.Effort = v
	}
	if v := strings.TrimSpace(opts.ServiceTier); v != "" {
		out.ServiceTier = v
	}
	if v := strings.TrimSpace(opts.ContextWindow); v != "" {
		out.ContextWindow = v
	}
	if opts.AlwaysThinking != nil {
		v := *opts.AlwaysThinking
		out.AlwaysThinking = &v
	}
	if opts.Ultracode {
		out.Ultracode = true
	}
	return agentproto.NormalizeExecutionProfile(out)
}

// startTurnOptionsWithSelection pins a resolved selection onto start options so
// an automatic continuation cannot fall back to a stale engine or model.
func startTurnOptionsWithSelection(opts agentproto.StartTurnOptions, target agentproto.ExecutionProfile) agentproto.StartTurnOptions {
	target = agentproto.NormalizeExecutionProfile(target)
	opts.Engine = agentproto.EngineForProfile(target)
	opts.Model = target.Model
	opts.ReasoningEffort = target.Effort
	opts.ServiceTier = target.ServiceTier
	opts.ContextWindow = target.ContextWindow
	opts.AlwaysThinking = cloneOptionalBool(target.AlwaysThinking)
	opts.Ultracode = target.Ultracode
	return opts
}

func (s *Service) resolveProviderTurnModel(
	ctx context.Context,
	drv providerModelLister,
	profile agentproto.ExecutionProfile,
	cwd string,
	explicit bool,
) (string, bool, error) {
	model := strings.TrimSpace(profile.Model)
	if model != "" {
		return model, explicit, nil
	}
	resolved, err := ResolveDefaultModelForProvider(ctx, drv, profile.ProviderInstanceID, cwd)
	if err != nil {
		if explicit {
			return "", true, err
		}
		return "", false, nil
	}
	return resolved, explicit, nil
}

func normalizedSelectionTier(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default", "standard":
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func sameSelectionBool(a, b *bool) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// commitSteerSelection keeps what a message of the user's was sent with. A
// successful steer is the newest explicit execution intent. It counts even when
// it matches the live provider exactly, so an older cross-engine
// PendingSelection cannot survive and hijack the next automatic turn.
func (s *Service) commitSteerSelection(sess agentproto.Session, target agentproto.ExecutionProfile, liveEngine string) agentproto.Session {
	prior := sess.EffectiveUserSelection()
	if sess.IsBotChat() && sess.BotHost == "" {
		// The turn talks with less effort than the bot works with. A message
		// into it leaves the effort for working as it is.
		target.Effort = prior.Effort
	}
	s.persistSteerSelection(sess.ID, prior, target, liveEngine)
	if latest, _, ok := s.store.FindSession(sess.ID); ok {
		s.retargetQueuedTurnSelection(sess.ID, latest.EffectiveUserSelection(), latest.RuntimeMode)
		sess = latest
	}
	s.setTurnTrackingSelection(sess.ID, sess.EffectiveUserSelection())
	return sess
}

// selectionSwitchRequired reports whether target differs from the provider
// selection that is actually running.
func selectionSwitchRequired(target, live agentproto.ExecutionProfile, modelAuthoritative bool) bool {
	if agentproto.EngineForProfile(target) != agentproto.EngineForProfile(live) {
		return true
	}
	if inst := strings.TrimSpace(target.ProviderInstanceID); inst != "" {
		if liveInst := strings.TrimSpace(live.ProviderInstanceID); liveInst != "" && inst != liveInst {
			return true
		}
	}
	targetModel := strings.TrimSpace(target.Model)
	liveModel := strings.TrimSpace(live.Model)
	if (modelAuthoritative || targetModel != "") && targetModel != liveModel {
		return true
	}
	if effort := strings.TrimSpace(target.Effort); effort != "" {
		if liveEffort := strings.TrimSpace(live.Effort); effort != liveEffort {
			return true
		}
	}
	if tier := normalizedSelectionTier(target.ServiceTier); tier != "" {
		if liveTier := normalizedSelectionTier(live.ServiceTier); tier != liveTier {
			return true
		}
	}
	if cw := strings.TrimSpace(target.ContextWindow); cw != "" {
		if liveCW := strings.TrimSpace(live.ContextWindow); cw != liveCW {
			return true
		}
	}
	if target.AlwaysThinking != nil && !sameSelectionBool(target.AlwaysThinking, live.AlwaysThinking) {
		return true
	}
	if target.Ultracode && !live.Ultracode {
		return true
	}
	return false
}

func canSteerSelectionSwitch(target, live agentproto.ExecutionProfile, snap liveProviderSelectionSnapshot) bool {
	if !snap.available || !snap.caps.SupportsSelectionSwitchViaSteer {
		return false
	}
	if agentproto.EngineForProfile(target) != agentproto.EngineForProfile(live) {
		return false
	}
	if inst := strings.TrimSpace(target.ProviderInstanceID); inst != "" {
		if liveInst := strings.TrimSpace(live.ProviderInstanceID); liveInst != "" && inst != liveInst {
			return false
		}
	}
	return true
}

// selectionCommitAllowed reports whether the selection used by a turn may still
// replace the persisted one. If a newer pick arrived while the turn was starting,
// current differs from both the pre-turn selection and the applied selection, so
// the newer pick must survive.
func selectionCommitAllowed(current, prior, applied agentproto.ExecutionProfile) bool {
	return sameExecutionSelection(current, applied) || sameExecutionSelection(current, prior)
}

// persistSteerSelection records a successful in-session selection switch so the
// next automatic continuation reads the new model instead of the old one.
func (s *Service) persistSteerSelection(
	sessionID string,
	prior agentproto.ExecutionProfile,
	target agentproto.ExecutionProfile,
	liveEngine string,
) {
	if s == nil || sessionID == "" {
		return
	}
	target = agentproto.NormalizeExecutionProfile(target)
	if liveEngine != "" && agentproto.EngineForProfile(target) != liveEngine {
		return
	}
	_, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if !selectionCommitAllowed(st.EffectiveUserSelection(), prior, target) {
			return false
		}
		changed := false
		if st.PendingSelection != nil {
			// A successful steer is the newest confirmed execution selection.
			// Clear any older staged choice, including a cross-engine pick that
			// the user superseded by explicitly steering the live engine.
			st.PendingSelection = nil
			changed = true
		}
		if !sameExecutionSelection(st.UserSelection, target) {
			st.UserSelection = target.Clone()
			changed = true
		}
		return changed
	})
	if err == nil && changed {
		if hc := s.HookChain(); hc != nil {
			hc.ClearSessionFailover(sessionID)
		}
		s.notifyIndexChanged(snap)
	}
}

func sameExecutionSelection(a, b agentproto.ExecutionProfile) bool {
	an := agentproto.NormalizeExecutionProfile(a)
	bn := agentproto.NormalizeExecutionProfile(b)
	return strings.EqualFold(strings.TrimSpace(an.Driver), strings.TrimSpace(bn.Driver)) &&
		strings.TrimSpace(an.ProviderInstanceID) == strings.TrimSpace(bn.ProviderInstanceID) &&
		strings.TrimSpace(an.Model) == strings.TrimSpace(bn.Model) &&
		strings.TrimSpace(an.Effort) == strings.TrimSpace(bn.Effort) &&
		normalizedSelectionTier(an.ServiceTier) == normalizedSelectionTier(bn.ServiceTier) &&
		strings.TrimSpace(an.ContextWindow) == strings.TrimSpace(bn.ContextWindow) &&
		sameSelectionBool(an.AlwaysThinking, bn.AlwaysThinking) &&
		an.Ultracode == bn.Ultracode
}

// syncSelectionMutation keeps turn tracking and queued turns aligned after a
// persisted selection changed. Failover history is cleared only by explicit
// user selection writes: an automatic failover also persists its applied
// profile, and clearing attempts there would restart the fallback chain.
func (s *Service) syncSelectionMutation(sessionID string, prior, updated agentproto.Session) {
	if s == nil || sessionID == "" {
		return
	}
	if sameExecutionSelection(prior.EffectiveUserSelection(), updated.EffectiveUserSelection()) {
		return
	}
	s.setTurnTrackingSelection(sessionID, updated.EffectiveUserSelection())
	s.retargetQueuedTurnSelection(sessionID, updated.EffectiveUserSelection(), updated.RuntimeMode)
}

// resetSelectionFailover starts a new failover chain from the selection the
// user just chose. This must only run for explicit user mutations.
func (s *Service) resetSelectionFailover(sessionID string, prior, updated agentproto.Session) {
	if s == nil || sessionID == "" {
		return
	}
	if sameExecutionSelection(prior.EffectiveUserSelection(), updated.EffectiveUserSelection()) {
		return
	}
	if hc := s.HookChain(); hc != nil {
		hc.ClearSessionFailover(sessionID)
	}
}

// updateManagedSteerSelection keeps the managed provider snapshot in sync after
// a steer applies a new model or execution control.
func (s *Service) updateManagedSteerSelection(sessionID string, ps ProviderSession, target agentproto.ExecutionProfile) {
	if s == nil || sessionID == "" || ps == nil {
		return
	}
	target = agentproto.NormalizeExecutionProfile(target)
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sessionID]
	if managed != nil && managed.ps == ps {
		managed.driverName = target.Driver
		managed.providerInstID = target.ProviderInstanceID
		managed.model = target.Model
		managed.effort = target.Effort
		managed.serviceTier = target.ServiceTier
		managed.contextWindow = target.ContextWindow
		managed.alwaysThinking = cloneOptionalBool(target.AlwaysThinking)
		managed.ultracode = target.Ultracode
	}
	s.providers.providerMu.Unlock()
}
