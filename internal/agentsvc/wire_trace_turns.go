//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/usagesvc"
	"os"
	"sort"
	"strings"
)

// LoadCodexWireTraceTurn loads the full chronological wire entries for one specific turn on demand,
// seeking directly to that turn's byte range in its exact rollout segment file if its entries were trimmed.
func (s *Service) LoadCodexWireTraceTurn(ctx context.Context, sessionID string, turnIndex int) (agentproto.CodexWireTurnDetailResult, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return agentproto.CodexWireTurnDetailResult{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSessionAny(sid)
	if !ok {
		return agentproto.CodexWireTurnDetailResult{}, ErrSessionNotFound
	}
	if sess.EffectiveEngine() == agentproto.EngineAntigravity {
		return s.loadAntigravityWireTraceTurn(ctx, sess, turnIndex)
	}
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	segments := resolveCodexRolloutSegmentsFromDisk(threadID, sess.CreatedAt)
	rpcEvents, _ := snapshotCodexWireRPCs(sid)
	rateTable := usagesvc.LoadEffectiveRateTable(s.stateDir)

	if len(segments) == 0 {
		rpcEntries := buildRPCTailEntries(rpcEvents, 0)
		return agentproto.CodexWireTurnDetailResult{
			SessionID: sid,
			TurnIndex: turnIndex,
			Entries:   fitWireEntriesToBudget(rpcEntries, wireTraceMaxResponseBytes),
		}, nil
	}

	// Ensure multi-segment rollout cache is up to date.
	cacheKey := wireTraceCacheKey(threadID, segments)
	wireTraceCacheMu.Lock()
	state := wireTraceRolloutCache[cacheKey]
	if state == nil {
		state = &codexWireRolloutState{
			threadID:          threadID,
			path:              segments[len(segments)-1],
			segmentPaths:      append([]string(nil), segments...),
			segmentOffsets:    make(map[string]int64, len(segments)),
			currentModel:      strings.TrimSpace(sess.UserSelection.Model),
			currentEffort:     strings.TrimSpace(sess.UserSelection.Effort),
			pendingCompactIdx: -1,
			modelStats:        make(map[string]*agentproto.CodexWireModelStats),
		}
		if len(wireTraceRolloutCache) >= 128 {
			clear(wireTraceRolloutCache)
		}
		wireTraceRolloutCache[cacheKey] = state
	}
	for _, seg := range segments {
		if st, err := os.Stat(seg); err == nil {
			off := state.segmentOffsets[seg]
			if off < st.Size() || (off == 0 && st.Size() > 0) {
				_ = advanceCodexRolloutSegmentLocked(state, seg, rateTable)
			}
		}
	}

	var found *codexWireTurnState
	for _, ts := range state.turns {
		if ts.summary.Index == turnIndex {
			found = ts
			break
		}
	}
	if found == nil {
		wireTraceCacheMu.Unlock()
		return agentproto.CodexWireTurnDetailResult{SessionID: sid, TurnIndex: turnIndex}, nil
	}

	turnID := found.summary.TurnID
	startedAt := found.summary.StartedAt
	endedAt := found.summary.EndedAt
	segPath := firstNonEmptyString(found.filePath, segments[len(segments)-1])
	startOff := found.startFileOffset
	endOff := found.endFileOffset
	startLine := found.startLineNo
	startModel := found.startModel
	startEffort := found.startEffort
	startCtx := found.startContextTok
	hasSpan := found.hasFileSpan
	cachedTrimmed := found.summary.EntriesTrimmed
	var entries []agentproto.CodexWireTraceEntry
	if !cachedTrimmed && len(found.summary.Entries) > 0 {
		entries = append([]agentproto.CodexWireTraceEntry(nil), found.summary.Entries...)
	}
	nextSeq := state.nextSeq
	wireTraceCacheMu.Unlock()

	if len(entries) == 0 && hasSpan && endOff > startOff {
		entries = readCodexTurnEntriesFromDiskRange(codexDiskRangeQuery{
			rolloutPath: segPath, startOff: startOff, endOff: endOff, startLine: startLine,
			startModel: startModel, startEffort: startEffort, startCtx: startCtx,
			turnIndex: turnIndex, turnID: turnID, rateTable: rateTable,
		})
	}

	// Attach matching RPC events whose timestamps fall in this turn's window.
	rpcEntries := buildRPCTailEntries(rpcEvents, nextSeq)
	for _, rpc := range rpcEntries {
		if startedAt != "" && endedAt != "" && rpc.Timestamp != "" {
			if rpc.Timestamp < startedAt || rpc.Timestamp > endedAt {
				continue
			}
		}
		rc := rpc
		rc.TurnIndex = turnIndex
		rc.TurnID = turnID
		entries = append(entries, rc)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		ti, tj := entries[i].Timestamp, entries[j].Timestamp
		if ti != "" && tj != "" && ti != tj {
			return ti < tj
		}
		return entries[i].Seq < entries[j].Seq
	})
	return agentproto.CodexWireTurnDetailResult{
		SessionID: sid,
		TurnIndex: turnIndex,
		TurnID:    turnID,
		Entries:   fitWireEntriesToBudget(entries, wireTraceMaxResponseBytes),
	}, nil
}

type codexDiskRangeQuery struct {
	rolloutPath string
	startOff    int64
	endOff      int64
	startLine   int
	startModel  string
	startEffort string
	startCtx    int64
	turnIndex   int
	turnID      string
	rateTable   usagesvc.RateTable
}

func readCodexTurnEntriesFromDiskRange(q codexDiskRangeQuery) []agentproto.CodexWireTraceEntry {
	rolloutPath, startOff, endOff, startLine := q.rolloutPath, q.startOff, q.endOff, q.startLine
	startModel, startEffort, startCtx, turnIndex, turnID, rateTable := q.startModel, q.startEffort, q.startCtx, q.turnIndex, q.turnID, q.rateTable
	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()
	if startOff > 0 {
		if _, err := f.Seek(startOff, io.SeekStart); err != nil {
			return nil
		}
	}
	tmp := &codexWireRolloutState{
		path:              rolloutPath,
		lineNo:            max(0, startLine-1),
		currentModel:      startModel,
		currentEffort:     startEffort,
		currentTokens:     startCtx,
		prevLastInput:     startCtx,
		hasPrevLastInput:  startCtx > 0,
		pendingCompactIdx: -1,
		modelStats:        make(map[string]*agentproto.CodexWireModelStats),
	}
	reader := bufio.NewReaderSize(f, 128*1024)
	pos := startOff
	for pos < endOff {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 0 {
			break
		}
		tmp.curLineStart = pos
		pos += int64(len(line))
		tmp.curLineEnd = pos
		tmp.lineNo++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			parseCodexRolloutLineLocked(tmp, trimmed, rateTable)
		}
		if readErr != nil {
			break
		}
	}
	var out []agentproto.CodexWireTraceEntry
	for _, ts := range tmp.turns {
		for _, e := range ts.summary.Entries {
			e.TurnIndex = turnIndex
			if turnID != "" {
				e.TurnID = turnID
			}
			out = append(out, e)
		}
	}
	return out
}

func truncateWireEntryContent(e *agentproto.CodexWireTraceEntry, maxBytes int) {
	if maxBytes <= 0 || len(e.Content) <= maxBytes {
		return
	}
	// Preserve UTF-8 boundary cleanly.
	cut := maxBytes
	for cut > 0 && (e.Content[cut]&0xc0) == 0x80 {
		cut--
	}
	e.Content = e.Content[:cut] + fmt.Sprintf("\n\n... [preview capped at %d B; click to load full %d B]", cut, e.RawBytes)
	e.Truncated = true
}

func fitWireEntriesToBudget(entries []agentproto.CodexWireTraceEntry, maxJSONBytes int) []agentproto.CodexWireTraceEntry {
	if len(entries) == 0 {
		return nil
	}
	out := append([]agentproto.CodexWireTraceEntry(nil), entries...)
	// Fast path: check if already under budget.
	if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
		return out
	}
	// Step 1: progressively cap per-entry Content (16 KiB -> 4 KiB -> 1 KiB -> 512 B).
	for _, capBytes := range []int{16 * 1024, 4 * 1024, 1024, 512} {
		for i := range out {
			truncateWireEntryContent(&out[i], capBytes)
		}
		if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
			return out
		}
	}
	// Step 2: if still over budget (hundreds of entries in one turn), keep tail entries.
	for len(out) > 10 {
		out = out[len(out)/4:]
		if raw, err := json.Marshal(out); err == nil && len(raw) <= maxJSONBytes {
			return out
		}
	}
	return out
}

func fitCodexWireTraceSnapshotToBudget(snap *agentproto.CodexWireTraceSnapshot, maxJSONBytes int) {
	if snap == nil || len(snap.Turns) == 0 {
		return
	}
	// 1. Walk turns newest -> oldest, capping overview inline content to 4 KiB and keeping inline entries
	// only while cumulative inline content stays within wireTraceOverviewInlineBudget.
	budget := wireTraceOverviewInlineBudget
	for i := len(snap.Turns) - 1; i >= 0; i-- {
		t := &snap.Turns[i]
		if len(t.Entries) == 0 {
			continue
		}
		var turnBytes int
		for j := range t.Entries {
			truncateWireEntryContent(&t.Entries[j], wireTraceOverviewContentCap)
			turnBytes += len(t.Entries[j].Content) + len(t.Entries[j].Preview) + 280
		}
		if budget >= turnBytes {
			budget -= turnBytes
		} else {
			t.Entries = nil
			t.EntriesTrimmed = true
		}
	}
	// 2. Hard guarantee against kongd.MaxMessageBytes (1 MiB): verify actual encoded JSON length.
	for {
		raw, err := json.Marshal(snap)
		if err != nil || len(raw) <= maxJSONBytes {
			return
		}
		// Trim the oldest turn that still carries inline entries.
		trimmedAny := false
		for i := 0; i < len(snap.Turns); i++ {
			if len(snap.Turns[i].Entries) > 0 {
				snap.Turns[i].Entries = nil
				snap.Turns[i].EntriesTrimmed = true
				trimmedAny = true
				break
			}
		}
		if !trimmedAny {
			// Even metadata alone exceeded cap (extreme turn count): drop oldest turn summaries.
			if len(snap.Turns) <= 20 {
				return
			}
			snap.Turns = snap.Turns[len(snap.Turns)/4:]
		}
	}
}

func snapshotTurnSummariesLocked(state *codexWireRolloutState) []agentproto.CodexWireTurnSummary {
	if len(state.turns) == 0 {
		return nil
	}
	out := make([]agentproto.CodexWireTurnSummary, 0, len(state.turns))
	for _, ts := range state.turns {
		cp := ts.summary
		if cp.InputTokens > 0 {
			cp.CacheHitRate = float64(cp.CachedTokens) / float64(cp.InputTokens)
			cp.HasCacheRate = true
		}
		if len(ts.summary.Models) > 0 {
			cp.Models = append([]string(nil), ts.summary.Models...)
		}
		if len(ts.summary.Entries) > 0 {
			cp.Entries = append([]agentproto.CodexWireTraceEntry(nil), ts.summary.Entries...)
		}
		out = append(out, cp)
	}
	return out
}

func attachRPCToTurnSummaries(turns []agentproto.CodexWireTurnSummary, rpcEntries []agentproto.CodexWireTraceEntry) []agentproto.CodexWireTurnSummary {
	if len(rpcEntries) == 0 {
		return turns
	}
	out := make([]agentproto.CodexWireTurnSummary, len(turns))
	copy(out, turns)
	if len(out) == 0 {
		out = append(out, agentproto.CodexWireTurnSummary{
			Index:     0,
			StartedAt: rpcEntries[0].Timestamp,
			Model:     rpcEntries[0].Model,
			Effort:    rpcEntries[0].Effort,
		})
	}
	for _, rpc := range rpcEntries {
		target := len(out) - 1
		if rpc.Timestamp != "" {
			// Prefer the first turn starting at or shortly after the RPC (e.g. thread/resume or turn/start),
			// otherwise attach to the turn whose time span contains rpc.Timestamp.
			for i := range out {
				tStart := out[i].StartedAt
				tEnd := out[i].EndedAt
				if tEnd == "" {
					tEnd = tStart
				}
				if tStart != "" && rpc.Timestamp <= tEnd {
					target = i
					break
				}
			}
		}
		tr := &out[target]
		rpcCopy := rpc
		rpcCopy.TurnIndex = tr.Index
		rpcCopy.TurnID = tr.TurnID
		tr.RPCCount++
		if !tr.EntriesTrimmed {
			tr.Entries = append(tr.Entries, rpcCopy)
			sort.SliceStable(tr.Entries, func(i, j int) bool {
				ti, tj := tr.Entries[i].Timestamp, tr.Entries[j].Timestamp
				if ti != "" && tj != "" && ti != tj {
					return ti < tj
				}
				return tr.Entries[i].Seq < tr.Entries[j].Seq
			})
		}
		if tr.EndedAt == "" || (rpc.Timestamp != "" && rpc.Timestamp > tr.EndedAt) {
			tr.EndedAt = rpc.Timestamp
		}
	}
	return out
}

func buildRPCTailEntries(events []codexWireRPCEvent, baseSeq int) []agentproto.CodexWireTraceEntry {
	if len(events) == 0 {
		return nil
	}
	out := make([]agentproto.CodexWireTraceEntry, 0, len(events))
	for i, ev := range events {
		out = append(out, agentproto.CodexWireTraceEntry{
			ID:        fmt.Sprintf("rpc-%d", ev.seq),
			Seq:       baseSeq + i + 1,
			Timestamp: ev.timestamp,
			Kind:      "rpc",
			Direction: "out",
			Role:      "kong",
			Model:     ev.model,
			Effort:    ev.effort,
			Title:     firstNonEmptyString(ev.title, ev.method),
			Preview:   makeWirePreview(ev.content),
			Content:   ev.content,
			RawBytes:  ev.rawBytes,
		})
	}
	return out
}

func advanceCodexRolloutSegmentLocked(state *codexWireRolloutState, segPath string, rateTable usagesvc.RateTable) error {
	f, err := os.Open(segPath)
	if err != nil {
		return err
	}
	defer f.Close()

	offset := state.segmentOffsets[segPath]
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
	}

	state.curFilePath = segPath
	reader := bufio.NewReaderSize(f, 256*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) == 0 {
			if readErr == io.EOF {
				break
			}
			return readErr
		}
		// Only advance past complete newline-terminated JSON lines so partial mid-write lines wait for next tick.
		if line[len(line)-1] != '\n' {
			break
		}
		state.curLineStart = offset
		offset += int64(len(line))
		state.curLineEnd = offset
		state.lineNo++
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			parseCodexRolloutLineLocked(state, trimmed, rateTable)
			if len(state.turns) > 0 {
				lastTurn := state.turns[len(state.turns)-1]
				if !lastTurn.hasFileSpan {
					lastTurn.filePath = segPath
					lastTurn.startFileOffset = state.curLineStart
					lastTurn.startLineNo = state.lineNo
					lastTurn.startModel = state.currentModel
					lastTurn.startEffort = state.currentEffort
					lastTurn.hasFileSpan = true
				}
				if lastTurn.filePath == segPath && state.curLineEnd > lastTurn.endFileOffset {
					lastTurn.endFileOffset = state.curLineEnd
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			state.segmentOffsets[segPath] = offset
			return readErr
		}
	}
	state.segmentOffsets[segPath] = offset
	return nil
}

func ensureActiveTurnLocked(state *codexWireRolloutState, ts string) *codexWireTurnState {
	if len(state.turns) > 0 {
		return state.turns[len(state.turns)-1]
	}
	t := &codexWireTurnState{
		summary: agentproto.CodexWireTurnSummary{
			Index:     0,
			StartedAt: ts,
			EndedAt:   ts,
			Model:     state.currentModel,
			Effort:    state.currentEffort,
		},
		pendingCompactIdx: -1,
	}
	if state.currentModel != "" {
		t.summary.Models = []string{state.currentModel}
	}
	state.turns = append(state.turns, t)
	return t
}

func startNewTurnLocked(state *codexWireRolloutState, turnID, model, effort, ts string) *codexWireTurnState {
	tid := strings.TrimSpace(turnID)
	if len(state.turns) > 0 {
		cur := state.turns[len(state.turns)-1]
		// If the current turn already matches this turnID, stay in the same turn (e.g. task_started followed by turn_context, or mid-turn model switch).
		if tid != "" && cur.summary.TurnID == tid {
			recordTurnModelLocked(cur, model, effort)
			if ts != "" {
				if cur.summary.StartedAt == "" {
					cur.summary.StartedAt = ts
				}
				cur.summary.EndedAt = ts
			}
			return cur
		}
		// If the current turn has no turnID yet and hasn't had activity yet (e.g. bootstrap turn 0 with 0 items), adopt it as Turn #1.
		if cur.summary.Index == 0 && !cur.hasActivity && len(cur.summary.Entries) == 0 {
			state.nextTurnIndex++
			cur.summary.Index = state.nextTurnIndex
			cur.summary.TurnID = tid
			if ts != "" {
				cur.summary.StartedAt = ts
				cur.summary.EndedAt = ts
			}
			recordTurnModelLocked(cur, model, effort)
			return cur
		}
		// If turn_context arrived without a turn_id right after a turn that hasn't had activity yet (just started), stay in it.
		if tid == "" && cur.summary.Index > 0 && !cur.hasActivity {
			recordTurnModelLocked(cur, model, effort)
			if ts != "" {
				cur.summary.EndedAt = ts
			}
			return cur
		}
	}

	state.nextTurnIndex++
	t := &codexWireTurnState{
		summary: agentproto.CodexWireTurnSummary{
			Index:     state.nextTurnIndex,
			TurnID:    tid,
			StartedAt: ts,
			EndedAt:   ts,
			Model:     firstNonEmptyString(model, state.currentModel),
			Effort:    firstNonEmptyString(effort, state.currentEffort),
		},
		pendingCompactIdx: -1,
		filePath:          state.curFilePath,
		startFileOffset:   state.curLineStart,
		endFileOffset:     state.curLineEnd,
		startLineNo:       state.lineNo,
		startModel:        firstNonEmptyString(model, state.currentModel),
		startEffort:       firstNonEmptyString(effort, state.currentEffort),
		hasFileSpan:       state.curLineEnd > state.curLineStart,
	}
	if t.summary.Model != "" {
		t.summary.Models = []string{t.summary.Model}
	}
	if state.hasPrevLastInput {
		t.startContextTok = state.prevLastInput
		t.hasStartContext = true
	} else if state.currentTokens > 0 {
		t.startContextTok = state.currentTokens
		t.hasStartContext = true
	}
	state.turns = append(state.turns, t)

	// Retain full raw entries on the most recent wireTraceMaxRetainedTurnsRaw turns; older turns keep summary metrics only.
	if len(state.turns) > wireTraceMaxRetainedTurnsRaw {
		cutoff := len(state.turns) - wireTraceMaxRetainedTurnsRaw
		for i := 0; i < cutoff; i++ {
			if len(state.turns[i].summary.Entries) > 0 {
				state.turns[i].summary.Entries = nil
				state.turns[i].summary.EntriesTrimmed = true
				state.turns[i].pendingCompactIdx = -1
			}
		}
	}
	return t
}

func recordTurnModelLocked(t *codexWireTurnState, model, effort string) {
	if t == nil {
		return
	}
	if m := strings.TrimSpace(model); m != "" {
		t.summary.Model = m
		found := false
		for _, existing := range t.summary.Models {
			if existing == m {
				found = true
				break
			}
		}
		if !found {
			t.summary.Models = append(t.summary.Models, m)
		}
	}
	if ef := strings.TrimSpace(effort); ef != "" {
		t.summary.Effort = ef
	}
}

func isBoilerplateUserPrompt(cleaned string) bool {
	return strings.Contains(cleaned, "# AGENTS.md instructions") ||
		strings.Contains(cleaned, "<environment_context>") ||
		strings.Contains(cleaned, "<kong_scheduler_context>")
}
