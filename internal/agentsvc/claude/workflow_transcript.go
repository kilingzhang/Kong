//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
	"time"
)

const (
	workflowMemberFlushWait = 400 * time.Millisecond
	workflowMaxDrainReads   = 64
)

type claudeTranscriptProjector struct {
	seenUUIDs   map[string]bool
	items       []agentproto.TurnItem
	itemIdx     map[string]int
	openToolIDs map[string]bool
	seq         int64
	openingDone bool
	textShown   bool
	resultShown bool
	turnEnded   bool
	model       string
	effort      string
	speed       string
}

func newClaudeTranscriptProjector() *claudeTranscriptProjector {
	return &claudeTranscriptProjector{
		seenUUIDs:   make(map[string]bool),
		itemIdx:     make(map[string]int),
		openToolIDs: make(map[string]bool),
	}
}

func (p *claudeTranscriptProjector) upsertItem(item agentproto.TurnItem) {
	if idx, exists := p.itemIdx[item.ID]; exists {
		p.items[idx] = item
		return
	}
	p.itemIdx[item.ID] = len(p.items)
	p.items = append(p.items, item)
}

func (p *claudeTranscriptProjector) ensureOpeningItem(id, text, source string, startedAtMs int64) (agentproto.TurnItem, bool) {
	clean := strings.TrimSpace(text)
	if p.openingDone || clean == "" {
		return agentproto.TurnItem{}, false
	}
	p.openingDone = true
	it := agentproto.TurnItem{
		ID:            id,
		Kind:          "user",
		Source:        source,
		Text:          clean,
		Status:        "completed",
		StartedAtMs:   startedAtMs,
		CompletedAtMs: startedAtMs,
	}
	p.upsertItem(it)
	return it, true
}

func parseTranscriptTimestampMs(raw string) int64 {
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); err == nil {
		return t.UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (p *claudeTranscriptProjector) applyEntry(entry settings.TranscriptEntry, stopRequestedAtMs int64) []agentproto.TurnItem {
	if entry.IsMeta || entry.Message == nil {
		return nil
	}
	if uuid := strings.TrimSpace(entry.UUID); uuid != "" {
		if p.seenUUIDs[uuid] {
			return nil
		}
		p.seenUUIDs[uuid] = true
	}
	tsMs := parseTranscriptTimestampMs(entry.Timestamp)
	if m := strings.TrimSpace(entry.Message.Model); m != "" && !strings.EqualFold(m, "<synthetic>") && p.model == "" {
		p.model = m
	}
	if eff := strings.TrimSpace(entry.Message.Effort); eff != "" {
		p.effort = eff
	}
	if sp := strings.TrimSpace(entry.Message.Speed); sp != "" {
		p.speed = sp
	}

	trimmed := bytes.TrimSpace(entry.Message.Content)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		var txt string
		if entry.Type == "assistant" && json.Unmarshal(trimmed, &txt) == nil && strings.TrimSpace(txt) != "" {
			p.seq++
			id := agentsvc.FirstNonEmptyString(strings.TrimSpace(entry.UUID), fmt.Sprintf("sub-asst-%d", p.seq))
			it := agentproto.TurnItem{
				ID:            id,
				Kind:          "assistant",
				Text:          strings.TrimSpace(txt),
				Status:        "completed",
				StartedAtMs:   tsMs,
				CompletedAtMs: tsMs,
			}
			p.upsertItem(it)
			p.textShown = true
			p.turnEnded = true
			return []agentproto.TurnItem{it}
		}
		return nil
	}
	if trimmed[0] != '[' {
		return nil
	}
	var blocks []protocol.ContentBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil
	}

	var changed []agentproto.TurnItem
	hasToolUse := false
	for _, blk := range blocks {
		switch {
		case entry.Type == "assistant" && blk.Type == "thinking":
			if strings.TrimSpace(blk.Thinking) == "" {
				continue
			}
			p.seq++
			id := agentsvc.FirstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("%s-think-%d", agentsvc.FirstNonEmptyString(strings.TrimSpace(entry.UUID), "sub"), p.seq))
			it := agentproto.TurnItem{
				ID:            id,
				Kind:          "thought",
				ThoughtText:   blk.Thinking,
				Status:        "completed",
				StartedAtMs:   tsMs,
				CompletedAtMs: tsMs,
			}
			p.upsertItem(it)
			changed = append(changed, it)
		case entry.Type == "assistant" && blk.Type == "tool_use":
			hasToolUse = true
			it := p.buildToolStartItem(blk, tsMs)
			p.upsertItem(it)
			p.openToolIDs[it.ID] = true
			changed = append(changed, it)
		case entry.Type == "assistant" && blk.Type == "text":
			if strings.TrimSpace(blk.Text) == "" {
				continue
			}
			p.seq++
			id := agentsvc.FirstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("%s-text-%d", agentsvc.FirstNonEmptyString(strings.TrimSpace(entry.UUID), "sub"), p.seq))
			it := agentproto.TurnItem{
				ID:            id,
				Kind:          "assistant",
				Text:          blk.Text,
				Status:        "completed",
				StartedAtMs:   tsMs,
				CompletedAtMs: tsMs,
			}
			p.upsertItem(it)
			p.textShown = true
			changed = append(changed, it)
		case protocol.IsToolResultBlockType(blk.Type):
			toolID := agentsvc.FirstNonEmptyString(strings.TrimSpace(blk.ToolUseID), strings.TrimSpace(blk.ID))
			if toolID == "" {
				continue
			}
			it := p.applyToolResultBlock(toolID, blk, entry, tsMs, stopRequestedAtMs)
			p.upsertItem(it)
			delete(p.openToolIDs, toolID)
			changed = append(changed, it)
		}
	}
	if entry.Type == "assistant" {
		stopReason := strings.ToLower(strings.TrimSpace(entry.Message.StopReason))
		p.turnEnded = !hasToolUse && (stopReason == "" || stopReason == "end_turn" || stopReason == "stop_sequence")
	}
	return changed
}

func (p *claudeTranscriptProjector) buildToolStartItem(blk protocol.ContentBlock, tsMs int64) agentproto.TurnItem {
	p.seq++
	toolID := agentsvc.FirstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("sub-tool-%d", p.seq))
	kind := "mcp_tool"
	cmdStr := ""
	queryStr := ""
	toolCwd := ""
	var changes []agentproto.FileChangeMeta
	switch strings.ToLower(strings.TrimSpace(blk.Name)) {
	case "bash":
		kind = "command"
		var inObj struct {
			Command string `json:"command"`
			Cwd     string `json:"cwd"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			cmdStr = inObj.Command
			toolCwd = strings.TrimSpace(inObj.Cwd)
		}
	case "edit", "write", "multiedit", "notebookedit":
		kind = "file_change"
		changes = toAgentFileChanges(protocol.ExtractToolFileChanges(blk.Name, blk.Input))
	case "websearch", "webfetch":
		kind = "web_search"
		var inObj struct {
			Query string `json:"query"`
			URL   string `json:"url"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			queryStr = agentsvc.FirstNonEmptyString(strings.TrimSpace(inObj.Query), strings.TrimSpace(inObj.URL))
		}
	}
	return agentproto.TurnItem{
		ID:          toolID,
		Kind:        kind,
		ToolName:    blk.Name,
		Command:     cmdStr,
		Query:       queryStr,
		Cwd:         toolCwd,
		Changes:     changes,
		Status:      "running",
		StartedAtMs: tsMs,
	}
}

func (p *claudeTranscriptProjector) applyToolResultBlock(
	toolID string,
	blk protocol.ContentBlock,
	entry settings.TranscriptEntry,
	tsMs, stopRequestedAtMs int64,
) agentproto.TurnItem {
	var cur agentproto.TurnItem
	if idx, ok := p.itemIdx[toolID]; ok {
		cur = p.items[idx]
	} else {
		cur = agentproto.TurnItem{
			ID:          toolID,
			Kind:        "mcp_tool",
			StartedAtMs: tsMs,
		}
	}
	if patchDiff := protocol.ExtractStructuredPatchDiff(entry.ToolUseResult); patchDiff != "" && len(cur.Changes) > 0 {
		adds, dels := protocol.CountUnifiedDiffLines(patchDiff)
		for i := range cur.Changes {
			if cur.Changes[i].Diff == "" {
				cur.Changes[i].Diff = patchDiff
				if cur.Changes[i].Additions == 0 && adds > 0 {
					cur.Changes[i].Additions = adds
				}
				if cur.Changes[i].Deletions == 0 && dels > 0 {
					cur.Changes[i].Deletions = dels
				}
			}
		}
	}
	contentText := protocol.ExtractToolContentText(blk.Content)
	stdoutText, stderrText, explicitExit := protocol.ParseToolUseResultIO(entry.ToolUseResult)
	output := contentText
	if output == "" {
		switch {
		case stdoutText != "" && stderrText != "":
			output = stdoutText + "\n" + stderrText
		case stdoutText != "":
			output = stdoutText
		case stderrText != "":
			output = stderrText
		}
	}
	nonExecKind := strings.ToLower(protocol.ParseToolResultNonExecutionKind(entry.ToolResultMeta))
	stoppedDenial := stopRequestedAtMs > 0 && strings.TrimSpace(entry.ToolDenialKind) != "" && tsMs >= stopRequestedAtMs
	isInterrupted := stoppedDenial || nonExecKind == "user-rejected" || nonExecKind == "interrupted"
	isErr := blk.IsError || protocol.IsToolResultContentError(blk.Content)
	exitCode := explicitExit
	if cur.Kind == "command" && exitCode == nil && !isInterrupted {
		code := int32(0)
		if isErr {
			code = 1
		}
		exitCode = &code
	}
	failed := !isInterrupted && (isErr || (exitCode != nil && *exitCode != 0))
	cur.Output = output
	cur.ExitCode = exitCode
	cur.CompletedAtMs = tsMs
	if cur.StartedAtMs > 0 && tsMs > cur.StartedAtMs {
		cur.DurationMs = tsMs - cur.StartedAtMs
	}
	switch {
	case isInterrupted:
		cur.Status = "interrupted"
		cur.ExitCode = nil
	case failed:
		cur.Status = "failed"
	default:
		cur.Status = "completed"
	}
	return cur
}

func (p *claudeTranscriptProjector) settleOpenTools(completedAtMs int64, status string) []agentproto.TurnItem {
	if len(p.openToolIDs) == 0 {
		return nil
	}
	var changed []agentproto.TurnItem
	for id := range p.openToolIDs {
		idx, ok := p.itemIdx[id]
		if !ok {
			continue
		}
		it := p.items[idx]
		if it.Status == "running" {
			it.Status = status
			if completedAtMs > 0 {
				it.CompletedAtMs = completedAtMs
				if it.StartedAtMs > 0 && completedAtMs > it.StartedAtMs {
					it.DurationMs = completedAtMs - it.StartedAtMs
				}
			}
			p.items[idx] = it
			changed = append(changed, it)
		}
	}
	p.openToolIDs = make(map[string]bool)
	return changed
}

func (p *claudeTranscriptProjector) ensureFallbackResult(id, text string, atMs int64) (agentproto.TurnItem, bool) {
	clean := strings.TrimSpace(text)
	if p.textShown || p.resultShown || clean == "" {
		return agentproto.TurnItem{}, false
	}
	p.resultShown = true
	it := agentproto.TurnItem{
		ID:            id,
		Kind:          "assistant",
		Text:          clean,
		Status:        "completed",
		StartedAtMs:   atMs,
		CompletedAtMs: atMs,
	}
	p.upsertItem(it)
	return it, true
}

func (p *claudeTranscriptProjector) buildHydrateTurns(turnID, status string, startedAtMs, completedAtMs int64) []agentproto.HydrateTurn {
	var durMs int64
	if completedAtMs > 0 && startedAtMs > 0 && completedAtMs > startedAtMs {
		durMs = completedAtMs - startedAtMs
	}
	items := make([]agentproto.TurnItem, len(p.items))
	copy(items, p.items)
	return []agentproto.HydrateTurn{{
		TurnID:        turnID,
		Status:        status,
		StartedAtMs:   startedAtMs,
		CompletedAtMs: completedAtMs,
		DurationMs:    durMs,
		Items:         items,
	}}
}

func projectClaudeTranscriptFileInto(txPath string, proj *claudeTranscriptProjector) []agentproto.TurnItem {
	if proj == nil {
		return nil
	}
	entries := settings.ReadTranscriptFileEntries(txPath)
	var changed []agentproto.TurnItem
	for _, entry := range entries {
		changed = append(changed, proj.applyEntry(entry, 0)...)
	}
	return changed
}

type claudeWorkflowMemberState struct {
	status                 string
	attempt                int
	agentID                string
	childSessionID         string
	label                  string
	prompt                 string
	model                  string
	result                 string
	cursor                 settings.TranscriptCursor
	transcriptRead         bool
	finalTranscriptRead    bool
	transcriptReadAttempts int
	projector              *claudeTranscriptProjector
}
