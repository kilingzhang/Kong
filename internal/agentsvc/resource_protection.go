//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strconv"
	"strings"
	"time"

	"kong/internal/redact"
	"kong/internal/resourcediag"
	"kong/locales"
)

type ResourceProtectionActions struct {
	Cleanup          func(context.Context, resourcediag.Exceedance) error
	Recheck          func(context.Context, resourcediag.Exceedance) (bool, error)
	RecordTransition func(resourcediag.Exceedance, string, string)
}

// ProtectSessionResources persists the admission fence before attempting any scoped cancellation.
func (s *Service) ProtectSessionResources(ctx context.Context, event resourcediag.Exceedance, actions ResourceProtectionActions) error {
	if event.SessionID == "" || (!event.CPUExceeded && !event.MemoryExceeded) {
		return errors.New("invalid resource protection event")
	}
	s.setResourceActions(actions)
	incident := &agentproto.ResourceProtection{ID: newID("resource"), Phase: agentproto.ResourceProtectionPending, Event: event}
	if event.At.IsZero() {
		incident.Event.At = time.Now()
	}
	incident.UpdatedAtMs = incident.Event.At.UnixMilli()
	s.queue.queueMu.Lock()
	_, snap, changed, err := s.store.UpdateSessionAny(event.SessionID, true, func(st *agentproto.Session) bool {
		if st.ArchivedAt != nil {
			return false
		}
		if prior := st.ResourceProtection; prior != nil {
			if incident.Event.At.Equal(prior.Event.At) || (st.ResourcePaused() && prior.Phase != agentproto.ResourceProtectionDiagnosing) {
				return false
			}
			if prior.Phase == agentproto.ResourceProtectionDiagnosing || (event.TurnID != "" && event.TurnID == prior.DiagnosticTurnID) {
				if event.TurnID != "" && event.TurnID == prior.Event.TurnID {
					return false
				}
				incident.Reason = "diagnosis_exceeded"
			}
		}
		incident.Engine = st.EffectiveEngine()
		incident.ThreadID = st.ActiveNativeThreadID()
		incident.Queue, incident.QueueOpts = s.resourceQueueSnapshotLocked(s.queue.queuedBySession[event.SessionID])
		st.ResourceProtection = incident.Clone()
		return true
	})
	s.queue.queueMu.Unlock()
	if err != nil || !changed {
		return err
	}
	s.notifyIndexChanged(s.withPendingCounts(snap))
	s.recordResourceProtectionTransition(incident)
	s.emitResourceProtectionTimeline(event.SessionID, incident)
	return s.advanceResourceProtection(ctx, incident, actions)
}

func (s *Service) setResourceActions(actions ResourceProtectionActions) {
	s.resourceActionsMu.Lock()
	s.resourceActions = actions
	s.resourceActionsMu.Unlock()
}

func (s *Service) resourceProtectionActions() ResourceProtectionActions {
	s.resourceActionsMu.RLock()
	defer s.resourceActionsMu.RUnlock()
	return s.resourceActions
}

// RestoreSessionResourceProtection installs process callbacks and reconciles unfinished incidents.
// The caller runs this after the host sampler becomes available.
func (s *Service) RestoreSessionResourceProtection(ctx context.Context, actions ResourceProtectionActions) {
	s.setResourceActions(actions)
	for _, sess := range s.store.Snapshot().Sessions {
		r := sess.ResourceProtection
		if r == nil {
			continue
		}
		initial := *r
		initial.Phase = agentproto.ResourceProtectionPending
		s.emitResourceProtectionTimeline(sess.ID, &initial)
		s.emitResourceProtectionTimeline(sess.ID, r)
		switch r.Phase {
		case agentproto.ResourceProtectionPending, agentproto.ResourceProtectionRechecking:
			_ = s.advanceResourceProtection(ctx, r, actions)
		case agentproto.ResourceProtectionInterrupting, agentproto.ResourceProtectionDiagnosing:
			reason, err := s.reconcileResourceStop(ctx, r, actions, true)
			if reason == "" {
				reason = "restart_during_protection"
			}
			_ = s.failResourceProtection(r, reason, err)
		case agentproto.ResourceProtectionPaused:
			_, _ = s.reconcileResourceStop(ctx, r, actions, false)
		case agentproto.ResourceProtectionReleased:
			if len(r.Queue) > 0 {
				go s.drainNextQueuedTurn(sess.ID)
			}
		}
	}
}

func (s *Service) restoreProtectedQueues() {
	for _, sess := range s.store.Snapshot().Sessions {
		if r := sess.ResourceProtection; r != nil && len(r.Queue) > 0 {
			s.queue.queuedBySession[sess.ID] = agentproto.CloneQueuedTurnSlice(r.Queue)
			for id, opts := range r.QueueOpts {
				if s.queue.queuedMetaByID == nil {
					s.queue.queuedMetaByID = make(map[string]agentproto.TurnOptions)
				}
				s.queue.queuedMetaByID[id] = opts
			}
		}
	}
}

func (s *Service) advanceResourceProtection(ctx context.Context, r *agentproto.ResourceProtection, actions ResourceProtectionActions) error {
	sessionID := r.Event.SessionID
	if r.Phase == agentproto.ResourceProtectionPending {
		if changed, err := s.transitionResourceProtection(r, agentproto.ResourceProtectionInterrupting, r.Reason); err != nil || !changed {
			return err
		}
		if err := s.stopResourceWork(ctx, r, actions); err != nil {
			return s.failResourceProtection(r, "stop_unconfirmed", err)
		}
		if changed, err := s.transitionResourceProtection(r, agentproto.ResourceProtectionRechecking, r.Reason); err != nil || !changed {
			return err
		}
	}
	if err := s.verifyResourceRecovery(ctx, r, actions, true); err != nil {
		return s.failResourceProtection(r, "recheck_unconfirmed", err)
	}
	if r.Reason == "diagnosis_exceeded" {
		return s.failResourceProtection(r, r.Reason, nil)
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok && sess.ResourceProtection != nil && sess.ResourceProtection.ID == r.ID && sess.ResourceProtection.TurnStartUnconfirmed {
		return s.failResourceProtection(r, "turn_start_unconfirmed", agentproto.ErrResourceTurnStartUnconfirmed)
	}
	if r.ThreadID == "" {
		return s.failResourceProtection(r, "thread_unavailable", nil)
	}
	if changed, err := s.transitionResourceProtection(r, agentproto.ResourceProtectionDiagnosing, ""); err != nil || !changed {
		return err
	}
	_, turnID, err := s.executeScheduledOrDirectTurn(ctx, sessionID, s.resourceDiagnosticPrompt(r), agentproto.TurnOptions{
		IsSchedulerTurn: true, ResourceDiagnosticID: r.ID,
	})
	if err != nil || turnID == "" {
		return s.failResourceProtection(r, "diagnosis_start_failed", err)
	}
	if _, _, _, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		cur := st.ResourceProtection
		if cur == nil || cur.ID != r.ID || cur.Phase != agentproto.ResourceProtectionDiagnosing || cur.DiagnosticTurnID != "" {
			return false
		}
		cur.DiagnosticTurnID = turnID
		return true
	}); err != nil {
		return s.failResourceProtection(r, "diagnosis_start_failed", err)
	}
	return nil
}

func (s *Service) stopResourceWork(ctx context.Context, r *agentproto.ResourceProtection, actions ResourceProtectionActions) error {
	stopCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	providerDone := make(chan error, 1)
	incident := *r
	go func() { providerDone <- s.interruptResourceSession(stopCtx, &incident) }()
	cleanupErr := errors.New("session process cleanup unavailable")
	if actions.Cleanup != nil {
		cleanupErr = actions.Cleanup(stopCtx, r.Event)
	}
	select {
	case err := <-providerDone:
		return errors.Join(err, cleanupErr)
	case <-stopCtx.Done():
		return errors.Join(stopCtx.Err(), cleanupErr)
	}
}

func (s *Service) transitionResourceProtection(r *agentproto.ResourceProtection, to, reason string) (bool, error) {
	nowMs := time.Now().UnixMilli()
	_, snap, changed, err := s.store.UpdateSessionAny(r.Event.SessionID, true, func(st *agentproto.Session) bool {
		cur := st.ResourceProtection
		if cur == nil || cur.ID != r.ID || cur.Phase != r.Phase || st.ArchivedAt != nil {
			return false
		}
		cur.Phase, cur.Reason = to, reason
		if r.DiagnosticTurnID != "" {
			cur.DiagnosticTurnID = r.DiagnosticTurnID
		}
		cur.UpdatedAtMs = nowMs
		if to == agentproto.ResourceProtectionPaused || to == agentproto.ResourceProtectionReleased {
			st.Status = "interrupted"
			if to == agentproto.ResourceProtectionReleased {
				st.Status = "idle"
			}
			st.InterruptedByRestart = false
			st.TurnStartedAt = nil
			st.AwaitingInput = false
		}
		return true
	})
	if err == nil && changed {
		r.Phase, r.Reason = to, reason
		r.UpdatedAtMs = nowMs
		s.notifyIndexChanged(s.withPendingCounts(snap))
		s.recordResourceProtectionTransition(r)
	}
	return changed, err
}

func (s *Service) recordResourceProtectionTransition(r *agentproto.ResourceProtection) {
	if record := s.resourceProtectionActions().RecordTransition; record != nil {
		record(r.Event, r.Phase, r.Reason)
	}
}

func (s *Service) failResourceProtection(r *agentproto.ResourceProtection, reason string, cause error) error {
	changed, err := s.transitionResourceProtection(r, agentproto.ResourceProtectionPaused, reason)
	if changed {
		s.emitResourceProtectionTimeline(r.Event.SessionID, r)
		if cause != nil {
			s.diagEvent("agent", "resource_protection.paused", map[string]any{
				"session_id": r.Event.SessionID, "reason": reason, "error": redact.Line(cause.Error()),
			})
		}
	}
	return errors.Join(err, cause)
}

// ResumeResourcePausedSession retries unresolved, scoped cleanup and releases the
// queue only after a fresh under-limit reading and an original-thread check.
func (s *Service) ResumeResourcePausedSession(ctx context.Context, sessionID string) error {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	if !sess.ResourcePaused() {
		return nil
	}
	r := sess.ResourceProtection
	if r.Phase != agentproto.ResourceProtectionPaused {
		return errors.New("resource protection is still in progress")
	}
	if _, err := s.reconcileResourceStop(ctx, r, s.resourceProtectionActions(), true); err != nil {
		return err
	}
	if err := s.verifyResourceThreadResumable(ctx, sess, proj, r); err != nil {
		return err
	}
	return s.releaseResourceProtection(r)
}

func (s *Service) verifyResourceThreadResumable(ctx context.Context, sess agentproto.Session, proj agentproto.Project, r *agentproto.ResourceProtection) error {
	if r.ThreadID == "" {
		return nil
	}
	if sess.ActiveNativeThreadID() != r.ThreadID || sess.EffectiveEngine() != r.Engine {
		return errors.New("the original resource-protected thread is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()
	switch r.Engine {
	case agentproto.EngineCodex:
		drv, ok := s.DriverForEngine(agentproto.EngineCodex)
		if !ok || drv == nil {
			return errors.New("codex driver unavailable")
		}
		ra, ok := drv.(ResourceAbortDriver)
		if !ok {
			return ErrUnsupportedCapability
		}
		proj.RootPath = s.resolveSessionCwd(sess, proj)
		return ra.VerifyThreadResumable(ctx, sess, proj)
	case agentproto.EngineAntigravity:
		mode := agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
		client, err := s.ensureAntigravityClientForMode(ctx, proj.RootPath, mode == agentproto.RuntimeModeFullAccess && allSchedulersNil(&sess))
		if err != nil {
			return err
		}
		_, _, _, err = s.ensureAntigravitySession(ctx, antigravitySessionSetupParams{
			client: client, sess: sess, proj: proj, wantModel: sess.UserSelection.Model, wantEffort: sess.UserSelection.Effort,
			wantRuntimeMode: mode, requireOriginal: true,
		})
		return err
	default:
		return nil
	}
}

func (s *Service) releaseResourceProtection(r *agentproto.ResourceProtection) error {
	changed, err := s.transitionResourceProtection(r, agentproto.ResourceProtectionReleased, "")
	if changed {
		s.emitResourceProtectionTimeline(r.Event.SessionID, r)
		go s.drainNextQueuedTurn(r.Event.SessionID)
	}
	return err
}

// Only the process owner can confirm fresh attribution and signal a process.
// A surviving original identity asks the owner to retry this verification.
func (s *Service) reconcileResourceStop(ctx context.Context, r *agentproto.ResourceProtection, actions ResourceProtectionActions, recheckIfStopped bool) (string, error) {
	live, err := liveResourceOriginal(r.Event.Processes)
	if err != nil {
		return "recheck_unconfirmed", err
	}
	sessionID := r.Event.SessionID
	if live != 0 || s.hasActiveOrStartingTurn(sessionID) || s.isTurnActive(sessionID) {
		if err := s.stopResourceWork(ctx, r, actions); err != nil {
			return "stop_unconfirmed", err
		}
	} else if !recheckIfStopped {
		return "", nil
	}
	if err := s.verifyResourceRecovery(ctx, r, actions, true); err != nil {
		return "recheck_unconfirmed", err
	}
	return "", nil
}

func liveResourceOriginal(processes []resourcediag.Identity) (int, error) {
	for _, expected := range processes {
		identity, err := resourcediag.ProcessIdentity(expected.PID)
		if err != nil {
			return 0, err
		}
		if identity == expected {
			return identity.PID, nil
		}
	}
	return 0, nil
}

func (s *Service) verifyResourceRecovery(ctx context.Context, r *agentproto.ResourceProtection, actions ResourceProtectionActions, originalsMustExit bool) error {
	if actions.Recheck == nil {
		return errors.New("resource recheck unavailable")
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if originalsMustExit {
		pid, err := liveResourceOriginal(r.Event.Processes)
		if err != nil {
			return err
		}
		if pid != 0 {
			return fmt.Errorf("resource process %d is still running; scoped cleanup has not been confirmed", pid)
		}
	}
	if err := s.waitForResourceTurnStop(checkCtx, r.Event.SessionID); err != nil {
		return err
	}
	for {
		within, err := actions.Recheck(checkCtx, r.Event)
		if err != nil || within {
			return err
		}
		if !waitResourceCheck(checkCtx, time.Second) {
			return errors.New("session resource usage is above its limit or unknown")
		}
	}
}

func (s *Service) waitForResourceTurnStop(ctx context.Context, sessionID string) error {
	for s.hasActiveOrStartingTurn(sessionID) || s.isTurnActive(sessionID) {
		if !waitResourceCheck(ctx, 100*time.Millisecond) {
			return errors.New("active session turn did not stop")
		}
	}
	return nil
}

func waitResourceCheck(ctx context.Context, delay time.Duration) bool {
	t := time.NewTimer(delay)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Service) interruptResourceSession(ctx context.Context, r *agentproto.ResourceProtection) error {
	sessionID, threadID := r.Event.SessionID, r.ThreadID
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	if threadID == "" && !s.hasActiveOrStartingTurn(sessionID) {
		return nil
	}
	if r.Engine == agentproto.EngineAntigravity {
		return s.interruptAntigravityResourceSession(ctx, sessionID, threadID, r.Event.TurnID)
	}
	drv, ok := s.DriverForEngine(r.Engine)
	if !ok || drv == nil {
		return errors.New("session-scoped resource interruption unavailable for this provider")
	}
	abortDrv, ok := drv.(ResourceAbortDriver)
	if !ok || abortDrv == nil {
		return errors.New("session-scoped resource interruption unavailable for this provider")
	}
	turnID, _ := s.activeOrRequestInterrupt(sessionID)
	if threadID == "" || (r.Event.TurnID != "" && turnID != "" && r.Event.TurnID != turnID) {
		return errors.New("resource event does not identify the active thread and turn")
	}
	return abortDrv.AbortSessionResources(ctx, sessionID, threadID, turnID)
}

func (s *Service) interruptAntigravityResourceSession(ctx context.Context, sessionID, threadID, exceededTurnID string) error {
	if threadID == "" {
		return errors.New("Antigravity session identity unavailable")
	}
	turnID, starting := s.activeOrRequestInterrupt(sessionID)
	if exceededTurnID != "" && turnID != "" && exceededTurnID != turnID {
		return errors.New("resource event does not identify the active Antigravity turn")
	}
	s.agy.rt.mu.Lock()
	ts := s.agy.rt.activeTurns[threadID]
	client := s.antigravityClientForThreadLocked(threadID)
	if meta, ok := s.agy.rt.loadedSessions[threadID]; ok {
		meta.clearPendingWakeup()
		s.agy.rt.loadedSessions[threadID] = meta
	}
	s.agy.rt.mu.Unlock()
	if ts != nil {
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ts.doneCh:
		}
	} else if client != nil && !starting {
		if err := client.SessionCancel(threadID); err != nil {
			return err
		}
	}
	if err := s.waitForResourceTurnStop(ctx, sessionID); err != nil {
		return err
	}
	if client != nil {
		err := client.SessionClose(ctx, threadID)
		if err == nil {
			s.agy.rt.mu.Lock()
			if s.agy.rt.loadedSessions[threadID].client == client {
				delete(s.agy.rt.loadedSessions, threadID)
			}
			s.agy.rt.mu.Unlock()
		} else if !isAntigravityMethodNotFound(err) || (ts != nil && ts.resourceCancelForced.Load()) {
			return err
		}
	}
	s.settleAntigravityDetachedTools(threadID, "interrupted")
	s.notifyBackgroundWorkChanged()
	return nil
}

func (s *Service) resourceTurnAllowed(sessionID, diagnosisID string) bool {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.ResourcePaused() {
		return diagnosisID == ""
	}
	r := sess.ResourceProtection
	return diagnosisID != "" && r.ID == diagnosisID && r.Phase == agentproto.ResourceProtectionDiagnosing
}

func (s *Service) markResourceTurnStartUnconfirmed(sessionID string) error {
	_, _, _, err := s.store.UpdateSessionAny(sessionID, true, func(st *agentproto.Session) bool {
		if !st.ResourcePaused() || st.ResourceProtection.TurnStartUnconfirmed {
			return false
		}
		st.ResourceProtection.TurnStartUnconfirmed = true
		return true
	})
	return err
}

func (s *Service) launchResourceDiagnostic(ctx context.Context, sess agentproto.Session, proj agentproto.Project, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	r := sess.ResourceProtection
	if r == nil || r.ThreadID == "" || sess.ActiveNativeThreadID() != r.ThreadID || sess.EffectiveEngine() != r.Engine || sess.IsProviderNativeSubagent() {
		return sess, "", errors.New("the original resource-protected thread is unavailable")
	}
	profile := sess.UserSelection.Clone()
	if profile.ServerID != "" && profile.ServerID != "local" {
		return sess, "", errors.New("diagnosis must run on the original execution host")
	}
	profile.AppendPrompt = ""
	s.beginTurnTracking(sess.ID, prompt, profile, true, r.ID)
	switch r.Engine {
	case agentproto.EngineCodex:
		drv, ok := s.DriverForEngine(agentproto.EngineCodex)
		if !ok || drv == nil {
			return sess, "", ErrUnsupportedCapability
		}
		plan := TurnPlan{IsSchedulerTurn: true, RuntimeModeOverride: agentproto.RuntimeModeReadOnly}
		return s.startProviderDriverTurn(ctx, providerDriverTurnInput{
			drv:                 drv,
			sess:                sess,
			proj:                proj,
			cwd:                 s.resolveSessionCwd(sess, proj),
			prompt:              prompt,
			opts:                opts,
			plan:                plan,
			decision:            TransitionDecision{Kind: TransitionReuse, ResumeNativeThreadID: r.ThreadID},
			effProfile:          profile,
			effRuntime:          agentproto.RuntimeModeReadOnly,
			isScheduledOverride: true,
		})
	case agentproto.EngineAntigravity:
		opts.RuntimeModeOverride = agentproto.RuntimeModeReadOnly
		return s.startAntigravityTurn(ctx, antigravityTurnStartRequest{
			sess: sess, proj: proj, prompt: prompt, opts: opts,
		})
	default:
		return sess, "", ErrUnsupportedCapability
	}
}

func (s *Service) currentLocale() string {
	if s != nil && s.locale != nil {
		return strings.TrimSpace(s.locale())
	}
	return ""
}

func resourceReading(r *agentproto.ResourceProtection, tx locales.Messages) string {
	var parts []string
	e := r.Event
	if e.CPUExceeded {
		parts = append(parts, tx.ResourceDiagnosticCPUReading(
			fmt.Sprintf("%.1f", e.CPUPercent),
			fmt.Sprintf("%.1f", e.Limits.CPUPercent),
		))
	}
	if e.MemoryExceeded {
		parts = append(parts, tx.ResourceDiagnosticMemoryReading(
			strconv.FormatUint(e.MemoryBytes, 10),
			strconv.FormatUint(e.Limits.MemoryBytes, 10),
		))
	}
	return strings.Join(parts, "; ")
}

func (s *Service) resourceDiagnosticPrompt(r *agentproto.ResourceProtection) string {
	return resourceDiagnosticPromptForLocale(r, s.currentLocale())
}

func resourceDiagnosticPromptForLocale(r *agentproto.ResourceProtection, locale string) string {
	tx := locales.In(locale)
	body := tx.ResourceDiagnosticPromptBody(r.Event.At.Format(time.RFC3339), resourceReading(r, tx))
	return fmt.Sprintf("KONG_RESOURCE_DIAGNOSTIC_REQUEST %[1]s\n%[2]s\nKONG_RESOURCE_DIAGNOSIS %[1]s safe_to_continue\nKONG_RESOURCE_DIAGNOSIS %[1]s needs_review", r.ID, body)
}

func resourceDiagnosticApproved(id, answer string) bool {
	findings, verdict, ok := strings.Cut(strings.TrimSpace(answer), "\nKONG_RESOURCE_DIAGNOSIS ")
	return ok && strings.TrimSpace(findings) != "" && verdict == id+" safe_to_continue"
}

func resourceDiagnosticAnswer(items []agentproto.TurnItem) string {
	for _, item := range slices.Backward(items) {
		if item.Kind == "assistant" && (item.Phase == "" || item.Phase == "final_answer") {
			return item.Text
		}
	}
	return ""
}

func (s *Service) liveResourceDiagnosticAnswer(sessionID, turnID string) string {
	s.streams.streamMu.Lock()
	defer s.streams.streamMu.Unlock()
	if state := s.streams.streamBySession[sessionID]; state != nil {
		for _, key := range slices.Backward(state.liveOrder) {
			item := state.liveItems[key]
			if item != nil && item.turnID == turnID && item.item.Kind == "assistant" && item.item.Status == "completed" && item.item.Phase == "final_answer" {
				return item.item.Text
			}
		}
	}
	return ""
}

func (s *Service) completeResourceDiagnostic(sessionID, threadID, id string, outcome TurnOutcome) {
	if id == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.ResourcePaused() || sess.ResourceProtection.ID != id || sess.ResourceProtection.Phase != agentproto.ResourceProtectionDiagnosing {
		return
	}
	r := sess.ResourceProtection
	if r.DiagnosticTurnID != "" && r.DiagnosticTurnID != outcome.TurnID {
		return
	}
	r.DiagnosticTurnID = outcome.TurnID
	if threadID != r.ThreadID || outcome.Status != "completed" || !resourceDiagnosticApproved(id, outcome.AssistantText) {
		_ = s.failResourceProtection(r, "diagnosis_needs_review", nil)
		return
	}
	if err := s.verifyResourceRecovery(s.serviceRunCtx(), r, s.resourceProtectionActions(), false); err != nil {
		_ = s.failResourceProtection(r, "recheck_unconfirmed", err)
		return
	}
	_ = s.releaseResourceProtection(r)
}

func (s *Service) emitResourceProtectionTimeline(sessionID string, r *agentproto.ResourceProtection) {
	phase := r.Phase
	if phase != agentproto.ResourceProtectionReleased && phase != agentproto.ResourceProtectionPaused {
		phase = agentproto.ResourceProtectionPending
	}
	key := r.ID + "-" + phase
	meta := agentproto.SchedulerEventMeta{
		Module: "resource_protection", EventKind: "resource_" + phase,
		TargetTurnID: r.Event.TurnID, CreatedAtMs: r.Event.At.UnixMilli(),
		Title: "Session resource limit exceeded", Detail: resourceReading(r, locales.In("en")),
	}
	usage := r.Event
	usage.Processes = nil
	usage.MarkerProofs = nil
	meta.ResourceUsage = &usage
	switch phase {
	case agentproto.ResourceProtectionPaused:
		meta.Title = "Session remains paused for resource review"
		meta.ReasonCode = r.Reason
		meta.CreatedAtMs = r.UpdatedAtMs
	case agentproto.ResourceProtectionReleased:
		meta.Title = "Session resource pause ended"
		meta.CreatedAtMs = r.UpdatedAtMs
	}
	if phase != agentproto.ResourceProtectionPending && r.DiagnosticTurnID != "" {
		meta.TargetTurnID = r.DiagnosticTurnID
	}
	s.emitSchedulerEvent(sessionID, key, meta)
}
