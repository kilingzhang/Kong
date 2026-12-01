//go:build !ios && !android

package antigravity

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"path/filepath"
	"strings"
	"time"
)

func isSpinnerOnlyLine(s string) bool {
	for _, r := range s {
		switch {
		case r >= 0x2800 && r <= 0x28ff: // Braille spinner frames (gh, npm, etc.)
		case r == '|' || r == '/' || r == '-' || r == '\\' || r == '.' || r == ' ':
		default:
			return false
		}
	}
	return true
}

func antigravitySiblingDBPath(parentDBPath, childConvID string) string {
	parentDBPath = strings.TrimSpace(parentDBPath)
	childConvID = strings.TrimSpace(childConvID)
	if parentDBPath == "" || !isSafeAntigravityThreadID(childConvID) {
		return ""
	}
	return filepath.Join(filepath.Dir(parentDBPath), childConvID+".db")
}

func (d *Driver) upsertAntigravityChildSubagentSession(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	sub *agentproto.SubagentStateMeta,
) (created bool, changed bool) {
	if d == nil || sub == nil || strings.TrimSpace(sub.ThreadID) == "" || strings.TrimSpace(parentSessionID) == "" {
		return false, false
	}
	convID := strings.TrimSpace(sub.ThreadID)
	status := strings.ToLower(strings.TrimSpace(sub.Status))
	if status == "" {
		status = agentproto.SubagentStatusRunning
	}
	if sub.SubagentID == "" || !strings.Contains(sub.SubagentID, convID) {
		sub.SubagentID = "antigravity:" + convID
	}
	if sub.Title == "" {
		sub.Title = agentproto.FormatSubagentDisplayTitle("", sub.Role, sub.Message, convID)
	}
	startMs := firstNonZeroInt64(sub.StartedAtMs, fallbackStartMs)
	completedMs := sub.CompletedAtMs
	if agentproto.IsSubagentSettledStatus(status) && completedMs <= 0 {
		completedMs = time.Now().UnixMilli()
		sub.CompletedAtMs = completedMs
	}
	childSess, _, wasCreated, uErr := d.svc.Store().UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parentSessionID,
		ParentThreadID:  parentThreadID,
		ParentTurnID:    parentTurnID,
		ThreadID:        convID,
		SubagentID:      sub.SubagentID,
		Role:            sub.Role,
		Title:           sub.Title,
		Origin:          agentproto.SubagentOriginProviderNative,
		Model:           sub.Model,
		Status:          status,
		Prompt:          sub.Message,
		Result:          sub.Result,
		StartedAtMs:     startMs,
		CompletedAtMs:   completedMs,
	})
	if uErr != nil {
		return false, false
	}
	prevSessID := sub.SessionID
	sub.SessionID = childSess.ID
	if childSess.UserSelection.Driver != agentproto.DriverACP || childSess.UserSelection.ProviderInstanceID != "acp:antigravity" {
		_, _, _ = d.svc.Store().UpdateSession(childSess.ID, func(st *agentproto.Session) {
			st.UserSelection.Driver = agentproto.DriverACP
			st.UserSelection.ProviderInstanceID = "acp:antigravity"
		})
	}
	return wasCreated, wasCreated || prevSessID != sub.SessionID
}

func (d *Driver) syncAntigravitySubagentSessions(
	parentSessionID, parentThreadID, parentTurnID string,
	fallbackStartMs int64,
	it *agentproto.TurnItem,
) (anyCreated bool, anyChanged bool) {
	if it == nil || len(it.Subagents) == 0 {
		return false, false
	}
	for i := range it.Subagents {
		if strings.TrimSpace(it.Subagents[i].ThreadID) == "" {
			continue
		}
		created, changed := d.upsertAntigravityChildSubagentSession(parentSessionID, parentThreadID, parentTurnID, fallbackStartMs, &it.Subagents[i])
		if created {
			anyCreated = true
		}
		if changed {
			anyChanged = true
		}
	}
	return anyCreated, anyChanged
}

func antigravitySettledSubagentStatus(st AntigravityConversationState) string {
	if st.Killed {
		return agentproto.SubagentStatusInterrupted
	}
	if st.Failed {
		return agentproto.SubagentStatusFailed
	}
	return agentproto.SubagentStatusCompleted
}

func computeAggregateAntigravitySubagentStatus(subs []agentproto.SubagentStateMeta) (status string, anyActive bool, allWaiting bool) {
	if len(subs) == 0 {
		return agentproto.SubagentStatusCompleted, false, false
	}
	var runningCount, waitingCount, failedCount, interruptedCount, completedCount int
	for _, sub := range subs {
		switch strings.ToLower(strings.TrimSpace(sub.Status)) {
		case agentproto.SubagentStatusSpawning, agentproto.SubagentStatusRunning, "":
			runningCount++
		case agentproto.SubagentStatusWaiting:
			waitingCount++
		case agentproto.SubagentStatusFailed:
			failedCount++
		case agentproto.SubagentStatusInterrupted:
			interruptedCount++
		default:
			completedCount++
		}
	}
	if runningCount > 0 {
		return agentproto.SubagentStatusRunning, true, false
	}
	if waitingCount > 0 {
		return agentproto.SubagentStatusWaiting, true, true
	}
	if failedCount > 0 && completedCount == 0 {
		return agentproto.SubagentStatusFailed, false, false
	}
	if interruptedCount > 0 && completedCount == 0 && failedCount == 0 {
		return agentproto.SubagentStatusInterrupted, false, false
	}
	return agentproto.SubagentStatusCompleted, false, false
}

func (d *Driver) startAntigravityDetachedSubagentWatcher(ref *agyDetachedToolRef) {
	if ref == nil || ref.toolCallID == "" {
		return
	}
	interval := agyDetachedSubagentPollInterval
	if interval <= 0 {
		return
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	d.agy.rt.mu.Lock()
	byTool := d.agy.rt.detachedTools[ref.threadID]
	if byTool == nil || byTool[ref.toolCallID] != ref {
		d.agy.rt.mu.Unlock()
		cancel()
		return
	}
	ref.tailCancel = cancel
	ts := agyWatcherTickState{
		sessionID:    ref.sessionID,
		threadID:     ref.threadID,
		turnID:       ref.turnID,
		toolCallID:   ref.toolCallID,
		dbPath:       ref.dbPath,
		preStepIdx:   ref.preStepIdx,
		interval:     interval,
		waitingSince: make(map[string]time.Time),
		waitingStep:  make(map[string]int64),
		progressStep: make(map[string]int64),
		progressAt:   make(map[string]time.Time),
	}
	d.agy.rt.mu.Unlock()

	go func() {
		defer cancel()
		pollOnce := func() (bool, time.Duration) {
			d.agy.rt.mu.Lock()
			stillActive := d.agy.rt.detachedTools[ts.threadID] != nil && d.agy.rt.detachedTools[ts.threadID][ts.toolCallID] == ref
			var itemSnapshot agentproto.TurnItem
			var startedAt, extendedUntil time.Time
			var prevStalledMs int64
			var prevStall *agentproto.SessionStallState
			if stillActive {
				itemSnapshot = agentsvc.CloneTurnItem(ref.item)
				startedAt = ref.startedAt
				extendedUntil = ref.extendedUntil
				prevStalledMs = ref.stalledSinceMs
				prevStall = agentproto.CloneSessionStallState(ref.stallState)
			}
			d.agy.rt.mu.Unlock()
			if !stillActive {
				return false, interval
			}

			now := time.Now()
			if startedAt.IsZero() {
				if itemSnapshot.StartedAtMs > 0 {
					startedAt = time.UnixMilli(itemSnapshot.StartedAtMs)
				} else {
					startedAt = now
				}
			}

			eval := d.evaluateAntigravityWatcherChildren(ts, &itemSnapshot, startedAt, extendedUntil, now)
			_, anyActive, allWaiting := computeAggregateAntigravitySubagentStatus(itemSnapshot.Subagents)
			if anyActive {
				return d.emitActiveAntigravitySubagentUpdate(ref, ts, agyActiveSubagentUpdateArgs{
					itemSnapshot: itemSnapshot, prevStalledMs: prevStalledMs, prevStall: prevStall, now: now,
					allWaiting: allWaiting, itemChanged: eval.itemChanged, indexDirty: eval.indexDirty,
					stallSinceMs: eval.stallSinceMs, stallState: eval.stallState,
				})
			}
			d.settleAntigravityDetachedSubagent(ref, ts, itemSnapshot, now)
			return false, interval
		}

		keepGoing, currentInterval := pollOnce()
		if !keepGoing {
			return
		}
		ticker := time.NewTicker(currentInterval)
		defer ticker.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				ok, nextInterval := pollOnce()
				if !ok {
					return
				}
				if nextInterval != currentInterval {
					currentInterval = nextInterval
					ticker.Reset(currentInterval)
				}
			}
		}
	}()
}

func isAntigravitySubagentPlaceholderTitle(s string) bool {
	trimmed := strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), "? ")
	switch trimmed {
	case "", "antigravity subagent", "antigravity subagent batch",
		"invoke_subagent", "run invoke_subagent", "running invoke_subagent",
		"start_subagent", "run start_subagent", "running start_subagent":
		return true
	default:
		return false
	}
}

func (d *Driver) reconcileAntigravitySubagentFromDB(
	dbPath string,
	turnStartedAtMs int64,
	it *agentproto.TurnItem,
	launches []AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := d.bindAntigravitySubagentLaunches(it, turnStartedAtMs, agentproto.SubagentStatusRunning, launches, used)
	if !bound && !hasAntigravityAsyncChildThreads(*it) {
		return false
	}
	swarmMembers, _ := InspectAntigravitySwarmMembers(dbPath)
	inboxReports := InspectAntigravityParentInboxReports(dbPath)
	now := time.Now()
	nowMs := now.UnixMilli()
	anyActive := false
	for j := range it.Subagents {
		sub := &it.Subagents[j]
		childID := strings.TrimSpace(sub.ThreadID)
		if childID == "" {
			continue
		}
		childDB := antigravitySiblingDBPath(dbPath, childID)
		if strings.TrimSpace(sub.Model) == "" && childDB != "" {
			if execModel := ReadAntigravityExecutedModel(childDB); execModel != "" {
				sub.Model = execModel
			}
		}
		if sub.Status == agentproto.SubagentStatusFailed || sub.Status == agentproto.SubagentStatusInterrupted || sub.Status == "declined" {
			continue
		}
		if settledSwarm, swarmSt := applyAntigravitySwarmMemberSettlement(swarmMembers, sub, nowMs); settledSwarm {
			sub.Status = swarmSt
			if sub.Result == "" {
				if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		if rep, ok := inboxReports[childID]; ok && rep.Reported {
			if rep.Errored {
				sub.Status = agentproto.SubagentStatusFailed
			} else {
				sub.Status = agentproto.SubagentStatusCompleted
			}
			if sub.CompletedAtMs <= 0 {
				sub.CompletedAtMs = nowMs
			}
			if sub.Result == "" {
				if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		st := inspectAntigravityConversationStateFn(childDB, -1)
		if st.Known && !st.Busy {
			sub.Status = antigravitySettledSubagentStatus(st)
			if sub.CompletedAtMs <= 0 {
				sub.CompletedAtMs = nowMs
			}
			if sub.Result == "" {
				if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
					sub.Result = resText
				}
			}
			continue
		}
		if (st.Known && st.Busy) || (bound && dbPath != "") {
			childStart := time.UnixMilli(firstNonZeroInt64(sub.StartedAtMs, it.StartedAtMs, turnStartedAtMs))
			if st.Busy || agyDetachedSubagentSpawnGrace <= 0 || now.Sub(childStart) < agyDetachedSubagentSpawnGrace {
				anyActive = true
				sub.Status = agentproto.SubagentStatusRunning
				sub.CompletedAtMs = 0
				continue
			}
		}
		sub.Status = agentproto.SubagentStatusCompleted
		if sub.CompletedAtMs <= 0 {
			sub.CompletedAtMs = nowMs
		}
		if sub.Result == "" {
			if resText := d.summarizeAntigravitySubagentTranscript(childID); resText != "" {
				sub.Result = resText
			}
		}
	}
	if anyActive {
		it.Status = "running"
		it.CompletedAtMs = 0
		it.DurationMs = 0
		return true
	}
	aggStatus, _, _ := computeAggregateAntigravitySubagentStatus(it.Subagents)
	it.Status = aggStatus
	if it.CompletedAtMs <= 0 {
		it.CompletedAtMs = nowMs
	}
	return false
}

func (d *Driver) bindAntigravitySubagentLaunches(
	it *agentproto.TurnItem,
	turnStartedAtMs int64,
	defaultStatus string,
	launches []AntigravitySubagentLaunch,
	used map[string]bool,
) bool {
	if it == nil || len(launches) == 0 {
		return false
	}
	// Mark any ThreadIDs already attached directly from live ACP launch receipts so fallback matching never duplicates them.
	for _, sub := range it.Subagents {
		if tid := strings.TrimSpace(sub.ThreadID); tid != "" {
			used[tid] = true
		}
	}
	var matched []AntigravitySubagentLaunch
	for _, ln := range launches {
		if ln.ConversationID == "" || used[ln.ConversationID] {
			continue
		}
		if ln.ToolCallID != "" && ln.ToolCallID == it.ID {
			matched = append(matched, ln)
		}
	}
	if len(matched) == 0 {
		need := 0
		for _, sub := range it.Subagents {
			if strings.TrimSpace(sub.ThreadID) == "" {
				need++
			}
		}
		if len(it.Subagents) == 0 {
			need = 1
		}
		if need == 0 {
			return false
		}
		for _, ln := range launches {
			if ln.ConversationID == "" || used[ln.ConversationID] {
				continue
			}
			if ln.ToolCallID != "" && ln.ToolCallID != it.ID {
				continue
			}
			matched = append(matched, ln)
			if len(matched) >= need {
				break
			}
		}
	}
	if len(matched) == 0 {
		return false
	}

	// Count currently unbound placeholder entries before expanding.
	unbound := 0
	for _, sub := range it.Subagents {
		if strings.TrimSpace(sub.ThreadID) == "" {
			unbound++
		}
	}
	for unbound < len(matched) {
		it.Subagents = append(it.Subagents, agentproto.SubagentStateMeta{
			Origin:      agentproto.SubagentOriginProviderNative,
			Status:      defaultStatus,
			StartedAtMs: firstNonZeroInt64(it.StartedAtMs, turnStartedAtMs),
		})
		unbound++
	}

	bound := false
	matchIdx := 0
	for j := range it.Subagents {
		if strings.TrimSpace(it.Subagents[j].ThreadID) != "" || matchIdx >= len(matched) {
			continue
		}
		ln := matched[matchIdx]
		matchIdx++
		used[ln.ConversationID] = true
		it.Subagents[j].ThreadID = ln.ConversationID
		it.Subagents[j].SubagentID = "antigravity:" + ln.ConversationID
		if it.Subagents[j].Origin == "" {
			it.Subagents[j].Origin = agentproto.SubagentOriginProviderNative
		}
		if it.Subagents[j].Role == "" && ln.Role != "" {
			it.Subagents[j].Role = ln.Role
		}
		if (it.Subagents[j].Message == "" || isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Message)) && ln.Prompt != "" {
			it.Subagents[j].Message = ln.Prompt
		}
		if isAntigravitySubagentPlaceholderTitle(it.Subagents[j].Title) {
			it.Subagents[j].Title = agentproto.FormatSubagentDisplayTitle("", it.Subagents[j].Role, agentsvc.FirstNonEmptyString(ln.Prompt, it.Subagents[j].Message), ln.ConversationID)
		}
		if it.Subagents[j].Status == "" {
			it.Subagents[j].Status = defaultStatus
		}
		bound = true
	}
	if bound && isAntigravitySubagentPlaceholderTitle(it.Text) {
		var roles []string
		for _, sub := range it.Subagents {
			if r := strings.TrimSpace(sub.Role); r != "" {
				roles = append(roles, r)
			}
		}
		if len(roles) > 0 {
			it.Text = strings.Join(roles, ", ")
		}
	}
	return bound
}

type antigravitySubagentEnrichInput struct {
	sessionID       string
	threadID        string
	turnID          string
	turnStartedAtMs int64
	terminalStatus  string
	item            *agentproto.TurnItem
	launches        []AntigravitySubagentLaunch
	used            map[string]bool
}

func (d *Driver) enrichAntigravitySubagentItem(in antigravitySubagentEnrichInput) bool {
	sessionID, threadID, turnID := in.sessionID, in.threadID, in.turnID
	turnStartedAtMs, terminalStatus := in.turnStartedAtMs, in.terminalStatus
	it, launches, used := in.item, in.launches, in.used
	if it == nil || len(launches) == 0 {
		return false
	}
	bound := d.bindAntigravitySubagentLaunches(it, turnStartedAtMs, terminalStatus, launches, used)
	if !bound {
		return false
	}
	nowMs := time.Now().UnixMilli()
	for j := range it.Subagents {
		convID := strings.TrimSpace(it.Subagents[j].ThreadID)
		if convID == "" {
			continue
		}
		it.Subagents[j].Status = terminalStatus
		if it.Subagents[j].CompletedAtMs <= 0 {
			it.Subagents[j].CompletedAtMs = nowMs
		}
		if it.Subagents[j].Result == "" {
			if resText := d.summarizeAntigravitySubagentTranscript(convID); resText != "" {
				it.Subagents[j].Result = resText
			}
		}
		d.upsertAntigravityChildSubagentSession(sessionID, threadID, turnID, turnStartedAtMs, &it.Subagents[j])
	}
	return true
}
