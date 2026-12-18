//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

const (
	olderTurnsTargetTurns     = 24
	olderTurnsMaxWalkPages    = 100
	olderTurnsPageLimit       = uint32(50)
	olderTurnsItemPageLimit   = uint32(100)
	olderTurnsItemsPerTurnMax = 50
	olderTurnsItemWaveMax     = 4
)

type olderTurnPage struct {
	turns []protocol.Turn
}

// LoadOlderTurns fetches the slice of persisted turns immediately preceding
// beforeTurnID. In a bot chat that set threads aside, the page before the
// start of a thread is the end of the thread before it.
func (d *Driver) LoadOlderTurns(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	beforeTurnID string,
) (agentproto.OlderTurnsResult, error) {
	if d.svc == nil {
		return agentproto.OlderTurnsResult{}, agentsvc.ErrUnsupportedCapability
	}
	threads, hasActive := timelineThreads(sess)
	if len(threads) == 0 || strings.TrimSpace(beforeTurnID) == "" {
		return agentproto.OlderTurnsResult{}, nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for i := len(threads) - 1; i >= 0; i-- {
		active := hasActive && i == len(threads)-1
		page, found, err := d.olderThreadPage(rpcCtx, proc, sess, proj, olderPageRequest{threadID: threads[i], beforeTurnID: beforeTurnID, live: active, limit: olderTurnsTargetTurns})
		if err != nil {
			if active {
				return agentproto.OlderTurnsResult{}, err
			}
			continue // an earlier thread Codex can no longer read
		}
		if !found {
			continue
		}
		if len(page.turns) == 0 {
			boundaryMs := page.boundaryMs
			if page, i = d.earlierThreadTail(rpcCtx, proc, sess, proj, threads, i-1, olderTurnsTargetTurns); i < 0 {
				return agentproto.OlderTurnsResult{}, nil
			}
			page.boundaryMs = boundaryMs
		}
		turns, err := d.convertThreadPage(rpcCtx, proc, sess, page)
		if err != nil || len(turns) == 0 {
			return agentproto.OlderTurnsResult{}, err
		}
		// A page ends at its size: the turns before it stay older.
		turns = turns[agentsvc.PageStart(turns, len(turns)):]
		hasMore := page.more || len(turns) < len(page.turns) || i > 0
		turns = d.svc.OverlaySchedulerEventsOnPage(sess.ID, turns, agentsvc.SchedulerEventPage{
			Complete: !hasMore,
			BeforeMs: page.boundaryMs,
		})
		return agentproto.OlderTurnsResult{Turns: turns, HasMore: hasMore}, nil
	}
	return agentproto.OlderTurnsResult{}, nil
}

// olderPageBoundaryStartMs is when the turn the older page ends before
// started: a turn of the thread, or the live turn past its last page.
func olderPageBoundaryStartMs(pages []olderTurnPage, boundaryPage, boundaryIdx int, svc *agentsvc.Service, sessionID string) int64 {
	if turns := pages[boundaryPage].turns; boundaryIdx < len(turns) {
		if at := turns[boundaryIdx].StartedAt; at != nil && *at > 0 {
			return *at * 1000
		}
		return 0
	}
	live, _ := svc.OverlayLiveStreamOnHydrate(sessionID, svc.ActiveTurnForSession(sessionID), nil)
	for _, t := range live {
		if t.StartedAtMs > 0 {
			return t.StartedAtMs
		}
	}
	return 0
}

func collectOlderCandidateTurns(sess agentproto.Session, pages []olderTurnPage, boundaryPage, boundaryIdx int) []protocol.Turn {
	seen := make(map[string]bool)
	candidates := make([]protocol.Turn, 0, olderTurnsTargetTurns)
	forkedSide := sess.IsSideChat() && sess.SideChat != nil && sess.SideChat.ForkedFromParent
	for i := 0; i <= boundaryPage; i++ {
		limit := len(pages[i].turns)
		if i == boundaryPage {
			limit = boundaryIdx
		}
		for _, t := range pages[i].turns[:limit] {
			if seen[t.ID] {
				continue
			}
			if !forkedSide || agentsvc.SideChatOwnsTurn(sess, t.ID) {
				seen[t.ID] = true
				candidates = append(candidates, t)
			}
		}
	}
	return candidates
}

// loadOlderTurnItemsInWaves loads the items of the picked turns, newest
// first, a few turns at a time.
func (d *Driver) loadOlderTurnItemsInWaves(
	ctx context.Context,
	proc *appserver.Process,
	threadID string,
	picked []protocol.Turn,
) ([]protocol.Turn, error) {
	loadedStart := len(picked)
	for end := len(picked); end > 0; {
		if ctx.Err() != nil {
			if loadedStart == len(picked) {
				return nil, ctx.Err()
			}
			break
		}
		start := max(0, end-olderTurnsItemWaveMax)
		var wg sync.WaitGroup
		for idx := start; idx < end; idx++ {
			if picked[idx].ItemsView != protocol.TurnItemsViewFull &&
				(picked[idx].ItemsView != "" || len(picked[idx].Items) == 0) {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					picked[i].Items = loadThreadTurnItems(ctx, proc, threadID, picked[i].ID)
				}(idx)
			}
		}
		wg.Wait()
		loadedStart = start
		end = start
	}
	return picked[loadedStart:], nil
}

// LoadSingleHydratedTurn hydrates one turn (or matching item) at higher
// text/output caps for chunked pulls, looking in the active thread first and
// then in the threads a bot chat set aside.
func (d *Driver) LoadSingleHydratedTurn(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	turnID, itemID string,
	textCap, outputCap int,
) (agentproto.HydrateTurn, bool, error) {
	if d.svc == nil {
		return agentproto.HydrateTurn{}, false, agentsvc.ErrUnsupportedCapability
	}
	cleanTurnID := strings.TrimSpace(turnID)
	cleanItemID := strings.TrimSpace(itemID)
	threads, hasActive := timelineThreads(sess)
	if !hasActive {
		if liveTurns, _ := d.svc.OverlayLiveStreamOnHydrate(sess.ID, "", nil); len(liveTurns) > 0 {
			agentsvc.StripConversationContextFromTurns(liveTurns, sess)
			if match, ok := findHydratedTurnMatch(liveTurns, cleanTurnID, cleanItemID); ok {
				return match, true, nil
			}
		}
	}
	if len(threads) == 0 {
		return agentproto.HydrateTurn{}, false, nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HydrateTurn{}, false, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for i := len(threads) - 1; i >= 0; i-- {
		match, found, err := d.singleTurnInThread(rpcCtx, proc, sess, proj, singleTurnRequest{
			threadID: threads[i], turnID: cleanTurnID, itemID: cleanItemID, textCap: textCap, outputCap: outputCap,
		})
		if err != nil && hasActive && i == len(threads)-1 {
			return agentproto.HydrateTurn{}, false, err
		}
		if found {
			return match, true, nil
		}
	}
	return agentproto.HydrateTurn{}, false, nil
}

// singleTurnRequest names one turn, or one of its items, in a thread and the
// caps to hydrate it with.
type singleTurnRequest struct {
	threadID, turnID, itemID string
	textCap, outputCap       int
}

// singleTurnInThread hydrates one turn (or matching item) of a thread.
func (d *Driver) singleTurnInThread(
	rpcCtx context.Context,
	proc *appserver.Process,
	sess agentproto.Session,
	proj agentproto.Project,
	req singleTurnRequest,
) (agentproto.HydrateTurn, bool, error) {
	threadID, cleanTurnID, cleanItemID := req.threadID, req.turnID, req.itemID
	textCap, outputCap := req.textCap, req.outputCap
	rolloutPath, err := d.ensureHistoryThread(rpcCtx, proc, sess, proj, threadID)
	if err != nil {
		return agentproto.HydrateTurn{}, false, err
	}

	var rawTurns []protocol.Turn
	if cleanTurnID != "" && d.ProtocolProfile().UsePaginatedHydration {
		items := loadThreadTurnItems(rpcCtx, proc, threadID, cleanTurnID)
		if len(items) > 0 {
			rawTurns = []protocol.Turn{{
				ID:     cleanTurnID,
				Status: protocol.TurnStatusCompleted,
				Items:  items,
			}}
		}
	}
	// A turn that is not in this thread has no items to page. Only a thread that
	// cannot be paged, or a lookup by item alone, falls back to the full history.
	if len(rawTurns) == 0 && (cleanTurnID == "" || d.threadReadsFullHistory(rpcCtx, proc, threadID)) {
		if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
			ThreadID:     threadID,
			IncludeTurns: protocol.Ptr(true),
		}); fErr == nil {
			if fullResp.Thread.Path != nil && rolloutPath == "" {
				rolloutPath = *fullResp.Thread.Path
			}
			for _, rt := range fullResp.Thread.Turns {
				if cleanTurnID == "" || rt.ID == cleanTurnID {
					rawTurns = append(rawTurns, rt)
				}
			}
		}
	}

	turns := convertTurnsWithLimits(rawTurns, textCap, outputCap)
	if len(rawTurns) > 0 {
		d.enrichHydratedTurns(sess.ID, threadID, rawTurns, turns)
		d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns(rawTurns), turns)
		d.svc.ApplyFoldedSubagentTurns(sess, rolloutPath, turns, extractFoldedSubagentTurns(threadID, rawTurns, turns))
		agentsvc.HydrateCompactionItemsFromRollout(rolloutPath, turns)
	}
	turns, _ = d.svc.OverlayLiveStreamOnHydrate(sess.ID, "", turns)
	turns, _ = d.svc.HydrateSubagentInputItemsFromRollout(sess, rolloutPath, "", turns)
	agentsvc.StripConversationContextFromTurns(turns, sess)
	_ = d.svc.RestoreViewedImagesFromRollout(rpcCtx, sess.ID, rolloutPath, turns)

	if match, ok := findHydratedTurnMatch(turns, cleanTurnID, cleanItemID); ok {
		return match, true, nil
	}
	return agentproto.HydrateTurn{}, false, nil
}

func findHydratedTurnMatch(turns []agentproto.HydrateTurn, cleanTurnID, cleanItemID string) (agentproto.HydrateTurn, bool) {
	for _, t := range turns {
		if cleanTurnID != "" && t.TurnID != cleanTurnID {
			continue
		}
		if cleanItemID == "" {
			return t, true
		}
		for _, it := range t.Items {
			if it.ID == cleanItemID {
				return t, true
			}
		}
	}
	return agentproto.HydrateTurn{}, false
}

func walkOlderTurnPages(ctx context.Context, proc *appserver.Process, threadID, beforeTurnID string) ([]olderTurnPage, int, int, error) {
	pages := make([]olderTurnPage, 0, 8)
	cursor := ""
	notLoaded := protocol.TurnItemsViewNotLoaded
	asc := protocol.SortDirectionAsc
	for page := 0; page < olderTurnsMaxWalkPages; page++ {
		params := protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(olderTurnsPageLimit),
			SortDirection: &asc,
		}
		if cursor != "" {
			params.Cursor = protocol.Ptr(cursor)
		}
		resp, err := proc.Client.Thread.TurnsList(ctx, params)
		if err != nil {
			return nil, -1, -1, err
		}
		hp := olderTurnPage{turns: make([]protocol.Turn, 0, len(resp.Data))}
		boundaryIdx := -1
		for _, t := range resp.Data {
			hp.turns = append(hp.turns, t)
			if t.ID == beforeTurnID {
				boundaryIdx = len(hp.turns) - 1
				break
			}
		}
		pages = append(pages, hp)
		if boundaryIdx >= 0 {
			return pages, len(pages) - 1, boundaryIdx, nil
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	return pages, -1, -1, nil
}

// threadReadsFullHistory reports whether threadID can only be read whole: the
// server predates paginated hydration, or the thread is ephemeral or legacy and
// has no pages to list. Codex deprecates full-history reads of paginated
// threads, so callers page those and use this only for their fallback.
func (d *Driver) threadReadsFullHistory(ctx context.Context, proc *appserver.Process, threadID string) bool {
	if !d.ProtocolProfile().UsePaginatedHydration {
		return true
	}
	resp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{ThreadID: threadID})
	return err == nil && (resp.Thread.Ephemeral || resp.Thread.HistoryMode == protocol.ThreadHistoryModeLegacy)
}

// ensureHistoryThread makes threadID readable, one of sess's Codex threads,
// and returns its rollout path.
func (d *Driver) ensureHistoryThread(ctx context.Context, proc *appserver.Process, sess agentproto.Session, proj agentproto.Project, threadID string) (string, error) {
	if threadID == "" {
		return "", errors.New("no codex native thread bound")
	}
	if resp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{ThreadID: threadID}); err == nil {
		return derefStr(resp.Thread.Path), nil
	}
	if d.svc != nil {
		if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
			return "", err
		}
	}
	sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
	params := protocol.ThreadResumeParams{
		ThreadID:       threadID,
		Cwd:            protocol.Ptr(proj.RootPath),
		ApprovalPolicy: &approval,
		Sandbox:        &sandbox,
	}
	if d.svc != nil {
		if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection); instr != "" {
			params.DeveloperInstructions = &instr
		}
	}
	if d.ProtocolProfile().UsePaginatedHydration {
		params.ExcludeTurns = protocol.Ptr(true)
	}
	if sess.EffectiveEngine() == agentproto.EngineCodex {
		if sess.UserSelection.Model != "" {
			params.Model = protocol.Ptr(sess.UserSelection.Model)
		}
		if cfg := agentsvc.CodexResumeEffortConfig(d.effectiveCodexEffort(sess.UserSelection.Model, sess.UserSelection.Effort)); len(cfg) > 0 {
			params.Config = cfg
		}
	}
	resp, err := proc.Client.Thread.Resume(ctx, params)
	if err != nil {
		return "", err
	}
	d.markThreadLoaded(resp.Thread.ID)
	return derefStr(resp.Thread.Path), nil
}

func loadThreadTurnItems(ctx context.Context, proc *appserver.Process, threadID, turnID string) []protocol.ThreadItemWrapper {
	var items []protocol.ThreadItemWrapper
	var cursor *string
	asc := protocol.SortDirectionAsc
	for page := 0; page < olderTurnsItemsPerTurnMax; page++ {
		resp, err := proc.Client.Thread.ItemsList(ctx, protocol.ThreadItemsListParams{
			ThreadID:      threadID,
			TurnID:        protocol.Ptr(turnID),
			Cursor:        cursor,
			Limit:         protocol.Ptr(olderTurnsItemPageLimit),
			SortDirection: &asc,
		})
		if err != nil {
			return items
		}
		for _, entry := range resp.Data {
			if entry.TurnID == "" || entry.TurnID == turnID {
				items = append(items, entry.Item)
			}
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return items
}
