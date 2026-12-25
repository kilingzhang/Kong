//go:build !ios && !android

package codex

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/redact"
)

type codexHydrateFetchResult struct {
	rawTurns           []protocol.Turn
	paginatedTruncated bool
	paginatedPrevID    string
	incrementalPrefix  int
	rolloutPath        string
	historyMode        protocol.ThreadHistoryMode
	ephemeral          bool
	preview            string
	threadName         string
}

// HydrateSession reconstructs live and persisted history, runtime telemetry, and unread/goal state.
func (d *Driver) HydrateSession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	page agentsvc.HydratePage,
) (agentproto.HydrateResult, error) {
	if d.svc == nil {
		snap, err := d.LoadPersistedTurns(ctx, sess, proj, agentsvc.HistoryLoadOptions{AllowSpawn: true})
		if err != nil {
			return agentproto.HydrateResult{}, err
		}
		res := agentproto.HydrateResult{
			Session:    sess,
			Turns:      snap.Turns,
			TokenUsage: snap.TokenUsage,
			TurnDiff:   snap.TurnDiff,
		}
		if reg := d.resolveSessionByIDOrThread(sess.ID, snap.ThreadID); reg != nil {
			res.ActiveTurnID = reg.currentActiveTurnID()
		}
		return res, nil
	}

	started := time.Now()
	sessionID := sess.ID
	sess.PendingCount = d.svc.PendingCountForSession(sessionID)
	preSeq, preActive := d.svc.StreamSeq(sessionID)
	res := agentproto.HydrateResult{
		Session:             sess,
		ActiveTurnID:        d.svc.ActiveTurnForSession(sessionID),
		PendingRequests:     d.svc.PendingRequests(sessionID),
		AnsweredInputs:      d.svc.AnsweredInputsForSession(sessionID),
		QueuedTurns:         d.svc.QueuedTurns(sessionID),
		PendingSystemEvents: d.svc.PendingSystemEvents(sessionID),
		TokenUsage:          d.svc.TokenUsageForSession(sessionID),
		Goal:                agentsvc.CloneGoalState(sess.Schedulers.Goal),
		LastSeq:             preSeq,
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return d.hydrateWithoutThread(ctx, sess, proj, res, preSeq, preActive), nil
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	limit := turnPageLimit{end: agentsvc.FullPage(), until: started.Add(pageLoadBudget)}
	if page.Opening {
		limit.end = agentsvc.OpeningPage()
	}
	fetched, err := d.fetchThreadTurnsForHydrate(rpcCtx, sess, proj, threadID, page.Known, true, limit)
	if err != nil {
		fields := map[string]any{
			"session_id": sess.ID,
			"thread_id":  threadID,
			"error":      redact.Line(err.Error()),
			"elapsed_ms": time.Since(started).Milliseconds(),
		}
		if agentsvc.IsNoRolloutError(err) {
			fields["no_rollout"] = true
			res.LastSeq, _ = d.svc.StreamSeq(sessionID)
			d.svc.DiagEvent("agent", "thread.hydrate", fields)
			return d.hydrateWithoutThread(ctx, sess, proj, res, preSeq, preActive), nil
		}
		d.svc.DiagEvent("agent", "thread.hydrate_error", fields)
		return agentproto.HydrateResult{}, fmt.Errorf("hydrate thread %s: %w", threadID, err)
	}

	if fetched.preview != "" && strings.TrimSpace(fetched.threadName) == "" && !res.Session.IsSideChat() && !res.Session.IsCreation() && !res.Session.TitleAuto {
		if derived := agentsvc.DeriveSessionTitle(fetched.preview); derived != "" && strings.TrimSpace(res.Session.Title) == derived {
			res.Session.TitleAuto = true
			d.svc.MarkSessionTitleAuto(sessionID)
		}
	}

	d.svc.FlushSession(sessionID)
	if len(fetched.rawTurns) > 0 {
		knownIDs := make([]string, 0, len(fetched.rawTurns))
		for _, rt := range fetched.rawTurns {
			if id := strings.TrimSpace(rt.ID); id != "" {
				knownIDs = append(knownIDs, id)
			}
		}
	}
	turns := convertTurns(fetched.rawTurns)
	d.enrichHydratedTurns(sessionID, threadID, fetched.rawTurns, turns)
	d.svc.OverlayHydratedTurnMeta(sessionID, clientIDMapFromTurns(fetched.rawTurns), turns)
	d.svc.ApplyFoldedSubagentTurns(sess, fetched.rolloutPath, turns, extractFoldedSubagentTurns(threadID, fetched.rawTurns, turns))
	agentsvc.HydrateCompactionItemsFromRollout(fetched.rolloutPath, turns)
	turns, res.ActiveTurnID, res.LastSeq = d.svc.OverlayLiveStreamOnHydrateWithSeq(sessionID, res.ActiveTurnID, turns, preSeq, preActive)
	// A page that reaches the start of the thread goes on with what came
	// before it.
	moreEarlier := false
	if fetched.incrementalPrefix == 0 && !fetched.paginatedTruncated {
		turns, moreEarlier = d.fillFromEarlierThreads(rpcCtx, sess, proj, turns)
	}
	// The page reaches the start of the history only when nothing is older
	// and the client holds no prefix of it.
	turns = d.svc.OverlaySchedulerEventsOnPage(sessionID, turns, agentsvc.SchedulerEventPage{
		Complete: fetched.incrementalPrefix == 0 && !fetched.paginatedTruncated && !moreEarlier,
	})
	if current, _, ok := d.svc.FindSessionByID(sessionID); ok && current.ActiveNativeThreadID() == threadID {
		res.Session = current
	}
	turns, res.Session = d.svc.HydrateSubagentInputItemsFromRollout(res.Session, fetched.rolloutPath, res.ActiveTurnID, turns)

	paginatedTruncated := fetched.paginatedTruncated || moreEarlier
	paginatedPrevID := fetched.paginatedPrevID
	hasEarlierTurns := paginatedTruncated
	if res.Session.IsSideChat() && res.Session.SideChat != nil && res.Session.SideChat.ForkedFromParent {
		turns = agentsvc.FilterSideChatTurns(turns, res.Session)
		ownCount := max(res.Session.MessageCount, len(res.Session.SideChat.OwnTurnIDs))
		paginatedTruncated = paginatedTruncated && len(turns) > 0 && len(turns) < ownCount
		if !paginatedTruncated || !agentsvc.SideChatOwnsTurn(res.Session, paginatedPrevID) {
			paginatedPrevID = ""
		}
		if !agentsvc.SideChatOwnsTurn(res.Session, res.ActiveTurnID) {
			res.ActiveTurnID = ""
		}
	}
	if res.Session.IsSideChat() {
		sc := res.Session.EnsureSideChatState()
		if latest := agentsvc.LatestSideChatCompletedTurn(turns); latest >= 0 {
			sc.CompletedTurnID = turns[latest].TurnID
		} else if !hasEarlierTurns {
			sc.CompletedTurnID = ""
		}
	}
	if res.ActiveTurnID == "" && len(turns) > 0 {
		last := turns[len(turns)-1]
		if last.Status == string(protocol.TurnStatusInProgress) {
			res.ActiveTurnID = last.TurnID
		}
	}
	agentsvc.StripConversationContextFromTurns(turns, res.Session)
	res.Turns = turns
	res.Truncated = paginatedTruncated
	hasEarlier := paginatedTruncated
	res.HasEarlierTurns = &hasEarlier
	res.PreviousTurnID = paginatedPrevID
	res.IncrementalPrefixTurns = fetched.incrementalPrefix
	if res.IncrementalPrefixTurns == 0 {
		// A page ends at its size, whatever the provider's own paging gave.
		agentsvc.PageHydrateResult(&res)
	} else {
		res.Turns = agentsvc.FoldTurns(res.Turns)
	}
	res.Session.PendingCount = d.svc.PendingCountForSession(sessionID)
	res.PendingRequests = d.svc.PendingRequests(sessionID)
	res.AnsweredInputs = d.svc.AnsweredInputsForSession(sessionID)
	res.QueuedTurns = d.svc.QueuedTurns(sessionID)
	res.PendingSystemEvents = d.svc.PendingSystemEvents(sessionID)
	d.svc.HydrateTokenUsageFromRollout(sessionID, fetched.rolloutPath)
	res.TokenUsage = d.svc.TokenUsageForSession(sessionID)
	res.TurnDiff = d.svc.TurnDiffForSession(sessionID)
	res.Goal = agentsvc.CloneGoalState(res.Session.Schedulers.Goal)
	res.Warnings = d.svc.WarningsForSession(sessionID)
	res.ModelReroute = d.svc.ModelRerouteForSession(sessionID)
	res.PromptSuggestion = d.svc.PromptSuggestionForHydrate(sessionID, res)
	d.svc.RestoreViewedImagesFromRollout(rpcCtx, sessionID, fetched.rolloutPath, res.Turns)
	if threadID != "" {
		d.svc.DiagEvent("agent", "thread.hydrate", agentsvc.DiagHydrateFields(sess, res, string(fetched.historyMode), fetched.ephemeral, fetched.rolloutPath, time.Since(started).Milliseconds()))
	}
	return res, nil
}

// LoadPersistedTurns reads converted turns from Codex app-server (best effort for multi-engine history).
func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d.svc == nil {
		return d.loadStandaloneTurns(ctx, sess)
	}
	threadID := strings.TrimSpace(sess.NativeThreadIDForEngine(agentproto.EngineCodex))
	if threadID == "" {
		return agentsvc.HistorySnapshot{}, nil
	}
	if _, _, ok := d.currentProc(); !ok && !opts.AllowSpawn {
		return agentsvc.HistorySnapshot{ThreadID: threadID}, nil
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	fetched, err := d.fetchThreadTurnsForHydrate(rpcCtx, sess, proj, threadID, nil, opts.AllowSpawn, turnPageLimit{whole: opts.Whole})
	if err != nil && opts.Whole && rpcCtx.Err() != nil {
		return agentsvc.HistorySnapshot{}, fmt.Errorf("read thread %s: %w", threadID, rpcCtx.Err())
	}
	if err != nil || len(fetched.rawTurns) == 0 {
		return agentsvc.HistorySnapshot{ThreadID: threadID}, nil
	}
	turns := convertTurns(fetched.rawTurns)
	d.enrichHydratedTurns(sess.ID, threadID, fetched.rawTurns, turns)
	d.svc.OverlayHydratedTurnMeta(sess.ID, clientIDMapFromTurns(fetched.rawTurns), turns)
	d.svc.ApplyFoldedSubagentTurns(sess, fetched.rolloutPath, turns, extractFoldedSubagentTurns(threadID, fetched.rawTurns, turns))
	agentsvc.HydrateCompactionItemsFromRollout(fetched.rolloutPath, turns)
	turns, sess = d.svc.HydrateSubagentInputItemsFromRollout(sess, fetched.rolloutPath, "", turns)
	agentsvc.StripConversationContextFromTurns(turns, sess)
	return agentsvc.HistorySnapshot{
		Turns:    turns,
		ThreadID: threadID,
	}, nil
}

func (d *Driver) loadStandaloneTurns(ctx context.Context, sess agentproto.Session) (agentsvc.HistorySnapshot, error) {
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	reg := d.resolveSessionByIDOrThread(sess.ID, threadID)
	if threadID == "" && reg != nil {
		threadID = strings.TrimSpace(reg.NativeThreadID())
	}
	if threadID == "" {
		return agentsvc.HistorySnapshot{}, nil
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentsvc.HistorySnapshot{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureClientReady(rpcCtx, proc); err != nil {
		return agentsvc.HistorySnapshot{}, err
	}
	resp, err := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
		ThreadID:     threadID,
		IncludeTurns: protocol.Ptr(true),
	})
	if err != nil {
		return agentsvc.HistorySnapshot{}, err
	}
	turns := convertProtocolTurns(resp.Thread.ID, resp.Thread.Turns, func(tid string, item protocol.ThreadItem) {
		d.recordChildThreadsFromItem(tid, item)
	})
	snap := agentsvc.HistorySnapshot{
		Turns:    turns,
		ThreadID: resp.Thread.ID,
	}
	if reg != nil {
		snap.TokenUsage, snap.TurnDiff = reg.snapshotRuntimeMeta()
	}
	return snap, nil
}

func (d *Driver) fetchThreadTurnsForHydrate(
	rpcCtx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	threadID string,
	known []agentproto.KnownTurnFingerprint,
	allowSpawn bool,
	page turnPageLimit,
) (codexHydrateFetchResult, error) {
	var (
		proc *appserver.Process
		ok   bool
		err  error
	)
	if allowSpawn {
		proc, _, _, err = d.ensureProcess(rpcCtx)
	} else {
		proc, _, ok = d.currentProc()
		if !ok {
			err = fmt.Errorf("codex process unavailable")
		}
	}
	if err != nil || proc == nil || proc.Client == nil {
		return codexHydrateFetchResult{}, err
	}
	profile := d.ProtocolProfile()
	var out codexHydrateFetchResult
	readParams := protocol.ThreadReadParams{ThreadID: threadID}
	if !profile.UsePaginatedHydration {
		readParams.IncludeTurns = protocol.Ptr(true)
	}
	readResp, err := proc.Client.Thread.Read(rpcCtx, readParams)
	if err != nil && !d.IsThreadLoaded(threadID) {
		if d.svc != nil {
			if policyErr := d.svc.CheckCreationPolicy(sess, proj); policyErr != nil {
				return out, fmt.Errorf("%v (resume blocked: %w)", err, policyErr)
			}
		}
		sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
		resumeParams := protocol.ThreadResumeParams{
			ThreadID:       threadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandbox,
		}
		if d.svc != nil {
			resumeParams.BaseInstructions = d.baseInstructions(sess)
			if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection); instr != "" {
				resumeParams.DeveloperInstructions = &instr
			}
		}
		if profile.UsePaginatedHydration {
			resumeParams.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.EffectiveEngine() == agentproto.EngineCodex {
			if sess.UserSelection.Model != "" {
				resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
			}
			if cfg := agentsvc.CodexResumeEffortConfig(d.effectiveCodexEffort(sess.UserSelection.Model, sess.UserSelection.Effort)); len(cfg) > 0 {
				resumeParams.Config = cfg
			}
		}
		if resumeResp, rErr := proc.Client.Thread.Resume(rpcCtx, resumeParams); rErr == nil {
			d.markThreadLoaded(resumeResp.Thread.ID)
			out.rawTurns = resumeResp.Thread.Turns
			out.historyMode = resumeResp.Thread.HistoryMode
			out.ephemeral = resumeResp.Thread.Ephemeral
			out.preview = resumeResp.Thread.Preview
			out.threadName = derefStr(resumeResp.Thread.Name)
			if resumeResp.Thread.Path != nil {
				out.rolloutPath = *resumeResp.Thread.Path
				agentsvc.RecordCodexRolloutPath(threadID, out.rolloutPath)
			}
			err = nil
		} else {
			err = fmt.Errorf("%v (resume: %w)", err, rErr)
		}
	} else if err == nil {
		out.rawTurns = readResp.Thread.Turns
		out.historyMode = readResp.Thread.HistoryMode
		out.ephemeral = readResp.Thread.Ephemeral
		out.preview = readResp.Thread.Preview
		out.threadName = derefStr(readResp.Thread.Name)
		if readResp.Thread.Path != nil {
			out.rolloutPath = *readResp.Thread.Path
			agentsvc.RecordCodexRolloutPath(threadID, out.rolloutPath)
		}
	}
	if err != nil {
		return out, err
	}
	if len(out.rawTurns) == 0 && profile.UsePaginatedHydration {
		switch {
		case !out.ephemeral && out.historyMode == protocol.ThreadHistoryModePaginated:
			if sess.IsSideChat() {
				known = nil
			}
			out.rawTurns, out.paginatedTruncated, out.paginatedPrevID, out.incrementalPrefix, err = d.hydratePaginatedTurnsWithKnown(rpcCtx, proc, sess, threadID, known, page)
			if err != nil {
				return out, err
			}
		case out.ephemeral, out.historyMode == protocol.ThreadHistoryModeLegacy && (strings.TrimSpace(out.preview) != "" || out.rolloutPath != ""):
			fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
				ThreadID:     threadID,
				IncludeTurns: protocol.Ptr(true),
			})
			// A history too large to read in time must not pass for an empty one.
			if fErr != nil && rpcCtx.Err() != nil {
				return out, fErr
			}
			if fErr == nil {
				out.rawTurns = fullResp.Thread.Turns
				if fullResp.Thread.Path != nil {
					out.rolloutPath = *fullResp.Thread.Path
					agentsvc.RecordCodexRolloutPath(threadID, out.rolloutPath)
				}
			}
		}
	}
	return out, nil
}

func isSettledProtocolTurnStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "failed", "interrupted":
		return true
	default:
		return false
	}
}

func matchPaginatedKnownTurnPrefix(newestFirst []protocol.Turn, known []agentproto.KnownTurnFingerprint) int {
	n := len(newestFirst)
	if n == 0 || len(known) == 0 {
		return 0
	}
	oldestID := strings.TrimSpace(newestFirst[n-1].ID)
	if oldestID == "" {
		return 0
	}
	startIdx := -1
	for i := range known {
		if strings.TrimSpace(known[i].TurnID) == oldestID {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return 0
	}
	matched := 0
	for c := 0; c < n && startIdx+c < len(known); c++ {
		st := newestFirst[n-1-c]
		kt := known[startIdx+c]
		if strings.TrimSpace(st.ID) == "" || st.ID != kt.TurnID || kt.ItemCount <= 0 {
			break
		}
		status := strings.TrimSpace(string(st.Status))
		if !isSettledProtocolTurnStatus(status) || !strings.EqualFold(status, strings.TrimSpace(kt.Status)) {
			break
		}
		matched++
	}
	if matched == 0 {
		return 0
	}
	if matched == n && startIdx+matched < len(known) {
		return 0
	}
	return matched
}

func (d *Driver) hydratePaginatedTurnsWithKnown(ctx context.Context, proc *appserver.Process, sess agentproto.Session, threadID string, known []agentproto.KnownTurnFingerprint, page turnPageLimit) ([]protocol.Turn, bool, string, int, error) {
	const (
		pageLimit = uint32(50)
		maxPages  = 20
	)
	maxTurns := agentsvc.HydrateTurnsPage()
	desc := protocol.SortDirectionDesc
	notLoaded := protocol.TurnItemsViewNotLoaded
	newestFirst := make([]protocol.Turn, 0, pageLimit)
	var cursor *string
	exhausted, stopped := false, false
	for n := 0; n < maxPages && len(newestFirst) < maxTurns; n++ {
		limit := min(pageLimit, uint32(maxTurns-len(newestFirst)))
		resp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(limit),
			SortDirection: &desc,
		})
		if err != nil {
			if len(newestFirst) == 0 {
				return nil, false, "", 0, fmt.Errorf("list turns: %w", err)
			}
			break
		}
		for _, t := range resp.Data {
			if len(newestFirst) >= maxTurns {
				stopped = true
				break
			}
			newestFirst = append(newestFirst, t)
		}
		if stopped {
			break
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			exhausted = true
			break
		}
		cursor = resp.NextCursor
	}
	if len(newestFirst) == 0 {
		return nil, false, "", 0, nil
	}
	// Rewinding to the start counts every turn seen here, loaded or not.
	seen := make([]string, len(newestFirst))
	for i, t := range newestFirst {
		seen[len(seen)-1-i] = t.ID
	}
	truncated := !exhausted || stopped
	if len(known) > 0 {
		// What is older than the client's turns loads as it is asked for.
		oldest := slices.IndexFunc(newestFirst, func(t protocol.Turn) bool { return t.ID == known[0].TurnID })
		if oldest >= 0 && oldest < len(newestFirst)-1 {
			newestFirst, truncated = newestFirst[:oldest+1], true
		}
	}
	matchedKnown := matchPaginatedKnownTurnPrefix(newestFirst, known)
	if matchedKnown > 0 {
		// An event after the newest turn the client holds, such as an answered
		// card, shows in that turn, and the thread does not know of it. So the
		// turn goes out again.
		done := newestFirst[len(newestFirst)-matchedKnown].CompletedAt
		if done != nil && d.svc.HasSchedulerEventSince(sess.ID, *done*1000) {
			matchedKnown--
		}
	}
	loadLimit := len(newestFirst) - matchedKnown
	if matchedKnown > 0 && loadLimit == 0 {
		return nil, truncated, newestFirst[0].ID, matchedKnown, nil
	}

	turns := slices.Clone(newestFirst[:loadLimit])
	slices.Reverse(turns)
	if matchedKnown > 0 {
		page.end = page.end.Joining()
	}
	start, err := loadPageItems(ctx, proc, threadID, turns, page)
	if err != nil {
		return nil, false, "", 0, err
	}
	turns = turns[start:]
	kept := len(turns)
	prevTurnID, incrementalPrefix := "", 0
	if matchedKnown > 0 && kept == loadLimit {
		prevTurnID = newestFirst[loadLimit].ID
		incrementalPrefix = matchedKnown
	} else if kept < len(newestFirst) {
		truncated = true
		prevTurnID = newestFirst[kept].ID
	}
	return turns, truncated, prevTurnID, incrementalPrefix, nil
}
