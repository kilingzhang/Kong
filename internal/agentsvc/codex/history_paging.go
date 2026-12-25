//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

const (
	olderTurnsTargetTurns   = 24
	olderTurnsMaxWalkPages  = 100
	olderTurnsPageLimit     = uint32(50)
	olderTurnsItemPageLimit = uint32(100)
	turnItemWaveMax         = 4
)

// pageLoadBudget is how long a page keeps taking older turns. A request has
// 20 s to start its reply, the trip to another computer included, so a slow
// read ends the page early and the rest loads as the person scrolls up.
const pageLoadBudget = 5 * time.Second

// turnPageLimit ends a page of turns while it loads. The zero value takes
// every turn asked for, however its items load: rewind counts the turns, and
// a missing one would skew the count.
type turnPageLimit struct {
	end   agentsvc.PageEnd // where the page ends; zero for never
	until time.Time        // when to stop taking older turns; zero for never
	whole bool             // a turn whose items do not all arrive fails the load
}

// ends reports whether the page ends at its size.
func (l turnPageLimit) ends() bool { return l.end != agentsvc.PageEnd{} }

// takes counts t towards the page as it goes out, with its steps closed, or
// reports that the page ends before it.
func (l *turnPageLimit) takes(t protocol.Turn) bool {
	if !l.ends() {
		return true
	}
	for _, turn := range agentsvc.FoldTurns(convertTurns([]protocol.Turn{t})) {
		if !l.end.Takes(turn) {
			return false
		}
	}
	return true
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
		turns, _ = agentsvc.CutOlderPage(turns, len(turns))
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
// started: boundary, a turn of the thread, or with none the live turn past its
// newest one.
func olderPageBoundaryStartMs(boundary *protocol.Turn, svc *agentsvc.Service, sessionID string) int64 {
	if boundary != nil {
		if at := boundary.StartedAt; at != nil && *at > 0 {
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

// loadPageItems loads the items of turns, which are oldest first, from the
// newest backwards and returns where the loaded page starts. It reads only as
// far as the page goes, so opening a session costs what is sent and not what
// its recent turns hold. A turn whose items did not all arrive in time ends
// the page rather than going out short, and fails it if it is the newest. One
// Codex answers with something Kong cannot use goes out as far as it was read,
// so that it never keeps a session from opening. A load with no limit is only
// failed, and only when it asked to be whole.
func loadPageItems(
	ctx context.Context,
	proc *appserver.Process,
	threadID string,
	turns []protocol.Turn,
	limit turnPageLimit,
) (int, error) {
	newest, start := len(turns)-1, len(turns)
	// The newest turn goes alone: a heavy one fills the page by itself.
	for wave := 1; start > 0; wave = turnItemWaveMax {
		if start <= newest && !limit.until.IsZero() && !time.Now().Before(limit.until) {
			break
		}
		from := max(0, start-wave)
		errs := make([]error, start-from)
		var wg sync.WaitGroup
		for i := from; i < start; i++ {
			turn := &turns[i]
			if turn.ItemsView == protocol.TurnItemsViewFull || (turn.ItemsView == "" && len(turn.Items) > 0) {
				continue
			}
			wg.Go(func() {
				turnCtx := ctx
				if i < newest && !limit.until.IsZero() {
					var cancel context.CancelFunc
					turnCtx, cancel = context.WithDeadline(ctx, limit.until)
					defer cancel()
				}
				items, err := loadThreadTurnItems(turnCtx, proc, threadID, turn.ID)
				turn.Items = items
				if err != nil && turnCtx.Err() != nil && (limit.ends() || limit.whole) {
					errs[i-from] = err
				}
			})
		}
		wg.Wait()
		for i := start - 1; i >= from; i-- {
			if err := errs[i-from]; err != nil {
				if i == newest || limit.whole {
					return len(turns), fmt.Errorf("load turn %s items: %w", turns[i].ID, err)
				}
				return start, nil
			}
			if !limit.takes(turns[i]) {
				return start, nil
			}
			start = i
		}
	}
	return start, nil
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

	if cleanTurnID != "" && cleanItemID != "" && d.ProtocolProfile().UsePaginatedHydration {
		if match, ok := d.commandStep(rpcCtx, proc, sess.ID, req); ok {
			return match, true, nil
		}
	}

	var rawTurns []protocol.Turn
	if cleanTurnID != "" && d.ProtocolProfile().UsePaginatedHydration {
		items, iErr := loadThreadTurnItems(rpcCtx, proc, threadID, cleanTurnID)
		if iErr != nil && rpcCtx.Err() != nil {
			return agentproto.HydrateTurn{}, false, iErr
		}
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

// commandStep finds a command among a turn's steps, newest first, and returns
// a turn holding only it. Commands stand alone, unlike steps that are folded
// together or read against the rest of their turn, so their output is read
// without the whole turn. ok is false for any other step.
func (d *Driver) commandStep(ctx context.Context, proc *appserver.Process, sessionID string, req singleTurnRequest) (agentproto.HydrateTurn, bool) {
	desc := protocol.SortDirectionDesc
	var cursor *string
	for {
		resp, err := proc.Client.Thread.ItemsList(ctx, protocol.ThreadItemsListParams{
			ThreadID:      req.threadID,
			TurnID:        protocol.Ptr(req.turnID),
			Cursor:        cursor,
			Limit:         protocol.Ptr(olderTurnsItemPageLimit),
			SortDirection: &desc,
		})
		if err != nil {
			return agentproto.HydrateTurn{}, false
		}
		for _, entry := range resp.Data {
			if threadItemID(entry.Item.Value) != req.itemID {
				continue
			}
			if _, command := entry.Item.Value.(*protocol.CommandExecutionThreadItem); !command {
				return agentproto.HydrateTurn{}, false
			}
			item, ok := convertThreadItemWithLimits(entry.Item.Value, req.textCap, req.outputCap)
			if !ok {
				return agentproto.HydrateTurn{}, false
			}
			d.enrichSessionThreadItem(sessionID, req.threadID, entry.Item.Value, &item)
			return agentproto.HydrateTurn{TurnID: req.turnID, Items: []agentproto.TurnItem{item}}, true
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" || (cursor != nil && *resp.NextCursor == *cursor) {
			return agentproto.HydrateTurn{}, false
		}
		cursor = resp.NextCursor
	}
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

// olderTurnsWalk asks for the turns of a thread before a boundary.
type olderTurnsWalk struct {
	threadID     string
	beforeTurnID string                   // empty for the end of the thread
	pastNewest   func() bool              // whether a boundary the newest turns lack comes after them
	owns         func(turnID string) bool // the turns that belong in the page
	limit        int
}

type olderTurns struct {
	turns    []protocol.Turn // oldest first, items not loaded
	more     bool            // older turns remain in the thread
	found    bool            // the boundary is in this thread or right after it
	boundary *protocol.Turn  // nil when the thread does not hold it
}

// walkOlderTurns lists a thread's turns from the newest backwards, past the
// boundary and then far enough to fill the page, so a page costs how far back
// it is and not how long the thread is.
func walkOlderTurns(ctx context.Context, proc *appserver.Process, w olderTurnsWalk) (olderTurns, error) {
	res := olderTurns{found: w.beforeTurnID == ""}
	notLoaded := protocol.TurnItemsViewNotLoaded
	desc := protocol.SortDirectionDesc
	seen := make(map[string]bool)
	var cursor *string
	for page := 0; page < olderTurnsMaxWalkPages && len(res.turns) <= w.limit; page++ {
		resp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
			ThreadID:      w.threadID,
			Cursor:        cursor,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(olderTurnsPageLimit),
			SortDirection: &desc,
		})
		if err != nil {
			return olderTurns{}, err
		}
		older := resp.Data
		if !res.found {
			i := slices.IndexFunc(older, func(t protocol.Turn) bool { return t.ID == w.beforeTurnID })
			switch {
			case i >= 0:
				res.found, res.boundary, older = true, &older[i], older[i+1:]
			case page == 0 && w.pastNewest():
				res.found = true
			default:
				older = nil
			}
		}
		for _, t := range older {
			if !seen[t.ID] && w.owns(t.ID) {
				seen[t.ID] = true
				res.turns = append(res.turns, t)
			}
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	if len(res.turns) > w.limit {
		res.turns, res.more = res.turns[:w.limit], true
	}
	slices.Reverse(res.turns)
	return res, nil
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
		params.BaseInstructions = d.baseInstructions(sess)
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

// loadThreadTurnItems reads every item of a turn. With an error it returns
// what it read before it.
func loadThreadTurnItems(ctx context.Context, proc *appserver.Process, threadID, turnID string) ([]protocol.ThreadItemWrapper, error) {
	var items []protocol.ThreadItemWrapper
	var cursor *string
	asc := protocol.SortDirectionAsc
	for {
		resp, err := proc.Client.Thread.ItemsList(ctx, protocol.ThreadItemsListParams{
			ThreadID:      threadID,
			TurnID:        protocol.Ptr(turnID),
			Cursor:        cursor,
			Limit:         protocol.Ptr(olderTurnsItemPageLimit),
			SortDirection: &asc,
		})
		if err != nil {
			return items, err
		}
		for _, entry := range resp.Data {
			if entry.TurnID == "" || entry.TurnID == turnID {
				items = append(items, entry.Item)
			}
		}
		next := resp.NextCursor
		if next == nil || *next == "" || (cursor != nil && *next == *cursor) {
			return items, nil
		}
		cursor = next
	}
}
