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

// LoadOlderTurns fetches the slice of persisted turns immediately preceding beforeTurnID.
func (d *Driver) LoadOlderTurns(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	beforeTurnID string,
) (agentproto.OlderTurnsResult, error) {
	if d.svc == nil {
		return agentproto.OlderTurnsResult{}, agentsvc.ErrUnsupportedCapability
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || strings.TrimSpace(beforeTurnID) == "" {
		return agentproto.OlderTurnsResult{}, nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rolloutPath, err := d.ensureHistoryThread(rpcCtx, proc, sess, proj)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	pages, boundaryPage, boundaryIdx, err := walkOlderTurnPages(rpcCtx, proc, threadID, beforeTurnID)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	if boundaryPage < 0 && len(pages) > 0 {
		liveTurns, liveActive := d.svc.OverlayLiveStreamOnHydrate(sess.ID, d.svc.ActiveTurnForSession(sess.ID), nil)
		isLiveBoundary := beforeTurnID == liveActive
		for _, lt := range liveTurns {
			if lt.TurnID == beforeTurnID {
				isLiveBoundary = true
				break
			}
		}
		if isLiveBoundary {
			boundaryPage = len(pages) - 1
			boundaryIdx = len(pages[boundaryPage].turns)
		}
	}
	if boundaryPage < 0 {
		return agentproto.OlderTurnsResult{}, nil
	}

	olderCandidates := collectOlderCandidateTurns(sess, pages, boundaryPage, boundaryIdx)
	totalOlder := len(olderCandidates)
	if totalOlder == 0 {
		return agentproto.OlderTurnsResult{}, nil
	}
	startIdx := 0
	if totalOlder > olderTurnsTargetTurns {
		startIdx = totalOlder - olderTurnsTargetTurns
	}
	picked := olderCandidates[startIdx:]
	rawTurns, err := d.loadOlderTurnItemsInWaves(rpcCtx, proc, threadID, picked)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	if len(rawTurns) == 0 {
		return agentproto.OlderTurnsResult{}, nil
	}

	turns := convertTurns(rawTurns)
	d.enrichHydratedTurns(sess.ID, threadID, rawTurns, turns)
	d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns(rawTurns), turns)
	d.svc.ApplyFoldedSubagentTurns(sess, rolloutPath, turns, extractFoldedSubagentTurns(threadID, rawTurns, turns))
	agentsvc.HydrateCompactionItemsFromRollout(rolloutPath, turns)
	turns, _ = d.svc.HydrateSubagentInputItemsFromRollout(sess, rolloutPath, "", turns)
	agentsvc.StripConversationContextFromTurns(turns, sess)
	agentsvc.CompactHistoricalTurnTraces(turns)
	if d.svc.RestoreViewedImagesFromRollout(rpcCtx, sess.ID, rolloutPath, turns) {
		agentsvc.CompactHistoricalTurnTraces(turns)
	}
	// A page ends at its size: the turns before it stay older.
	turns = turns[agentsvc.PageStart(turns, len(turns)):]
	return agentproto.OlderTurnsResult{
		Turns:   turns,
		HasMore: len(turns) < totalOlder,
	}, nil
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

// LoadSingleHydratedTurn hydrates one turn (or matching item) at higher text/output caps for chunked pulls.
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
	threadID := sess.ActiveNativeThreadID()
	if liveTurns, _ := d.svc.OverlayLiveStreamOnHydrate(sess.ID, "", nil); len(liveTurns) > 0 && threadID == "" {
		agentsvc.StripConversationContextFromTurns(liveTurns, sess)
		if match, ok := findHydratedTurnMatch(liveTurns, cleanTurnID, cleanItemID); ok {
			return match, true, nil
		}
		return agentproto.HydrateTurn{}, false, nil
	}
	if threadID == "" {
		return agentproto.HydrateTurn{}, false, nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HydrateTurn{}, false, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rolloutPath, err := d.ensureHistoryThread(rpcCtx, proc, sess, proj)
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
	if len(rawTurns) == 0 {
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

func (d *Driver) ensureHistoryThread(ctx context.Context, proc *appserver.Process, sess agentproto.Session, proj agentproto.Project) (string, error) {
	threadID := sess.NativeThreadIDForEngine(agentproto.EngineCodex)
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
