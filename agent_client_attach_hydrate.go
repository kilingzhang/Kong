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
		a.agent.providerStat.Catalog.ApplyStatusSnapshot(sid, agentproto.BuildAntigravityProviderStatusSnapshot(st))
	}
	if sid == localServerID {
		a.agent.providerStat.Antigravity = st
		a.agent.providerStat.AntigravityLoaded = true
		a.agent.providerStat.AntigravityLoading = false
		a.agent.providerStat.AntigravityUpdatedAt = now
		a.agent.providerStat.AntigravityErr = ""
		if st.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentproto.AntigravityAuthPhaseVerifying {
			a.agent.providerStat.AntigravityCallbackIn = ""
			a.agent.providerStat.AgySettings.CallbackURL = ""
			a.agent.providerStat.AntigravityAutoOpened = ""
		}
		return
	}
	a.gw.Mu.Lock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		cur.Providers.AntigravityStatus = st
		cur.Providers.AntigravityLoaded = true
		cur.Providers.AntigravityLoading = false
		cur.Providers.AntigravityUpdatedAt = now
	}
	a.gw.Mu.Unlock()
	if st.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentproto.AntigravityAuthPhaseVerifying {
		if r := a.settingsCtrl().RemoteDeviceSettings(sid); r != nil {
			r.AgyForm.CallbackURL = ""
		}
	}
}

func (a *app) antigravityStatusForServer(serverID string) (agentproto.AntigravityStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.Antigravity, a.agent.providerStat.AntigravityLoaded
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.AntigravityStatus, cur.Providers.AntigravityLoaded
	}
	return agentproto.AntigravityStatus{}, false
}

func (a *app) antigravityLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.AntigravityLoading
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.AntigravityLoading
	}
	return false
}

func (a *app) antigravityStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.providerStat.AntigravityUpdatedAt
	} else {
		a.gw.Mu.RLock()
		if cur := a.gw.Nodes[sid]; cur != nil {
			updatedAt = cur.Providers.AntigravityUpdatedAt
		}
		a.gw.Mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshAntigravityStatusAsync() {
	a.refreshAntigravityStatusForServerAsync(localServerID)
}

func (a *app) refreshAntigravityStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	if sid == localServerID {
		if a.agent.providerStat.AntigravityLoading {
			return
		}
		a.agent.providerStat.AntigravityLoading = true
	} else {
		a.gw.Mu.Lock()
		cur := a.gw.Nodes[sid]
		if cur == nil || cur.Providers.AntigravityLoading {
			a.gw.Mu.Unlock()
			return
		}
		cur.Providers.AntigravityLoading = true
		a.gw.Mu.Unlock()
	}
	gen := a.gwMgr().ServerGenFor(sid)
	statusTimeout := 12 * time.Second
	refreshTimeout := 30 * time.Second
	if sid != localServerID {
		statusTimeout = 20 * time.Second
		refreshTimeout = 45 * time.Second
	}
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
		defer cancel()
		var stSnap agentproto.ProviderStatusSnapshot
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.status", map[string]any{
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
				alreadyTried = a.agent.providerStat.AntigravityAutoRefreshed
				if !alreadyTried {
					a.agent.providerStat.AntigravityAutoRefreshed = true
				}
			} else {
				a.gw.Mu.Lock()
				if cur := a.gw.Nodes[sid]; cur != nil && cur.Gen == gen {
					alreadyTried = cur.Providers.AntigravityAutoRefreshed
					if !alreadyTried {
						cur.Providers.AntigravityAutoRefreshed = true
					}
				} else {
					alreadyTried = true
				}
				a.gw.Mu.Unlock()
			}
			if !alreadyTried {
				initialSnap := st
				applyInitial := func() {
					if a.gwMgr().ServerGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.providerStat.Antigravity.Models) == 0 {
							a.agent.providerStat.Antigravity = initialSnap
							a.agent.providerStat.AntigravityLoaded = true
						}
					} else {
						a.gw.Mu.Lock()
						if cur := a.gw.Nodes[sid]; cur != nil && len(cur.Providers.AntigravityStatus.Models) == 0 {
							cur.Providers.AntigravityStatus = initialSnap
							cur.Providers.AntigravityLoaded = true
						}
						a.gw.Mu.Unlock()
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
				_, refErr := a.gwMgr().CallServerNode(refCtx, sid, "provider.refresh", map[string]any{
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
			if a.gwMgr().ServerGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.Mu.Lock()
					if cur := a.gw.Nodes[sid]; cur != nil {
						cur.Providers.AntigravityLoading = false
					}
					a.gw.Mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.providerStat.AntigravityLoading = false
				if resetAutoRefresh {
					a.agent.providerStat.AntigravityAutoRefreshed = false
				}
				if err != nil {
					a.agent.providerStat.AntigravityErr = err.Error()
				} else {
					a.applyAntigravityStatus(sid, st)
				}
			} else {
				a.gw.Mu.Lock()
				if cur := a.gw.Nodes[sid]; cur != nil {
					cur.Providers.AntigravityLoading = false
					if resetAutoRefresh {
						cur.Providers.AntigravityAutoRefreshed = false
					}
				}
				a.gw.Mu.Unlock()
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
	if sv != nil && sv.Hydration.DetachTimer != nil {
		sv.Hydration.DetachTimer.Stop()
		sv.Hydration.DetachTimer = nil
	}
	if sv != nil && sv.Hydration.AttachDebounceTimer != nil {
		sv.Hydration.AttachDebounceTimer.Stop()
		sv.Hydration.AttachDebounceTimer = nil
	}
}

func (a *app) hasInFlightRemoteAttachForServer(ownerSID, excludeSessionID string) bool {
	if normalizeServerID(ownerSID) == localServerID {
		return false
	}
	for id, view := range a.agent.sessions {
		if view == nil || id == excludeSessionID || !view.Hydration.AttachInFlight {
			continue
		}
		if sid, _ := splitServerEntityID(id); sid == ownerSID {
			return true
		}
	}
	return false
}

func (a *app) syncAgentAttachments() {
	wl := a.wsCtrl().EnsureLayout()
	desired := make(map[string]struct{})
	for _, blk := range wl.Blocks {
		if blk != nil && blk.SessionID != "" {
			if _, ok := a.agentFindSession(blk.SessionID); ok {
				desired[blk.SessionID] = struct{}{}
			}
		}
	}

	if a.gwMgr().IsInlineTestGateway() {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.Hydration.AttachSeq++
			}
		}
		now := time.Now()
		for sid := range desired {
			sv := a.agent.ensureSessionView(sid)
			sv.Hydration.LastViewedAt = now
			sv.stopDetachTimer()
			ownerSID, _ := splitServerEntityID(sid)
			if !a.gwMgr().HasControlBackendFor(ownerSID) {
				continue
			}
			a.agent.attached[sid] = true
			if !sv.Hydration.Hydrated || sv.Hydration.NeedsHydrate {
				if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
					SessionID: sid,
					Hydrate:   true,
				}); err == nil {
					a.applyAgentHydrateResult(hyd)
				} else {
					sv.Hydration.HydrateError = true
					sv.SetTurnError(err.Error(), "", "")
					sv.ContentSeq++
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
			sv.Hydration.AttachSeq++
			a.agentDetachSession(sid)
		}
	} else {
		for sid := range a.agent.attached {
			if _, need := desired[sid]; !need {
				sv := a.agent.ensureSessionView(sid)
				sv.stopDetachTimer()
				delete(a.agent.attached, sid)
				sv.Hydration.AttachSeq++
				a.agentDetachSession(sid)
			}
		}
	}

	now := time.Now()
	for sid := range desired {
		sv := a.agent.ensureSessionView(sid)
		sv.Hydration.LastViewedAt = now
		sv.stopDetachTimer()
		if !sv.Hydration.Hydrated {
			a.gwMgr().HydrateSessionFromClientCache(sid)
		}
		if a.agent.attached[sid] {
			if sv.Hydration.Hydrated && !sv.Hydration.Hydrating {
				a.agentScheduleAutoItemPulls(sid, sv)
			}
			continue
		}
		ownerSID, _ := splitServerEntityID(sid)
		if !a.gwMgr().HasControlBackendFor(ownerSID) {
			if a.winLifecycle.runtimeReady && ownerSID != localServerID {
				a.gwMgr().WakeIdleRemoteHostConnect(ownerSID)
			}
			continue
		}
		a.agent.attached[sid] = true
		sv.Hydration.AttachSeq++
		hydrate := !sv.Hydration.Hydrated || sv.Hydration.NeedsHydrate
		if a.winLifecycle.runtimeReady && ownerSID != localServerID && hydrate && a.hasInFlightRemoteAttachForServer(ownerSID, sid) {
			sessionID := sid
			seq := sv.Hydration.AttachSeq
			gen := a.gwMgr().ServerGenFor(ownerSID)
			if !sv.Hydration.Hydrated {
				sv.Hydration.Hydrating = true
				sv.ContentSeq++
				a.invalidateAllWindows()
			}
			sv.Hydration.AttachDebounceTimer = time.AfterFunc(remoteAgentSwitchDebounce, func() {
				mygo.RunOnMain(func() {
					view := a.agent.ensureSessionView(sessionID)
					view.Hydration.AttachDebounceTimer = nil
					if a.gwMgr().ServerGenFor(ownerSID) != gen || !a.agent.attached[sessionID] || view.Hydration.AttachSeq != seq {
						return
					}
					a.agentAttachSession(sessionID, !view.Hydration.Hydrated || view.Hydration.NeedsHydrate)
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
	if !a.gwMgr().HasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.Hydration.AttachInFlight {
		return
	}
	sv.Hydration.AttachInFlight = true
	sv.Hydration.AttachOp++
	op := sv.Hydration.AttachOp
	gen := a.gwMgr().ServerGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, _ = a.gwMgr().CallAgentRPC(ctx, ownerSID, "agent.session.detach", map[string]any{"session_id": sessionID}, nil)
		a.postHubUIUpdate(func() {
			view := a.agent.ensureSessionView(sessionID)
			if view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			if a.gwMgr().ServerGenFor(ownerSID) != gen {
				return
			}
			if a.agent.attached[sessionID] {
				a.agentAttachSession(sessionID, !view.Hydration.Hydrated || view.Hydration.NeedsHydrate)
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
	if !a.gwMgr().HasControlBackendFor(ownerSID) {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.Hydration.AttachInFlight {
		return
	}
	sv.Hydration.AttachInFlight = true
	sv.Hydration.AttachOp++
	op := sv.Hydration.AttachOp
	seq := sv.Hydration.AttachSeq
	hasAfterSeq := !hydrate && sv.Hydration.Hydrated
	afterSeq := sv.LastSeq
	knownTurns := buildKnownTurnFingerprints(sv)
	clearedBanner := false
	if sv.Hydration.HydrateError || sv.Hydration.HydrateAttempt >= agentAttachMaxAttempts {
		// A fresh attach (reselected session or manual retry) gets a full retry
		// budget and clears any stale attach-failure banner.
		sv.Hydration.HydrateAttempt = 0
		if sv.Hydration.HydrateError {
			sv.Hydration.HydrateError = false
			sv.ClearTurnError()
			sv.ContentSeq++
			clearedBanner = true
		}
	}
	if hydrate && !sv.Hydration.Hydrated {
		sv.Hydration.Hydrating = true
		sv.ContentSeq++
		a.invalidateAllWindows()
	} else if clearedBanner {
		a.invalidateAllWindows()
	}
	gen := a.gwMgr().ServerGenFor(ownerSID)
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
			if view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr().ServerGenFor(ownerSID) != expectedGen {
				view.Hydration.Hydrating = false
				return
			}
			stillAttached := a.agent.attached[sessionID]
			if err != nil {
				if !stillAttached {
					view.Hydration.Hydrating = false
					a.agentDetachSession(sessionID)
					a.invalidateAllWindows()
					return
				}
				a.agentAttachFailed(sessionID, hydrate, err)
				return
			}
			wasHydrateError := view.Hydration.HydrateError
			view.Hydration.HydrateAttempt = 0
			view.Hydration.HydrateError = false
			view.Hydration.Hydrating = false
			if wasHydrateError {
				view.ClearTurnError()
				view.ContentSeq++
			}
			// Always cache a successfully downloaded hydrate/replay result even if
			// the user switched away while it was in flight so switching back is instant.
			if hydrate || (hasAfterSeq && !res.Replayed) || len(res.Turns) > 0 || res.SupplementalItems != nil || res.Truncated || res.IncrementalPrefixTurns > 0 {
				a.applyAgentHydrateResult(res)
				a.invalidateAllWindows()
			} else {
				replayedAny, _ := a.applyAgentReplayedEvents(res.ReplayedEvents)
				if hasAfterSeq && res.Replayed && res.LastSeq > view.LastSeq {
					// One or more batched replay frames did not reach the view before
					// the attach response. Never advance view.LastSeq across a gap;
					// rehydrate so missing items and turn completion recover cleanly.
					a.shell().RecordDiag("session", "replay_gap_rehydrate", map[string]any{
						"session_id":      sessionID,
						"view_last_seq":   view.LastSeq,
						"server_last_seq": res.LastSeq,
					})
					view.Hydration.NeedsHydrate = true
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
				if replayedAny || view.LastSeq > afterSeq || attachChanged || view.CacheDirty {
					a.gwMgr().ScheduleClientCacheSaveSession(sessionID)
				}
			}
			if !stillAttached {
				a.agentDetachSession(sessionID)
				return
			}
			if view.Hydration.AttachSeq != seq && (!view.Hydration.Hydrated || view.Hydration.NeedsHydrate) {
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
		sv.Hydration.Hydrating = false
		a.invalidateAllWindows()
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if ownerSID != localServerID && !a.gwMgr().HasControlBackendFor(ownerSID) {
		// The remote host is currently disconnected or reconnecting; the composer
		// banner already communicates host connectivity and reconnect re-attaches.
		delete(a.agent.attached, sessionID)
		sv.Hydration.Hydrating = false
		sv.ContentSeq++
		a.invalidateAllWindows()
		return
	}
	if isPermanentAgentAttachError(err) {
		sv.Hydration.HydrateAttempt = agentAttachMaxAttempts
	} else {
		sv.Hydration.HydrateAttempt++
	}
	if sv.Hydration.HydrateAttempt >= agentAttachMaxAttempts {
		sv.Hydration.Hydrating = false
		sv.Hydration.HydrateError = true
		sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
		sv.ContentSeq++
		a.shell().RecordDiag("session", "hydrate_failed", map[string]any{
			"session_id": sessionID,
			"attempts":   sv.Hydration.HydrateAttempt,
			"hydrated":   sv.Hydration.Hydrated,
			"error":      err.Error(),
		})
		a.invalidateAllWindows()
		return
	}
	sv.ContentSeq++
	a.invalidateAllWindows()
	gen := a.gwMgr().ServerGenFor(ownerSID)
	seq := sv.Hydration.AttachSeq
	delay := time.Duration(sv.Hydration.HydrateAttempt) * agentAttachRetryDelay
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.gwMgr().ServerGenFor(ownerSID) != gen {
				return
			}
			view := a.agent.ensureSessionView(sessionID)
			if _, stillAttached := a.agent.attached[sessionID]; !stillAttached || view.Hydration.AttachSeq != seq {
				view.Hydration.Hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.gwMgr().HasControlBackendFor(ownerSID) {
				view.Hydration.Hydrating = false
				if ownerSID != localServerID {
					delete(a.agent.attached, sessionID)
				}
				a.invalidateAllWindows()
				return
			}
			a.agentAttachSession(sessionID, hydrate || !view.Hydration.Hydrated || view.Hydration.NeedsHydrate)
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
	if sv.Hydration.AttachInFlight {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.gwMgr().HasControlBackendFor(ownerSID) {
		// Keep the banner until the connection is back and hydration can
		// actually run again; reconnect re-attaches automatically.
		if ownerSID == localServerID && kit.PlatformDesktop {
			a.gwMgr().ConnectServerAsync()
		} else if ownerSID != localServerID {
			a.gwMgr().ConnectRemoteHostAsync(ownerSID)
		}
		return
	}
	if a.gwMgr().IsInlineTestGateway() {
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		sv.ContentSeq++
		a.syncAgentAttachments()
		a.invalidateAllWindows()
		return
	}
	sv.Hydration.HydrateAttempt = 0
	sv.Hydration.HydrateError = false
	sv.ClearTurnError()
	sv.Hydration.AttachSeq++
	sv.ContentSeq++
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
	if sv.Hydration.ForceRefreshing {
		return
	}
	ownerSID, _ := splitServerEntityID(sessionID)
	if !a.gwMgr().HasControlBackendFor(ownerSID) {
		sv.Hydration.NeedsHydrate = true
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		sv.ContentSeq++
		if ownerSID == localServerID && kit.PlatformDesktop {
			a.gwMgr().ConnectServerAsync()
		} else if ownerSID != localServerID {
			a.gwMgr().ConnectRemoteHostAsync(ownerSID)
		}
		a.invalidateAllWindows()
		return
	}
	if a.gwMgr().IsInlineTestGateway() {
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		var hyd agentproto.HydrateResult
		_, err := a.gwMgr().CallAgentRPC(context.Background(), ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &hyd)
		if err != nil {
			sv.Hydration.HydrateError = true
			sv.SetTurnError(a.gwMgr().FormatAppError(err), "", "")
			sv.ContentSeq++
			a.invalidateAllWindows()
			return
		}
		a.applyAgentHydrateResultWithMode(hyd, true)
		a.invalidateAllWindows()
		return
	}

	sv.Hydration.AttachInFlight = true
	sv.Hydration.ForceRefreshing = true
	sv.Hydration.AttachOp++
	sv.Hydration.AttachSeq++
	op := sv.Hydration.AttachOp
	sv.Hydration.HydrateAttempt = 0
	sv.Hydration.HydrateError = false
	sv.ClearTurnError()
	sv.Hydration.NeedsHydrate = false
	sv.ContentSeq++
	a.agent.attached[sessionID] = true
	a.invalidateAllWindows()

	gen := a.gwMgr().ServerGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
		defer cancel()
		var res agentproto.HydrateResult
		_, rpcGen, err := a.gwMgr().CallAgentRPCWithGeneration(ctx, ownerSID, "agent.session.refresh", map[string]any{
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
			if view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			view.Hydration.ForceRefreshing = false
			expectedGen := gen
			if ownerSID != localServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr().ServerGenFor(ownerSID) != expectedGen {
				view.Hydration.Hydrating = false
				a.invalidateAllWindows()
				return
			}
			if !a.agent.attached[sessionID] {
				view.Hydration.Hydrating = false
				a.agentDetachSession(sessionID)
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.agentAttachFailed(sessionID, true, err)
				return
			}
			view.Hydration.HydrateAttempt = 0
			view.Hydration.HydrateError = false
			view.Hydration.Hydrating = false
			a.applyAgentHydrateResultWithMode(res, true)
			a.invalidateAllWindows()
		})
	}()
}

func (sv *agentSessionView) resetRenderCaches() {
	if sv == nil {
		return
	}
	sv.RenderEpoch++
	sv.TurnCache.TurnMetaCacheSeq = 0
	sv.TurnCache.CachedTurnsSeq = 0
	sv.TurnCache.CachedDisplayTurns = nil
	sv.TurnCache.CachedTurnLabels = nil
	sv.TurnCache.CachedTraceSeq = 0
	sv.TurnCache.CachedTraceSummary = nil
	sv.TurnCache.CachedTraceGroups = nil
	clear(sv.Disclosures.ToolCompactHeights)
	clear(sv.Disclosures.UserMsgMeasured)
	clear(sv.Disclosures.UserMsgOverflow)
	clear(sv.DiagTraceSig)
	clear(sv.DiagStaleTools)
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
	if sv == nil || sv.TurnError == "" || sv.Hydration.Hydrating {
		return false
	}
	if sv.Hydration.HydrateError {
		return true
	}
	if sv.Hydration.AttachInFlight {
		return false
	}
	if a.winLifecycle.runtimeReady && !a.agent.attached[sessionID] {
		return true
	}
	if sv.Status == "running" || sv.ActiveTurnID != "" {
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
	if sv.Hydration.Hydrating {
		return
	}
	if sv.Hydration.HydrateError {
		sv.Hydration.AttachInFlight = false
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.Hydration.AttachInFlight {
		return
	}
	if a.winLifecycle.runtimeReady && !a.agent.attached[sessionID] {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.Status == "running" || sv.ActiveTurnID != "" {
		return
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID != sessionID {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if a.agentPaneHasComposerContent(blockID) {
		pv := a.agent.ensurePaneView(blockID)
		if pv.transUI.Busy {
			return
		}
		text := pv.draft
		sv.ClearTurnError()
		sv.ContentSeq++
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
