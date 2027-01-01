//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"os"
	"strings"
	"time"
)

// recordTokenUsageSnapshot takes the usage an engine reports for a
// conversation. replayed says the report repeats what the conversation had
// used before: an engine sends that when a conversation is taken up again.
// It sets the totals and counts as no model call.
func (s *Service) recordTokenUsageSnapshot(threadID, turnID string, snap agentproto.TokenUsageSnapshot, replayed bool) {
	sess, _, ok := s.store.FindSessionByThreadID(threadID)
	if !ok {
		if !replayed {
			s.noteLooseThreadUsage(threadID, snap)
		}
		return
	}
	if replayed {
		s.tokens.tokenMu.Lock()
		if s.tokens.tokenUsageBySession == nil {
			s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
		}
		if prev, has := s.tokens.tokenUsageBySession[sess.ID]; has {
			snap.TokensPerSecond, snap.SpeedModel = prev.TokensPerSecond, prev.SpeedModel
			if snap.ModelContextWindow == nil {
				snap.ModelContextWindow = prev.ModelContextWindow
			}
		}
		s.tokens.tokenUsageBySession[sess.ID] = snap
		s.tokens.tokenMu.Unlock()
		EmitTokenUsage(s.emitEvent, nil, TokenUsageEmitInput{SessionID: sess.ID, NativeID: threadID, Usage: cloneTokenUsage(&snap), SkipStep: true})
		return
	}
	model := resolveSpeedModel(sess.UserSelection.Model, nil)

	s.tokens.tokenMu.Lock()
	prev, hasPrev := s.tokens.tokenUsageBySession[sess.ID]
	duplicate := hasPrev && isDuplicateTokenUsageCounters(prev, snap)
	s.tokens.tokenMu.Unlock()

	var stepDur time.Duration
	if !duplicate && snap.LastOutputTokens > 0 {
		stepDur = s.consumeStepDuration(sess.ID, time.Now())
	}

	s.tokens.tokenMu.Lock()
	prev, hasPrev = s.tokens.tokenUsageBySession[sess.ID]
	nextUsed := s.notePreCompactionFromUsageLocked(sess.ID, hasPrev, prev, snap)
	if snap.ModelContextWindow == nil && hasPrev && prev.ModelContextWindow != nil && *prev.ModelContextWindow > 0 {
		w := *prev.ModelContextWindow
		snap.ModelContextWindow = &w
	}
	if !duplicate && stepDur >= minSpeedStepDuration && snap.LastOutputTokens > 0 {
		if rate, speedModel, measured := s.recordSessionOutputSpeedLocked(sess.ID, model, snap.LastOutputTokens, stepDur, false); measured {
			snap.TokensPerSecond = rate
			snap.SpeedModel = speedModel
		} else {
			snap.TokensPerSecond, snap.SpeedModel = s.retainSessionSpeedLocked(sess.ID, model, prev, hasPrev)
		}
	} else {
		snap.TokensPerSecond, snap.SpeedModel = s.retainSessionSpeedLocked(sess.ID, model, prev, hasPrev)
	}
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]agentproto.TokenUsageSnapshot)
	}
	s.tokens.tokenUsageBySession[sess.ID] = snap
	s.tokens.tokenMu.Unlock()
	s.fillPendingCompactionToTokens(sess.ID, nextUsed)

	evSnap := cloneTokenUsage(&snap)
	stepTurnID := firstNonEmptyString(strings.TrimSpace(turnID), s.activeTurn(sess.ID))
	EmitTokenUsage(s.emitEvent, func(st StepEvent) {
		st.TurnID = stepTurnID
		s.observeStep(context.Background(), sess.ID, st)
	}, TokenUsageEmitInput{
		SessionID: sess.ID,
		NativeID:  threadID,
		TurnID:    strings.TrimSpace(turnID),
		Usage:     evSnap,
		TurnTotal: snap.LastTurnTotalTokens,
	})
}

const (
	rolloutScanChunkSize = 64 * 1024
	rolloutMaxScanBytes  = 4 * 1024 * 1024
)

type rolloutTokenBreakdown struct {
	InputTokens           int64 `json:"input_tokens"`
	CachedInputTokens     int64 `json:"cached_input_tokens"`
	OutputTokens          int64 `json:"output_tokens"`
	ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
	TotalTokens           int64 `json:"total_tokens"`
}

func parseRolloutTokenCountLine(line []byte) *agentproto.TokenUsageSnapshot {
	if len(line) == 0 || !bytes.Contains(line, []byte(`"token_count"`)) {
		return nil
	}
	var env struct {
		Type    string `json:"type"`
		Payload struct {
			Type string `json:"type"`
			Info *struct {
				Total              rolloutTokenBreakdown `json:"total_token_usage"`
				Last               rolloutTokenBreakdown `json:"last_token_usage"`
				ModelContextWindow *int64                `json:"model_context_window"`
			} `json:"info"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &env); err != nil {
		return nil
	}
	if env.Type != "event_msg" || env.Payload.Type != "token_count" || env.Payload.Info == nil {
		return nil
	}
	info := env.Payload.Info
	snap := agentproto.TokenUsageSnapshot{
		TotalTokens:               info.Total.TotalTokens,
		InputTokens:               info.Total.InputTokens,
		CachedInputTokens:         info.Total.CachedInputTokens,
		OutputTokens:              info.Total.OutputTokens,
		ReasoningOutputTokens:     info.Total.ReasoningOutputTokens,
		LastTurnTotalTokens:       info.Last.TotalTokens,
		LastInputTokens:           info.Last.InputTokens,
		LastCachedInputTokens:     info.Last.CachedInputTokens,
		LastOutputTokens:          info.Last.OutputTokens,
		LastReasoningOutputTokens: info.Last.ReasoningOutputTokens,
	}
	if info.ModelContextWindow != nil && *info.ModelContextWindow > 0 {
		v := *info.ModelContextWindow
		snap.ModelContextWindow = &v
	}
	return &snap
}

// readRolloutLatestTokenUsage recovers the newest token counters recorded in a
// rollout file. The rollout carries no per-token stream timestamps, so output
// rate cannot be reconstructed from it; callers leave TokensPerSecond unset
// rather than dividing output by turn wall time, which includes input prefill.
func readRolloutLatestTokenUsage(rolloutPath string) *agentproto.TokenUsageSnapshot {
	rolloutPath = strings.TrimSpace(rolloutPath)
	if rolloutPath == "" {
		return nil
	}
	f, err := os.Open(rolloutPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.Size() <= 0 {
		return nil
	}

	var (
		offset        = st.Size()
		scanned       int64
		carry         []byte
		lookbackLimit = int64(rolloutMaxScanBytes)
	)
	for offset > 0 && scanned < lookbackLimit {
		readSize := int64(rolloutScanChunkSize)
		if readSize > offset {
			readSize = offset
		}
		if remaining := lookbackLimit - scanned; readSize > remaining {
			readSize = remaining
		}
		start := offset - readSize
		buf := make([]byte, readSize)
		n, err := f.ReadAt(buf, start)
		if n <= 0 {
			break
		}
		buf = buf[:n]
		if len(carry) > 0 {
			buf = append(buf, carry...)
		}

		scanStart := 0
		var nextCarry []byte
		if start > 0 {
			if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
				nextCarry = append([]byte(nil), buf[:nl]...)
				scanStart = nl + 1
			} else {
				carry = buf
				offset = start
				scanned += int64(n)
				continue
			}
		}

		end := len(buf)
		for end > scanStart {
			nl := bytes.LastIndexByte(buf[:end], '\n')
			var line []byte
			if nl >= scanStart {
				line = buf[nl+1 : end]
				end = nl
			} else {
				line = buf[scanStart:end]
				end = scanStart
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			if snap := parseRolloutTokenCountLine(line); snap != nil {
				return snap
			}
		}

		carry = nextCarry
		offset = start
		scanned += int64(n)
		if err != nil && err != io.EOF {
			break
		}
	}
	return nil
}

func (s *Service) hydrateTokenUsageFromRollout(sessionID, rolloutPath string) {
	if sessionID == "" || strings.TrimSpace(rolloutPath) == "" || s.tokenUsageForSession(sessionID) != nil {
		return
	}
	snap := readRolloutLatestTokenUsage(rolloutPath)
	if snap == nil {
		return
	}
	s.tokens.tokenMu.Lock()
	if _, exists := s.tokens.tokenUsageBySession[sessionID]; !exists {
		s.tokens.tokenUsageBySession[sessionID] = *snap
	}
	s.tokens.tokenMu.Unlock()
}

func (s *Service) tokenUsageForSession(sessionID string) *agentproto.TokenUsageSnapshot {
	if sessionID == "" {
		return nil
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	u, ok := s.tokens.tokenUsageBySession[sessionID]
	if !ok {
		return nil
	}
	return cloneTokenUsage(&u)
}

func (s *Service) recordItemApproval(sessionID, itemID, outcome, attribution string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	byItem := s.streams.itemMetaBySess[sessionID]
	if byItem == nil {
		byItem = make(map[string]trackedItemMeta)
		s.streams.itemMetaBySess[sessionID] = byItem
	}
	meta := byItem[itemID]
	meta.approvalOutcome = outcome
	meta.handlerAttribution = attribution
	byItem[itemID] = meta
}

func (s *Service) recordSteeredTurnItem(sessionID string, marker steeredTurnMarker) {
	if sessionID == "" {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if marker.clientID != "" {
		byItem := s.streams.itemMetaBySess[sessionID]
		if byItem == nil {
			byItem = make(map[string]trackedItemMeta)
			s.streams.itemMetaBySess[sessionID] = byItem
		}
		byItem[marker.clientID] = trackedItemMeta{
			phase:       "steer",
			attachments: append([]string(nil), marker.attachments...),
			media:       append([]agentproto.MediaInput(nil), marker.media...),
			skills:      append([]agentproto.SkillInput(nil), marker.skills...),
			mentions:    append([]agentproto.MentionInput(nil), marker.mentions...),
		}
	}
	s.streams.steeredMarkers[sessionID] = append(s.streams.steeredMarkers[sessionID], marker)
}

func (s *Service) removeSteeredTurnItem(sessionID, clientID string) {
	if sessionID == "" || clientID == "" {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	if byItem := s.streams.itemMetaBySess[sessionID]; byItem != nil {
		delete(byItem, clientID)
	}
	markers := s.streams.steeredMarkers[sessionID]
	if len(markers) == 0 {
		return
	}
	kept := markers[:0]
	for _, m := range markers {
		if m.clientID == clientID {
			continue
		}
		kept = append(kept, m)
	}
	s.streams.steeredMarkers[sessionID] = kept
}

func (s *Service) updateSteeredTurnItemTurnID(sessionID, clientID, turnID string) {
	if sessionID == "" || clientID == "" || turnID == "" {
		return
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	markers := s.streams.steeredMarkers[sessionID]
	for i := range markers {
		if markers[i].clientID == clientID {
			markers[i].turnID = turnID
		}
	}
}

func mediaMatchesRef(a, b agentproto.MediaInput) bool {
	if a.Path != "" && b.Path != "" && a.Path == b.Path {
		return true
	}
	if a.Kind != b.Kind {
		return false
	}
	if a.URL != "" && b.URL != "" && a.URL == b.URL {
		return true
	}
	if a.FileID != "" && b.FileID != "" && a.FileID == b.FileID {
		return true
	}
	return false
}

func mediaSliceHasOverlap(a, b []agentproto.MediaInput) bool {
	for _, x := range a {
		for _, y := range b {
			if mediaMatchesRef(x, y) {
				return true
			}
		}
	}
	return false
}

func mergeTrackedMedia(dst, tracked []agentproto.MediaInput) []agentproto.MediaInput {
	if len(tracked) == 0 {
		return dst
	}
	if len(dst) == 0 {
		return append([]agentproto.MediaInput(nil), tracked...)
	}
	out := make([]agentproto.MediaInput, len(dst))
	copy(out, dst)
	for i := range out {
		for _, t := range tracked {
			if !mediaMatchesRef(out[i], t) {
				continue
			}
			if out[i].Name == "" && t.Name != "" {
				out[i].Name = t.Name
			}
			if out[i].Detail == "" && t.Detail != "" {
				out[i].Detail = t.Detail
			}
			if out[i].DurationMs == 0 && t.DurationMs > 0 {
				out[i].DurationMs = t.DurationMs
			}
			if out[i].MimeType == "" && t.MimeType != "" {
				out[i].MimeType = t.MimeType
			}
			break
		}
	}
	return out
}

func (s *Service) applyTrackedItemMeta(sessionID, turnID, clientID string, ti *agentproto.TurnItem) {
	if sessionID == "" || ti == nil {
		return
	}
	showRemoteControlPicture(ti)
	if ti.Kind == "user" {
		if normalizeWorktreeHandoffTurnItem(ti) || normalizeSystemEventTurnItem(ti) {
			return
		}
		if ti.Phase != "steer" && s.normalizeSubagentWakeTurnItem(sessionID, turnID, ti) {
			return
		}
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	byItem := s.streams.itemMetaBySess[sessionID]
	if byItem != nil {
		for _, key := range []string{ti.ID, clientID} {
			if key == "" {
				continue
			}
			if meta, ok := byItem[key]; ok {
				if meta.status != "" {
					ti.Status = meta.status
				}
				if meta.phase != "" && ti.Phase == "" {
					ti.Phase = meta.phase
				}
				if len(meta.attachments) > 0 && len(ti.Attachments) == 0 {
					ti.Attachments = append([]string(nil), meta.attachments...)
				}
				if len(meta.media) > 0 {
					ti.Media = mergeTrackedMedia(ti.Media, meta.media)
				}
				if len(meta.skills) > 0 && len(ti.Skills) == 0 {
					ti.Skills = append([]agentproto.SkillInput(nil), meta.skills...)
				}
				if len(meta.mentions) > 0 && len(ti.Mentions) == 0 {
					ti.Mentions = append([]agentproto.MentionInput(nil), meta.mentions...)
				}
				if meta.approvalOutcome != "" {
					ti.ApprovalOutcome = meta.approvalOutcome
				}
				if meta.handlerAttribution != "" {
					ti.HandlerAttribution = meta.handlerAttribution
				}
				if meta.compactedFromTokens > 0 && ti.CompactedFromTokens <= 0 {
					ti.CompactedFromTokens = meta.compactedFromTokens
				}
				if meta.compactedToTokens > 0 && ti.CompactedToTokens <= 0 {
					ti.CompactedToTokens = meta.compactedToTokens
				}
				if meta.durationMs > 0 && ti.DurationMs <= 0 {
					ti.DurationMs = meta.durationMs
				}
			}
		}
	}
	if ti.Kind == "user" && ti.Phase == "" {
		trimmed := strings.TrimSpace(ti.Text)
		for _, m := range s.streams.steeredMarkers[sessionID] {
			promptMatch := trimmed != "" && strings.TrimSpace(m.prompt) == trimmed
			mediaOnlyMatch := trimmed == "" && strings.TrimSpace(m.prompt) == "" && len(m.media) > 0 && len(ti.Media) > 0 && mediaSliceHasOverlap(m.media, ti.Media)
			if (clientID != "" && m.clientID == clientID) ||
				(turnID != "" && m.turnID == turnID && (promptMatch || mediaOnlyMatch)) {
				ti.Phase = "steer"
				if len(m.attachments) > 0 && len(ti.Attachments) == 0 {
					ti.Attachments = append([]string(nil), m.attachments...)
				}
				if len(m.media) > 0 {
					ti.Media = mergeTrackedMedia(ti.Media, m.media)
				}
				if len(m.skills) > 0 && len(ti.Skills) == 0 {
					ti.Skills = append([]agentproto.SkillInput(nil), m.skills...)
				}
				if len(m.mentions) > 0 && len(ti.Mentions) == 0 {
					ti.Mentions = append([]agentproto.MentionInput(nil), m.mentions...)
				}
				break
			}
		}
	}
}

func (s *Service) clearSessionRuntimeMeta(sessionID string) {
	if sessionID == "" {
		return
	}
	s.clearSubagentRuntimeForSession(sessionID)
	s.elsewhere.mountPaths.forget(sessionID)
	s.tokens.tokenMu.Lock()
	delete(s.tokens.tokenUsageBySession, sessionID)
	delete(s.tokens.preCompactTokensBySession, sessionID)
	s.tokens.tokenMu.Unlock()

	s.streams.itemMetaMu.Lock()
	delete(s.streams.itemMetaBySess, sessionID)
	delete(s.streams.pendingCompactToItemBySess, sessionID)
	delete(s.streams.injectedDevItemsBySess, sessionID)
	delete(s.streams.awaitingContextRestore, sessionID)
	delete(s.streams.steeredMarkers, sessionID)
	delete(s.streams.answeredInputsBySess, sessionID)
	s.streams.itemMetaMu.Unlock()
}

func (s *Service) isSteeredClientID(sessionID, clientID string) bool {
	if sessionID == "" || clientID == "" {
		return false
	}
	s.streams.itemMetaMu.Lock()
	defer s.streams.itemMetaMu.Unlock()
	for _, m := range s.streams.steeredMarkers[sessionID] {
		if m.clientID == clientID {
			return true
		}
	}
	return false
}

func (s *Service) overlayHydratedTurnMetaByClientID(sessionID string, clientIDByItemID map[string]string, turns []agentproto.HydrateTurn) {
	if sessionID == "" || len(turns) == 0 {
		return
	}
	for i := range turns {
		turnID := turns[i].TurnID
		for j := range turns[i].Items {
			item := &turns[i].Items[j]
			s.applyTrackedItemMeta(sessionID, turnID, clientIDByItemID[item.ID], item)
			if item.Kind == "compaction" && s.isCompactionItemRunning(sessionID, turnID, item.ID) {
				item.Status = "running"
			}
		}
	}
}
