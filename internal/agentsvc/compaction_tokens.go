//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/redact"
)

type cachedRolloutCompactions struct {
	size            int64
	modTimeUnixNano int64
	records         []rolloutCompactionRecord
}

var (
	rolloutCompactionsMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=128 rollout compaction file-mtime parse cache
	rolloutCompactionsCache = make(map[string]cachedRolloutCompactions)
)

func snapshotContextUsedTokens(u TokenUsageSnapshot) int64 {
	if u.LastTurnTotalTokens > 0 {
		return u.LastTurnTotalTokens
	}
	if sum := u.LastInputTokens + u.LastOutputTokens; sum > 0 {
		return sum
	}
	return 0
}

// notePreCompactionFromUsageLocked preserves the pre-compaction context size
// when Codex emits a post-compaction tokenUsage snapshot (where LastInputTokens
// and LastOutputTokens drop to 0) immediately before item/completed.
// Caller must hold s.tokenMu.
func (s *Service) notePreCompactionFromUsageLocked(sessionID string, hasPrev bool, prev, next TokenUsageSnapshot) int64 {
	nextUsed := snapshotContextUsedTokens(next)
	if hasPrev {
		prevUsed := snapshotContextUsedTokens(prev)
		if prevUsed > 0 && (nextUsed == 0 || (next.LastInputTokens == 0 && next.LastOutputTokens == 0 && nextUsed < prevUsed)) {
			if s.tokens.preCompactTokensBySession == nil {
				s.tokens.preCompactTokensBySession = make(map[string]int64)
			}
			s.tokens.preCompactTokensBySession[sessionID] = prevUsed
		}
	}
	return nextUsed
}

// noteCompactionRequested snapshots the current context usage before a manual
// Thread.CompactStart call so the compaction item retains its starting size.
func (s *Service) noteCompactionRequested(sessionID string) {
	if sessionID == "" {
		return
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	u, ok := s.tokens.tokenUsageBySession[sessionID]
	if !ok {
		return
	}
	if used := snapshotContextUsedTokens(u); used > 0 {
		if s.tokens.preCompactTokensBySession == nil {
			s.tokens.preCompactTokensBySession = make(map[string]int64)
		}
		s.tokens.preCompactTokensBySession[sessionID] = used
	}
}

func (s *Service) clearPreCompactionTokens(sessionID string) {
	if sessionID == "" {
		return
	}
	s.tokens.tokenMu.Lock()
	delete(s.tokens.preCompactTokensBySession, sessionID)
	s.tokens.tokenMu.Unlock()
}

func (s *Service) markCompactionItemRunning(sessionID, turnID, itemID string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.runningCompactions == nil {
		s.turnRT.runningCompactions = make(map[turnKey][]string)
	}
	k := turnKey{sessionID: sessionID, turnID: turnID}
	for _, existing := range s.turnRT.runningCompactions[k] {
		if existing == itemID {
			return
		}
	}
	s.turnRT.runningCompactions[k] = append(s.turnRT.runningCompactions[k], itemID)
}

func (s *Service) unmarkCompactionItemRunning(sessionID, turnID, itemID string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	removeFrom := func(k turnKey) {
		ids := s.turnRT.runningCompactions[k]
		if len(ids) == 0 {
			return
		}
		out := ids[:0]
		for _, id := range ids {
			if id != itemID {
				out = append(out, id)
			}
		}
		if len(out) == 0 {
			delete(s.turnRT.runningCompactions, k)
		} else {
			s.turnRT.runningCompactions[k] = out
		}
	}
	if turnID != "" {
		removeFrom(turnKey{sessionID: sessionID, turnID: turnID})
	} else {
		for k := range s.turnRT.runningCompactions {
			if k.sessionID == sessionID {
				removeFrom(k)
			}
		}
	}
}

func (s *Service) isCompactionItemRunning(sessionID, turnID, itemID string) bool {
	if sessionID == "" || itemID == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if turnID != "" {
		for _, id := range s.turnRT.runningCompactions[turnKey{sessionID: sessionID, turnID: turnID}] {
			if id == itemID {
				return true
			}
		}
	}
	for k, ids := range s.turnRT.runningCompactions {
		if k.sessionID == sessionID {
			for _, id := range ids {
				if id == itemID {
					return true
				}
			}
		}
	}
	return false
}

func (s *Service) takeRunningCompactionItems(sessionID, turnID string) []string {
	if sessionID == "" {
		return nil
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	var out []string
	if turnID != "" {
		k := turnKey{sessionID: sessionID, turnID: turnID}
		if ids := s.turnRT.runningCompactions[k]; len(ids) > 0 {
			out = append(out, ids...)
			delete(s.turnRT.runningCompactions, k)
		}
		return out
	}
	for k, ids := range s.turnRT.runningCompactions {
		if k.sessionID == sessionID {
			out = append(out, ids...)
			delete(s.turnRT.runningCompactions, k)
		}
	}
	return out
}

func compactionTerminalStatusFromTurn(st protocol.TurnStatus) string {
	switch st {
	case protocol.TurnStatusFailed:
		return "failed"
	case protocol.TurnStatusInterrupted:
		return "interrupted"
	default:
		return "completed"
	}
}

// settleAbortedCompactionItems settles any ContextCompaction items that started
// in (sessionID, turnID) without receiving item/completed before the turn ended
// (codex-rs skips emit_turn_item_completed when compaction fails or aborts).
func (s *Service) settleAbortedCompactionItems(sessionID, threadID, turnID, termStatus string) {
	ids := s.takeRunningCompactionItems(sessionID, turnID)
	if len(ids) == 0 {
		return
	}
	if termStatus == "" {
		termStatus = "failed"
	}
	for _, itemID := range ids {
		durMs := s.takeThoughtDurationMs(sessionID, turnID, itemID)
		var from int64
		s.streams.itemMetaMu.Lock()
		if byItem := s.streams.itemMetaBySess[sessionID]; byItem != nil {
			from = byItem[itemID].compactedFromTokens
		}
		s.streams.itemMetaMu.Unlock()

		s.tokens.tokenMu.Lock()
		if from <= 0 {
			from = s.tokens.preCompactTokensBySession[sessionID]
		}
		delete(s.tokens.preCompactTokensBySession, sessionID)
		s.tokens.tokenMu.Unlock()

		s.streams.itemMetaMu.Lock()
		byItem := s.streams.itemMetaBySess[sessionID]
		if byItem == nil {
			byItem = make(map[string]trackedItemMeta)
			s.streams.itemMetaBySess[sessionID] = byItem
		}
		meta := byItem[itemID]
		meta.status = termStatus
		if from > 0 {
			meta.compactedFromTokens = from
		}
		if durMs > 0 {
			meta.durationMs = durMs
		}
		byItem[itemID] = meta
		delete(s.streams.pendingCompactToItemBySess, sessionID)
		s.streams.itemMetaMu.Unlock()

		ti := TurnItem{
			ID:                  itemID,
			Kind:                "compaction",
			Status:              termStatus,
			DurationMs:          durMs,
			CompactedFromTokens: from,
		}
		s.emitEvent(SessionEvent{
			Type:       "item_completed",
			SessionID:  sessionID,
			ThreadID:   threadID,
			TurnID:     turnID,
			ItemID:     itemID,
			Status:     "compaction",
			DurationMs: durMs,
			Item:       &ti,
		})
	}
}

// retainInjectedContextItems keeps dynamic developer-role message items injected
// via thread/inject_items so they can be restored after Codex compaction strips
// developer messages from replacement history.
func (s *Service) retainInjectedContextItems(sessionID string, items []json.RawMessage) {
	if sessionID == "" || len(items) == 0 {
		return
	}
	var kept []json.RawMessage
	for _, raw := range items {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			continue
		}
		var hdr struct {
			Type string `json:"type"`
			Role string `json:"role"`
		}
		if err := json.Unmarshal(trimmed, &hdr); err != nil {
			continue
		}
		if strings.EqualFold(hdr.Type, "message") && strings.EqualFold(hdr.Role, "developer") {
			kept = append(kept, append(json.RawMessage(nil), trimmed...))
		}
	}
	if len(kept) == 0 {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if s.streams.injectedDevItemsBySess == nil {
		s.streams.injectedDevItemsBySess = make(map[string][]json.RawMessage)
	}
	cur := s.streams.injectedDevItemsBySess[sessionID]
	for _, next := range kept {
		dup := false
		for _, prev := range cur {
			if bytes.Equal(prev, next) {
				dup = true
				break
			}
		}
		if !dup {
			cur = append(cur, next)
		}
	}
	s.streams.injectedDevItemsBySess[sessionID] = cur
}

func (s *Service) noteCompactionContextRestoreNeeded(sessionID string) {
	if sessionID == "" {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if len(s.streams.injectedDevItemsBySess[sessionID]) == 0 {
		return
	}
	if s.streams.awaitingContextRestore == nil {
		s.streams.awaitingContextRestore = make(map[string]bool)
	}
	s.streams.awaitingContextRestore[sessionID] = true
}

func (s *Service) takePendingContextRestoreItems(sessionID string) []json.RawMessage {
	if sessionID == "" {
		return nil
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if !s.streams.awaitingContextRestore[sessionID] {
		return nil
	}
	delete(s.streams.awaitingContextRestore, sessionID)
	src := s.streams.injectedDevItemsBySess[sessionID]
	if len(src) == 0 {
		return nil
	}
	out := make([]json.RawMessage, len(src))
	for i, raw := range src {
		out[i] = append(json.RawMessage(nil), raw...)
	}
	return out
}

func (s *Service) restoreCompactedDeveloperContext(sessionID, threadID string, items []json.RawMessage) {
	if sessionID == "" || threadID == "" || len(items) == 0 {
		return
	}
	proc, _, ok := s.currentProc()
	if !ok || proc == nil || proc.Client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := proc.Client.Thread.InjectItems(ctx, protocol.ThreadInjectItemsParams{
		ThreadID: threadID,
		Items:    items,
	}); err != nil {
		s.diagEvent("agent", "compaction.context_restore_failed", map[string]any{
			"session_id": sessionID,
			"thread_id":  threadID,
			"items":      len(items),
			"error":      redact.Line(err.Error()),
		})
	}
}

func (s *Service) noteCompactionItemStarted(sessionID string, ti *TurnItem) {
	if sessionID == "" || ti == nil || ti.Kind != "compaction" {
		return
	}
	var from int64
	s.tokens.tokenMu.Lock()
	if u, ok := s.tokens.tokenUsageBySession[sessionID]; ok {
		if u.LastInputTokens > 0 || u.LastOutputTokens > 0 {
			from = snapshotContextUsedTokens(u)
		} else if pre := s.tokens.preCompactTokensBySession[sessionID]; pre > 0 {
			from = pre
		} else {
			from = snapshotContextUsedTokens(u)
		}
	} else if pre := s.tokens.preCompactTokensBySession[sessionID]; pre > 0 {
		from = pre
	}
	if from > 0 {
		if s.tokens.preCompactTokensBySession == nil {
			s.tokens.preCompactTokensBySession = make(map[string]int64)
		}
		s.tokens.preCompactTokensBySession[sessionID] = from
	}
	s.tokens.tokenMu.Unlock()

	if from > 0 {
		ti.CompactedFromTokens = from
		if ti.ID != "" {
			s.streams.itemMetaMu.Lock()
			byItem := s.streams.itemMetaBySess[sessionID]
			if byItem == nil {
				byItem = make(map[string]trackedItemMeta)
				s.streams.itemMetaBySess[sessionID] = byItem
			}
			meta := byItem[ti.ID]
			meta.compactedFromTokens = from
			byItem[ti.ID] = meta
			s.streams.itemMetaMu.Unlock()
		}
	}
}

func (s *Service) noteCompactionItemCompleted(sessionID string, ti *TurnItem) {
	if sessionID == "" || ti == nil || ti.Kind != "compaction" {
		return
	}
	var from, cur int64
	if ti.ID != "" {
		s.streams.itemMetaMu.Lock()
		if byItem := s.streams.itemMetaBySess[sessionID]; byItem != nil {
			from = byItem[ti.ID].compactedFromTokens
		}
		s.streams.itemMetaMu.Unlock()
	}

	s.tokens.tokenMu.Lock()
	if from <= 0 {
		from = s.tokens.preCompactTokensBySession[sessionID]
	}
	if u, ok := s.tokens.tokenUsageBySession[sessionID]; ok {
		cur = snapshotContextUsedTokens(u)
		if from <= 0 {
			from = cur
		}
	}
	delete(s.tokens.preCompactTokensBySession, sessionID)
	s.tokens.tokenMu.Unlock()

	var to int64
	if cur > 0 && cur != from {
		to = cur
	}
	if from > 0 && ti.CompactedFromTokens <= 0 {
		ti.CompactedFromTokens = from
	}
	if to > 0 && ti.CompactedToTokens <= 0 {
		ti.CompactedToTokens = to
	}

	if ti.ID != "" {
		s.streams.itemMetaMu.Lock()
		byItem := s.streams.itemMetaBySess[sessionID]
		if byItem == nil {
			byItem = make(map[string]trackedItemMeta)
			s.streams.itemMetaBySess[sessionID] = byItem
		}
		meta := byItem[ti.ID]
		meta.status = "completed"
		if ti.CompactedFromTokens > 0 {
			meta.compactedFromTokens = ti.CompactedFromTokens
		}
		if ti.CompactedToTokens > 0 {
			meta.compactedToTokens = ti.CompactedToTokens
		}
		if ti.DurationMs > 0 {
			meta.durationMs = ti.DurationMs
		}
		byItem[ti.ID] = meta
		if ti.CompactedToTokens <= 0 && ti.CompactedFromTokens > 0 {
			if s.streams.pendingCompactToItemBySess == nil {
				s.streams.pendingCompactToItemBySess = make(map[string]string)
			}
			s.streams.pendingCompactToItemBySess[sessionID] = ti.ID
		} else {
			delete(s.streams.pendingCompactToItemBySess, sessionID)
		}
		s.streams.itemMetaMu.Unlock()
	}
}

func (s *Service) fillPendingCompactionToTokens(sessionID string, nextUsed int64) {
	if sessionID == "" || nextUsed <= 0 {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	itemID := s.streams.pendingCompactToItemBySess[sessionID]
	if itemID == "" {
		return
	}
	byItem := s.streams.itemMetaBySess[sessionID]
	if byItem == nil {
		delete(s.streams.pendingCompactToItemBySess, sessionID)
		return
	}
	meta, ok := byItem[itemID]
	if !ok {
		delete(s.streams.pendingCompactToItemBySess, sessionID)
		return
	}
	if meta.compactedFromTokens > 0 && nextUsed != meta.compactedFromTokens {
		meta.compactedToTokens = nextUsed
		byItem[itemID] = meta
		delete(s.streams.pendingCompactToItemBySess, sessionID)
	}
}

type rolloutCompactionRecord struct {
	id         string
	fromTokens int64
	toTokens   int64
	durationMs int64
}

func parseRolloutCompactionItemLine(line []byte) (id string, durMs int64, ok bool) {
	if !bytes.Contains(line, []byte("ContextCompaction")) && !bytes.Contains(line, []byte("contextCompaction")) {
		return "", 0, false
	}
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			Type          string `json:"type"`
			StartedAtMs   *int64 `json:"started_at_ms"`
			CompletedAtMs *int64 `json:"completed_at_ms"`
			Item          struct {
				ID            string `json:"id"`
				Type          string `json:"type"`
				StartedAtMs   *int64 `json:"startedAtMs"`
				CompletedAtMs *int64 `json:"completedAtMs"`
			} `json:"item"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return "", 0, false
	}
	if env.Type != "event_msg" || env.Payload.Type != "item_completed" {
		return "", 0, false
	}
	if env.Payload.Item.Type != "ContextCompaction" && env.Payload.Item.Type != "contextCompaction" {
		return "", 0, false
	}
	dur := durationFromMsPtrs(env.Payload.StartedAtMs, env.Payload.CompletedAtMs)
	if dur <= 0 {
		dur = durationFromMsPtrs(env.Payload.Item.StartedAtMs, env.Payload.Item.CompletedAtMs)
	}
	return env.Payload.Item.ID, dur, true
}

func isRolloutCompactedRecordLine(line []byte) bool {
	if !bytes.Contains(line, []byte(`"compacted"`)) {
		return false
	}
	// Avoid unmarshaling huge replacement_history payloads; check the outer type header.
	limit := len(line)
	if limit > 256 {
		limit = 256
	}
	head := line[:limit]
	return bytes.Contains(head, []byte(`"type":"compacted"`)) || bytes.Contains(head, []byte(`"type": "compacted"`))
}

func readRolloutCompactionRecords(rolloutPath string) []rolloutCompactionRecord {
	rolloutPath = strings.TrimSpace(rolloutPath)
	if rolloutPath == "" {
		return nil
	}
	st, err := os.Stat(rolloutPath)
	if err != nil {
		return nil
	}
	size := st.Size()
	mtime := st.ModTime().UnixNano()
	rolloutCompactionsMu.Lock()
	if hit, ok := rolloutCompactionsCache[rolloutPath]; ok && hit.size == size && hit.modTimeUnixNano == mtime {
		out := append([]rolloutCompactionRecord(nil), hit.records...)
		rolloutCompactionsMu.Unlock()
		return out
	}
	rolloutCompactionsMu.Unlock()

	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, rolloutScanChunkSize)
	var (
		records          []rolloutCompactionRecord
		waitingIdx       = -1
		lastActiveTokens int64
		pendingFrom      int64
		pendingTo        int64
		sawCompacted     bool
	)

	for {
		line, readErr := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			switch {
			case bytes.Contains(line, []byte(`"token_count"`)):
				if snap := parseRolloutTokenCountLine(line); snap != nil {
					used := snapshotContextUsedTokens(*snap)
					if waitingIdx >= 0 && used > 0 && used != records[waitingIdx].fromTokens {
						records[waitingIdx].toTokens = used
						waitingIdx = -1
					}
					if snap.LastInputTokens == 0 && snap.LastOutputTokens == 0 {
						if pendingFrom == 0 && lastActiveTokens > 0 {
							pendingFrom = lastActiveTokens
						}
						if used > 0 {
							pendingTo = used
						}
					} else if used > 0 {
						if sawCompacted && pendingTo == 0 {
							pendingTo = used
						}
						lastActiveTokens = used
					}
				}
			case isRolloutCompactedRecordLine(line):
				if pendingFrom == 0 && lastActiveTokens > 0 {
					pendingFrom = lastActiveTokens
				}
				sawCompacted = true
			default:
				if id, durMs, ok := parseRolloutCompactionItemLine(line); ok {
					from := pendingFrom
					if from == 0 {
						from = lastActiveTokens
					}
					to := pendingTo
					if to == from {
						to = 0
					}
					rec := rolloutCompactionRecord{
						id:         id,
						fromTokens: from,
						toTokens:   to,
						durationMs: durMs,
					}
					records = append(records, rec)
					if rec.toTokens == 0 {
						waitingIdx = len(records) - 1
					} else {
						waitingIdx = -1
						lastActiveTokens = rec.toTokens
					}
					pendingFrom = 0
					pendingTo = 0
					sawCompacted = false
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			break
		}
	}

	rolloutCompactionsMu.Lock()
	if len(rolloutCompactionsCache) >= 128 {
		clear(rolloutCompactionsCache)
	}
	rolloutCompactionsCache[rolloutPath] = cachedRolloutCompactions{
		size:            size,
		modTimeUnixNano: mtime,
		records:         append([]rolloutCompactionRecord(nil), records...),
	}
	rolloutCompactionsMu.Unlock()
	return records
}

func hydrateCompactionItemsFromRollout(rolloutPath string, turns []HydrateTurn) {
	if strings.TrimSpace(rolloutPath) == "" || len(turns) == 0 {
		return
	}
	needsHydrate := false
	for i := range turns {
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			if it.Kind == "compaction" && (it.CompactedFromTokens <= 0 || it.CompactedToTokens <= 0 || it.DurationMs <= 0) {
				needsHydrate = true
				break
			}
		}
		if needsHydrate {
			break
		}
	}
	if !needsHydrate {
		return
	}

	records := readRolloutCompactionRecords(rolloutPath)
	if len(records) == 0 {
		return
	}
	byID := make(map[string]rolloutCompactionRecord, len(records))
	for _, rec := range records {
		if rec.id != "" {
			byID[rec.id] = rec
		}
	}

	ord := 0
	for i := range turns {
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			if it.Kind != "compaction" {
				continue
			}
			var rec rolloutCompactionRecord
			var matched bool
			if it.ID != "" {
				rec, matched = byID[it.ID]
			}
			if !matched && ord < len(records) {
				rec = records[ord]
				matched = true
			}
			ord++
			if !matched {
				continue
			}
			if it.CompactedFromTokens <= 0 && rec.fromTokens > 0 {
				it.CompactedFromTokens = rec.fromTokens
			}
			if it.CompactedToTokens <= 0 && rec.toTokens > 0 {
				it.CompactedToTokens = rec.toTokens
			}
			if it.DurationMs <= 0 && rec.durationMs > 0 {
				it.DurationMs = rec.durationMs
			}
		}
	}
}
