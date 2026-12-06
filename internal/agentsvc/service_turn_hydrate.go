//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"kong/internal/agentproto"
	"kong/internal/redact"
	"slices"
	"strconv"
	"strings"
	"time"
)

// StartTurnWithOptions starts a turn with optional service tier, file/image/audio attachments, skills, and mentions.
func (s *Service) StartTurnWithOptions(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	if err := s.checkSessionCreationPolicy(sessionID); err != nil {
		return agentproto.Session{}, "", err
	}
	if !s.resourceTurnAllowed(sessionID, opts.ResourceDiagnosticID) {
		return agentproto.Session{}, "", agentproto.ErrResourcePaused
	}
	s.consumeRestartInterruption(sessionID)
	if !opts.IsSchedulerTurn {
		s.cancelUsageLimitRecovery(sessionID)
		s.resetRestartContinuationOnManualTurn(sessionID)
	}
	return s.startTurnWithScheduling(ctx, sessionID, prompt, opts)
}

// consumeRestartInterruption clears the one-shot restart marker as soon as any
// new turn is requested, including a manual Continue that fails before start.
func (s *Service) consumeRestartInterruption(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok || !sess.InterruptedByRestart {
		return
	}
	if _, snap, err := s.store.UpdateSession(sid, func(st *agentproto.Session) {
		st.InterruptedByRestart = false
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}

func (s *Service) startTurnWithOptionsRaw(ctx context.Context, sessionID, prompt string, opts agentproto.TurnOptions) (agentproto.Session, string, error) {
	return s.executeScheduledOrDirectTurn(ctx, sessionID, prompt, opts)
}

// InterruptTurn cancels the currently running turn and any open blocking requests for sessionID, if any.
func (s *Service) InterruptTurn(ctx context.Context, sessionID string) error {
	return s.interruptTurn(ctx, sessionID, true)
}

func (s *Service) interruptTurn(ctx context.Context, sessionID string, pauseGoal bool) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return ErrSessionNotFound
	}
	if sess.ResourcePaused() {
		return agentproto.ErrResourcePaused
	}
	s.cancelUsageLimitRecovery(sessionID)
	if sess.IsSubagent() {
		return s.interruptSubagentChild(ctx, sess)
	}
	pauseActiveGoal := func() {
		if !pauseGoal {
			return
		}
		if sess.Schedulers.Goal == nil || agentproto.NormalizeThreadGoalStatus(sess.Schedulers.Goal.Status) != "active" {
			return
		}
		if s.hasRegisteredSlashHandlers() || s.hasLiveProviderSession(sessionID) {
			if updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
				if st.Schedulers.Goal != nil && agentproto.NormalizeThreadGoalStatus(st.Schedulers.Goal.Status) == "active" {
					st.Schedulers.Goal.Status = "paused"
					st.Schedulers.Goal.UpdatedAt = time.Now().Unix()
				}
			}); err == nil {
				s.notifyIndexChanged(s.withPendingCounts(snap))
				s.NotifyToolsChanged(sessionID)
				s.EmitGoalState(sessionID, updated.Schedulers.Goal)
			}
			return
		}
		if _, err := s.SetThreadGoal(ctx, agentproto.ThreadGoalSetOptions{
			SessionID: sessionID,
			Status:    "paused",
		}); err != nil {
			s.diagEvent("agent", "goal.pause_failed", map[string]any{
				"session_id": sessionID,
				"error":      redact.Line(err.Error()),
			})
		}
	}
	if handled, err := s.interruptLiveProviderSession(ctx, sessionID); handled {
		pauseActiveGoal()
		return err
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if idrv, ok := drv.(SessionInterruptDriver); ok {
			err := idrv.InterruptSession(ctx, sess)
			pauseActiveGoal()
			return err
		}
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	pauseActiveGoal()
	return nil
}

type sessionDiskFileStamp struct {
	modTimeUnixNano int64
	size            int64
}

const maxCachedSessionDiskHistories = 64

type hydrateFlight struct {
	done chan struct{}
	res  agentproto.HydrateResult
	err  error
}

func cloneHydrateResult(src agentproto.HydrateResult) agentproto.HydrateResult {
	cp := src
	cp.SupplementalItems = slices.Clone(src.SupplementalItems)
	for i := range cp.SupplementalItems {
		cp.SupplementalItems[i].Item = cloneTurnItem(cp.SupplementalItems[i].Item)
	}
	if len(src.Turns) > 0 {
		cp.Turns = make([]agentproto.HydrateTurn, len(src.Turns))
		for i, t := range src.Turns {
			cp.Turns[i] = cloneTurnForBudget(t)
		}
	}
	if len(src.PendingRequests) > 0 {
		cp.PendingRequests = make([]agentproto.PendingRequest, len(src.PendingRequests))
		for i, r := range src.PendingRequests {
			cp.PendingRequests[i] = clonePendingRequest(r)
		}
	}
	if len(src.AnsweredInputs) > 0 {
		cp.AnsweredInputs = append([]agentproto.AnsweredInputRecord(nil), src.AnsweredInputs...)
	}
	if len(src.QueuedTurns) > 0 {
		cp.QueuedTurns = agentproto.CloneQueuedTurnSlice(src.QueuedTurns)
	}
	if len(src.PendingSystemEvents) > 0 {
		cp.PendingSystemEvents = agentproto.ClonePendingSystemEventSlice(src.PendingSystemEvents)
	}
	if src.TokenUsage != nil {
		cp.TokenUsage = cloneTokenUsage(src.TokenUsage)
	}
	if src.Goal != nil {
		cp.Goal = agentproto.CloneGoal(src.Goal)
	}
	if len(src.Warnings) > 0 {
		cp.Warnings = append([]string(nil), src.Warnings...)
	}
	if src.HasEarlierTurns != nil {
		v := *src.HasEarlierTurns
		cp.HasEarlierTurns = &v
	}
	if src.PromptSuggestion != nil {
		ps := *src.PromptSuggestion
		cp.PromptSuggestion = &ps
	}
	if len(src.ReplayedEvents) > 0 {
		cp.ReplayedEvents = make([]agentproto.SessionEvent, len(src.ReplayedEvents))
		for i, ev := range src.ReplayedEvents {
			cp.ReplayedEvents[i] = cloneSessionEventForReplay(ev)
		}
	}
	return cp
}

func knownTurnsFlightKey(sessionID string, known []agentproto.KnownTurnFingerprint) string {
	if len(known) == 0 {
		return sessionID
	}
	h := fnv.New64a()
	var buf [32]byte
	for _, k := range known {
		_, _ = h.Write([]byte(k.TurnID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(k.Status))
		_, _ = h.Write([]byte{0})
		b := strconv.AppendInt(buf[:0], int64(k.ItemCount), 10)
		b = append(b, ',')
		b = strconv.AppendInt(b, int64(k.OmittedItems), 10)
		if k.OverlayVersion != nil {
			b = append(b, ',')
			b = strconv.AppendInt(b, *k.OverlayVersion, 10)
		}
		b = append(b, '\n')
		_, _ = h.Write(b)
	}
	return sessionID + "\x00known:" + strconv.Itoa(len(known)) + ":" + strconv.FormatUint(h.Sum64(), 16)
}

func (s *Service) hydrateSessionSingleflight(
	ctx context.Context,
	flightKey string,
	sessionID string,
	known []agentproto.KnownTurnFingerprint,
) (agentproto.HydrateResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	s.providers.hydrateFlightsMu.Lock()
	if s.providers.hydrateFlights == nil {
		s.providers.hydrateFlights = make(map[string]*hydrateFlight)
	}
	if flight, ok := s.providers.hydrateFlights[flightKey]; ok {
		s.providers.hydrateFlightsMu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				return agentproto.HydrateResult{}, flight.err
			}
			return cloneHydrateResult(flight.res), nil
		case <-ctx.Done():
			return agentproto.HydrateResult{}, ctx.Err()
		}
	}
	flight := &hydrateFlight{done: make(chan struct{})}
	s.providers.hydrateFlights[flightKey] = flight
	s.providers.hydrateFlightsMu.Unlock()

	// Run the shared hydration with a detached bounded context so one caller
	// disconnecting mid-flight cannot abort a shared hydrate for another waiter.
	flightCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		res, err := s.hydrateSessionOnce(flightCtx, sessionID, known)
		if err == nil {
			s.DecorateHydrateResultAttribution(&res)
		}
		flight.res = res
		flight.err = err
		s.providers.hydrateFlightsMu.Lock()
		if s.providers.hydrateFlights[flightKey] == flight {
			delete(s.providers.hydrateFlights, flightKey)
		}
		s.providers.hydrateFlightsMu.Unlock()
		close(flight.done)
	}()

	select {
	case <-flight.done:
		if flight.err != nil {
			return agentproto.HydrateResult{}, flight.err
		}
		return cloneHydrateResult(flight.res), nil
	case <-ctx.Done():
		return agentproto.HydrateResult{}, ctx.Err()
	}
}

// HydrateSession loads bounded turn history, open requests, and token usage for a session via Codex thread/read.
// Concurrent hydrates for the same session share one in-flight execution so rapid switches or multi-client
// refreshes do not duplicate provider RPCs or rollout disk scans.
func (s *Service) HydrateSession(ctx context.Context, sessionID string) (agentproto.HydrateResult, error) {
	return s.hydrateSessionSingleflight(ctx, sessionID, sessionID, nil)
}

func (s *Service) hydrateSessionFresh(ctx context.Context, sessionID string) (agentproto.HydrateResult, error) {
	if strings.TrimSpace(sessionID) == "" {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	res, err := s.hydrateSessionOnce(ctx, sessionID, nil)
	if err == nil {
		s.DecorateHydrateResultAttribution(&res)
	}
	return res, err
}

// backfillTriageSummaryMarkdown gives a session whose digest was persisted
// before SummaryMarkdown existed the Markdown source of the reply that digest
// describes, taken from the history a hydrate just loaded.
func (s *Service) backfillTriageSummaryMarkdown(sessionID string, turns []agentproto.HydrateTurn) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || sess.HasActiveWork() || sess.Triage == nil ||
		sess.Triage.Summary == "" || sess.Triage.SummaryMarkdown != "" {
		return
	}
	reply := agentproto.AssistantReplyInTurns(turns, sess.Triage.TurnID)
	if reply == "" {
		return
	}
	summaryMarkdown := agentproto.PreviewMarkdownSource(reply)
	// The digest is derived data, so the session keeps its place in the index.
	if _, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *agentproto.Session) bool {
		if st.Triage == nil || st.Triage.SummaryMarkdown != "" || st.Triage.TurnID != sess.Triage.TurnID {
			return false
		}
		cp := agentproto.CloneSessionTriageState(st.Triage)
		cp.SummaryMarkdown = summaryMarkdown
		st.Triage = cp
		return true
	}); err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// HydrateSessionWithKnownTurns hydrates a session while skipping already-known
// settled historical turns. For paginated Codex threads, known turns are pushed
// down into pagination so the server avoids unnecessary thread/items/list RPCs;
// other engines reuse singleflight + in-memory validated history caches and trim
// the wire payload via TrimHydrateResultForKnownTurns.
func (s *Service) HydrateSessionWithKnownTurns(ctx context.Context, sessionID string, known []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	return s.HydrateSessionWithKnownTurnsAndOverlays(ctx, sessionID, known, false, nil)
}

// HydrateSessionWithKnownTurnsAndOverlays hydrates sessionID, invokes
// hydrateOverlays on any returned turns before applying known_turns prefix
// trimming, and can bypass paginated provider prefix skipping when an overlay
// store has updates newer than the client's cached overlay versions.
func (s *Service) HydrateSessionWithKnownTurnsAndOverlays(
	ctx context.Context,
	sessionID string,
	known []agentproto.KnownTurnFingerprint,
	skipPaginatedPrefix bool,
	hydrateOverlays func([]agentproto.HydrateTurn),
) (agentproto.HydrateResult, error) {
	if len(known) == 0 {
		res, err := s.HydrateSession(ctx, sessionID)
		if err == nil && hydrateOverlays != nil {
			hydrateOverlays(res.Turns)
		}
		return res, err
	}
	if !skipPaginatedPrefix {
		if sess, _, ok := s.store.FindSession(sessionID); ok &&
			sess.EffectiveEngine() == agentproto.EngineCodex &&
			len(sess.DistinctProviderEngines()) <= 1 &&
			!sess.IsSideChat() &&
			sess.NativeThreadIDForEngine(agentproto.EngineCodex) != "" &&
			s.ProtocolProfile().UsePaginatedHydration {
			res, err := s.hydrateSessionSingleflight(ctx, knownTurnsFlightKey(sessionID, known), sessionID, known)
			if err != nil {
				return agentproto.HydrateResult{}, err
			}
			if hydrateOverlays != nil {
				hydrateOverlays(res.Turns)
			}
			if res.IncrementalPrefixTurns == 0 {
				TrimHydrateResultForKnownTurns(&res, known)
			}
			return res, nil
		}
	}
	res, err := s.HydrateSession(ctx, sessionID)
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	if hydrateOverlays != nil {
		hydrateOverlays(res.Turns)
	}
	TrimHydrateResultForKnownTurns(&res, known)
	return res, nil
}

// hydrateWithoutProviderHistory keeps the authoritative Turns field empty for
// older clients. The additive field carries recent durable cards within the
// normal attach budget and does not create provider paging cursors.
func (s *Service) hydrateWithoutProviderHistory(res agentproto.HydrateResult) agentproto.HydrateResult {
	res.SupplementalItems = []agentproto.SupplementalHistoryItem{}
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	records := s.loadPersistedSchedulerEvents(res.Session.ID)
	if len(records) == 0 {
		return res
	}
	baseSize, _ := fullHydrateResultSize(&res)
	remaining := hydrateBudgetBytes - baseSize
	for i := len(records) - 1; i >= 0; i-- {
		rec := records[i]
		if rec.Item == nil || (rec.Item.ArtifactCard == nil && rec.Item.ExtensionEvent == nil && rec.Meta.Module != "resource_protection") {
			continue
		}
		entry := agentproto.SupplementalHistoryItem{TurnID: rec.TurnID, Item: *rec.Item}
		data, err := json.Marshal(entry)
		if err != nil || len(data) > hydrateBudgetBytes-baseSize {
			continue
		}
		if len(data)+1 > remaining {
			break
		}
		remaining -= len(data) + 1
		entry.Item = cloneTurnItem(entry.Item)
		res.SupplementalItems = append(res.SupplementalItems, entry)
	}
	slices.Reverse(res.SupplementalItems)
	return res
}

func (s *Service) hydrateSessionOnce(ctx context.Context, sessionID string, known []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	res, err := s.loadSessionOnce(ctx, sessionID, known)
	if err == nil {
		s.backfillTriageSummaryMarkdown(sessionID, res.Turns)
	}
	return res, err
}

func (s *Service) loadSessionOnce(ctx context.Context, sessionID string, known []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	s.FlushSession(sessionID)
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.hydrateMultiEngineSession(ctx, sess, proj)
	}
	if drv, hasDrv := s.DriverForProfile(sess.UserSelection); hasDrv && drv != nil {
		if hp, ok := drv.(HistoryProvider); ok {
			res, err := hp.HydrateSession(ctx, sess, proj, known)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return res, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		return s.hydrateLocalSession(ctx, sess, ns)
	}
	sess.PendingCount = s.pendingCountForSession(sessionID)
	res := agentproto.HydrateResult{
		Session:             sess,
		ActiveTurnID:        s.activeTurn(sessionID),
		PendingRequests:     s.PendingRequests(sessionID),
		AnsweredInputs:      s.answeredInputsForSession(sessionID),
		QueuedTurns:         s.QueuedTurns(sessionID),
		PendingSystemEvents: s.PendingSystemEvents(sessionID),
		TokenUsage:          s.tokenUsageForSession(sessionID),
		Goal:                agentproto.CloneGoal(sess.Schedulers.Goal),
		LastSeq:             s.SessionLastSeq(sessionID),
	}
	return s.hydrateWithoutProviderHistory(res), nil
}

// Close shuts down the delta batcher, pending requests, binary operations, and shared codex app-server child process cleanly.
func (s *Service) Close() error {
	s.reqs.reqMu.Lock()
	s.reqs.reqClosed = true
	s.reqs.reqMu.Unlock()
	s.checkpointBackgroundWork(true)
	s.closeBinaryManager()
	s.closeExternalCLIManager()
	s.cancelAllPromptSuggestions()
	s.cancelAllSessionTitleSamples()
	if !s.closed.CompareAndSwap(false, true) {
		return nil
	}
	s.hooks.hookMu.RLock()
	drivers := make([]ProviderDriver, 0, len(s.hooks.drivers))
	for _, drv := range s.hooks.drivers {
		if drv != nil {
			drivers = append(drivers, drv)
		}
	}
	s.hooks.hookMu.RUnlock()
	for _, drv := range drivers {
		_ = drv.Close()
	}
	s.clearAllSharedMCPAttachments()
	s.closeAutoArchiveManager()
	s.closeScheduledTasksManager()
	s.clearCachedCodexModels()
	s.resetThreadToolConfigs()

	s.cancelAllPendingRequests("cancelled")

	s.closeSchedulerRuntime()
	s.stallMonitor.close()
	s.batcher.Close()
	if s.drafts != nil {
		_ = s.drafts.Close()
	}
	if closer, ok := s.hooks.worktreeMgr.(interface{ Close() error }); ok && closer != nil {
		_ = closer.Close()
	}
	_ = s.store.Close()
	if s.db != nil {
		_ = s.db.Close()
	}
	return nil
}

func (s *Service) readConfigJSON(key string, out any) bool {
	if s == nil || s.db == nil {
		return false
	}
	_, ok, err := s.db.GetConfigJSON(key, out)
	return err == nil && ok
}

func (s *Service) writeConfigJSON(key string, val any) error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.PutConfigJSON(key, 1, "", s.currentTime().UnixMilli(), val)
}

func (s *Service) deleteConfigKey(key string) {
	if s == nil || s.db == nil {
		return
	}
	_ = s.db.DeleteConfig(key)
}
