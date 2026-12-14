//go:build !ios && !android

package codex

import (
	"context"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// A bot chat's New chat sets its Codex thread aside, and the next turn starts
// a fresh one (agentsvc ClearSessionContext). The set-aside threads stay in
// Codex, so the chat's timeline is its earlier threads, oldest first, then
// the active thread. A hydrate whose page reaches the start of the active
// thread fills the rest of the page from the earlier threads, and an older
// page continues from one thread into the one before it.

// earlierCodexThreads lists the Codex threads sess set aside, oldest first.
func earlierCodexThreads(sess agentproto.Session) []string {
	var out []string
	for _, pt := range sess.EarlierThreads {
		if !strings.EqualFold(strings.TrimSpace(pt.Driver), agentproto.DriverCodex) {
			continue
		}
		if tid := strings.TrimSpace(pt.NativeThreadID); tid != "" {
			out = append(out, tid)
		}
	}
	return out
}

// timelineThreads lists every Codex thread in sess's timeline, oldest first,
// and whether the last one is the active thread.
func timelineThreads(sess agentproto.Session) ([]string, bool) {
	threads := earlierCodexThreads(sess)
	if active := strings.TrimSpace(sess.ActiveNativeThreadID()); active != "" {
		return append(threads, active), true
	}
	return threads, false
}

// threadPage is a page of one thread's turns before a boundary, oldest first,
// with their items not loaded yet.
type threadPage struct {
	threadID    string
	rolloutPath string
	turns       []protocol.Turn
	more        bool  // older turns remain in the thread
	boundaryMs  int64 // when the turn right after the page started; 0 when unknown
}

// olderPageRequest asks for the turns of a thread before a boundary.
type olderPageRequest struct {
	threadID     string
	beforeTurnID string // empty for the end of the thread
	live         bool   // the active thread, whose live turn may not be in its pages yet
	limit        int
}

// olderThreadPage finds the turns of a thread before a boundary, at most
// limit of them. found is false when the boundary is not in the thread.
func (d *Driver) olderThreadPage(ctx context.Context, proc *appserver.Process, sess agentproto.Session, proj agentproto.Project, req olderPageRequest) (threadPage, bool, error) {
	threadID, beforeTurnID, live, limit := req.threadID, req.beforeTurnID, req.live, req.limit
	rolloutPath, err := d.ensureHistoryThread(ctx, proc, sess, proj, threadID)
	if err != nil {
		return threadPage{}, false, err
	}
	pages, boundaryPage, boundaryIdx, err := walkOlderTurnPages(ctx, proc, threadID, beforeTurnID)
	if err != nil {
		return threadPage{}, false, err
	}
	if boundaryPage < 0 && len(pages) > 0 && (beforeTurnID == "" || (live && d.isLiveBoundary(sess.ID, beforeTurnID))) {
		boundaryPage = len(pages) - 1
		boundaryIdx = len(pages[boundaryPage].turns)
	}
	if boundaryPage < 0 {
		return threadPage{}, false, nil
	}
	page := threadPage{threadID: threadID, rolloutPath: rolloutPath}
	if beforeTurnID != "" {
		page.boundaryMs = olderPageBoundaryStartMs(pages, boundaryPage, boundaryIdx, d.svc, sess.ID)
	}
	candidates := collectOlderCandidateTurns(sess, pages, boundaryPage, boundaryIdx)
	start := max(0, len(candidates)-limit)
	page.turns = candidates[start:]
	page.more = start > 0
	return page, true, nil
}

// isLiveBoundary reports whether turnID is the session's live turn.
func (d *Driver) isLiveBoundary(sessionID, turnID string) bool {
	liveTurns, liveActive := d.svc.OverlayLiveStreamOnHydrate(sessionID, d.svc.ActiveTurnForSession(sessionID), nil)
	if turnID == liveActive {
		return true
	}
	for _, lt := range liveTurns {
		if lt.TurnID == turnID {
			return true
		}
	}
	return false
}

// convertThreadPage loads the page's items and converts its turns the way
// the active thread's history is. When time runs out it keeps the newest turns.
func (d *Driver) convertThreadPage(ctx context.Context, proc *appserver.Process, sess agentproto.Session, page threadPage) ([]agentproto.HydrateTurn, error) {
	rawTurns, err := d.loadOlderTurnItemsInWaves(ctx, proc, page.threadID, page.turns)
	if err != nil || len(rawTurns) == 0 {
		return nil, err
	}
	turns := convertTurns(rawTurns)
	d.enrichHydratedTurns(sess.ID, page.threadID, rawTurns, turns)
	d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns(rawTurns), turns)
	d.svc.ApplyFoldedSubagentTurns(sess, page.rolloutPath, turns, extractFoldedSubagentTurns(page.threadID, rawTurns, turns))
	agentsvc.HydrateCompactionItemsFromRollout(page.rolloutPath, turns)
	turns, _ = d.svc.HydrateSubagentInputItemsFromRollout(sess, page.rolloutPath, "", turns)
	agentsvc.StripConversationContextFromTurns(turns, sess)
	agentsvc.CompactHistoricalTurnTraces(turns)
	if d.svc.RestoreViewedImagesFromRollout(ctx, sess.ID, page.rolloutPath, turns) {
		agentsvc.CompactHistoricalTurnTraces(turns)
	}
	return turns, nil
}

// earlierThreadTail returns the end of the newest earlier thread at or
// before index i that has turns, and that thread's index. A thread Codex can
// no longer read is passed over.
func (d *Driver) earlierThreadTail(ctx context.Context, proc *appserver.Process, sess agentproto.Session, proj agentproto.Project, threads []string, i, limit int) (threadPage, int) {
	for ; i >= 0; i-- {
		page, found, err := d.olderThreadPage(ctx, proc, sess, proj, olderPageRequest{threadID: threads[i], limit: limit})
		if err == nil && found && len(page.turns) > 0 {
			return page, i
		}
	}
	return threadPage{}, -1
}

// fillFromEarlierThreads puts the end of the earlier threads before turns,
// the start of the active thread, until the page is full. more reports
// earlier turns left out.
func (d *Driver) fillFromEarlierThreads(ctx context.Context, sess agentproto.Session, proj agentproto.Project, turns []agentproto.HydrateTurn) ([]agentproto.HydrateTurn, bool) {
	threads := earlierCodexThreads(sess)
	if len(threads) == 0 {
		return turns, false
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return turns, true
	}
	for i := len(threads) - 1; i >= 0; i-- {
		room := agentsvc.HydrateTurnsPage() - len(turns)
		if room <= 0 {
			return turns, true
		}
		var page threadPage
		if page, i = d.earlierThreadTail(ctx, proc, sess, proj, threads, i, room); i < 0 {
			return turns, false
		}
		earlier, err := d.convertThreadPage(ctx, proc, sess, page)
		if err != nil {
			return turns, true
		}
		turns = append(earlier, turns...)
		if page.more || len(earlier) < len(page.turns) {
			return turns, true
		}
	}
	return turns, false
}

// hydrateEarlierOnly hydrates a bot chat that set its thread aside and has
// not started a new one: the page is the end of its earlier threads.
func (d *Driver) hydrateEarlierOnly(ctx context.Context, sess agentproto.Session, proj agentproto.Project, res agentproto.HydrateResult, preSeq uint64, preActive string) agentproto.HydrateResult {
	turns, more := d.fillFromEarlierThreads(ctx, sess, proj, nil)
	turns, res.ActiveTurnID, res.LastSeq = d.svc.OverlayLiveStreamOnHydrateWithSeq(sess.ID, res.ActiveTurnID, turns, preSeq, preActive)
	turns = d.svc.OverlaySchedulerEventsOnPage(sess.ID, turns, agentsvc.SchedulerEventPage{Complete: !more})
	res.Turns = turns
	res.Truncated = more
	res.HasEarlierTurns = &more
	agentsvc.PageHydrateResult(&res)
	return res
}
