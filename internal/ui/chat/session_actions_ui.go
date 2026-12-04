package chat

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"strings"
	"time"

	"kong/internal/client/agentchat"
	"kong/locales"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

var (
	agentForkIcon     = kit.AgentForkIcon
	agentRollbackIcon = kit.IconRef{
		Symbol: "arrow.uturn.backward",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 4.25 2.5 7.25l3.25 3"/>` +
				`<path d="M3 7.25h6.5a3.5 3.5 0 0 1 0 7H7.25"/>` +
				`</svg>`,
		)),
	}
	agentGoalIcon   = kit.AgentGoalIcon
	AgentReviewIcon = kit.IconRef{
		Symbol: "checkmark.rectangle.stack",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="4.25" width="11.5" height="9.5" rx="1.75"/>` +
				`<path d="M4.25 2.25h7.5"/>` +
				`<path d="M5.6 9.1l1.7 1.8 3.2-3.4"/>` +
				`</svg>`,
		)),
	}
	AgentHookIcon = kit.IconRef{
		Symbol: "bolt.horizontal",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 8.75l6.5-4.5-1.1 3.75H14l-6.5 4.5 1.1-3.75H2z"/>` +
				`</svg>`,
		)),
	}
	AgentSleepIcon = kit.IconRef{
		Symbol: "moon.zzz",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.6 10.6A5.25 5.25 0 0 1 6.2 3.1a5.25 5.25 0 1 0 6.4 7.5z"/>` +
				`<path d="M9.5 3.2h2.5L9.5 5.8H12"/>` +
				`</svg>`,
		)),
	}
	agentSideChatIcon = kit.AgentSideChatIcon
)

// codexSessionVisible reports whether any pane currently shows the session, so
// an action that failed there has a visible in-place surface.
func (a *Controller) agentSessionVisible(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	for _, blk := range a.Host.EnsureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (a *Controller) AgentFindSessionAny(sessionID string) (agentproto.Session, bool) {
	if s, ok := a.AgentFindSession(sessionID); ok {
		return s, true
	}
	for _, s := range a.State.Index.ArchivedSessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentproto.Session{}, false
}

func (a *Controller) agentBlockProjectRoot(blockID, sessionID string) string {
	wl := a.Host.EnsureLayout()
	if wl != nil && blockID != "" {
		if blk := wl.Blocks[blockID]; blk != nil {
			if proj, ok := a.AgentPaneProject(blk); ok && proj.RootPath != "" {
				return proj.RootPath
			}
		}
	}
	if sess, ok := a.AgentFindSessionAny(sessionID); ok {
		if proj, ok := a.AgentFindProject(sess.ProjectID); ok {
			return proj.RootPath
		}
	}
	return ""
}

func (a *Controller) agentRehydrateSession(sessionID string) {
	a.AgentRehydrateSessionWithReset(sessionID, false)
}

func (a *Controller) AgentRehydrateSessionWithReset(sessionID string, resetBeforeApply bool) {
	if sessionID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	sv := a.State.EnsureSessionView(sessionID)
	sv.historyRetention.pullsInFlight++
	var knownTurns []agentproto.KnownTurnFingerprint
	if !resetBeforeApply {
		knownTurns = BuildKnownTurnFingerprints(sv)
	}
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hyd, rpcGen, err := a.chatPort().AttachSession(ctx, sid, agentchat.AttachRequest{
			SessionID:  sessionID,
			Hydrate:    true,
			KnownTurns: knownTurns,
		})
		a.Host.RunOnCodexBinaryMain(func() {
			view := a.State.Sessions[sessionID]
			if view != sv {
				return
			}
			view.historyRetention.pullsInFlight--
			expectedGen := gen
			if sid != gateway.LocalServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr.ServerGenFor(sid) != expectedGen {
				return
			}
			// This RPC subscribes too. When there is no desired attachment,
			// wait for the unsubscribe before discarding any hydrated rows.
			if !a.State.Attached[sessionID] && !a.gwMgr.IsInlineTestGateway() {
				view.historyRetention.unconfirmedDetach = expectedGen + 1
				defer a.agentDetachSession(sessionID)
			}
			if err != nil {
				return
			}
			deferredSeq := view.Hydration.DeferredLiveSeq
			view.Hydration.DeferredLiveSeq = 0
			if resetBeforeApply {
				a.applyAuthoritativeRehydrate(sessionID, hyd)
			} else {
				a.ApplyAgentHydrateResult(hyd)
			}
			if a.State.Attached[sessionID] && deferredSeq > view.LastSeq && !view.Hydration.AttachInFlight {
				a.AgentAttachSession(sessionID, false)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentForkSession(sessionID, lastTurnID string) {
	if sessionID == "" {
		return
	}
	opKey := AgentPendingOpKey(AgentPendingFork, sessionID)
	cleanTurn := strings.TrimSpace(lastTurnID)
	if !a.BeginAgentPendingOp(opKey, agentForkOpTimeout, cleanTurn) {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	opts := agentproto.ForkSessionOptions{
		SessionID:  sessionID,
		LastTurnID: cleanTurn,
	}
	applyForked := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		a.FinishAgentPendingOp(opKey)
		a.gwMgr.RecordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.Host.Translation().InheritSessionOverride(sessionID, sess.ID)
			a.BindActivePaneToSession(sess.ID)
			a.agentRehydrateSession(sess.ID)
		}
		a.Host.InvalidateAllWindows()
	}
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentForkOpTimeout)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.fork", opts, &out)
		a.AgentRunMain(func() {
			a.FinishAgentPendingOp(opKey)
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.State.EnsureSessionView(sessionID).SetTurnError(err.Error(), "", "")
				a.ShowAgentActionFailure(sessionID, err.Error())
				if !a.agentSessionVisible(sessionID) {
					a.Host.QueueErrorToast(err)
				}
				a.Host.InvalidateAllWindows()
				return
			}
			applyForked(out.Session, out.Index)
		})
	})
}

func (a *Controller) agentPrepareRehydrateReset(sessionID string) {
	sv := a.State.EnsureSessionView(sessionID)
	sv.Hydration.AttachOp++
	sv.Hydration.AttachInFlight = false
	sv.streamedReply.release()
	sv.ResetTimelineItems()
	sv.historyRetention.paged = false
	sv.OlderPull.OldestLoadedTurnID = ""
	sv.OlderPull.TurnOmitted = nil
	sv.TurnStatus = nil
	sv.TurnServerItemCount = nil
	sv.Disclosures.AnsweredUserInputs = nil
	sv.Disclosures.TurnStartedAtMs = nil
	sv.Disclosures.TurnDurationMs = nil
	sv.Disclosures.TurnCompletedAtMs = nil
	sv.Disclosures.TraceCompletedAt = nil
	sv.ArtideckReviewItems = nil
	sv.LatestArtideckReview = nil
	sv.Hydration.RepairTurns = nil
	sv.TurnDiff = ""
	a.Host.SyncTurnDiffPreviewPanes(sessionID, "")
	sv.PromptSuggestion = nil
	sv.LatestTurnID = ""
	sv.ContentSeq++
}

func (a *Controller) applyAuthoritativeRehydrate(sessionID string, hyd agentproto.HydrateResult) {
	if hyd.Session.ID == "" {
		hyd.Session.ID = sessionID
	}
	a.agentPrepareRehydrateReset(sessionID)
	a.ApplyAgentHydrateResultWithMode(hyd, true)
}

func (a *Controller) agentRollbackSession(sessionID string, numTurns uint32) {
	if sessionID == "" {
		return
	}
	if numTurns == 0 {
		numTurns = 1
	}
	opKey := AgentPendingOpKey(AgentPendingRewind, sessionID)
	if !a.BeginAgentPendingOp(opKey, agentRewindOpTimeout, "") {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	applyHyd := func(hyd agentproto.HydrateResult) {
		a.FinishAgentPendingOp(opKey)
		a.applyAuthoritativeRehydrate(sessionID, hyd)
		a.Host.InvalidateAllWindows()
	}
	sv := a.State.EnsureSessionView(sessionID)
	sv.RewindInFlight++
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentproto.HydrateResult
		_, rpcGen, err := a.gwMgr.CallAgentRPCWithGeneration(ctx, sid, "agent.session.rollback", map[string]any{
			"session_id": sessionID,
			"num_turns":  numTurns,
		}, &hyd)
		a.Host.RunOnCodexBinaryMain(func() {
			a.FinishAgentPendingOp(opKey)
			if sv := a.State.EnsureSessionView(sessionID); sv.RewindInFlight > 0 {
				sv.RewindInFlight--
			}
			expectedGen := gen
			if sid != gateway.LocalServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr.ServerGenFor(sid) != expectedGen {
				return
			}
			if err != nil {
				a.State.EnsureSessionView(sessionID).SetTurnError(err.Error(), "", "")
				a.ShowAgentActionFailure(sessionID, err.Error())
				a.Host.InvalidateAllWindows()
				return
			}
			applyHyd(hyd)
		})
	})
}

// codexRevertSession reverts the thread before beforeTurnID. onDone, when set,
// runs once the revert finished (or failed) so a confirmation dialog can stay
// open with a busy state until the timeline is actually updated.
func (a *Controller) agentRevertSession(sessionID, beforeTurnID string, restore *agentRestoreDraft, onDone func(error)) {
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if sessionID == "" || cleanTurn == "" {
		return
	}
	opKey := AgentPendingOpKey(AgentPendingRewind, sessionID)
	if !a.BeginAgentPendingOp(opKey, agentRewindOpTimeout, cleanTurn) {
		return
	}
	done := func(err error) {
		a.FinishAgentPendingOp(opKey)
		if onDone != nil {
			onDone(err)
		}
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	sv := a.State.EnsureSessionView(sessionID)
	sv.RewindInFlight++
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentproto.HydrateResult
		_, rpcGen, err := a.gwMgr.CallAgentRPCWithGeneration(ctx, sid, "agent.session.revert", map[string]any{
			"session_id":     sessionID,
			"before_turn_id": cleanTurn,
		}, &hyd)
		a.Host.RunOnCodexBinaryMain(func() {
			if sv := a.State.EnsureSessionView(sessionID); sv.RewindInFlight > 0 {
				sv.RewindInFlight--
			}
			expectedGen := gen
			if sid != gateway.LocalServerID && rpcGen != 0 {
				expectedGen = rpcGen
			}
			if a.gwMgr.ServerGenFor(sid) != expectedGen {
				done(nil)
				return
			}
			if err != nil {
				a.State.EnsureSessionView(sessionID).SetTurnError(err.Error(), "", "")
				a.ShowAgentActionFailure(sessionID, err.Error())
				a.Host.InvalidateAllWindows()
				done(err)
				return
			}
			a.applyAuthoritativeRehydrate(sessionID, hyd)
			a.AgentRestoreDraft(sessionID, restore)
			a.Host.InvalidateAllWindows()
			done(nil)
		})
	})
}

// codexUnarchiveSessionWithDone restores an archived session and runs done once
// the fresh index is applied, so callers can navigate to it right away.
func (a *Controller) AgentUnarchiveSessionWithDone(sessionID string, done func()) {
	a.agentUnarchiveSessionWithResult(sessionID, func(ok bool) {
		if ok && done != nil {
			done()
		}
	})
}

// codexUnarchiveSessionWithResult restores an archived session and always
// reports whether the fresh index contains it, so batch callers can continue.
func (a *Controller) agentUnarchiveSessionWithResult(sessionID string, done func(bool)) {
	finish := func(ok bool) {
		if done != nil {
			done(ok)
		}
	}
	if sessionID == "" {
		finish(false)
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.unarchive", map[string]any{"session_id": sessionID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				finish(false)
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				finish(false)
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
			finish(true)
		})
	})
}

func (a *Controller) AgentDeleteSession(sessionID string) {
	a.AgentDeleteSessionWithResult(sessionID, nil)
}

// codexDeleteSessionWithResult permanently removes a session and always
// reports completion, so batch callers can continue in order.
func (a *Controller) AgentDeleteSessionWithResult(sessionID string, done func(bool)) {
	finish := func(ok bool) {
		if done != nil {
			done(ok)
		}
	}
	if sessionID == "" {
		finish(false)
		return
	}
	a.Host.Voice().StopAllAudioAndRecording()
	sid, _ := kit.SplitServerEntityID(sessionID)
	deletedIDs := map[string]bool{sessionID: true}
	for added := true; added; {
		added = false
		for _, sess := range a.State.Index.Sessions {
			if sess.IsHiddenChild() && deletedIDs[sess.Lineage.ParentSessionID] && !deletedIDs[sess.ID] {
				deletedIDs[sess.ID] = true
				added = true
			}
		}
	}
	applyDeleted := func(snap *agentproto.IndexSnapshot) {
		var deletedBlocks []string
		if wl := a.Host.EnsureLayout(); wl != nil {
			for id, blk := range wl.Blocks {
				if blk != nil && len(blk.SideChatTabs) == 0 && a.Host.RightPanelOwningSubBlock(id) == "" && deletedIDs[blk.SessionID] {
					deletedBlocks = append(deletedBlocks, id)
				}
			}
		}
		a.AgentCleanupSessionPastedImages(sessionID)
		a.Host.CloseTerminalsForSession(sessionID)
		a.Host.CloseInlineArtideckSession(sessionID)
		a.gwMgr.DeleteSessionFromClientCache(sessionID)
		delete(a.State.Sessions, sessionID)
		delIDs := make([]string, 0, len(deletedIDs))
		delIDs = append(delIDs, sessionID)
		for id := range deletedIDs {
			if id == sessionID {
				continue
			}
			delIDs = append(delIDs, id)
			a.AgentCleanupSessionPastedImages(id)
			a.Host.CloseTerminalsForSession(id)
			a.Host.CloseInlineArtideckSession(id)
			a.gwMgr.DeleteSessionFromClientCache(id)
			delete(a.State.Sessions, id)
		}
		a.deletePersistedSessionDrafts(delIDs...)
		a.gwMgr.RecordMutationAgentIndex(sid, snap)
		a.PruneStaleBlockSessions()
		for _, blockID := range deletedBlocks {
			a.Host.EnsureLayout().CloseBlock(blockID)
		}
		a.SyncAgentAttachments()
		a.Host.InvalidateAllWindows()
	}
	a.gwMgr.EnsureServerReadyForAction(sid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.delete", map[string]any{"session_id": sessionID}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				finish(false)
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				finish(false)
				return
			}
			applyDeleted(out.Index)
			finish(true)
		})
	})
}

func (a *Controller) AgentDeleteSessions(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	first := sessionIDs[0]
	a.AgentDeleteSessionWithResult(first, func(bool) {
		a.AgentDeleteSessions(sessionIDs[1:])
	})
}

func (a *Controller) AgentMarkSessionRead(sessionID string) {
	if a.State.SidebarShelves.KeepActiveUnreadSessionID == sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	sess, ok := a.AgentFindSession(sessionID)
	if !ok || !sess.HasUnread {
		return
	}
	var (
		found        bool
		prevUnread   bool
		prevLastKey  string
		prevAckedKey string
		prevSettled  *int64
	)
	mark := func(sessions []agentproto.Session, recordPrev bool) {
		for i := range sessions {
			if sessions[i].ID == sessionID {
				if recordPrev {
					found = true
					prevUnread = sessions[i].HasUnread
					prevLastKey = sessions[i].LastUnreadKey
					prevAckedKey = sessions[i].AckedUnreadKey
					prevSettled = sessions[i].SettledAt
				}
				sessions[i].ClearUnread()
				break
			}
		}
	}
	mark(a.State.Index.Sessions, true)
	sid, _ := kit.SplitServerEntityID(sessionID)
	a.gw.Mu.Lock()
	if sid == gateway.LocalServerID {
		mark(a.gw.LocalAgentIndex.Sessions, false)
	} else if st := a.gw.Nodes[sid]; st != nil {
		mark(st.AgentIndex.Sessions, false)
	}
	a.gw.Mu.Unlock()
	a.Host.MobileRuntime().SyncLiveActivity()
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.mark_read", map[string]any{
			"session_id": sessionID,
			"omit_index": true,
		}, &out)
		a.Host.AgentRunOnMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				if found {
					restore := func(sessions []agentproto.Session) {
						for i := range sessions {
							if sessions[i].ID != sessionID {
								continue
							}
							sessions[i].HasUnread = prevUnread
							sessions[i].LastUnreadKey = prevLastKey
							sessions[i].AckedUnreadKey = prevAckedKey
							sessions[i].SettledAt = prevSettled
							break
						}
					}
					restore(a.State.Index.Sessions)
					a.gw.Mu.Lock()
					if sid == gateway.LocalServerID {
						restore(a.gw.LocalAgentIndex.Sessions)
					} else if st := a.gw.Nodes[sid]; st != nil {
						restore(st.AgentIndex.Sessions)
					}
					a.gw.Mu.Unlock()
					a.Host.MobileRuntime().SyncLiveActivity()
					a.Host.InvalidateAllWindows()
				}
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentSetSessionUnread(sessionID string, unread bool) {
	if sessionID == "" {
		return
	}
	if !unread {
		a.AgentClearSessionsUnread(sessionID)
		return
	}
	sess, ok := a.AgentFindSession(sessionID)
	if !ok {
		return
	}
	if unread && sess.HasActiveWork() {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	prevKeepActiveUnread := a.State.SidebarShelves.KeepActiveUnreadSessionID
	var (
		found        bool
		prevUnread   bool
		prevAckedKey string
		prevSettled  *int64
	)
	applyOne := func(sessions []agentproto.Session, recordPrev bool) {
		for i := range sessions {
			if sessions[i].ID != sessionID {
				continue
			}
			s := &sessions[i]
			if recordPrev {
				found = true
				prevUnread = s.HasUnread
				prevAckedKey = s.AckedUnreadKey
				prevSettled = s.SettledAt
			}
			if unread {
				s.HasUnread = true
				if s.LastUnreadKey != "" && s.AckedUnreadKey == s.LastUnreadKey {
					s.AckedUnreadKey = ""
				}
				s.SettledAt = nil
			} else {
				s.ClearUnread()
			}
			break
		}
	}
	applyOne(a.State.Index.Sessions, true)
	a.gw.Mu.Lock()
	if sid == gateway.LocalServerID {
		applyOne(a.gw.LocalAgentIndex.Sessions, false)
	} else if st := a.gw.Nodes[sid]; st != nil {
		applyOne(st.AgentIndex.Sessions, false)
	}
	a.gw.Mu.Unlock()
	if unread {
		if a.ActiveSidebarSessionID(nil) == sessionID {
			a.State.SidebarShelves.KeepActiveUnreadSessionID = sessionID
		}
	} else if a.State.SidebarShelves.KeepActiveUnreadSessionID == sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	if found {
		a.Host.MobileRuntime().SyncLiveActivity()
		a.Host.InvalidateAllWindows()
	}
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.unread", map[string]any{
			"session_id": sessionID,
			"unread":     unread,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.State.SidebarShelves.KeepActiveUnreadSessionID = prevKeepActiveUnread
				if found {
					restore := func(sessions []agentproto.Session) {
						for i := range sessions {
							if sessions[i].ID != sessionID {
								continue
							}
							sessions[i].HasUnread = prevUnread
							sessions[i].AckedUnreadKey = prevAckedKey
							sessions[i].SettledAt = prevSettled
							break
						}
					}
					restore(a.State.Index.Sessions)
					a.gw.Mu.Lock()
					if sid == gateway.LocalServerID {
						restore(a.gw.LocalAgentIndex.Sessions)
					} else if st := a.gw.Nodes[sid]; st != nil {
						restore(st.AgentIndex.Sessions)
					}
					a.gw.Mu.Unlock()
					a.Host.MobileRuntime().SyncLiveActivity()
				}
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
				return
			}
			a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentToggleSessionUnread(sessionID string) {
	if sess, ok := a.AgentFindSession(sessionID); ok {
		a.AgentSetSessionUnread(sessionID, !sess.HasUnread)
	}
}

func (a *Controller) agentStartReview(sessionID string, opts agentproto.ReviewStartOptions, onDone func(error)) {
	if sessionID == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	opts.SessionID = sessionID
	if strings.TrimSpace(opts.TargetKind) == "" {
		opts.TargetKind = "uncommittedChanges"
	}
	opKey := AgentPendingOpKey(AgentPendingReview, sessionID)
	if !a.BeginAgentPendingOp(opKey, agentReviewOpTimeout, "") {
		return
	}
	done := func(err error) {
		a.FinishAgentPendingOp(opKey)
		if onDone != nil {
			onDone(err)
		}
	}
	sv := a.State.EnsureSessionView(sessionID)
	sv.ClearTurnError()
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentReviewOpTimeout)
		defer cancel()
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.review.start", opts, nil)
		a.Host.AgentRunOnMain(func() {
			if a.gwMgr.ServerGenFor(sid) == gen && err != nil {
				sv.SetTurnError(err.Error(), "", "")
				a.ShowAgentActionFailure(sessionID, err.Error())
				a.Host.InvalidateAllWindows()
				done(err)
				return
			}
			done(nil)
		})
	})
}

func (a *Controller) AgentOpenTurnDiffPreview(blockID, sessionID string, tx locales.Messages) {
	sv := a.State.Sessions[sessionID]
	if sv == nil || strings.TrimSpace(sv.TurnDiff) == "" {
		return
	}
	projectRoot := a.agentBlockProjectRoot(blockID, sessionID)
	a.Host.OpenFilePreviewFromBlock(blockID, projectRoot, kit.FilePreviewTarget{
		Path:              tx.AgentTurnDiffTitle(),
		Diff:              sv.TurnDiff,
		DiffKind:          "update",
		PreferDiff:        true,
		TurnDiffSessionID: sessionID,
	})
}

// codexDismissCodexWarning clears the warning in the owning Codex service as
// well as this view. Hydration returns the service's warning list, so removing
// only the local copy brings the notice back on the next hydrate or turn.
func (a *Controller) agentDismissAgentWarning(sessionID, message string) {
	var (
		hadSV        bool
		prevWarnings []string
	)
	if sv := a.State.Sessions[sessionID]; sv != nil {
		hadSV = true
		prevWarnings = append([]string(nil), sv.Warnings...)
		key := agentproto.SessionWarningKey(message)
		kept := make([]string, 0, len(sv.Warnings))
		for _, existing := range sv.Warnings {
			if agentproto.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.Warnings = kept
		a.Host.InvalidateAllWindows()
	}
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.session.dismiss_warning", map[string]any{
			"session_id": sessionID,
			"message":    message,
		}, nil)
		a.Host.AgentRunOnMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				if hadSV {
					if sv := a.State.Sessions[sessionID]; sv != nil {
						sv.Warnings = prevWarnings
					}
				}
				a.Host.QueueErrorToast(err)
				a.Host.InvalidateAllWindows()
				return
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) AgentOpenReviewPopover(pv *PaneView, now time.Time) {
	if pv == nil {
		return
	}
	if pv.ReqDeck.reviewTargetKind == "" {
		pv.ReqDeck.reviewTargetKind = "uncommittedChanges"
	}
	pv.ReqDeck.ReviewPopoverOpen = true
	pv.ReqDeck.ReviewError = ""
	pv.ReqDeck.reviewOpenedAt = now
}

func (a *Controller) agentCompactSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.State.EnsureSessionView(sessionID)
	if sv.IsCompacting() {
		return
	}
	noteAgentClientCompactionRequested(sv)
	sv.Compacting = true
	sv.ClearTurnError()
	a.Host.InvalidateAllWindows()

	finish := func(err error) {
		if err != nil {
			sv.Compacting = false
			sv.PreCompactTokens = 0
			sv.SetTurnError(err.Error(), "", "")
			sv.ContentSeq++
			a.ShowAgentActionFailure(sessionID, err.Error())
		}
		a.Host.InvalidateAllWindows()
	}

	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		err := a.chatPort().CompactSession(ctx, sid, sessionID)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	})
}

func (a *Controller) agentReconnectDaemon() {
	a.State.ProviderStat.DaemonErr = ""
	for _, h := range a.gwMgr.RemoteHostsSnapshot() {
		if !h.Disabled && !a.gwMgr.HasControlBackendFor(h.ID) {
			a.gwMgr.RetryRemoteHostAsync(h.ID)
		}
	}
	if a.Host.Gateway() == nil || !a.Host.ServerConnected() {
		a.gwMgr.ConnectServerAsync()
		a.Host.InvalidateAllWindows()
		return
	}
	for id := range a.State.Attached {
		if ownerSID, _ := kit.SplitServerEntityID(id); ownerSID == gateway.LocalServerID {
			delete(a.State.Attached, id)
		}
	}
	a.RefreshCodexStatusAsync()
	a.SyncAgentAttachments()
	a.Host.InvalidateAllWindows()
}
