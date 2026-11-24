package main

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentsvc"
	"kong/locales"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

var (
	agentForkIcon = iconRef{
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round">` +
				`<circle cx="4.5" cy="4.25" r="1.5"/>` +
				`<circle cx="11.5" cy="4.25" r="1.5"/>` +
				`<circle cx="8" cy="11.75" r="1.5"/>` +
				`<path d="M4.5 5.75v1a2 2 0 0 0 2 2h3a2 2 0 0 0 2-2v-1"/>` +
				`<path d="M8 8.75v1.5"/>` +
				`</svg>`,
		)),
	}
	agentRollbackIcon = iconRef{
		symbol: "arrow.uturn.backward",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M5.75 4.25 2.5 7.25l3.25 3"/>` +
				`<path d="M3 7.25h6.5a3.5 3.5 0 0 1 0 7H7.25"/>` +
				`</svg>`,
		)),
	}
	agentGoalIcon = iconRef{
		symbol: "target",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35">` +
				`<circle cx="8" cy="8" r="5.75"/><circle cx="8" cy="8" r="3.1"/><circle cx="8" cy="8" r="0.9" fill="currentColor" stroke="none"/>` +
				`</svg>`,
		)),
	}
	agentReviewIcon = iconRef{
		symbol: "checkmark.rectangle.stack",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="4.25" width="11.5" height="9.5" rx="1.75"/>` +
				`<path d="M4.25 2.25h7.5"/>` +
				`<path d="M5.6 9.1l1.7 1.8 3.2-3.4"/>` +
				`</svg>`,
		)),
	}
	agentArchiveIcon = iconRef{
		symbol: "archivebox",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<rect x="2.25" y="3" width="11.5" height="2.75" rx="0.8"/>` +
				`<path d="M3.25 5.75v6.25a1.25 1.25 0 0 0 1.25 1.25h7a1.25 1.25 0 0 0 1.25-1.25V5.75"/>` +
				`<path d="M6.5 8.75h3"/>` +
				`</svg>`,
		)),
	}
	agentUnarchiveIcon = iconRef{
		symbol: "tray.and.arrow.up",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 9.25v3a1.5 1.5 0 0 0 1.5 1.5h8a1.5 1.5 0 0 0 1.5-1.5v-3"/>` +
				`<path d="M8 9.25V2.75M5.5 5.25 8 2.75l2.5 2.5"/>` +
				`</svg>`,
		)),
	}
	agentTrashIcon = iconRef{
		symbol: "trash",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.75 4.25h10.5M6 4.25V2.75a.75.75 0 0 1 .75-.75h2.5a.75.75 0 0 1 .75.75v1.5"/>` +
				`<path d="M4 4.25l.65 8.1a1.25 1.25 0 0 0 1.25 1.15h4.2a1.25 1.25 0 0 0 1.25-1.15l.65-8.1"/>` +
				`</svg>`,
		)),
	}
	agentHookIcon = iconRef{
		symbol: "bolt.horizontal",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2 8.75l6.5-4.5-1.1 3.75H14l-6.5 4.5 1.1-3.75H2z"/>` +
				`</svg>`,
		)),
	}
	agentSleepIcon = iconRef{
		symbol: "moon.zzz",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M12.6 10.6A5.25 5.25 0 0 1 6.2 3.1a5.25 5.25 0 1 0 6.4 7.5z"/>` +
				`<path d="M9.5 3.2h2.5L9.5 5.8H12"/>` +
				`</svg>`,
		)),
	}
	agentSideChatIcon = iconRef{
		symbol: "bubble.left.and.bubble.right",
		weight: sfsymbols.Medium,
		svg: ui.MustParseSVG([]byte(
			`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
				`<path d="M2.5 3.75A1.5 1.5 0 0 1 4 2.25h5.5A1.5 1.5 0 0 1 11 3.75v3.5a1.5 1.5 0 0 1-1.5 1.5H5.75l-2.25 1.75v-1.75H4a1.5 1.5 0 0 1-1.5-1.5z"/>` +
				`<path d="M11 6h1.25a1.5 1.5 0 0 1 1.5 1.5v3.25a1.5 1.5 0 0 1-1.5 1.5h-.25v1.75L9.75 12.25H7.25A1.5 1.5 0 0 1 5.75 10.75"/>` +
				`</svg>`,
		)),
	}
)

func cloneThreadGoal(g *agentsvc.GoalState) *agentsvc.GoalState {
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

func (a *app) agentFindSessionAny(sessionID string) (agentsvc.Session, bool) {
	if s, ok := a.agentFindSession(sessionID); ok {
		return s, true
	}
	for _, s := range a.agent.index.ArchivedSessions {
		if s.ID == sessionID {
			return s, true
		}
	}
	return agentsvc.Session{}, false
}

func (a *app) agentRemoteConnected() bool {
	return a != nil && a.server.client != nil && a.server.connected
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
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if hyd, err := svc.HydrateSession(context.Background(), sessionID); err == nil {
				if resetBeforeApply {
					a.agentPrepareRehydrateReset(sessionID)
				}
				a.applyAgentHydrateResult(hyd)
				a.invalidateAllWindows()
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var hyd agentsvc.HydrateResult
		_, err := a.callAgentRPC(ctx, sid, "agent.session.attach", map[string]any{
			"session_id": sessionID,
			"hydrate":    true,
		}, &hyd)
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
	}()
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
	opts := agentsvc.ForkSessionOptions{
		SessionID:  sessionID,
		LastTurnID: cleanTurn,
	}
	applyForked := func(sess agentsvc.Session, snap agentsvc.IndexSnapshot) {
		a.finishAgentPendingOp(opKey)
		a.recordServerAgentIndex(sid, snap)
		if sess.ID != "" {
			a.inheritTranslationSessionOverride(sessionID, sess.ID)
			a.bindActivePaneToSession(sess.ID)
			a.agentRehydrateSession(sess.ID)
		}
		a.invalidateAllWindows()
	}
	if a.agentUseLocalFallback(sid) {
		defer a.finishAgentPendingOp(opKey)
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			sess, snap, err := svc.ForkSession(context.Background(), opts)
			if err != nil {
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
				a.showAgentActionFailure(sessionID, err.Error())
				if !a.agentSessionVisible(sessionID) {
					a.queueErrorToast(err)
				}
				a.invalidateAllWindows()
				return
			}
			applyForked(sess, snap)
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentForkOpTimeout)
		defer cancel()
		var out struct {
			Session agentsvc.Session       `json:"session"`
			Index   agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.fork", opts, &out)
		mygo.RunOnMain(func() {
			a.finishAgentPendingOp(opKey)
			if a.serverGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
				a.showAgentActionFailure(sessionID, err.Error())
				if !a.agentSessionVisible(sessionID) {
					a.queueErrorToast(err)
				}
				a.invalidateAllWindows()
				return
			}
			applyForked(out.Session, out.Index)
		})
	}()
}

func (a *app) agentPrepareRehydrateReset(sessionID string) {
	sv := a.agent.ensureSessionView(sessionID)
	sv.items = nil
	sv.itemByID = nil
	sv.itemByTurnAndID = nil
	sv.turnOmitted = nil
	sv.answeredUserInputs = nil
	sv.turnDiff = ""
	a.syncTurnDiffPreviewPanes(sessionID, "")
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
	applyHyd := func(hyd agentsvc.HydrateResult) {
		a.finishAgentPendingOp(opKey)
		a.agentPrepareRehydrateReset(sessionID)
		a.applyAgentHydrateResult(hyd)
		if a.agentUseLocalFallback(sid) {
			if svc := a.ensureLocalAgentSvc(); svc != nil {
				a.recordLocalAgentIndex(svc.Index())
			}
		}
		a.invalidateAllWindows()
	}
	if a.agentUseLocalFallback(sid) {
		defer a.finishAgentPendingOp(opKey)
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			hyd, err := svc.RollbackSession(context.Background(), sessionID, numTurns)
			if err != nil {
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
				a.invalidateAllWindows()
				return
			}
			applyHyd(hyd)
		}
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.rewindInFlight++
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentsvc.HydrateResult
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
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
				a.invalidateAllWindows()
				return
			}
			applyHyd(hyd)
		})
	}()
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
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			hyd, err := svc.RevertSession(context.Background(), sessionID, cleanTurn)
			if err != nil {
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
				a.showAgentActionFailure(sessionID, err.Error())
				a.invalidateAllWindows()
				done(err)
				return
			}
			a.agentPrepareRehydrateReset(sessionID)
			a.applyAgentHydrateResult(hyd)
			a.recordLocalAgentIndex(svc.Index())
			a.agentRestoreDraft(sessionID, restore)
			a.invalidateAllWindows()
		}
		done(nil)
		return
	}
	sv := a.agent.ensureSessionView(sessionID)
	sv.rewindInFlight++
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentRewindOpTimeout)
		defer cancel()
		var hyd agentsvc.HydrateResult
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
				a.agent.ensureSessionView(sessionID).turnError = err.Error()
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
	}()
}

func (a *app) agentUnarchiveSession(sessionID string) {
	a.agentUnarchiveSessionWithDone(sessionID, nil)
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
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			finish(false)
			return
		}
		if _, snap, err := svc.UnarchiveSession(context.Background(), sessionID); err == nil {
			a.recordLocalAgentIndex(snap)
			a.invalidateAllWindows()
			finish(true)
		} else {
			a.queueErrorToast(err)
			finish(false)
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.unarchive", map[string]any{"session_id": sessionID}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				finish(false)
				return
			}
			if err != nil {
				a.queueErrorToast(err)
				finish(false)
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
			finish(true)
		})
	}()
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
	applyDeleted := func(snap agentsvc.IndexSnapshot) {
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
		a.closeInlineRyugiSession(sessionID)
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
			a.closeInlineRyugiSession(id)
			delete(a.agent.sessions, id)
		}
		a.deletePersistedSessionDrafts(delIDs...)
		a.recordServerAgentIndex(sid, snap)
		a.pruneStaleBlockSessions()
		for _, blockID := range deletedBlocks {
			a.ensureLayout().closeBlock(blockID)
		}
		a.syncAgentAttachments()
		a.invalidateAllWindows()
	}
	if a.agentUseLocalFallback(sid) {
		svc := a.ensureLocalAgentSvc()
		if svc == nil {
			finish(false)
			return
		}
		if snap, err := svc.DeleteSession(context.Background(), sessionID); err == nil {
			applyDeleted(snap)
			finish(true)
		} else {
			a.queueErrorToast(err)
			finish(false)
		}
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.delete", map[string]any{"session_id": sessionID}, &out)
		mygo.RunOnMain(func() {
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
	}()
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
	sess, ok := a.agentFindSession(sessionID)
	if !ok || !sess.HasUnread {
		return
	}
	for i := range a.agent.index.Sessions {
		if a.agent.index.Sessions[i].ID == sessionID {
			a.agent.index.Sessions[i].HasUnread = false
			break
		}
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			if _, snap, err := svc.MarkSessionRead(sessionID); err == nil {
				a.recordLocalAgentIndex(snap)
				a.invalidateAllWindows()
			}
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var out struct {
			Index agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.session.mark_read", map[string]any{
			"session_id": sessionID,
			"omit_index": true,
		}, &out)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen || err != nil {
				return
			}
			if out.Index.Revision > 0 || len(out.Index.Projects) > 0 || len(out.Index.Sessions) > 0 {
				a.recordServerAgentIndex(sid, out.Index)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentSyncExternalThreads(projectID string, done func(imported int, err error)) {
	finish := func(imported int, err error) {
		if done != nil {
			done(imported, err)
		}
	}
	opKey := agentPendingOpKey(agentPendingSync, projectID)
	if opKey != "" && !a.beginAgentPendingOp(opKey, agentSyncOpTimeout, "") {
		finish(0, errors.New(a.msg().HistoryImportBusy()))
		return
	}
	complete := func(imported int, err error) {
		a.finishAgentPendingOp(opKey)
		finish(imported, err)
	}
	sid := localServerID
	if projectID != "" {
		sid, _ = splitServerEntityID(projectID)
	}
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
				defer cancel()
				imported, snap, err := svc.SyncExternalThreads(ctx, projectID, true)
				a.agentRunOnMain(func() {
					if err == nil {
						a.recordLocalAgentIndex(snap)
						a.invalidateAllWindows()
					}
					complete(imported, err)
				})
			}()
			return
		}
		complete(0, errors.New(a.msg().HistoryImportServiceUnavailable()))
		return
	}
	a.ensureServerReadyForAction(sid)
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentSyncOpTimeout)
		defer cancel()
		var out struct {
			Imported int                    `json:"imported"`
			Index    agentsvc.IndexSnapshot `json:"index"`
		}
		_, err := a.callAgentRPC(ctx, sid, "agent.threads.sync", map[string]any{
			"project_id":       projectID,
			"include_archived": true,
		}, &out)
		a.agentRunOnMain(func() {
			if err != nil {
				complete(0, err)
				return
			}
			if a.serverGenFor(sid) != gen {
				complete(0, errors.New(a.msg().HistoryImportInterrupted()))
				return
			}
			a.recordServerAgentIndex(sid, out.Index)
			a.invalidateAllWindows()
			complete(out.Imported, nil)
		})
	}()
}

func (a *app) agentStartReview(sessionID string, opts agentsvc.ReviewStartOptions, onDone func(error)) {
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
	sv.turnError = ""
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), agentReviewOpTimeout)
				defer cancel()
				_, _, err := svc.StartReview(ctx, opts)
				mygo.RunOnMain(func() {
					if err != nil {
						sv.turnError = err.Error()
						a.showAgentActionFailure(sessionID, err.Error())
					}
					a.invalidateAllWindows()
					done(err)
				})
			}()
			return
		}
		done(nil)
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentReviewOpTimeout)
		defer cancel()
		_, err := a.callAgentRPC(ctx, sid, "agent.review.start", opts, nil)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) == gen && err != nil {
				sv.turnError = err.Error()
				a.showAgentActionFailure(sessionID, err.Error())
				a.invalidateAllWindows()
				done(err)
				return
			}
			done(nil)
		})
	}()
}

func (a *app) agentOpenTurnDiffPreview(blockID, sessionID string, tx locales.Messages) {
	sv := a.agent.sessions[sessionID]
	if sv == nil || strings.TrimSpace(sv.turnDiff) == "" {
		return
	}
	projectRoot := a.agentBlockProjectRoot(blockID, sessionID)
	a.openFilePreviewFromBlock(blockID, projectRoot, filePreviewTarget{
		Path:              tx.AgentTurnDiffTitle(),
		Diff:              sv.turnDiff,
		DiffKind:          "update",
		PreferDiff:        true,
		TurnDiffSessionID: sessionID,
	})
}

func (a *app) agentDismissSessionNotices(sessionID string) {
	sv := a.agent.sessions[sessionID]
	if sv == nil {
		return
	}
	warnings := append([]string(nil), sv.warnings...)
	sv.warnings = nil
	sv.modelReroute = ""
	a.invalidateAllWindows()
	for _, msg := range warnings {
		a.agentDismissAgentWarning(sessionID, msg)
	}
}

// codexDismissCodexWarning clears the warning in the owning Codex service as
// well as this view. Hydration returns the service's warning list, so removing
// only the local copy brings the notice back on the next hydrate or turn.
func (a *app) agentDismissAgentWarning(sessionID, message string) {
	if sv := a.agent.sessions[sessionID]; sv != nil {
		key := agentsvc.SessionWarningKey(message)
		kept := make([]string, 0, len(sv.warnings))
		for _, existing := range sv.warnings {
			if agentsvc.SessionWarningKey(existing) != key {
				kept = append(kept, existing)
			}
		}
		sv.warnings = kept
		a.invalidateAllWindows()
	}
	sid, _ := splitServerEntityID(sessionID)
	if a.agentUseLocalFallback(sid) {
		if svc := a.ensureLocalAgentSvc(); svc != nil {
			svc.DismissSessionWarning(sessionID, message)
		}
		return
	}
	gen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = a.callAgentRPC(ctx, sid, "agent.session.dismiss_warning", map[string]any{
			"session_id": sessionID,
			"message":    message,
		}, nil)
		mygo.RunOnMain(func() {
			if a.serverGenFor(sid) != gen {
				return
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) agentOpenReviewPopover(pv *agentPaneView, now time.Time) {
	if pv == nil {
		return
	}
	if pv.reviewTargetKind == "" {
		pv.reviewTargetKind = "uncommittedChanges"
	}
	pv.reviewPopoverOpen = true
	pv.reviewError = ""
	pv.reviewOpenedAt = now
}

func renderBatch1PopoverFrame(
	c *ui.Context, t *ui.Theme, surf agentSurfaceSpec, panel ui.Element,
	width float32, title string, anchor ui.Element, openedAt time.Time, disableMotion bool,
) {
	shadowCol := ui.RGBA(0, 0, 0, 0.16)
	if t.Dark {
		shadowCol = ui.RGBA(0, 0, 0, 0.34)
	}
	panel.Column().
		Width(width).MaxWidthPercent(94).
		Margin(0, 0, 6, 0).Padding(12, 12, 12, 12).Gap(10).Radius(16).Clip().
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 12, 34, 0, shadowCol).AttachEdgeMargin(10).
		AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).
		Label(title)
	panel.Draw(func(pt *ui.Painter, r ui.Rect) {
		if t.Dark {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.14), 0.45)
		} else {
			pt.Fill(ui.Rect{X: r.X + 12, Y: r.Y + 0.5, W: max(r.W-24, 0), H: 0.9}, ui.RGBA(255, 255, 255, 0.85), 0.45)
		}
	})
}

func (a *app) renderAgentReviewPopover(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, m UIMetrics, tx locales.Messages,
	pv *agentPaneView, sess agentsvc.Session, anchor ui.Element,
) {
	if pv == nil {
		return
	}
	if !pv.reviewPopoverOpen && !isPhoneWorkspace(c) {
		return
	}
	surf := a.agentSurfaces(t, p)
	disableMotion := a.agentMotionDisabled(c)
	phonePopoverOrSheet(c, "review-sheet-"+sess.ID, anchor, &pv.reviewPopoverOpen, tx.AgentReviewTitle(),
		surf.PopoverBg, surf.PopoverBorder, func() { pv.composerFocused = false }, func(panel ui.Element, sheet bool) {
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				pv.reviewPopoverOpen = false
			})
			if !sheet {
				renderBatch1PopoverFrame(c, t, surf, panel, 360, tx.AgentReviewTitle(), anchor, pv.reviewOpenedAt, disableMotion)
			}

			ui.Row(c.Key("review-pop-hdr")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				agentReviewIcon.standardView(c, p.Accent).Shrink(0)
				ui.Text(c, tx.AgentReviewTitle()).FontSize(14).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine()
			})

			targets := []struct {
				kind  string
				label string
			}{
				{"uncommittedChanges", tx.AgentReviewUncommitted()},
				{"baseBranch", tx.AgentReviewBaseBranch()},
				{"commit", tx.AgentReviewCommit()},
				{"custom", tx.AgentReviewCustom()},
			}
			if pv.reviewTargetKind == "" {
				pv.reviewTargetKind = "uncommittedChanges"
			}
			tgtH := float32(24)
			if sheet || a.useTouchUI(c) {
				tgtH = 38
			}
			ui.Row(c.Key("review-targets")).FillWidth().Wrap().Gap(6).Children(func() {
				for _, opt := range targets {
					selected := pv.reviewTargetKind == opt.kind
					btn := ui.ButtonBase(c.Key("review-tgt-"+opt.kind)).Height(tgtH).Padding(0, 12).Radius(9).
						Center().Label(opt.label).AccessSelected(selected)
					if selected {
						btn.Background(surf.SegmentActiveBg).Border(0.5, p.Accent.Alpha(0.38))
					} else if btn.Pressed() {
						btn.Background(p.Pressed).Border(0.5, surf.PopoverBorder)
					} else if touchHover(c, btn) {
						btn.Background(surf.RowHover).Border(0.5, surf.PopoverBorder)
					} else {
						btn.Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
					}
					applyTouchPressScale(c, btn, 0.95, disableMotion)
					fg := tones.Secondary
					if selected {
						fg = p.Accent
					}
					btn.Children(func() {
						ui.Text(c, opt.label).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
					})
					kind := opt.kind
					btn.OnClick(func() {
						a.touchHapticSelection(c)
						pv.reviewTargetKind = kind
					})
				}
			})

			reviewKey := agentPendingOpKey(agentPendingReview, sess.ID)
			reviewPending := a.agentPendingOpActive(c, reviewKey)
			submitReview := func() {
				if reviewPending {
					return
				}
				var opts agentsvc.ReviewStartOptions
				opts.TargetKind = pv.reviewTargetKind
				switch pv.reviewTargetKind {
				case "baseBranch":
					opts.Branch = strings.TrimSpace(pv.reviewBranch)
					if opts.Branch == "" {
						return
					}
				case "commit":
					opts.CommitSHA = strings.TrimSpace(pv.reviewCommitSHA)
					if opts.CommitSHA == "" {
						return
					}
				case "custom":
					opts.Instructions = strings.TrimSpace(pv.reviewInstructions)
					if opts.Instructions == "" {
						return
					}
				}
				pv.reviewError = ""
				a.agentStartReview(sess.ID, opts, func(err error) {
					if err != nil {
						// Keep the popover open with the reason where the user acted,
						// instead of closing it and leaving the error at the transcript
						// end, which may be far above or below the current scroll.
						pv.reviewError = err.Error()
						a.invalidateAllWindows()
						return
					}
					pv.reviewPopoverOpen = false
					a.invalidateAllWindows()
				})
			}

			var fieldPtr *string
			var ph, keyID string
			switch pv.reviewTargetKind {
			case "baseBranch":
				if strings.TrimSpace(pv.reviewBranch) == "" {
					if proj, ok := a.agentFindProject(sess.ProjectID); ok && strings.TrimSpace(proj.RootPath) != "" {
						sid, _ := splitServerEntityID(proj.ID)
						if sum, _, _ := a.agentGitSummaryForServer(normalizeServerID(sid), proj.RootPath, "", false); strings.TrimSpace(sum.DefaultBranch) != "" {
							pv.reviewBranch = strings.TrimSpace(sum.DefaultBranch)
						}
					}
					if strings.TrimSpace(pv.reviewBranch) == "" {
						pv.reviewBranch = "main"
					}
				}
				fieldPtr, ph, keyID = &pv.reviewBranch, tx.AgentReviewBranchPlaceholder(), "review-branch-in"
			case "commit":
				fieldPtr, ph, keyID = &pv.reviewCommitSHA, tx.AgentReviewCommitPlaceholder(), "review-commit-in"
			case "custom":
				fieldPtr, ph, keyID = &pv.reviewInstructions, tx.AgentReviewPromptPlaceholder(), "review-custom-in"
			}
			if fieldPtr != nil {
				inBox := applyCollapseTransition(c, ui.Row(c.Key("review-in-box")).FillWidth().Padding(6, 9).Radius(8).
					AlignItems(ui.Center).MinWidth(0))
				agentTrayFieldSurface(inBox, t.Dark, p, tones, false, false)
				inBox.Children(func() {
					in := ui.TextInputBase(c.Key(keyID), fieldPtr).FillWidth().MinWidth(0).
						FontSize(max(12, m.FontSize-0.5)).TextColor(p.Text).
						Placeholder(ph).PlaceholderColor(tones.Tertiary).Label(ph)
					if autoFocus := ui.Local(in, "review-in-autofocus", func() bool { return false }); !*autoFocus {
						*autoFocus = true
						in.Focus()
					}
					if in.Focused() {
						inBox.Border(1, surf.ComposerFocusEdge)
					}
					in.OnSubmit(submitReview)
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							pv.reviewPopoverOpen = false
							return true
						}
						return false
					})
				})
			}

			canStart := pv.reviewTargetKind == "uncommittedChanges" ||
				(pv.reviewTargetKind == "baseBranch" && strings.TrimSpace(pv.reviewBranch) != "") ||
				(pv.reviewTargetKind == "commit" && strings.TrimSpace(pv.reviewCommitSHA) != "") ||
				(pv.reviewTargetKind == "custom" && strings.TrimSpace(pv.reviewInstructions) != "")

			if pv.reviewError != "" && !reviewPending {
				ui.Row(c.Key("review-pop-error")).FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
					Background(p.DangerContainer.Alpha(0.72)).Border(0.5, p.Danger.Alpha(0.30)).Children(func() {
					statusErrorIcon.standardView(c, p.Danger).Shrink(0)
					ui.Text(c, displayHomeText(pv.reviewError)).FontSize(11.5).TextColor(p.DangerOnContainer).Grow(1).MinWidth(0).Selectable()
				})
			}

			ui.Row(c.Key("review-pop-actions")).FillWidth().Justify(ui.End).Gap(6).Children(func() {
				cancelBtn := agentReqGhostButton(c, p, surf, "review-start-cancel", tx.AgentReqCancel(), false, disableMotion, func() {
					pv.reviewPopoverOpen = false
				})
				cancelBtn.Children(func() {
					ui.Text(c, tx.AgentReqCancel()).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
				})
				startLabel := tx.AgentReviewStartAction()
				if reviewPending {
					startLabel = tx.AgentReviewStartingAction()
				}
				startBtn := agentReqActionButton(c, p, tones, surf, "review-start-submit", startLabel, !reviewPending, false, !canStart || reviewPending, disableMotion, submitReview)
				startBtn.Children(func() {
					if reviewPending {
						renderPixelOrbitSpinner(c, 11, t.Dark, p, disableMotion)
						ui.Text(c, startLabel).FontSize(12).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						return
					}
					ui.Text(c, startLabel).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				})
			})
		})
}

func (a *app) renderAgentSessionNoticesBar(
	c *ui.Context, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	sv *agentSessionView, sess agentsvc.Session,
) {
	if sv == nil {
		return
	}
	warnings := a.visibleAgentSessionWarnings(sv.warnings)
	if strings.TrimSpace(sv.modelReroute) == "" && len(warnings) == 0 {
		return
	}
	ui.Column(c.Key("session-notices-" + sess.ID)).FillWidth().Gap(6).MinWidth(0).Children(func() {
		if reroute := strings.TrimSpace(sv.modelReroute); reroute != "" {
			bar := ui.Row(c.Key("reroute-banner-"+sess.ID)).FillWidth().Padding(7, 10).Gap(8).Radius(10).
				AlignItems(ui.Center).MinWidth(0).
				Background(p.InfoContainer.Alpha(0.75)).Border(0.5, p.Info.Alpha(0.28))
			bar.Children(func() {
				infoIcon.standardView(c, p.Info).Shrink(0)
				ui.Text(c, tx.AgentModelReroutedFmt(reroute)).FontSize(12).FontWeight(500).
					TextColor(p.InfoOnContainer).Grow(1).MinWidth(0)
				dismissSz := float32(20)
				if a.useTouchUI(c) {
					dismissSz = 36
				}
				cls := ui.ButtonBase(c.Key("reroute-dismiss-"+sess.ID)).Size(dismissSz, dismissSz).Radius(6).Center().
					Shrink(0).Label(tx.AgentDismissNotice()).Tooltip(tx.AgentDismissNotice())
				if cls.Pressed() {
					cls.Background(p.Pressed)
				} else if touchHover(c, cls) {
					cls.Background(p.Hover)
				}
				applyTouchPressScale(c, cls, 0.92, a.agentMotionDisabled(c))
				cls.Children(func() {
					closeIcon.standardView(c, p.InfoOnContainer)
				})
				cls.OnClick(func() {
					a.touchHapticLight(c)
					sv.modelReroute = ""
					a.invalidateAllWindows()
				})
			})
		}
		for i, warn := range warnings {
			msg := strings.TrimSpace(warn)
			if msg == "" {
				continue
			}
			idx := i
			bar := ui.Row(c.Key("warning-banner-"+sess.ID+"-"+strconv.Itoa(idx))).FillWidth().Padding(7, 10).Gap(8).Radius(10).
				AlignItems(ui.Center).MinWidth(0).
				Background(p.WarningContainer.Alpha(0.72)).Border(0.5, p.Warning.Alpha(0.30))
			bar.Children(func() {
				statusErrorIcon.standardView(c, p.Warning).Shrink(0)
				ui.Text(c, msg).FontSize(12).FontWeight(500).
					TextColor(p.WarningOnContainer).Grow(1).MinWidth(0)
				dismissSz := float32(20)
				if a.useTouchUI(c) {
					dismissSz = 36
				}
				cls := ui.ButtonBase(c.Key("warning-dismiss-"+sess.ID+"-"+strconv.Itoa(idx))).Size(dismissSz, dismissSz).Radius(6).Center().
					Shrink(0).Label(tx.AgentDismissNotice()).Tooltip(tx.AgentDismissNotice())
				if cls.Pressed() {
					cls.Background(p.Pressed)
				} else if touchHover(c, cls) {
					cls.Background(p.Hover)
				}
				applyTouchPressScale(c, cls, 0.92, a.agentMotionDisabled(c))
				cls.Children(func() {
					closeIcon.standardView(c, p.WarningOnContainer)
				})
				cls.OnClick(func() {
					a.touchHapticLight(c)
					a.agentDismissAgentWarning(sess.ID, msg)
				})
			})
		}
	})
	_ = surf
	_ = tones
}

func (a *app) visibleAgentSessionWarnings(warnings []string) []string {
	if !a.prefs.Interface.HideModelServiceTierWarnings {
		return warnings
	}
	return nil
}

func buildAgentDynamicToolAnswers(pv *agentPaneView) map[string][]string {
	if pv == nil || len(pv.reqDraftAnswers) == 0 {
		return nil
	}
	vals := pv.reqDraftAnswers["output"]
	if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
		return nil
	}
	return map[string][]string{"output": {vals[0]}}
}

func (a *app) renderAgentDynamicToolCallBody(
	c *ui.Context, dark bool, p uiPalette, tones agentTones, surf agentSurfaceSpec, tx locales.Messages,
	pv *agentPaneView, st *agentDeckUIState,
	req agentsvc.PendingRequest, sessionID string, submitting, disableMotion bool,
) {
	monoFont := a.monoFontFamily()
	isToolPermission := strings.HasPrefix(strings.TrimSpace(req.ToolName), "mcp__") || strings.TrimSpace(req.Reason) != ""
	ui.Column(c.Key("req-dyntool-body-"+req.ID)).FillWidth().Padding(8, 14, 10, 14).Gap(8).Children(func() {
		if strings.TrimSpace(req.ToolName) != "" {
			ui.Row(c.Key("req-dyntool-meta-" + req.ID)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				agentMcpIcon.standardView(c, p.Accent).Shrink(0)
				ui.Text(c, req.ToolName).Font(monoFont).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			})
		}
		if reason := strings.TrimSpace(req.Reason); reason != "" {
			ui.Text(c, reason).FontSize(12).TextColor(tones.Secondary).FillWidth().MinWidth(0)
		}
		if argsText := strings.TrimSpace(req.ToolArguments); argsText != "" {
			argsBox := ui.Box(c.Key("req-dyntool-args-"+req.ID)).FillWidth().Padding(7, 10)
			agentPixelBracketSurface(argsBox, dark, p, tones, false)
			argsBox.Children(func() {
				ui.Text(c, argsText).Font(monoFont).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
			})
		}

		if isToolPermission {
			if req.AllowSessionScope && strings.TrimSpace(req.SessionScopeWarning) != "" {
				renderAgentSessionScopeWarningRow(c, p, "req-dyntool-warn-"+req.ID, strings.TrimSpace(req.SessionScopeWarning))
			}
			a.renderAgentApproveDeclineFooter(c, p, tones, surf, tx, st, "dyntool", sessionID, req.ID, req.AllowSessionScope, req.SessionScopeWarning, "", submitting, disableMotion)
			return
		}

		val := ""
		if pv != nil && pv.reqDraftAnswers != nil {
			if vals := pv.reqDraftAnswers["output"]; len(vals) > 0 {
				val = vals[0]
			}
		}
		inputBox := ui.Row(c.Key("req-dyntool-in-box-"+req.ID)).FillWidth().Padding(6, 9).Radius(8).AlignItems(ui.Center).MinWidth(0)
		agentTrayFieldSurface(inputBox, dark, p, tones, false, false)
		inputBox.Children(func() {
			in := ui.TextInputBase(c.Key("req-dyntool-out-"+req.ID), &val).FillWidth().MinWidth(0).
				FontSize(12.5).TextColor(p.Text).
				Placeholder(tx.AgentReqDynamicToolOutputPlaceholder()).PlaceholderColor(tones.Tertiary).
				Label(tx.AgentReqDynamicToolTitle())
			if in.Focused() {
				inputBox.Border(1, surf.ComposerFocusEdge)
			}
			in.OnChange(func() {
				if pv == nil {
					return
				}
				if pv.reqDraftAnswers == nil {
					pv.reqDraftAnswers = make(map[string][]string)
				}
				if val == "" {
					delete(pv.reqDraftAnswers, "output")
				} else {
					pv.reqDraftAnswers["output"] = []string{val}
				}
			})
			in.OnSubmit(func() {
				if submitting {
					return
				}
				if pv != nil {
					if pv.reqDraftAnswers == nil {
						pv.reqDraftAnswers = make(map[string][]string)
					}
					if val == "" {
						delete(pv.reqDraftAnswers, "output")
					} else {
						pv.reqDraftAnswers["output"] = []string{val}
					}
				}
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "accept",
					Answers:            buildAgentDynamicToolAnswers(pv),
					HandlerAttribution: "user",
				})
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEscape && pv != nil {
					pv.composerHandle.Focus(c)
					return true
				}
				return false
			})
		})

		ui.Row(c.Key("req-dyntool-actions-" + req.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			decBtn := agentReqActionButton(c, p, tones, surf, "dyntool-decline-"+req.ID, tx.AgentReqDecline(), false, true, submitting, disableMotion, func() {
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "decline",
					HandlerAttribution: "user",
				})
			}).Margin(0, 0, 0, -7)
			decBtn.Children(func() {
				fg := tones.Secondary
				if !submitting && (decBtn.Hovered() || decBtn.Pressed()) {
					fg = p.DangerOnContainer
				}
				ui.Text(c, tx.AgentReqDecline()).FontSize(12).FontWeight(500).TextColor(fg).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "Esc", false)
			})

			ui.Box(c).Grow(1).MinWidth(4)

			allowBtn := agentReqActionButton(c, p, tones, surf, "dyntool-allow-"+req.ID, tx.AgentReqDynamicToolRunAllow(), true, false, submitting, disableMotion, func() {
				st.triggerBurst(c, disableMotion)
				a.agentRespondRequest(sessionID, req.ID, agentsvc.RequestDecision{
					Action:             "accept",
					Answers:            buildAgentDynamicToolAnswers(pv),
					HandlerAttribution: "user",
				})
			})
			allowBtn.Draw(func(_ *ui.Painter, r ui.Rect) {
				if st != nil && !st.animatingOut {
					st.primaryBtnBounds = r
				}
			})
			allowBtn.Children(func() {
				ui.Text(c, tx.AgentReqDynamicToolRunAllow()).FontSize(12).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
				agentRenderKeycap(c, dark, p, tones, "↩", true)
			})
		})
	})
}

func agentBatch1TraceHasBody(it *agentRenderItem) (bool, bool) {
	switch it.Kind {
	case "review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true, true
	default:
		return false, false
	}
}

func agentBatch1IsToolItem(kind string) (bool, bool) {
	switch kind {
	case "review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep", "tool_output", "unknown_item":
		return true, true
	default:
		return false, false
	}
}

func agentBatch1StepIcon(item *agentRenderItem, p uiPalette, tones agentTones, active, running, failed, declined bool) (iconRef, ui.Color, bool) {
	col := tones.Tertiary
	if failed {
		col = p.Danger
	} else if declined {
		col = p.Warning
	} else if active || running {
		col = p.Accent
	}
	switch item.Kind {
	case "review_entered", "review_exited":
		return agentReviewIcon, col, true
	case "image_gen":
		return agentVisionIcon, col, true
	case "hook_prompt", "hook":
		return agentHookIcon, col, true
	case "sleep":
		return agentSleepIcon, col, true
	case "tool_output":
		return agentMcpIcon, col, true
	case "unknown_item":
		return infoIcon, col, true
	default:
		return iconRef{}, ui.Color{}, false
	}
}

func agentBatch1StepMonoTarget(projectRoot string, item *agentRenderItem) (string, bool) {
	switch item.Kind {
	case "image_gen":
		return agentRelPath(projectRoot, item.Query), true
	case "hook_prompt":
		return strings.TrimSpace(item.Query), true
	case "hook":
		return strings.TrimSpace(item.Source), true
	case "tool_output":
		if strings.TrimSpace(item.ToolServer) != "" {
			return strings.TrimSpace(item.ToolServer), true
		}
		return "", true
	case "review_entered", "review_exited", "sleep", "unknown_item":
		return "", true
	default:
		return "", false
	}
}

func agentBatch1StepLabel(tx locales.Messages, projectRoot string, item *agentRenderItem) (string, bool) {
	running := !item.Completed || item.Status == "running"
	switch item.Kind {
	case "review_entered":
		return tx.AgentStepReviewEntered(), true
	case "review_exited":
		return tx.AgentStepReviewExited(), true
	case "image_gen":
		if running {
			return tx.AgentStepImageGenRunning(), true
		}
		return tx.AgentStepImageGenDone(), true
	case "hook_prompt":
		return tx.AgentStepHookPrompt(), true
	case "hook":
		name := strings.TrimSpace(firstNonEmpty(item.ToolName, item.Query))
		if running {
			if name != "" {
				return tx.AgentStepHookRunningFmt(name), true
			}
			return tx.AgentStepHookRunningDefault(), true
		}
		if name != "" {
			return tx.AgentStepHookDoneFmt(name), true
		}
		return tx.AgentStepHookDefault(), true
	case "sleep":
		durMs := item.DurationMs
		if durMs <= 0 && strings.TrimSpace(item.Query) != "" {
			if parsed, err := strconv.ParseInt(strings.TrimSpace(item.Query), 10, 64); err == nil {
				durMs = parsed
			}
		}
		return tx.AgentStepSleepFmt(formatDurationSeconds(durMs) + "s"), true
	case "tool_output":
		name := firstNonEmpty(item.ToolName, "tool")
		return tx.AgentStepToolOutputFmt(name), true
	case "unknown_item":
		kind := firstNonEmpty(item.ToolName, item.ID, "item")
		return tx.AgentStepUnknownFmt(kind), true
	default:
		return "", false
	}
}

func agentBatch1StepHasDetail(item *agentRenderItem) (bool, bool) {
	switch item.Kind {
	case "image_gen":
		has := strings.TrimSpace(item.Query) != "" || strings.TrimSpace(item.Text) != "" ||
			strings.TrimSpace(item.Output) != "" || len(item.Media) > 0
		return has, true
	case "review_entered", "review_exited", "hook_prompt", "hook":
		return strings.TrimSpace(item.Text) != "" || strings.TrimSpace(item.Output) != "", true
	case "tool_output", "unknown_item":
		return strings.TrimSpace(item.Output) != "", true
	case "sleep":
		return false, true
	default:
		return false, false
	}
}

func agentBatch1StepPreviewTarget(projectRoot string, item *agentRenderItem) (filePreviewTarget, bool, bool) {
	if item.Kind != "image_gen" {
		return filePreviewTarget{}, false, false
	}
	rawPath := strings.TrimSpace(item.Query)
	if rawPath == "" && len(item.Media) > 0 {
		rawPath = strings.TrimSpace(item.Media[0].Path)
	}
	if rawPath == "" {
		return filePreviewTarget{}, false, true
	}
	tgt, ok := parseFilePreviewTarget(rawPath, projectRoot)
	return tgt, ok, true
}

func (a *app) prepareAgentBatch1Card(
	c *ui.Context, p uiPalette, tones agentTones, ct agentCardPalette, tx locales.Messages,
	cardMdOpts *markdown.Options, blockID, projectRoot string, item *agentRenderItem,
) (agentToolCardPrep, bool) {
	itemKey := agentItemKey(item)
	switch item.Kind {
	case "image_gen":
		rawPath := strings.TrimSpace(item.Query)
		if rawPath == "" && len(item.Media) > 0 {
			rawPath = strings.TrimSpace(item.Media[0].Path)
		}
		if rawPath != "" && !filepath.IsAbs(rawPath) && projectRoot != "" {
			rawPath = filepath.Join(projectRoot, rawPath)
		}
		tgt, canOpen := parseFilePreviewTarget(rawPath, projectRoot)
		var thumb *agentThumbEntry
		if canOpen {
			thumb = a.agentLoadImageThumbForBlock(blockID, tgt.Path)
		}
		var actions []agentToolCardAction
		rel := firstNonEmpty(agentRelPath(projectRoot, rawPath), rawPath)
		if canOpen {
			actions = append(actions, agentToolCardAction{
				kind:    "open",
				key:     "imggen-" + itemKey,
				label:   rel,
				tooltip: tx.FilePreviewOpenSplit(),
				onOpen: func() {
					a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
					c.Services().Invalidate()
				},
			})
		}
		hasThumb := thumb != nil && thumb.ok && thumb.src != nil
		promptText := strings.TrimSpace(item.Text)
		outText := strings.TrimSpace(item.Output)
		if !hasThumb && !canOpen && promptText == "" && outText == "" {
			return agentToolCardPrep{}, true
		}
		renderBody := func(fullView bool) {
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("imggen-body-"+itemKey)).Padding(8, rPad, 8, 9).Gap(6).FillWidth().MinWidth(0).Children(func() {
				if hasThumb {
					iw, ih := ui.ImageSize(thumb.src)
					dispW, dispH := fitMediaBoxSize(iw, ih, 288, 160)
					renderThumbImg := func() {
						img := ui.Image(c, thumb.src).Radius(5).Fit(ui.Contain)
						if dispW > 0 && dispH > 0 {
							img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(iw / ih)
						} else {
							img.MaxWidthPercent(100).MaxHeight(160)
						}
					}
					if canOpen {
						picBtn := ui.ButtonBase(c.Key("imggen-thumb-" + itemKey)).Radius(6).Center().MinWidth(0).
							Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
						if picBtn.Hovered() {
							picBtn.Border(1, p.Accent)
						} else {
							picBtn.Border(0.5, ct.Sep)
						}
						picBtn.Children(renderThumbImg)
						picBtn.OnClick(func() {
							a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
							c.Services().Invalidate()
						})
					} else {
						ui.Box(c).Radius(6).Border(0.5, ct.Sep).Center().Children(renderThumbImg)
					}
				} else if canOpen {
					btn := ui.ButtonBase(c.Key("imggen-open-"+itemKey)).Height(22).Padding(0, 6).Radius(5).
						Gap(5).AlignItems(ui.Center).Justify(ui.Start).MinWidth(0).Label(rel)
					if btn.Hovered() {
						btn.Background(p.Hover)
					}
					btn.Children(func() {
						agentVisionIcon.standardView(c, tones.Secondary).Shrink(0)
						ui.Text(c, rel).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(11)).TextColor(p.Text).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
					})
					btn.OnClick(func() {
						a.openFilePreviewFromBlock(blockID, projectRoot, tgt)
						c.Services().Invalidate()
					})
				}
				if promptText != "" {
					ui.Text(c, promptText).FontSize(11.5).TextColor(tones.Secondary).FillWidth().MinWidth(0)
				}
				if outText != "" {
					outCol := tones.Secondary
					if item.Status == "failed" {
						outCol = p.Danger
					}
					ui.Text(c, outText).FontSize(11.5).TextColor(outCol).FillWidth().MinWidth(0)
				}
			})
		}
		return agentToolCardPrep{actions: actions, renderBody: renderBody}, true

	case "review_entered", "review_exited", "hook_prompt", "hook", "tool_output":
		return a.prepareAgentGenericCard(c, tones, cardMdOpts, item), true

	case "unknown_item":
		body := strings.TrimSpace(item.Output)
		if body == "" {
			return agentToolCardPrep{}, true
		}
		lines := agentSplitLines(body)
		win := computeAgentLineWindow(len(lines), 6, 0, 1)
		hasMore := win.hiddenCount > 0
		monoFont := a.monoFontFamily()
		renderBody := func(fullView bool) {
			w := win
			if fullView {
				w = computeAgentLineWindow(len(lines), agentToolFullMaxHeadLines, agentToolFullMaxTailLines, 0)
			}
			rPad := float32(10)
			if fullView {
				rPad = 12
			}
			ui.Column(c.Key("unknown-raw-"+itemKey)).Padding(7, rPad, 7, 9).Gap(2).FillWidth().MinWidth(0).Children(func() {
				for i := 0; i < w.headEnd; i++ {
					txt := ui.Text(c, lines[i]).Font(monoFont).FontSize(a.scaledCardMonoFont(11)).TextColor(tones.Secondary).FillWidth().MinWidth(0)
					if !fullView {
						txt.SingleLine().Ellipsis("…")
					}
				}
				if w.hiddenCount > 0 {
					ui.Text(c, "…").FontSize(11).TextColor(tones.Tertiary).SingleLine()
				}
			})
		}
		return agentToolCardPrep{hasMore: hasMore, hiddenLines: win.hiddenCount, renderBody: renderBody}, true

	default:
		return agentToolCardPrep{}, false
	}
}
