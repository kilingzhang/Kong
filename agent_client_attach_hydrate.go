package main

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"strings"
	"time"
)

func (a *app) applyAntigravityStatus(serverID string, st agentproto.AntigravityStatus) {
	sid := normalizeServerID(serverID)
	now := time.Now()
	if a != nil {
		a.agent.providerStat.catalog.ApplyStatusSnapshot(sid, agentproto.BuildAntigravityProviderStatusSnapshot(st))
	}
	if sid == localServerID {
		a.agent.providerStat.antigravity = st
		a.agent.providerStat.antigravityLoaded = true
		a.agent.providerStat.antigravityLoading = false
		a.agent.providerStat.antigravityUpdatedAt = now
		a.agent.providerStat.antigravityErr = ""
		if st.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentproto.AntigravityAuthPhaseVerifying {
			a.agent.providerStat.antigravityCallbackIn = ""
			a.agent.providerStat.agySettings.callbackURL = ""
			a.agent.providerStat.antigravityAutoOpened = ""
		}
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		cur.providers.antigravityStatus = st
		cur.providers.antigravityLoaded = true
		cur.providers.antigravityLoading = false
		cur.providers.antigravityUpdatedAt = now
	}
	a.gw.mu.Unlock()
	if st.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentproto.AntigravityAuthPhaseVerifying {
		if r := a.remoteDeviceSettings(sid); r != nil {
			r.agyForm.callbackURL = ""
		}
	}
}

func (a *app) antigravityStatusForServer(serverID string) (agentproto.AntigravityStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.antigravity, a.agent.providerStat.antigravityLoaded
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.antigravityStatus, cur.providers.antigravityLoaded
	}
	return agentproto.AntigravityStatus{}, false
}

func (a *app) antigravityLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.antigravityLoading
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.antigravityLoading
	}
	return false
}

func (a *app) antigravityStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.providerStat.antigravityUpdatedAt
	} else {
		a.gw.mu.RLock()
		if cur := a.gw.nodes[sid]; cur != nil {
			updatedAt = cur.providers.antigravityUpdatedAt
		}
		a.gw.mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshAntigravityStatusAsync() {
	a.refreshAntigravityStatusForServerAsync(localServerID)
}

func (a *app) refreshAntigravityStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if sid == localServerID {
		if a.agent.providerStat.antigravityLoading {
			return
		}
		a.agent.providerStat.antigravityLoading = true
	} else {
		a.gw.mu.Lock()
		cur := a.gw.nodes[sid]
		if cur == nil || cur.providers.antigravityLoading {
			a.gw.mu.Unlock()
			return
		}
		cur.providers.antigravityLoading = true
		a.gw.mu.Unlock()
	}
	gen := a.serverGenFor(sid)
	statusTimeout := 12 * time.Second
	refreshTimeout := 30 * time.Second
	if sid != localServerID {
		statusTimeout = 20 * time.Second
		refreshTimeout = 45 * time.Second
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
		defer cancel()
		var stSnap agentproto.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentproto.EngineAntigravity,
		}, &stSnap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](stSnap)
		// If Antigravity is installed and signed in on this server, but its cold-start
		// in-memory/disk model cache is empty, self-heal via provider.refresh
		// instead of leaving the picker permanently empty. Apply the initial status first
		// (keeping loading=true) and clear antigravityAutoRefreshed if the refresh fails
		// so a transient P2P/Tailscale timeout never locks the server empty.
		shouldAutoDiscover := err == nil && st.Installed && st.Account.SignedIn && len(st.Models) == 0
		resetAutoRefresh := false
		if shouldAutoDiscover {
			alreadyTried := false
			if sid == localServerID {
				alreadyTried = a.agent.providerStat.antigravityAutoRefreshed
				if !alreadyTried {
					a.agent.providerStat.antigravityAutoRefreshed = true
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil && cur.gen == gen {
					alreadyTried = cur.providers.antigravityAutoRefreshed
					if !alreadyTried {
						cur.providers.antigravityAutoRefreshed = true
					}
				} else {
					alreadyTried = true
				}
				a.gw.mu.Unlock()
			}
			if !alreadyTried {
				initialSnap := st
				applyInitial := func() {
					if a.serverGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.providerStat.antigravity.Models) == 0 {
							a.agent.providerStat.antigravity = initialSnap
							a.agent.providerStat.antigravityLoaded = true
						}
					} else {
						a.gw.mu.Lock()
						if cur := a.gw.nodes[sid]; cur != nil && len(cur.providers.antigravityStatus.Models) == 0 {
							cur.providers.antigravityStatus = initialSnap
							cur.providers.antigravityLoaded = true
						}
						a.gw.mu.Unlock()
					}
					a.invalidateAllWindows()
				}
				if a.winLifecycle.runtimeReady {
					a.postHubUIUpdate(applyInitial)
				} else {
					applyInitial()
				}

				refCtx, refCancel := context.WithTimeout(context.Background(), refreshTimeout)
				var refSnap agentproto.ProviderStatusSnapshot
				_, refErr := a.callServerNode(refCtx, sid, "provider.refresh", map[string]any{
					"driver":         agentproto.EngineAntigravity,
					"refresh_models": true,
				}, &refSnap)
				refCancel()
				refreshed, _ := agentproto.DecodeProviderStatusDetail[agentproto.AntigravityStatus](refSnap)
				if refErr == nil && (len(refreshed.Models) > 0 || refreshed.Installed) {
					st = refreshed
				}
				if refErr != nil || len(st.Models) == 0 {
					// Allow retry on next open/scope switch instead of staying empty forever.
					resetAutoRefresh = true
				}
			}
		}
		apply := func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.mu.Lock()
					if cur := a.gw.nodes[sid]; cur != nil {
						cur.providers.antigravityLoading = false
					}
					a.gw.mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.providerStat.antigravityLoading = false
				if resetAutoRefresh {
					a.agent.providerStat.antigravityAutoRefreshed = false
				}
				if err != nil {
					a.agent.providerStat.antigravityErr = err.Error()
				} else {
					a.applyAntigravityStatus(sid, st)
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil {
					cur.providers.antigravityLoading = false
					if resetAutoRefresh {
						cur.providers.antigravityAutoRefreshed = false
					}
				}
				a.gw.mu.Unlock()
				if err == nil {
					a.applyAntigravityStatus(sid, st)
				}
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			a.postHubUIUpdate(apply)
		} else {
			apply()
		}
	})
}

func (sv *agentSessionView) stopDetachTimer() {
	if sv != nil && sv.hydration.detachTimer != nil {
		sv.hydration.detachTimer.Stop()
		sv.hydration.detachTimer = nil
	}
	if sv != nil && sv.hydration.attachDebounceTimer != nil {
		sv.hydration.attachDebounceTimer.Stop()
		sv.hydration.attachDebounceTimer = nil
	}
}

func (a *app) hasInFlightRemoteAttachForServer(ownerSID, excludeSessionID string) bool {
	if normalizeServerID(ownerSID) == localServerID {
		return false
	}
	for id, view := range a.agent.sessions {
		if view == nil || id == excludeSessionID || !view.hydration.attachInFlight {
			continue
		}
		if sid, _ := splitServerEntityID(id); sid == ownerSID {
			return true
		}
	}
	return false
}

func (a *app) syncAgentAttachments() {
	wl := a.ensureLayout()
	desired := make(map[string]struct{})
	for _, blk := range wl.Blocks {
		if blk != nil && blk.SessionID != "" {
			if _, ok := a.agentFindSession(blk.SessionID); ok {
				desired[blk.SessionID] = struct{}{}
			}
		}
	}

	if a.isInlineTestGateway() {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.hydration.attachSeq++
			}
		}
		now := time.Now()
		for sid := range desired {
			sv := a.agent.ensureSessionView(sid)
			sv.hydration.lastViewedAt = now
			sv.stopDetachTimer()
			ownerSID, _ := splitServerEntityID(sid)
			if !a.hasControlBackendFor(ownerSID) {
				continue
			}
			a.agent.attached[sid] = true
			if !sv.hydration.hydrated || sv.hydration.needsHydrate {
				if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
					SessionID: sid,
					Hydrate:   true,
				}); err == nil {
					a.applyAgentHydrateResult(hyd)
				} else {
					sv.hydration.hydrateError = true
					sv.setTurnError(err.Error(), "", "")
					sv.contentSeq++
					a.invalidateAllWindows()
				}
			}
		}
		return
	}

	if a.winLifecycle.runtimeReady {
		for _, sid := range a.selectHotSessionsToDetach(desired) {
			sv := a.agent.ensureSessionView(sid)
			sv.stopDetachTimer()
			delete(a.agent.attached, sid)
			sv.hydration.attachSeq++
			a.agentDetachSession(sid)
		}
	} else {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.hydration.attachSeq++
				a.agentDetachSession(sid)
			}
		}
	}

	now := time.Now()
	for sid := range desired {
		sv := a.agent.ensureSessionView(sid)
		sv.hydration.lastViewedAt = now
		sv.stopDetachTimer()
		if !sv.hydration.hydrated {
			a.hydrateSessionFromClientCache(sid)
		}
		if a.agent.attached[sid] {
			if sv.hydration.hydrated && !sv.hydration.hydrating {
				a.agentScheduleAutoItemPulls(sid, sv)
			}
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		if !a.hasControlBackendFor(ownerSID) {
			if a.winLifecycle.runtimeReady && ownerSID != localServerID {
				a.wakeIdleRemoteHostConnect(ownerSID)
			}
			continue
		}
		a.agent.attached[sid] = true
		sv.hydration.attachSeq++
		hydrate := !sv.hydration.hydrated || sv.hydration.needsHydrate
		if a.winLifecycle.runtimeReady && ownerSID != localServerID && hydrate && a.hasInFlightRemoteAttachForServer(ownerSID, sid) {
			sessionID := sid
			seq := sv.hydration.attachSeq
			gen := a.serverGenFor(ownerSID)
			if !sv.hydration.hydrated {
				sv.hydration.hydrating = true
				sv.contentSeq++
				a.invalidateAllWindows()
			}
			sv.hydration.attachDebounceTimer = time.AfterFunc(remoteAgentSwitchDebounce, func() {
				mygo.RunOnMain(func() {
					view := a.agent.ensureSessionView(sessionID)
					view.hydration.attachDebounceTimer = nil
					if a.serverGenFor(ownerSID) != gen || !a.agent.attached[sessionID] || view.hydration.attachSeq != seq {
						return
					}
					a.agentAttachSession(sessionID, !view.hydration.hydrated || view.hydration.needsHydrate)
				})
			})
			continue
		}
		a.agentAttachSession(sid, hydrate)
	}
}

func (a *app) agentDetachSession(sessionID string) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydration.attachInFlight {
		return
	}
	sv.hydration.attachInFlight = true
	sv.hydration.attachOp++
	op := sv.hydration.attachOp
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = a.callAgentRPC(ctx, ownerSID, "agent.session.detach", map[string]any{"session_id": sessionID}, nil)
		a.postHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.hydration.attachOp != op {
				return
			}
			view.hydration.attachInFlight = false
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			if a.agent.attached[sessionID] {
				a.agentAttachSession(sessionID, !view.hydration.hydrated || view.hydration.needsHydrate)
			}
		})
	}()
}

// codexAttachSession subscribes this app to a session and hydrates its history.
// Both initial hydration and subsequent re-attach sync retry automatically with
// a short backoff so a cold codex app-server, a just-restarted Kong server, or a
// transient remote-relay stall recovers without user action.
func (a *app) agentAttachSession(sessionID string, hydrate bool) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydration.attachInFlight {
		return
	}
	sv.hydration.attachInFlight = true
	sv.hydration.attachOp++
	op := sv.hydration.attachOp
	seq := sv.hydration.attachSeq
	hasAfterSeq := !hydrate && sv.hydration.hydrated
	afterSeq := sv.lastSeq
	knownTurns := buildKnownTurnFingerprints(sv)
	clearedBanner := false
	if sv.hydration.hydrateError || sv.hydration.hydrateAttempt >= agentAttachMaxAttempts {
		// A fresh attach (reselected session or manual retry) gets a full retry
		// budget and clears any stale attach-failure banner.
		sv.hydration.hydrateAttempt = 0
		if sv.hydration.hydrateError {
			sv.hydration.hydrateError = false
			sv.clearTurnError()
			sv.contentSeq++
			clearedBanner = true
		}
	}
	if hydrate && !sv.hydration.hydrated {
		sv.hydration.hydrating = true
		sv.contentSeq++
		a.invalidateAllWindows()
	} else if clearedBanner {
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
		defer cancel()
		res, rpcGen, err := a.chatPort().AttachSession(ctx, ownerSID, agentchat.AttachRequest{
			SessionID:   sessionID,
			Hydrate:     hydrate,
			AfterSeq:    afterSeq,
			HasAfterSeq: hasAfterSeq,
			BatchReplay: hasAfterSeq,
			KnownTurns:  knownTurns,
		})
		a.postHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.hydration.attachOp != op {
				return
			}
			view.hydration.attachInFlight = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.serverGenFor(ownerSID) != expectedGen {
				view.hydration.hydrating = false
				return
			}
			stillAttached := a.agent.attached[sessionID]
			if err != nil {
				if !stillAttached {
					view.hydration.hydrating = false
					a.agentDetachSession(sessionID)
					a.invalidateAllWindows()
					return
				}
				a.agentAttachFailed(sessionID, hydrate, err)
				return
			}
			wasHydrateError := view.hydration.hydrateError
			view.hydration.hydrateAttempt = 0
			view.hydration.hydrateError = false
			view.hydration.hydrating = false
			if wasHydrateError {
				view.clearTurnError()
				view.contentSeq++
			}
			// Always cache a successfully downloaded hydrate/replay result even if
			// the user switched away while it was in flight so switching back is instant.
			if hydrate || (hasAfterSeq && !res.Replayed) || len(res.Turns) > 0 || res.SupplementalItems != nil || res.Truncated || res.IncrementalPrefixTurns > 0 {
				a.applyAgentHydrateResult(res)
				a.invalidateAllWindows()
			} else {
				replayedAny, _ := a.applyAgentReplayedEvents(res.ReplayedEvents)
				if hasAfterSeq && res.Replayed && res.LastSeq > view.lastSeq {
					// One or more batched replay frames did not reach the view before
					// the attach response. Never advance view.lastSeq across a gap;
					// rehydrate so missing items and turn completion recover cleanly.
					a.shell().RecordDiag("session", "replay_gap_rehydrate", map[string]any{
						"session_id":      sessionID,
						"view_last_seq":   view.lastSeq,
						"server_last_seq": res.LastSeq,
					})
					view.hydration.needsHydrate = true
					if stillAttached {
						a.agentAttachSession(sessionID, true)
					} else {
						a.agentDetachSession(sessionID)
					}
					return
				}
				attachChanged := a.applyAgentAttachResult(sessionID, res)
				if attachChanged || replayedAny || wasHydrateError {
					a.invalidateAllWindows()
				}
				if replayedAny || view.lastSeq > afterSeq || attachChanged || view.cacheDirty {
					a.scheduleClientCacheSaveSession(sessionID)
				}
			}
			if !stillAttached {
				a.agentDetachSession(sessionID)
				return
			}
			if view.hydration.attachSeq != seq && (!view.hydration.hydrated || view.hydration.needsHydrate) {
				a.agentAttachSession(sessionID, true)
			}
		})
	}()
}

func isPermanentAgentAttachError(err error) bool {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Status == 400 || apiErr.Status == 404
	}
	return false
}

// codexAttachFailed keeps the session usable through automatic retries and turns
// the failure into an actionable banner with a manual retry after the last attempt.
func (a *app) agentAttachFailed(sessionID string, hydrate bool, err error) {
	sv := a.agent.ensureSessionView(sessionID)
	if _, stillAttached := a.agent.attached[sessionID]; !stillAttached {
		sv.hydration.hydrating = false
		a.invalidateAllWindows()
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if ownerSID != localServerID && !a.hasControlBackendFor(ownerSID) {
		// The remote host is currently disconnected or reconnecting; the composer
		// banner already communicates host connectivity and reconnect re-attaches.
		delete(a.agent.attached, sessionID)
		sv.hydration.hydrating = false
		sv.contentSeq++
		a.invalidateAllWindows()
		return
	}
	if isPermanentAgentAttachError(err) {
		sv.hydration.hydrateAttempt = agentAttachMaxAttempts
	} else {
		sv.hydration.hydrateAttempt++
	}
	if sv.hydration.hydrateAttempt >= agentAttachMaxAttempts {
		sv.hydration.hydrating = false
		sv.hydration.hydrateError = true
		sv.setTurnError(a.formatAppError(err), "", "")
		sv.contentSeq++
		a.shell().RecordDiag("session", "hydrate_failed", map[string]any{
			"session_id": sessionID,
			"attempts":   sv.hydration.hydrateAttempt,
			"hydrated":   sv.hydration.hydrated,
			"error":      err.Error(),
		})
		a.invalidateAllWindows()
		return
	}
	sv.contentSeq++
	a.invalidateAllWindows()
	gen := a.serverGenFor(ownerSID)
	seq := sv.hydration.attachSeq
	delay := time.Duration(sv.hydration.hydrateAttempt) * agentAttachRetryDelay
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.serverGenFor(ownerSID) != gen {
				return
			}
			view := a.agent.ensureSessionView(sessionID)
			if _, stillAttached := a.agent.attached[sessionID]; !stillAttached || view.hydration.attachSeq != seq {
				view.hydration.hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.hasControlBackendFor(ownerSID) {
				view.hydration.hydrating = false
				if ownerSID != localServerID {
					delete(a.agent.attached, sessionID)
				}
				a.invalidateAllWindows()
				return
			}
			a.agentAttachSession(sessionID, hydrate || !view.hydration.hydrated || view.hydration.needsHydrate)
		})
	})
}

// codexRetryHydrateSession restarts history hydration after the automatic
// attempts are exhausted, driven by the banner's retry action.
func (a *app) agentRetryHydrateSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydration.attachInFlight {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		// Keep the banner until the connection is back and hydration can
		// actually run again; reconnect re-attaches automatically.
		if ownerSID == localServerID && kit.PlatformDesktop {
			a.connectServerAsync()
		} else if ownerSID != localServerID {
			a.connectRemoteHostAsync(ownerSID)
		}
		return
	}
	if a.isInlineTestGateway() {
		sv.hydration.hydrateAttempt = 0
		sv.hydration.hydrateError = false
		sv.clearTurnError()
		sv.contentSeq++
		a.syncAgentAttachments()
		a.invalidateAllWindows()
		return
	}
	sv.hydration.hydrateAttempt = 0
	sv.hydration.hydrateError = false
	sv.clearTurnError()
	sv.hydration.attachSeq++
	sv.contentSeq++
	a.agent.attached[sessionID] = true
	a.agentAttachSession(sessionID, true)
	a.invalidateAllWindows()
}

// agentForceRefreshSession forces a full server fetch of the latest messages and
// state for sessionID, then clears cached layout/markdown state and re-renders
// the timeline from the authoritative response.
func (a *app) agentForceRefreshSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydration.forceRefreshing {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.hasControlBackendFor(ownerSID) {
		sv.hydration.needsHydrate = true
		sv.hydration.hydrateAttempt = 0
		sv.hydration.hydrateError = false
		sv.clearTurnError()
		sv.contentSeq++
		if ownerSID == localServerID && kit.PlatformDesktop {
			a.connectServerAsync()
		} else if ownerSID != localServerID {
			a.connectRemoteHostAsync(ownerSID)
		}
		a.invalidateAllWindows()
		return
	}
	if a.isInlineTestGateway() {
		sv.hydration.hydrateAttempt = 0
		sv.hydration.hydrateError = false
		sv.clearTurnError()
		var hyd agentproto.HydrateResult
		_, err := a.callAgentRPC(context.Background(), ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &hyd)
		if err != nil {
			sv.hydration.hydrateError = true
			sv.setTurnError(a.formatAppError(err), "", "")
			sv.contentSeq++
			a.invalidateAllWindows()
			return
		}
		a.applyAgentHydrateResultWithMode(hyd, true)
		a.invalidateAllWindows()
		return
	}

	sv.hydration.attachInFlight = true
	sv.hydration.forceRefreshing = true
	sv.hydration.attachOp++
	sv.hydration.attachSeq++
	op := sv.hydration.attachOp
	sv.hydration.hydrateAttempt = 0
	sv.hydration.hydrateError = false
	sv.clearTurnError()
	sv.hydration.needsHydrate = false
	sv.contentSeq++
	a.agent.attached[sessionID] = true
	a.invalidateAllWindows()

	gen := a.serverGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
		defer cancel()
		var res agentproto.HydrateResult
		_, rpcGen, err := a.callAgentRPCWithGeneration(ctx, ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &res)
		if err != nil && agentErrIsMethodNotFound(err) {
			res, rpcGen, err = a.chatPort().AttachSession(ctx, ownerSID, agentchat.AttachRequest{
				SessionID: sessionID,
				Hydrate:   true,
			})
		}
		a.postHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.hydration.attachOp != op {
				return
			}
			view.hydration.attachInFlight = false
			view.hydration.forceRefreshing = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.serverGenFor(ownerSID) != expectedGen {
				view.hydration.hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.agent.attached[sessionID] {
				view.hydration.hydrating = false
				a.agentDetachSession(sessionID)
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.agentAttachFailed(sessionID, true, err)
				return
			}
			view.hydration.hydrateAttempt = 0
			view.hydration.hydrateError = false
			view.hydration.hydrating = false
			a.applyAgentHydrateResultWithMode(res, true)
			a.invalidateAllWindows()
		})
	}()
}

func (sv *agentSessionView) resetRenderCaches() {
	if sv == nil {
		return
	}
	sv.renderEpoch++
	sv.turnCache.turnMetaCacheSeq = 0
	sv.turnCache.cachedTurnsSeq = 0
	sv.turnCache.cachedDisplayTurns = nil
	sv.turnCache.cachedTurnLabels = nil
	sv.turnCache.cachedTraceSeq = 0
	sv.turnCache.cachedTraceSummary = nil
	sv.turnCache.cachedTraceGroups = nil
	clear(sv.disclosures.toolCompactHeights)
	clear(sv.disclosures.userMsgMeasured)
	clear(sv.disclosures.userMsgOverflow)
	clear(sv.diagTraceSig)
	clear(sv.diagStaleTools)
}

func (a *app) isSessionDisplayedInAnyPane(sessionID string) bool {
	if a == nil || sessionID == "" || a.layout == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk != nil && blk.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (a *app) resetSessionPaneRenderCaches(sessionID string) {
	if sessionID == "" {
		return
	}
	var blocks map[string]*UIBlock
	if a.layout != nil {
		blocks = a.layout.Blocks
	}
	for blockID, pv := range a.agent.panes {
		if pv == nil {
			continue
		}
		matches := pv.scrollAnchor.lastSessionID == sessionID
		if !matches && blocks != nil {
			if blk := blocks[blockID]; blk != nil && blk.SessionID == sessionID {
				matches = true
			}
		}
		if !matches {
			continue
		}
		clear(pv.mdLayout.turnHeights)
		clear(pv.mdLayout.turnHeightSegCounts)
		clear(pv.mdLayout.codeLinkCache)
		pv.mdLayout.mdOptsKeyLight = agentMdOptsKey{}
		pv.mdLayout.mdOptsKeyDark = agentMdOptsKey{}
		pv.mdLayout.traceMdOptsKeyLight = agentMdOptsKey{}
		pv.mdLayout.traceMdOptsKeyDark = agentMdOptsKey{}
		pv.mdLayout.cardMdOptsKeyLight = agentMdOptsKey{}
		pv.mdLayout.cardMdOptsKeyDark = agentMdOptsKey{}
		pv.scrollAnchor.lastMaxY = 0
	}
}

func (a *app) agentPaneHasComposerContent(blockID string) bool {
	if blockID == "" {
		return false
	}
	pv := a.agent.panes[blockID]
	if pv == nil {
		return false
	}
	return strings.TrimSpace(pv.draft) != "" ||
		len(pv.attachments) > 0 ||
		len(pv.media) > 0 ||
		len(pv.selectedSkills) > 0 ||
		len(pv.mentions) > 0
}

func (a *app) agentCanRetryTurnError(blk *UIBlock, sessionID string, sv *agentSessionView) bool {
	if sv == nil || sv.turnError == "" || sv.hydration.hydrating {
		return false
	}
	if sv.hydration.hydrateError {
		return true
	}
	if sv.hydration.attachInFlight {
		return false
	}
	if a.winLifecycle.runtimeReady && !a.agent.attached[sessionID] {
		return true
	}
	if sv.status == "running" || sv.activeTurnID != "" {
		return false
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return false
	}
	if blk != nil && blk.SessionID == sessionID {
		if a.agentPaneHasComposerContent(blk.ID) {
			return true
		}
		if canResume, _, _ := a.agentSessionResumeState(blk, sv); canResume {
			return true
		}
	}
	return false
}

// agentRetryTurnError handles the Retry button on the bottom error banner for
// both session attach/hydrate failures and failed turns so a session never gets
// stranded on an unrecoverable error banner.
func (a *app) agentRetryTurnError(blockID, sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.hydration.hydrating {
		return
	}
	if sv.hydration.hydrateError {
		sv.hydration.attachInFlight = false
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.hydration.attachInFlight {
		return
	}
	if a.winLifecycle.runtimeReady && !a.agent.attached[sessionID] {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.status == "running" || sv.activeTurnID != "" {
		return
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	blk := a.ensureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID != sessionID {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if a.agentPaneHasComposerContent(blockID) {
		pv := a.agent.ensurePaneView(blockID)
		if pv.transUI.transBusy {
			return
		}
		text := pv.draft
		sv.clearTurnError()
		sv.contentSeq++
		a.agentSubmitOrSteerMode(blockID, text, false)
		a.invalidateAllWindows()
		return
	}
	if canResume, _, _ := a.agentSessionResumeState(blk, sv); canResume {
		a.agentResumeSession(blockID, a.msg().AgentContinuePrompt())
		return
	}
	a.agentRetryHydrateSession(sessionID)
}
