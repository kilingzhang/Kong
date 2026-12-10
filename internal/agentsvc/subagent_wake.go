//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"math"
	"strings"
	"time"
)

const (
	subagentWakeCompletedHeaderSuffix = " completed while idle:"
	subagentWakeFailedHeaderSuffix    = " failed while idle:"
	subagentWakeCompletedFooter       = "Review this output and continue if further work is needed."
	subagentWakeFailedFooter          = "Review this failure and continue if further work is needed."
	pendingSubagentWakeTTLMs          = 5 * 60 * 1000
)

type pendingSubagentWake struct {
	id     uint64
	prompt string
	meta   agentproto.SubagentStateMeta
	atMs   int64
}

func formatSubagentIdleWakePrompt(title, outcome, preview string) string {
	cleanTitle := strings.TrimSpace(title)
	if cleanTitle == "" {
		cleanTitle = "Subagent"
	}
	body := strings.TrimSpace(preview)
	if outcome == agentproto.SubagentStatusFailed {
		if body == "" {
			body = "Failed."
		}
		return fmt.Sprintf("Subagent %s failed while idle:\n\n%s\n\n%s", cleanTitle, body, subagentWakeFailedFooter)
	}
	if body == "" {
		body = "Completed."
	}
	return fmt.Sprintf("Subagent %s completed while idle:\n\n%s\n\n%s", cleanTitle, body, subagentWakeCompletedFooter)
}

// ParseSubagentIdleWakePrompt extracts the title, outcome, and result preview from
// Kong's structured subagent idle-wake prompt envelope, returning ok=false unless both
// the opening header and closing instruction line match strictly.
func ParseSubagentIdleWakePrompt(text string) (title, outcome, preview string, ok bool) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	trimmed := strings.TrimSpace(norm)
	if !strings.HasPrefix(trimmed, "Subagent ") {
		return "", "", "", false
	}
	header, rest, hasNL := strings.Cut(trimmed, "\n")
	if !hasNL {
		return "", "", "", false
	}
	header = strings.TrimSpace(header)
	var expectedFooter string
	switch {
	case strings.HasSuffix(header, subagentWakeCompletedHeaderSuffix):
		title = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(header, "Subagent "), subagentWakeCompletedHeaderSuffix))
		outcome = agentproto.SubagentStatusCompleted
		expectedFooter = subagentWakeCompletedFooter
	case strings.HasSuffix(header, subagentWakeFailedHeaderSuffix):
		title = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(header, "Subagent "), subagentWakeFailedHeaderSuffix))
		outcome = agentproto.SubagentStatusFailed
		expectedFooter = subagentWakeFailedFooter
	default:
		return "", "", "", false
	}
	if title == "" {
		return "", "", "", false
	}
	bodyPart, hasFooter := strings.CutSuffix(strings.TrimSpace(rest), expectedFooter)
	if !hasFooter || (bodyPart != "" && !strings.HasSuffix(bodyPart, "\n")) {
		return "", "", "", false
	}
	return title, outcome, strings.TrimSpace(bodyPart), true
}

func cloneWakeSubagentMeta(meta agentproto.SubagentStateMeta) agentproto.SubagentStateMeta {
	cp := meta
	cp.Workflow = meta.Workflow.Clone()
	return cp
}

func (s *Service) registerPendingSubagentWake(parentSessionID, prompt string, meta agentproto.SubagentStateMeta) func() {
	pid := strings.TrimSpace(parentSessionID)
	if s == nil || pid == "" {
		return func() {}
	}
	nowMs := time.Now().UnixMilli()
	s.subagents.subagentMu.Lock()
	if s.subagents.pendingWakes == nil {
		s.subagents.pendingWakes = make(map[string][]pendingSubagentWake)
	}
	s.subagents.wakeSeq++
	seq := s.subagents.wakeSeq
	cutoff := nowMs - pendingSubagentWakeTTLMs
	kept := s.subagents.pendingWakes[pid][:0]
	for _, entry := range s.subagents.pendingWakes[pid] {
		if entry.atMs >= cutoff {
			kept = append(kept, entry)
		}
	}
	s.subagents.pendingWakes[pid] = append(kept, pendingSubagentWake{
		id:     seq,
		prompt: prompt,
		meta:   cloneWakeSubagentMeta(meta),
		atMs:   nowMs,
	})
	s.subagents.subagentMu.Unlock()

	return func() {
		s.subagents.subagentMu.Lock()
		defer s.subagents.subagentMu.Unlock()
		list := s.subagents.pendingWakes[pid]
		for i := range list {
			if list[i].id == seq {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(s.subagents.pendingWakes, pid)
		} else {
			s.subagents.pendingWakes[pid] = list
		}
	}
}

func (s *Service) recordSubagentWakeTurn(parentSessionID, turnID string, meta agentproto.SubagentStateMeta) {
	pid := strings.TrimSpace(parentSessionID)
	tid := strings.TrimSpace(turnID)
	if s == nil || pid == "" || tid == "" {
		return
	}
	cp := cloneWakeSubagentMeta(meta)
	s.subagents.subagentMu.Lock()
	if s.subagents.wakeAttrByTurn == nil {
		s.subagents.wakeAttrByTurn = make(map[string]agentproto.SubagentStateMeta)
	}
	s.subagents.wakeAttrByTurn[pid+"\x00"+tid] = cp
	s.subagents.subagentMu.Unlock()

	if cp.SessionID != "" {
		if _, snap, changed, err := s.store.SetSubagentWakeTurnID(cp.SessionID, tid); err == nil && changed {
			s.notifyIndexChanged(snap)
		}
	}
}

func (s *Service) cacheSubagentWakeTurnLocked(sessionID, turnID string, meta agentproto.SubagentStateMeta) {
	if sessionID == "" || turnID == "" {
		return
	}
	if s.subagents.wakeAttrByTurn == nil {
		s.subagents.wakeAttrByTurn = make(map[string]agentproto.SubagentStateMeta)
	}
	s.subagents.wakeAttrByTurn[sessionID+"\x00"+turnID] = cloneWakeSubagentMeta(meta)
}

func (s *Service) matchLegacySubagentChild(sessionID, turnID, title, preview string, startedAtMs int64) (agentproto.SubagentStateMeta, bool) {
	if s == nil || s.store == nil || sessionID == "" {
		return agentproto.SubagentStateMeta{}, false
	}
	pClean := agentproto.CleanSubagentResultPreview(preview, 200)
	var (
		bestChild  agentproto.Session
		hasBest    bool
		bestScore  int
		bestDistMs int64 = math.MaxInt64
		bestCompMs int64
	)
	for _, child := range s.store.ChildSessions(sessionID) {
		if !child.IsSubagent() {
			continue
		}
		csm := subMetaVal(child)
		cTitle := agentproto.FormatSubagentDisplayTitle(csm.AgentPath, csm.Role, child.Title, child.ActiveNativeThreadID())
		if !strings.EqualFold(strings.TrimSpace(cTitle), strings.TrimSpace(title)) {
			continue
		}
		score := 1
		if turnID != "" && csm.WakeTurnID == turnID {
			score += 1000
		}
		cClean := agentproto.CleanSubagentResultPreview(csm.Result, 200)
		if cClean != "" && pClean != "" && (strings.HasPrefix(pClean, cClean) || strings.HasPrefix(cClean, pClean)) {
			score += 100
		}
		compMs := derefInt64Ptr(csm.CompletedAt)
		if compMs <= 0 {
			compMs = child.UpdatedAt
		}
		var distMs int64 = math.MaxInt64
		if startedAtMs > 0 && compMs > 0 && compMs <= startedAtMs {
			distMs = startedAtMs - compMs
		}
		better := !hasBest ||
			score > bestScore ||
			(score == bestScore && distMs < bestDistMs) ||
			(score == bestScore && distMs == bestDistMs && compMs > bestCompMs)
		if better {
			bestChild = child
			hasBest = true
			bestScore = score
			bestDistMs = distMs
			bestCompMs = compMs
		}
	}
	if !hasBest {
		return agentproto.SubagentStateMeta{}, false
	}
	item := buildSubagentMetaAndItem(bestChild, nil, "", "")
	if len(item.Subagents) == 0 {
		return agentproto.SubagentStateMeta{}, false
	}
	return item.Subagents[0], true
}

func (s *Service) resolveSubagentWakeMeta(sessionID, turnID, text string, startedAtMs int64) (agentproto.SubagentStateMeta, string, bool) {
	if sessionID != "" && turnID != "" {
		s.subagents.subagentMu.RLock()
		meta, ok := s.subagents.wakeAttrByTurn[sessionID+"\x00"+turnID]
		s.subagents.subagentMu.RUnlock()
		if ok {
			_, _, parsedPreview, parsedOK := ParseSubagentIdleWakePrompt(text)
			if parsedOK {
				return cloneWakeSubagentMeta(meta), parsedPreview, true
			}
			return cloneWakeSubagentMeta(meta), meta.Result, true
		}
		if s.store != nil {
			for _, child := range s.store.ChildSessions(sessionID) {
				if child.IsSubagent() && subMetaVal(child).WakeTurnID == turnID {
					if built := buildSubagentMetaAndItem(child, nil, "", ""); len(built.Subagents) > 0 {
						meta = built.Subagents[0]
						s.subagents.subagentMu.Lock()
						s.cacheSubagentWakeTurnLocked(sessionID, turnID, meta)
						s.subagents.subagentMu.Unlock()
						_, _, parsedPreview, parsedOK := ParseSubagentIdleWakePrompt(text)
						if parsedOK {
							return cloneWakeSubagentMeta(meta), parsedPreview, true
						}
						return cloneWakeSubagentMeta(meta), meta.Result, true
					}
				}
			}
		}
	}

	if sessionID != "" {
		trimmedText := strings.TrimSpace(text)
		s.subagents.subagentMu.Lock()
		for _, pending := range s.subagents.pendingWakes[sessionID] {
			if strings.TrimSpace(pending.prompt) == trimmedText {
				meta := cloneWakeSubagentMeta(pending.meta)
				if turnID != "" {
					s.cacheSubagentWakeTurnLocked(sessionID, turnID, meta)
				}
				s.subagents.subagentMu.Unlock()
				_, _, parsedPreview, parsedOK := ParseSubagentIdleWakePrompt(text)
				if parsedOK {
					return meta, parsedPreview, true
				}
				return meta, meta.Result, true
			}
		}
		s.subagents.subagentMu.Unlock()
	}

	title, outcome, parsedPreview, ok := ParseSubagentIdleWakePrompt(text)
	if !ok {
		return agentproto.SubagentStateMeta{}, "", false
	}
	previewSource := agentproto.PreviewMarkdownSourceWithBudget(parsedPreview, subagentPreviewMaxRunes)
	if matchedMeta, found := s.matchLegacySubagentChild(sessionID, turnID, title, parsedPreview, startedAtMs); found {
		if matchedMeta.Status == "" {
			matchedMeta.Status = outcome
		}
		if matchedMeta.Result == "" && previewSource != "" {
			matchedMeta.Result = previewSource
		}
		if matchedMeta.Title == "" {
			matchedMeta.Title = title
		}
		return matchedMeta, parsedPreview, true
	}
	return agentproto.SubagentStateMeta{
		Title:  title,
		Status: outcome,
		Result: previewSource,
	}, parsedPreview, true
}

func (s *Service) normalizeSubagentWakeTurnItem(sessionID, turnID string, ti *agentproto.TurnItem) bool {
	if s == nil || ti == nil || ti.Kind != "user" || ti.Phase == "steer" {
		return false
	}
	sid := strings.TrimSpace(sessionID)
	tid := strings.TrimSpace(turnID)
	meta, preview, matched := s.resolveSubagentWakeMeta(sid, tid, ti.Text, ti.StartedAtMs)
	if !matched {
		return false
	}
	cleanText := agentproto.CleanSubagentResultPreview(preview, subagentPreviewMaxRunes)
	resultSource := agentproto.PreviewMarkdownSourceWithBudget(preview, subagentPreviewMaxRunes)
	status := firstNonEmptyString(meta.Status, agentproto.SubagentStatusCompleted)
	if meta.Status == "" {
		meta.Status = status
	}
	if meta.Result == "" && resultSource != "" {
		meta.Result = resultSource
	}
	ti.Kind = agentproto.TurnItemKindNotification
	ti.Source = agentproto.TurnItemSourceSubagentWake
	ti.Phase = ""
	ti.Status = status
	ti.Text = firstNonEmptyString(cleanText, meta.Result)
	ti.Subagents = []agentproto.SubagentStateMeta{cloneWakeSubagentMeta(meta)}
	ti.Attachments = nil
	ti.Media = nil
	ti.Skills = nil
	ti.Mentions = nil
	return true
}
