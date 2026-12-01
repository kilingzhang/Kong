//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

package acp

import (
	"kong/internal/agentproto"
	"path/filepath"
	"strings"

	"github.com/kilingzhang/acp-sdk-go/protocol"
	"kong/internal/agentsvc"
)

func normalizeACPPromptUsage(u *protocol.PromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	return protocol.NormalizePromptUsage(u)
}

func (s *Session) recordPromptUsage(nativeID, turnID string, u *protocol.PromptUsage) {
	inTok, cachedTok, outTok, reasonTok, turnTotal := normalizeACPPromptUsage(u)
	if turnTotal <= 0 {
		return
	}
	s.mu.Lock()
	s.cumUsage.InputTokens += inTok
	s.cumUsage.CachedInputTokens += cachedTok
	s.cumUsage.OutputTokens += outTok
	s.cumUsage.ReasoningOutputTokens += reasonTok
	s.cumUsage.TotalTokens += turnTotal
	cum := s.cumUsage
	lastUsed := s.lastUsedTokens
	var ctxWin *int64
	if s.lastContextWindow > 0 {
		w := s.lastContextWindow
		ctxWin = &w
	}
	s.mu.Unlock()

	snap := &agentproto.TokenUsageSnapshot{
		TotalTokens:           cum.TotalTokens,
		InputTokens:           cum.InputTokens,
		CachedInputTokens:     cum.CachedInputTokens,
		OutputTokens:          cum.OutputTokens,
		ReasoningOutputTokens: cum.ReasoningOutputTokens,
		ModelContextWindow:    ctxWin,
	}
	tol := max(int64(128), lastUsed/20)
	if lastUsed <= 0 || turnTotal <= lastUsed+tol {
		snap.LastTurnTotalTokens = turnTotal
		snap.LastInputTokens = inTok
		snap.LastCachedInputTokens = cachedTok
		snap.LastOutputTokens = outTok
		snap.LastReasoningOutputTokens = reasonTok
	} else {
		snap.LastTurnTotalTokens = lastUsed
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:       "token_usage_updated",
		SessionID:  s.sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		TokenUsage: snap,
	})
	s.emitStep(agentsvc.StepEvent{
		TurnID:      turnID,
		Kind:        agentsvc.StepKindTokenUsage,
		TokensDelta: turnTotal,
		TotalTokens: cum.TotalTokens,
	})
}

func (s *Session) streamTextChunk(nativeID, turnID, itemKind, deltaType, delta string) {
	s.mu.Lock()
	preClose, _, started, curID := s.stream.BeginOrAppend(&s.itemSeq, s.sessionID, nativeID, turnID, itemKind, delta)
	s.mu.Unlock()

	agentsvc.EmitTextChunkEvents(s.emitEvent, agentsvc.TextChunkEventInput{
		SessionID: s.sessionID,
		NativeID:  nativeID,
		TurnID:    turnID,
		ItemKind:  itemKind,
		DeltaType: deltaType,
		Delta:     delta,
		CurID:     curID,
		PreClose:  preClose,
		Started:   started,
	})
}

func (s *Session) flushOpenStreamItem(nativeID, turnID string) {
	s.flushOpenStreamItemWithStatus(nativeID, turnID, "completed")
}

func (s *Session) flushOpenStreamItemWithStatus(nativeID, turnID, finalStatus string) {
	s.mu.Lock()
	ev, ok := s.closeOpenStreamLocked(nativeID, turnID, finalStatus)
	s.mu.Unlock()
	if ok {
		s.emitEvent(ev)
	}
}

func (s *Session) closeOpenStreamLocked(nativeID, turnID, finalStatus string) (agentproto.SessionEvent, bool) {
	ev, _, ok := s.stream.Close(s.sessionID, nativeID, turnID, finalStatus)
	return ev, ok
}

func (s *Session) hasOpenAssistantCodeBlockLocked() bool {
	return s.stream.Kind == "assistant" && acpTextEndsInsideCode(s.stream.Text)
}

// acpTextEndsInsideCode reports whether streaming ACP assistant text currently ends
// inside an unclosed fenced code block or inline backtick span (#44638).
func acpTextEndsInsideCode(text string) bool {
	if text == "" {
		return false
	}
	var fenceChar byte
	fenceLen := 0
	inlineTicks := 0

	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if fenceChar != 0 {
			if closeChar, closeLen, isClose := parseMarkdownFenceClose(line); isClose && closeChar == fenceChar && closeLen >= fenceLen {
				fenceChar = 0
				fenceLen = 0
				inlineTicks = 0
			}
			continue
		}
		if openChar, openLen, isOpen := parseMarkdownFenceOpen(line); isOpen {
			fenceChar = openChar
			fenceLen = openLen
			inlineTicks = 0
			continue
		}
		if strings.TrimSpace(line) == "" {
			inlineTicks = 0
			continue
		}
		for i := 0; i < len(line); {
			ch := line[i]
			if inlineTicks == 0 && ch == '\\' {
				i += 2
				continue
			}
			if ch != '`' {
				i++
				continue
			}
			end := i + 1
			for end < len(line) && line[end] == '`' {
				end++
			}
			runLen := end - i
			if inlineTicks == 0 {
				inlineTicks = runLen
			} else if runLen == inlineTicks {
				inlineTicks = 0
			}
			i = end
		}
	}
	return fenceChar != 0 || inlineTicks > 0
}

func parseMarkdownFenceOpen(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	n := i - start
	if n < 3 {
		return 0, 0, false
	}
	info := line[i:]
	if ch == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, false
	}
	return ch, n, true
}

func parseMarkdownFenceClose(line string) (byte, int, bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	n := i - start
	if n < 3 {
		return 0, 0, false
	}
	if strings.Trim(line[i:], " \t") != "" {
		return 0, 0, false
	}
	return ch, n, true
}

func (s *Session) emitEvent(ev agentproto.SessionEvent) {
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Session) emitStep(step agentsvc.StepEvent) {
	if s.onStep != nil {
		s.onStep(step)
	}
}

type acpPromptCaps = protocol.PromptCapabilities

func buildACPPromptBlocks(req agentsvc.ProviderTurnRequest, devInstr string, caps acpPromptCaps) []map[string]any {
	media := make([]protocol.MediaAttachment, len(req.Media))
	for i, m := range req.Media {
		media[i] = protocol.MediaAttachment{
			Kind:     m.Kind,
			Path:     m.Path,
			URL:      m.URL,
			Name:     m.Name,
			MimeType: m.MimeType,
		}
	}
	mentions := make([]protocol.ResourceMention, 0, len(req.Mentions))
	for _, m := range req.Mentions {
		if strings.TrimSpace(m.Path) != "" {
			mentions = append(mentions, protocol.ResourceMention{
				Name: m.Name,
				Path: m.Path,
			})
		}
	}
	handoffText := ""
	if req.Handoff != nil {
		handoffText = agentsvc.FormatHandoffContext(*req.Handoff)
	}
	attachments := make([]string, 0, len(req.Attachments))
	for _, a := range req.Attachments {
		if p := strings.TrimSpace(a); p != "" {
			attachments = append(attachments, filepath.Clean(p))
		}
	}
	return protocol.BuildPromptBlocks(protocol.PromptBuildInput{
		Prompt:                req.Prompt,
		DeveloperInstructions: devInstr,
		HandoffText:           handoffText,
		AppendContext:         req.AppendContext,
		Media:                 media,
		Attachments:           attachments,
		Mentions:              mentions,
		Capabilities:          caps,
	})
}

func extractModelsFromSessionResult(res protocol.SessionResult) []agentproto.ModelOption {
	extracted := protocol.ExtractModels(res)
	if len(extracted) == 0 {
		return nil
	}
	out := make([]agentproto.ModelOption, len(extracted))
	for i, m := range extracted {
		out[i] = agentproto.ModelOption{
			ID:          m.ID,
			Model:       m.ID,
			DisplayName: m.DisplayName,
			IsDefault:   m.IsDefault,
		}
	}
	return out
}
