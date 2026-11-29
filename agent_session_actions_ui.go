package main

import (
	"context"
	"kong/internal/agentproto"
	"strings"
	"time"

	"kong/internal/client/agentchat"
	"kong/locales"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

var (
	agentForkIcon = kit.IconRef{
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.5" cy="4.25" r="1.5"/>` +
				`<circle cx="11.5" cy="4.25" r="1.5"/>` +
				`<circle cx="8" cy="11.75" r="1.5"/>` +
				`<path d="M4.5 5.75v1a2 2 0 0 0 2 2h3a2 2 0 0 0 2-2v-1"/>` +
				`<path d="M8 8.75v1.5"/>` +
				`</svg>`,
		)),
	}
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
	agentGoalIcon = kit.IconRef{
		Symbol: "target",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/><circle cx="8" cy="8" r="3.1"/><circle cx="8" cy="8" r="0.9" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentReviewIcon = kit.IconRef{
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
	agentArchiveIcon = kit.IconRef{
		Symbol: "archivebox",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="3" width="11.5" height="2.75" rx="0.8"/>` +
				`<path d="M3.25 5.75v6.25a1.25 1.25 0 0 0 1.25 1.25h7a1.25 1.25 0 0 0 1.25-1.25V5.75"/>` +
				`<path d="M6.5 8.75h3"/>` +
				`</svg>`,
		)),
	}
	agentUnarchiveIcon = kit.IconRef{
		Symbol: "tray.and.arrow.up",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 9.25v3a1.5 1.5 0 0 0 1.5 1.5h8a1.5 1.5 0 0 0 1.5-1.5v-3"/>` +
				`<path d="M8 9.25V2.75M5.5 5.25 8 2.75l2.5 2.5"/>` +
				`</svg>`,
		)),
	}
	agentTrashIcon = kit.IconRef{
		Symbol: "trash",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 4.25h10.5M6 4.25V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v1.5"/>` +
				`<path d="M4 4.25l.65 8.1a1.25 1.25 0 0 0 1.25 1.15h4.2a1.25 1.25 0 0 0 1.25-1.15l.65-8.1"/>` +
				`</svg>`,
		)),
	}
	agentHookIcon = kit.IconRef{
		Symbol: "bolt.horizontal",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 8.75l6.5-4.5-1.1 3.75H14l-6.5 4.5 1.1-3.75H2z"/>` +
				`</svg>`,
		)),
	}
	agentSleepIcon = kit.IconRef{
		Symbol: "moon.zzz",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.6 10.6A5.25 5.25 0 0 1 6.2 3.1a5.25 5.25 0 1 0 6.4 7.5z"/>` +
				`<path d="M9.5 3.2h2.5L9.5 5.8H12"/>` +
				`</svg>`,
		)),
	}
	agentSideChatIcon = kit.IconRef{
		Symbol: "bubble.left.and.bubble.right",
		Weight: sfsymbols.Medium,
		SVG: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.5 1.5 0 0 1 4 2.25h5.5A1.5 1.5 0 0 1 11 3.75v3.5a1.5 1.5 0 0 1-1.5 1.5H5.75l-2.25 1.75v-1.75H4a1.5 1.5 0 0 1-1.5-1.5z"/>` +
				`<path d="M11 6h1.25a1.5 1.5 0 0 1 1.5 1.5v3.25a1.5 1.5 0 0 1-1.5 1.5h-.25v1.75L9.75 12.25H7.25A1.5 1.5 0 0 1 5.75 10.75"/>` +
				`</svg>`,
		)),
	}
)

func cloneThreadGoal(g *agentproto.GoalState) *agentproto.GoalState {
	return g.Clone()
}

// codexSessionVisible reports whether any pane currently shows the session, so
// an action that failed there has a visible in-place surface.
func (a *app) agentSessionVisible(sessionID string) bool {
	if sessionID == "" {
		return false
	}
	for _, blk := range a.ensureLayout().Blocks {
		if blk != nil && blk.SessionID == sessionID {
			return true
		}
	}
	return false
}

func (a *app) agentFindSessionAny(sessionID string) (agentproto.Session, bool) {
	if s, ok := a.agentFindSession(sessionID); ok {
		return s, true
	}
	for _, s := range a.agent.index.ArchivedSessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentproto.Session{}, false
}

func (a *app) agentBlockProjectRoot(blockID, sessionID string) string {
	wl := a.ensureLayout()
	if wl != nil && blockID != "" {
		if blk := wl.Blocks[blockID]; blk != nil {
			if proj, ok := a.agentPaneProject(blk); ok && proj.RootPath != "" {
				return proj.RootPath
			}
		}
	}
	if sess, ok := a.agentFindSessionAny(sessionID); ok {
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			return proj.RootPath
		}
	}
	return ""
}

func (a *app) agentRehydrateSession(sessionID string) {
	a.agentRehydrateSessionWithReset(sessionID, false)
}

func (a *app) agentRehydrateSessionWithReset(sessionID string, resetBeforeApply bool) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	var knownTurns []agentproto.KnownTurnFingerprint
	if !resetBeforeApply {
		knownTurns = buildKnownTurnFingerprints(a.agent.ensureSessionView(sessionID))
	}
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		hyd, _, err := a.chatPort().AttachSession(ctx, sid, agentchat.AttachRequest{
			SessionID:  sessionID,
			Hydrate:    true,
			KnownTurns: knownTurns,
		})
		a.runOnCodexBinaryMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			if resetBeforeApply {
				a.agentPrepareRehydrateReset(sessionID)
			}
			a.applyAgentHydrateResult(hyd)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentForkSession(sessionID, lastTurnID string) {
	if sessionID == "" {
		return
	}
	opKey := agentPendingOpKey(agentPendingFork, sessionID)
	cleanTurn := strings.TrimSpace(lastTurnID)
	if !a.beginAgentPendingOp(opKey, agentForkOpTimeout, cleanTurn) {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	opts := agentproto.ForkSessionOptions{
		SessionID:  sessionID,
		LastTurnID: cleanTurn,
	}
	applyForked := func(sess agentproto.Session, snap *agentproto.IndexSnapshot) {
		a.finishAgentPendingOp(opKey)
		a.recordMutationAgentIndex(sid, snap)
		if sess.ID != "" {
			a.inheritTranslationSessionOverride(sessionID, sess.ID)
			a.bindActivePaneToSession(sess.ID)
			a.agentRehydrateSession(sess.ID)
		}
		a.invalidateAllWindows()
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentForkOpTimeout)
		defer cancel()
		var out struct {
			Session agentproto.Session        `json:"session"`
			Index   *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.fork", opts, &out)
		a.agentRunMain(func() {
			a.finishAgentPendingOp(opKey)
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.ensureSessionView(sessionID).setTurnError(err.Error(), "", "")
				a.showAgentActionFailure(sessionID, err.Error())
				if !a.agentSessionVisible(sessionID) {
					a.queueErrorToast(err)
				}
				a.invalidateAllWindows()
				return
			}
			applyForked(out.Session, out.Index)
		})
	})
}

func (a *app) agentPrepareRehydrateReset(sessionID string) {
	sv := a.agent.ensureSessionView(sessionID)
	sv.items = nil
	sv.itemByID = nil
	sv.itemByTurnAndID = nil
	sv.olderPull.turnOmitted = nil
	sv.disclosures.answeredUserInputs = nil
	sv.turnDiff = ""
	a.explorer().SyncTurnDiffPreviewPanes(sessionID, "")
	sv.promptSuggestion = nil
	sv.latestTurnID = ""
}

func (a *app) agentRollbackSession(sessionID string, numTurns uint32) {
	if sessionID == "" {
		return
	}
	if numTurns == 0 {
		numTurns = 1
	}
	opKey := agentPendingOpKey(agentPendingRewind, sessionID)
	if !a.beginAgentPendingOp(opKey, agentRewindOpTimeout, "") {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	applyHyd := func(hyd agentproto.HydrateResult) {
		a.finishAgentPendingOp(opKey)
		a.agentPrepareRehydrateReset(sessionID)
		a.applyAgentHydrateResult(hyd)
		a.invalidateAllWindows()
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.rewindInFlight++
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentproto.HydrateResult
		_, err := a.callAgentRPC(ctx, sid, "agent.session.rollback", map[string]any{
			"session_id": sessionID,
			"num_turns":  numTurns,
		}, &hyd)
		a.runOnCodexBinaryMain(func() {
			a.finishAgentPendingOp(opKey)
			if sv := a.agent.ensureSessionView(sessionID); sv.rewindInFlight > 0 {
				sv.rewindInFlight--
			}
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.ensureSessionView(sessionID).setTurnError(err.Error(), "", "")
				a.invalidateAllWindows()
				return
			}
			applyHyd(hyd)
		})
	})
}

// codexRevertSession reverts the thread before beforeTurnID. onDone, when set,
// runs once the revert finished (or failed) so a confirmation dialog can stay
// open with a busy state until the timeline is actually updated.
func (a *app) agentRevertSession(sessionID, beforeTurnID string, restore *agentRestoreDraft, onDone func(error)) {
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if sessionID == "" || cleanTurn == "" {
		return
	}
	opKey := agentPendingOpKey(agentPendingRewind, sessionID)
	if !a.beginAgentPendingOp(opKey, agentRewindOpTimeout, cleanTurn) {
		return
	}
	done := func(err error) {
		a.finishAgentPendingOp(opKey)
		if onDone != nil {
			onDone(err)
		}
	}
	sid, _ := splitServerEntityID(sessionID)
	sv := a.agent.ensureSessionView(sessionID)
	sv.rewindInFlight++
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentproto.HydrateResult
		_, err := a.callAgentRPC(ctx, sid, "agent.session.revert", map[string]any{
			"session_id":     sessionID,
			"before_turn_id": cleanTurn,
		}, &hyd)
		a.runOnCodexBinaryMain(func() {
			if sv := a.agent.ensureSessionView(sessionID); sv.rewindInFlight > 0 {
				sv.rewindInFlight--
			}
			if a.serverGenFor(sid) != gen {
				done(nil)
				return
			}
			if err != nil {
				a.agent.ensureSessionView(sessionID).setTurnError(err.Error(), "", "")
				a.showAgentActionFailure(sessionID, err.Error())
				a.invalidateAllWindows()
				done(err)
				return
			}
			a.agentPrepareRehydrateReset(sessionID)
			a.applyAgentHydrateResult(hyd)
			a.agentRestoreDraft(sessionID, restore)
			a.invalidateAllWindows()
			done(nil)
		})
	})
}

// codexUnarchiveSessionWithDone restores an archived session and runs done once
// the fresh index is applied, so callers can navigate to it right away.
func (a *app) agentUnarchiveSessionWithDone(sessionID string, done func()) {
	a.agentUnarchiveSessionWithResult(sessionID, func(ok bool) {
		if ok && done != nil {
			done()
		}
	})
}

// codexUnarchiveSessionWithResult restores an archived session and always
// reports whether the fresh index contains it, so batch callers can continue.
func (a *app) agentUnarchiveSessionWithResult(sessionID string, done func(bool)) {
	finish := func(ok bool) {
		if done != nil {
			done(ok)
		}
	}
	if sessionID == "" {
		finish(false)
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.unarchive", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				finish(false)
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				finish(false)
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
			finish(true)
		})
	})
}

func (a *app) agentUnarchiveSessions(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	first := sessionIDs[0]
	a.agentUnarchiveSessionWithResult(first, func(bool) {
		a.agentUnarchiveSessions(sessionIDs[1:])
	})
}

func (a *app) agentDeleteSession(sessionID string) {
	a.agentDeleteSessionWithResult(sessionID, nil)
}

// codexDeleteSessionWithResult permanently removes a session and always
// reports completion, so batch callers can continue in order.
func (a *app) agentDeleteSessionWithResult(sessionID string, done func(bool)) {
	finish := func(ok bool) {
		if done != nil {
			done(ok)
		}
	}
	if sessionID == "" {
		finish(false)
		return
	}
	a.agentStopAllAudioAndRecording()
	sid, _ := splitServerEntityID(sessionID)
	deletedIDs := map[string]bool{sessionID: true}
	for added := true; added; {
		added = false
		for _, sess := range a.agent.index.Sessions {
			if sess.IsHiddenChild() && deletedIDs[sess.Lineage.ParentSessionID] && !deletedIDs[sess.ID] {
				deletedIDs[sess.ID] = true
				added = true
			}
		}
	}
	applyDeleted := func(snap *agentproto.IndexSnapshot) {
		var deletedBlocks []string
		if wl := a.ensureLayout(); wl != nil {
			for id, blk := range wl.Blocks {
				if blk != nil && len(blk.SideChatTabs) == 0 && a.rightPanelOwningSubBlock(id) == "" && deletedIDs[blk.SessionID] {
					deletedBlocks = append(deletedBlocks, id)
				}
			}
		}
		a.agentCleanupSessionPastedImages(sessionID)
		a.closeTerminalsForSession(sessionID)
		a.closeInlineArtideckSession(sessionID)
		a.deleteSessionFromClientCache(sessionID)
		delete(a.agent.sessions, sessionID)
		delIDs := make([]string, 0, len(deletedIDs))
		delIDs = append(delIDs, sessionID)
		for id := range deletedIDs {
			if id == sessionID {
				continue
			}
			delIDs = append(delIDs, id)
			a.agentCleanupSessionPastedImages(id)
			a.closeTerminalsForSession(id)
			a.closeInlineArtideckSession(id)
			a.deleteSessionFromClientCache(id)
			delete(a.agent.sessions, id)
		}
		a.deletePersistedSessionDrafts(delIDs...)
		a.recordMutationAgentIndex(sid, snap)
		a.pruneStaleBlockSessions()
		for _, blockID := range deletedBlocks {
			a.ensureLayout().closeBlock(blockID)
		}
		a.syncAgentAttachments()
		a.invalidateAllWindows()
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.delete", map[string]any{"session_id": sessionID}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				finish(false)
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				finish(false)
				return
			}
			applyDeleted(out.Index)
			finish(true)
		})
	})
}

func (a *app) agentDeleteSessions(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	first := sessionIDs[0]
	a.agentDeleteSessionWithResult(first, func(bool) {
		a.agentDeleteSessions(sessionIDs[1:])
	})
}

func (a *app) agentMarkSessionRead(sessionID string) {
	if a.agent.sidebarShelves.keepActiveUnreadSessionID == sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok || !sess.HasUnread {
		return
	}
	mark := func(sessions []agentproto.Session) {
		for i := range sessions {
			if sessions[i].ID == sessionID {
				sessions[i].ClearUnread()
				break
			}
		}
	}
	mark(a.agent.index.Sessions)
	sid, _ := splitServerEntityID(sessionID)
	a.gw.mu.Lock()
	if sid == localServerID {
		mark(a.gw.localAgentIndex.Sessions)
	} else if st := a.gw.nodes[sid]; st != nil {
		mark(st.agentIndex.Sessions)
	}
	a.gw.mu.Unlock()
	a.syncMobileLiveActivity()
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.mark_read", map[string]any{
			"session_id": sessionID,
			"omit_index": true,
		}, &out)
		a.agentRunOnMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentSetSessionUnread(sessionID string, unread bool) {
	if sessionID == "" {
		return
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok {
		return
	}
	if unread && sess.HasActiveWork() {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	prevKeepActiveUnread := a.agent.sidebarShelves.keepActiveUnreadSessionID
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
	applyOne(a.agent.index.Sessions, true)
	a.gw.mu.Lock()
	if sid == localServerID {
		applyOne(a.gw.localAgentIndex.Sessions, false)
	} else if st := a.gw.nodes[sid]; st != nil {
		applyOne(st.agentIndex.Sessions, false)
	}
	a.gw.mu.Unlock()
	if unread {
		if a.activeSidebarSessionID(nil) == sessionID {
			a.agent.sidebarShelves.keepActiveUnreadSessionID = sessionID
		}
	} else if a.agent.sidebarShelves.keepActiveUnreadSessionID == sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	if found {
		a.syncMobileLiveActivity()
		a.invalidateAllWindows()
	}
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.unread", map[string]any{
			"session_id": sessionID,
			"unread":     unread,
		}, &out)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.sidebarShelves.keepActiveUnreadSessionID = prevKeepActiveUnread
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
					restore(a.agent.index.Sessions)
					a.gw.mu.Lock()
					if sid == localServerID {
						restore(a.gw.localAgentIndex.Sessions)
					} else if st := a.gw.nodes[sid]; st != nil {
						restore(st.agentIndex.Sessions)
					}
					a.gw.mu.Unlock()
					a.syncMobileLiveActivity()
				}
				a.queueErrorToast(err)
				a.invalidateAllWindows()
				return
			}
			a.recordMutationAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentToggleSessionUnread(sessionID string) {
	if sess, ok := a.agentFindSession(sessionID); ok {
		a.agentSetSessionUnread(sessionID, !sess.HasUnread)
	}
}

func (a *app) agentStartReview(sessionID string, opts agentproto.ReviewStartOptions, onDone func(error)) {
	if sessionID == "" {
		return
	}
	sid, _ := splitServerEntityID(sessionID)
	opts.SessionID = sessionID
	if strings.TrimSpace(opts.TargetKind) == "" {
		opts.TargetKind = "uncommittedChanges"
	}
	opKey := agentPendingOpKey(agentPendingReview, sessionID)
	if !a.beginAgentPendingOp(opKey, agentReviewOpTimeout, "") {
		return
	}
	done := func(err error) {
		a.finishAgentPendingOp(opKey)
		if onDone != nil {
			onDone(err)
		}
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.clearTurnError()
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentReviewOpTimeout)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.review.start", opts, nil)
		a.agentRunOnMain(func() {
			if a.serverGenFor(sid) == gen && err != nil {
				sv.setTurnError(err.Error(), "", "")
				a.showAgentActionFailure(sessionID, err.Error())
				a.invalidateAllWindows()
				done(err)
				return
			}
			done(nil)
		})
	})
}

func (a *app) agentOpenTurnDiffPreview(blockID, sessionID string, tx locales.Messages) {
	sv := a.agent.sessions[sessionID]
	if sv == nil || strings.TrimSpace(sv.turnDiff) == "" {
		return
	}
	projectRoot := a.agentBlockProjectRoot(blockID, sessionID)
	a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, kit.FilePreviewTarget{
		Path:              tx.AgentTurnDiffTitle(),
		Diff:              sv.turnDiff,
		DiffKind:          "update",
		PreferDiff:        true,
		TurnDiffSessionID: sessionID,
	})
}

// codexDismissCodexWarning clears the warning in the owning Codex service as
// well as this view. Hydration returns the service's warning list, so removing
// only the local copy brings the notice back on the next hydrate or turn.
func (a *app) agentDismissAgentWarning(sessionID, message string) {
	if sv := a.agent.sessions[sessionID]; sv != nil {
		key := agentproto.SessionWarningKey(message)
		kept := make([]string, 0, len(sv.warnings))
		for _, existing := range sv.warnings {
			if agentproto.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.warnings = kept
		a.invalidateAllWindows()
	}
	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = a.callAgentRPC(ctx, sid, "agent.session.dismiss_warning", map[string]any{
			"session_id": sessionID,
			"message":    message,
		}, nil)
		a.agentRunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			a.invalidateAllWindows()
		})
	})
}

func (a *app) agentOpenReviewPopover(pv *agentPaneView, now time.Time) {
	if pv == nil {
		return
	}
	if pv.reqDeck.reviewTargetKind == "" {
		pv.reqDeck.reviewTargetKind = "uncommittedChanges"
	}
	pv.reqDeck.reviewPopoverOpen = true
	pv.reqDeck.reviewError = ""
	pv.reqDeck.reviewOpenedAt = now
}

func (a *app) agentCompactSession(sessionID string) {
	if sessionID == "" {
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	if sv.isCompacting() {
		return
	}
	noteAgentClientCompactionRequested(sv)
	sv.compacting = true
	sv.clearTurnError()
	a.invalidateAllWindows()

	finish := func(err error) {
		if err != nil {
			sv.compacting = false
			sv.preCompactTokens = 0
			sv.setTurnError(err.Error(), "", "")
			sv.contentSeq++
			a.showAgentActionFailure(sessionID, err.Error())
		}
		a.invalidateAllWindows()
	}

	sid, _ := splitServerEntityID(sessionID)
	gen := a.serverGenFor(sid)
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		err := a.chatPort().CompactSession(ctx, sid, sessionID)
		a.agentRunMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			finish(err)
		})
	})
}

func (a *app) agentReconnectDaemon() {
	a.agent.providerStat.daemonErr = ""
	for _, h := range a.remoteHostsSnapshot() {
		if !h.Disabled && !a.hasControlBackendFor(h.ID) {
			a.retryRemoteHostAsync(h.ID)
		}
	}
	if a.gateway() == nil || !a.server.connected {
		a.connectServerAsync()
		a.invalidateAllWindows()
		return
	}
	for id := range a.agent.attached {
		if ownerSID, _ := splitServerEntityID(id); ownerSID == localServerID {
			delete(a.agent.attached, id)
		}
	}
	a.refreshCodexStatusAsync()
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}
