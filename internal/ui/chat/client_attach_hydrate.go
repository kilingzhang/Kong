package chat

import (
	"context"
	"errors"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"strings"
	"time"
)

func (a *Controller) ApplyAntigravityStatus(serverID string, st agentproto.AntigravityStatus) {
	sid := pathfmt.NormalizeServerID(serverID)
	now := time.Now()
	if a != nil {
		a.State.ProviderStat.Catalog.ApplyStatusSnapshot(sid, agentproto.BuildAntigravityProviderStatusSnapshot(st))
	}
	if sid == gateway.LocalServerID {
		a.State.ProviderStat.Antigravity = st
		a.State.ProviderStat.AntigravityLoaded = true
		a.State.ProviderStat.AntigravityLoading = false
		a.State.ProviderStat.AntigravityUpdatedAt = now
		a.State.ProviderStat.AntigravityErr = ""
		if st.AuthState.Phase != agentproto.AntigravityAuthPhaseWaiting && st.AuthState.Phase != agentproto.AntigravityAuthPhaseVerifying {
			a.State.ProviderStat.AntigravityCallbackIn = ""
			a.State.ProviderStat.AgySettings.CallbackURL = ""
			a.State.ProviderStat.AntigravityAutoOpened = ""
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
		a.Host.ClearRemoteAntigravityCallbackURL(sid)
	}
}

func (a *Controller) AntigravityStatusForServer(serverID string) (agentproto.AntigravityStatus, bool) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		return a.State.ProviderStat.Antigravity, a.State.ProviderStat.AntigravityLoaded
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.AntigravityStatus, cur.Providers.AntigravityLoaded
	}
	return agentproto.AntigravityStatus{}, false
}

func (a *Controller) AntigravityLoadingForServer(serverID string) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		return a.State.ProviderStat.AntigravityLoading
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.AntigravityLoading
	}
	return false
}

func (a *Controller) antigravityStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	var updatedAt time.Time
	if sid == gateway.LocalServerID {
		updatedAt = a.State.ProviderStat.AntigravityUpdatedAt
	} else {
		a.gw.Mu.RLock()
		if cur := a.gw.Nodes[sid]; cur != nil {
			updatedAt = cur.Providers.AntigravityUpdatedAt
		}
		a.gw.Mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *Controller) refreshAntigravityStatusAsync() {
	a.RefreshAntigravityStatusForServerAsync(gateway.LocalServerID)
}

func (a *Controller) RefreshAntigravityStatusForServerAsync(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	if sid == gateway.LocalServerID {
		if a.State.ProviderStat.AntigravityLoading {
			return
		}
		a.State.ProviderStat.AntigravityLoading = true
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
	gen := a.gwMgr.ServerGenFor(sid)
	statusTimeout := 12 * time.Second
	refreshTimeout := 30 * time.Second
	if sid != gateway.LocalServerID {
		statusTimeout = 20 * time.Second
		refreshTimeout = 45 * time.Second
	}
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), statusTimeout)
		defer cancel()
		var stSnap agentproto.ProviderStatusSnapshot
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.status", map[string]any{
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
			if sid == gateway.LocalServerID {
				alreadyTried = a.State.ProviderStat.AntigravityAutoRefreshed
				if !alreadyTried {
					a.State.ProviderStat.AntigravityAutoRefreshed = true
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
					if a.gwMgr.ServerGenFor(sid) != gen {
						return
					}
					if sid == gateway.LocalServerID {
						if len(a.State.ProviderStat.Antigravity.Models) == 0 {
							a.State.ProviderStat.Antigravity = initialSnap
							a.State.ProviderStat.AntigravityLoaded = true
						}
					} else {
						a.gw.Mu.Lock()
						if cur := a.gw.Nodes[sid]; cur != nil && len(cur.Providers.AntigravityStatus.Models) == 0 {
							cur.Providers.AntigravityStatus = initialSnap
							cur.Providers.AntigravityLoaded = true
						}
						a.gw.Mu.Unlock()
					}
					a.Host.InvalidateAllWindows()
				}
				if a.Host.RuntimeReady() {
					a.Host.PostHubUIUpdate(applyInitial)
				} else {
					applyInitial()
				}

				refCtx, refCancel := context.WithTimeout(context.Background(), refreshTimeout)
				var refSnap agentproto.ProviderStatusSnapshot
				_, refErr := a.gwMgr.CallServerNode(refCtx, sid, "provider.refresh", map[string]any{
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
			if a.gwMgr.ServerGenFor(sid) != gen {
				if sid != gateway.LocalServerID {
					a.gw.Mu.Lock()
					if cur := a.gw.Nodes[sid]; cur != nil {
						cur.Providers.AntigravityLoading = false
					}
					a.gw.Mu.Unlock()
				}
				return
			}
			if sid == gateway.LocalServerID {
				a.State.ProviderStat.AntigravityLoading = false
				if resetAutoRefresh {
					a.State.ProviderStat.AntigravityAutoRefreshed = false
				}
				if err != nil {
					a.State.ProviderStat.AntigravityErr = err.Error()
				} else {
					a.ApplyAntigravityStatus(sid, st)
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
					a.ApplyAntigravityStatus(sid, st)
				}
			}
			a.Host.InvalidateAllWindows()
		}
		if a.Host.RuntimeReady() {
			a.Host.PostHubUIUpdate(apply)
		} else {
			apply()
		}
	})
}

func (sv *SessionView) StopDetachTimer() {
	if sv != nil && sv.Hydration.DetachTimer != nil {
		sv.Hydration.DetachTimer.Stop()
		sv.Hydration.DetachTimer = nil
	}
	if sv != nil && sv.Hydration.AttachDebounceTimer != nil {
		sv.Hydration.AttachDebounceTimer.Stop()
		sv.Hydration.AttachDebounceTimer = nil
	}
}

func (a *Controller) hasInFlightRemoteAttachForServer(ownerSID, excludeSessionID string) bool {
	if pathfmt.NormalizeServerID(ownerSID) == gateway.LocalServerID {
		return false
	}
	for id, view := range a.State.Sessions {
		if view == nil || id == excludeSessionID || !view.Hydration.AttachInFlight {
			continue
		}
		if sid, _ := kit.SplitServerEntityID(id); sid == ownerSID {
			return true
		}
	}
	return false
}

func (a *Controller) SyncAgentAttachments() {
	wl := a.Host.EnsureLayout()
	pinsReleased := a.syncWorkspaceHistoryPins(wl)
	if pinsReleased {
		defer a.pruneDetachedSessionHistory(detachedHistoryBudget)
	}
	desired := make(map[string]struct{})
	for _, blk := range wl.Blocks {
		if blk != nil && blk.SessionID != "" {
			if _, ok := a.AgentFindSession(blk.SessionID); ok {
				desired[blk.SessionID] = struct{}{}
			}
		}
	}

	if a.gwMgr.IsInlineTestGateway() {
		detached := false
		for sid := range a.State.Attached {
			if _, need := desired[sid]; !need {
				sv := a.State.EnsureSessionView(sid)
				sv.StopDetachTimer()
				delete(a.State.Attached, sid)
				sv.Hydration.AttachSeq++
				detached = true
			}
		}
		if detached && !pinsReleased {
			defer a.pruneDetachedSessionHistory(detachedHistoryBudget)
		}
		now := time.Now()
		for sid := range desired {
			sv := a.State.EnsureSessionView(sid)
			sv.Hydration.LastViewedAt = now
			sv.StopDetachTimer()
			ownerSID, _ := kit.SplitServerEntityID(sid)
			if !a.gwMgr.HasControlBackendFor(ownerSID) {
				continue
			}
			a.State.Attached[sid] = true
			if sv.needsHistoryHydrate() {
				if hyd, _, err := a.chatPort().AttachSession(context.Background(), ownerSID, agentchat.AttachRequest{
					SessionID: sid,
					Hydrate:   true,
				}); err == nil {
					a.ApplyAgentHydrateResult(hyd)
				} else {
					sv.Hydration.HydrateError = true
					sv.SetTurnError(err.Error(), "", "")
					sv.ContentSeq++
					a.Host.InvalidateAllWindows()
				}
			}
		}
		return
	}

	if a.Host.RuntimeReady() {
		for _, sid := range a.selectHotSessionsToDetach(desired) {
			sv := a.State.EnsureSessionView(sid)
			sv.StopDetachTimer()
			delete(a.State.Attached, sid)
			sv.Hydration.AttachSeq++
			a.agentDetachSession(sid)
		}
	} else {
		for sid := range a.State.Attached {
			if _, need := desired[sid]; !need {
				sv := a.State.EnsureSessionView(sid)
				sv.StopDetachTimer()
				delete(a.State.Attached, sid)
				sv.Hydration.AttachSeq++
				a.agentDetachSession(sid)
			}
		}
	}

	now := time.Now()
	for sid := range desired {
		sv := a.State.EnsureSessionView(sid)
		sv.Hydration.LastViewedAt = now
		sv.StopDetachTimer()
		if !sv.Hydration.Hydrated {
			a.gwMgr.HydrateSessionFromClientCache(sid)
		}
		if a.State.Attached[sid] {
			if sv.Hydration.Hydrated && !sv.Hydration.Hydrating {
				a.agentScheduleAutoItemPulls(sid, sv)
			}
			continue
		}
		ownerSID, _ := kit.SplitServerEntityID(sid)
		if !a.gwMgr.HasControlBackendFor(ownerSID) {
			if a.Host.RuntimeReady() && ownerSID != gateway.LocalServerID {
				a.gwMgr.WakeIdleRemoteHostConnect(ownerSID)
			}
			continue
		}
		a.State.Attached[sid] = true
		sv.Hydration.AttachSeq++
		hydrate := sv.needsHistoryHydrate()
		if a.Host.RuntimeReady() && ownerSID != gateway.LocalServerID && hydrate && a.hasInFlightRemoteAttachForServer(ownerSID, sid) {
			sessionID := sid
			seq := sv.Hydration.AttachSeq
			gen := a.gwMgr.ServerGenFor(ownerSID)
			if !sv.Hydration.Hydrated {
				sv.Hydration.Hydrating = true
				sv.ContentSeq++
				a.Host.InvalidateAllWindows()
			}
			sv.Hydration.AttachDebounceTimer = time.AfterFunc(remoteAgentSwitchDebounce, func() {
				mygo.RunOnMain(func() {
					view := a.State.EnsureSessionView(sessionID)
					view.Hydration.AttachDebounceTimer = nil
					if a.gwMgr.ServerGenFor(ownerSID) != gen || !a.State.Attached[sessionID] || view.Hydration.AttachSeq != seq {
						return
					}
					a.AgentAttachSession(sessionID, view.needsHistoryHydrate())
				})
			})
			continue
		}
		a.AgentAttachSession(sid, hydrate)
	}
}

func (a *Controller) agentDetachSession(sessionID string) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	gen := a.gwMgr.ServerGenFor(ownerSID)
	sv.historyRetention.unconfirmedDetach = gen + 1
	if sv.Hydration.AttachInFlight {
		return
	}
	sv.Hydration.AttachInFlight = true
	sv.Hydration.AttachOp++
	op := sv.Hydration.AttachOp
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_, err := a.gwMgr.CallAgentRPC(ctx, ownerSID, "agent.session.detach", map[string]any{"session_id": sessionID}, nil)
		a.Host.PostHubUIUpdate(func() {
			view := a.State.Sessions[sessionID]
			if view == nil || view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			if a.gwMgr.ServerGenFor(ownerSID) != gen {
				return
			}
			if err == nil {
				view.historyRetention.unconfirmedDetach = 0
			}
			if a.State.Attached[sessionID] {
				a.AgentAttachSession(sessionID, view.needsHistoryHydrate())
			} else if err == nil {
				a.pruneDetachedSessionHistory(detachedHistoryBudget)
			}
		})
	}()
}

// codexAttachSession subscribes this app to a session and hydrates its history.
// Both initial hydration and subsequent re-attach sync retry automatically with
// a short backoff so a cold codex app-server, a just-restarted Kong server, or a
// transient remote-relay stall recovers without user action.
func (a *Controller) AgentAttachSession(sessionID string, hydrate bool) {
	if sessionID == "" {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Hydration.AttachInFlight {
		return
	}
	sv.Hydration.AttachInFlight = true
	sv.Hydration.AttachOp++
	op := sv.Hydration.AttachOp
	seq := sv.Hydration.AttachSeq
	// A disk placeholder after memory eviction must not turn this into a
	// replay-only attach based on a potentially older disk snapshot.
	hydrate = hydrate || sv.historyRetention.source == sessionHistoryEvicted
	hasAfterSeq := !hydrate && sv.Hydration.Hydrated
	afterSeq := sv.LastSeq
	knownTurns := BuildKnownTurnFingerprints(sv)
	clearedBanner := false
	if sv.Hydration.HydrateError || sv.Hydration.HydrateAttempt >= AgentAttachMaxAttempts {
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
		a.Host.InvalidateAllWindows()
	} else if clearedBanner {
		a.Host.InvalidateAllWindows()
	}
	gen := a.gwMgr.ServerGenFor(ownerSID)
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
		a.Host.PostHubUIUpdate(func() {
			view := a.State.EnsureSessionView(sessionID)
			if view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			expectedGen := gen
			if ownerSID != gateway.LocalServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr.ServerGenFor(ownerSID) != expectedGen {
				view.Hydration.Hydrating = false
				return
			}
			stillAttached := a.State.Attached[sessionID]
			if err != nil {
				if !stillAttached {
					view.Hydration.Hydrating = false
					a.agentDetachSession(sessionID)
					a.Host.InvalidateAllWindows()
					return
				}
				a.AgentAttachFailed(sessionID, hydrate, err)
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
				a.ApplyAgentHydrateResult(res)
				a.Host.InvalidateAllWindows()
			} else {
				replayedAny, _ := a.ApplyAgentReplayedEvents(res.ReplayedEvents)
				if hasAfterSeq && res.Replayed && res.LastSeq > view.LastSeq {
					// One or more batched replay frames did not reach the view before
					// the attach response. Never advance view.LastSeq across a gap;
					// rehydrate so missing items and turn completion recover cleanly.
					a.Host.RecordDiag("session", "replay_gap_rehydrate", map[string]any{
						"session_id":      sessionID,
						"view_last_seq":   view.LastSeq,
						"server_last_seq": res.LastSeq,
					})
					view.Hydration.NeedsHydrate = true
					if stillAttached {
						a.AgentAttachSession(sessionID, true)
					} else {
						a.agentDetachSession(sessionID)
					}
					return
				}
				if hasAfterSeq && res.Replayed && view.historyRetention.source == sessionHistoryDiskOnly {
					// The current owner has confirmed the disk cursor and replayed its tail.
					view.historyRetention.source = sessionHistoryLive
				}
				attachChanged := a.ApplyAgentAttachResult(sessionID, res)
				if attachChanged || replayedAny || wasHydrateError {
					a.Host.InvalidateAllWindows()
				}
				if replayedAny || view.LastSeq > afterSeq || attachChanged || view.CacheDirty {
					a.gwMgr.ScheduleClientCacheSaveSession(sessionID)
				}
			}
			if !stillAttached {
				a.agentDetachSession(sessionID)
				return
			}
			if view.Hydration.AttachSeq != seq && view.needsHistoryHydrate() {
				a.AgentAttachSession(sessionID, true)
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
func (a *Controller) AgentAttachFailed(sessionID string, hydrate bool, err error) {
	sv := a.State.EnsureSessionView(sessionID)
	if _, stillAttached := a.State.Attached[sessionID]; !stillAttached {
		sv.Hydration.Hydrating = false
		a.Host.InvalidateAllWindows()
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if ownerSID != gateway.LocalServerID && !a.gwMgr.HasControlBackendFor(ownerSID) {
		// The remote host is currently disconnected or reconnecting; the composer
		// banner already communicates host connectivity and reconnect re-attaches.
		delete(a.State.Attached, sessionID)
		sv.Hydration.Hydrating = false
		sv.ContentSeq++
		a.Host.InvalidateAllWindows()
		return
	}
	if isPermanentAgentAttachError(err) {
		sv.Hydration.HydrateAttempt = AgentAttachMaxAttempts
	} else {
		sv.Hydration.HydrateAttempt++
	}
	if sv.Hydration.HydrateAttempt >= AgentAttachMaxAttempts {
		sv.Hydration.Hydrating = false
		sv.Hydration.HydrateError = true
		sv.SetTurnError(a.gwMgr.FormatAppError(err), "", "")
		sv.ContentSeq++
		a.Host.RecordDiag("session", "hydrate_failed", map[string]any{
			"session_id": sessionID,
			"attempts":   sv.Hydration.HydrateAttempt,
			"hydrated":   sv.Hydration.Hydrated,
			"error":      err.Error(),
		})
		a.Host.InvalidateAllWindows()
		return
	}
	sv.ContentSeq++
	a.Host.InvalidateAllWindows()
	gen := a.gwMgr.ServerGenFor(ownerSID)
	seq := sv.Hydration.AttachSeq
	delay := time.Duration(sv.Hydration.HydrateAttempt) * agentAttachRetryDelay
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if a.gwMgr.ServerGenFor(ownerSID) != gen {
				return
			}
			view := a.State.EnsureSessionView(sessionID)
			if _, stillAttached := a.State.Attached[sessionID]; !stillAttached || view.Hydration.AttachSeq != seq {
				view.Hydration.Hydrating = false
				a.Host.InvalidateAllWindows()
				return
			}
			if !a.gwMgr.HasControlBackendFor(ownerSID) {
				view.Hydration.Hydrating = false
				if ownerSID != gateway.LocalServerID {
					delete(a.State.Attached, sessionID)
				}
				a.Host.InvalidateAllWindows()
				return
			}
			a.AgentAttachSession(sessionID, hydrate || view.needsHistoryHydrate())
		})
	})
}

// codexRetryHydrateSession restarts history hydration after the automatic
// attempts are exhausted, driven by the banner's retry action.
func (a *Controller) agentRetryHydrateSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Hydration.AttachInFlight {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		// Keep the banner until the connection is back and hydration can
		// actually run again; reconnect re-attaches automatically.
		if ownerSID == gateway.LocalServerID && kit.PlatformDesktop {
			a.gwMgr.ConnectServerAsync()
		} else if ownerSID != gateway.LocalServerID {
			a.gwMgr.ConnectRemoteHostAsync(ownerSID)
		}
		return
	}
	if a.gwMgr.IsInlineTestGateway() {
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		sv.ContentSeq++
		a.SyncAgentAttachments()
		a.Host.InvalidateAllWindows()
		return
	}
	sv.Hydration.HydrateAttempt = 0
	sv.Hydration.HydrateError = false
	sv.ClearTurnError()
	sv.Hydration.AttachSeq++
	sv.ContentSeq++
	a.State.Attached[sessionID] = true
	a.AgentAttachSession(sessionID, true)
	a.Host.InvalidateAllWindows()
}

// agentForceRefreshSession forces a full server fetch of the latest messages and
// state for sessionID, then clears cached layout/markdown state and re-renders
// the timeline from the authoritative response.
func (a *Controller) AgentForceRefreshSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.Hydration.ForceRefreshing {
		return
	}
	ownerSID, _ := kit.SplitServerEntityID(sessionID)
	if !a.gwMgr.HasControlBackendFor(ownerSID) {
		sv.Hydration.NeedsHydrate = true
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		sv.ContentSeq++
		if ownerSID == gateway.LocalServerID && kit.PlatformDesktop {
			a.gwMgr.ConnectServerAsync()
		} else if ownerSID != gateway.LocalServerID {
			a.gwMgr.ConnectRemoteHostAsync(ownerSID)
		}
		a.Host.InvalidateAllWindows()
		return
	}
	if a.gwMgr.IsInlineTestGateway() {
		sv.Hydration.HydrateAttempt = 0
		sv.Hydration.HydrateError = false
		sv.ClearTurnError()
		var hyd agentproto.HydrateResult
		_, err := a.gwMgr.CallAgentRPC(context.Background(), ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &hyd)
		if err != nil {
			sv.Hydration.HydrateError = true
			sv.SetTurnError(a.gwMgr.FormatAppError(err), "", "")
			sv.ContentSeq++
			a.Host.InvalidateAllWindows()
			return
		}
		a.ApplyAgentHydrateResultWithMode(hyd, true)
		a.Host.InvalidateAllWindows()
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
	a.State.Attached[sessionID] = true
	a.Host.InvalidateAllWindows()

	gen := a.gwMgr.ServerGenFor(ownerSID)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentAttachTimeoutForServer(ownerSID))
		defer cancel()
		var res agentproto.HydrateResult
		_, rpcGen, err := a.gwMgr.CallAgentRPCWithGeneration(ctx, ownerSID, "agent.session.refresh", map[string]any{
			"session_id": sessionID,
		}, &res)
		if err != nil && AgentErrIsMethodNotFound(err) {
			res, rpcGen, err = a.chatPort().AttachSession(ctx, ownerSID, agentchat.AttachRequest{
				SessionID: sessionID,
				Hydrate:   true,
			})
		}
		a.Host.PostHubUIUpdate(func() {
			view := a.State.EnsureSessionView(sessionID)
			if view.Hydration.AttachOp != op {
				return
			}
			view.Hydration.AttachInFlight = false
			view.Hydration.ForceRefreshing = false
			expectedGen := gen
			if ownerSID != gateway.LocalServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr.ServerGenFor(ownerSID) != expectedGen {
				view.Hydration.Hydrating = false
				a.Host.InvalidateAllWindows()
				return
			}
			if !a.State.Attached[sessionID] {
				view.Hydration.Hydrating = false
				a.agentDetachSession(sessionID)
				a.Host.InvalidateAllWindows()
				return
			}
			if err != nil {
				a.AgentAttachFailed(sessionID, true, err)
				return
			}
			view.Hydration.HydrateAttempt = 0
			view.Hydration.HydrateError = false
			view.Hydration.Hydrating = false
			a.ApplyAgentHydrateResultWithMode(res, true)
			a.Host.InvalidateAllWindows()
		})
	}()
}

func (sv *SessionView) resetRenderCaches() {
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

func (a *Controller) isSessionDisplayedInAnyPane(sessionID string) bool {
	if a == nil || sessionID == "" || a.Host.WorkspaceLayout() == nil {
		return false
	}
	for _, blk := range a.Host.WorkspaceLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (a *Controller) resetSessionPaneRenderCaches(sessionID string) {
	if sessionID == "" {
		return
	}
	var blocks map[string]*kit.UIBlock
	if a.Host.WorkspaceLayout() != nil {
		blocks = a.Host.WorkspaceLayout().Blocks
	}
	for blockID, pv := range a.State.Panes {
		if pv == nil {
			continue
		}
		matches := pv.ScrollAnchor.LastSessionID == sessionID
		if !matches && blocks != nil {
			if blk := blocks[blockID]; blk != nil && blk.SessionID == sessionID {
				matches = true
			}
		}
		if !matches {
			continue
		}
		pv.MdLayout.clearTurnHeightCache()
		clear(pv.MdLayout.CodeLinkCache)
		pv.MdLayout.mdOptsKeyLight = AgentMdOptsKey{}
		pv.MdLayout.mdOptsKeyDark = AgentMdOptsKey{}
		pv.MdLayout.traceMdOptsKeyLight = AgentMdOptsKey{}
		pv.MdLayout.traceMdOptsKeyDark = AgentMdOptsKey{}
		pv.MdLayout.cardMdOptsKeyLight = AgentMdOptsKey{}
		pv.MdLayout.cardMdOptsKeyDark = AgentMdOptsKey{}
		pv.ScrollAnchor.LastMaxY = 0
	}
}

func (a *Controller) agentPaneHasComposerContent(blockID string) bool {
	if blockID == "" {
		return false
	}
	pv := a.State.Panes[blockID]
	if pv == nil {
		return false
	}
	return strings.TrimSpace(pv.Draft) != "" ||
		len(pv.Attachments) > 0 ||
		len(pv.Media) > 0 ||
		len(pv.SelectedSkills) > 0 ||
		len(pv.Mentions) > 0
}

func (a *Controller) agentCanRetryTurnError(blk *kit.UIBlock, sessionID string, sv *SessionView) bool {
	if sv == nil || sv.TurnError == "" || sv.Hydration.Hydrating {
		return false
	}
	if sv.Hydration.HydrateError {
		return true
	}
	if sv.Hydration.AttachInFlight {
		return false
	}
	if a.Host.RuntimeReady() && !a.State.Attached[sessionID] {
		return true
	}
	if sv.Status == "running" || sv.ActiveTurnID != "" {
		return false
	}
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return false
	}
	if blk != nil && blk.SessionID == sessionID {
		if a.agentPaneHasComposerContent(blk.ID) {
			return true
		}
		if canResume, _, _ := a.AgentSessionResumeState(blk, sv); canResume {
			return true
		}
	}
	return false
}

// agentRetryTurnError handles the Retry button on the bottom error banner for
// both session attach/hydrate failures and failed turns so a session never gets
// stranded on an unrecoverable error banner.
func (a *Controller) agentRetryTurnError(blockID, sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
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
	if a.Host.RuntimeReady() && !a.State.Attached[sessionID] {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if sv.Status == "running" || sv.ActiveTurnID != "" {
		return
	}
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.IsProviderNativeSubagent() {
		return
	}
	blk := a.Host.EnsureLayout().Blocks[blockID]
	if blk == nil || blk.SessionID != sessionID {
		a.agentRetryHydrateSession(sessionID)
		return
	}
	if a.agentPaneHasComposerContent(blockID) {
		pv := a.State.EnsurePaneView(blockID)
		if pv.TransUI.Busy {
			return
		}
		text := pv.Draft
		sv.ClearTurnError()
		sv.ContentSeq++
		a.AgentSubmitOrSteerMode(blockID, text, false)
		a.Host.InvalidateAllWindows()
		return
	}
	if canResume, _, _ := a.AgentSessionResumeState(blk, sv); canResume {
		a.agentResumeSession(blockID, a.Host.Msg().AgentContinuePrompt())
		return
	}
	a.agentRetryHydrateSession(sessionID)
}
