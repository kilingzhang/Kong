//go:build !ios && !android

package codex

import (
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

const (
	maxHydrateItemTextBytes = 512 * 1024
	maxItemOutputBytes      = 256 * 1024
)

func convertTurns(turns []protocol.Turn) []agentproto.HydrateTurn {
	return convertTurnsWithLimits(turns, maxHydrateItemTextBytes, maxItemOutputBytes)
}

func convertProtocolTurns(threadID string, turns []protocol.Turn, onItem func(string, protocol.ThreadItem)) []agentproto.HydrateTurn {
	if onItem != nil {
		for _, t := range turns {
			for _, rw := range t.Items {
				if rw.Value != nil {
					onItem(threadID, rw.Value)
				}
			}
		}
	}
	return convertTurns(turns)
}

func convertTurnsWithLimits(turns []protocol.Turn, textCap, outputCap int) []agentproto.HydrateTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]agentproto.HydrateTurn, 0, len(turns))
	for _, t := range turns {
		ht := agentproto.HydrateTurn{
			TurnID: t.ID,
			Status: string(t.Status),
		}
		if t.StartedAt != nil && *t.StartedAt > 0 {
			ht.StartedAtMs = *t.StartedAt * 1000
		}
		if t.CompletedAt != nil && *t.CompletedAt > 0 {
			ht.CompletedAtMs = *t.CompletedAt * 1000
		}
		if t.DurationMs != nil && *t.DurationMs > 0 {
			ht.DurationMs = *t.DurationMs
		} else if t.StartedAt != nil && t.CompletedAt != nil && *t.CompletedAt > *t.StartedAt {
			ht.DurationMs = (*t.CompletedAt - *t.StartedAt) * 1000
		}
		if ht.CompletedAtMs == 0 && ht.StartedAtMs > 0 && ht.DurationMs > 0 {
			ht.CompletedAtMs = ht.StartedAtMs + ht.DurationMs
		}
		if t.Error != nil {
			ht.ErrorMessage = t.Error.Message
		}
		inProgress := t.Status == protocol.TurnStatusInProgress
		lastItemIdx := len(t.Items) - 1
		userCount := 0
		for rawIdx, wrapped := range t.Items {
			ti, ok := convertThreadItemWithLimits(wrapped.Value, textCap, outputCap)
			if !ok {
				continue
			}
			if ti.Kind == "user" {
				userCount++
				if userCount > 1 && ti.Phase == "" {
					ti.Phase = "steer"
				}
			} else if inProgress && ti.Status == "completed" && !threadItemHasCompletedTimestamp(wrapped.Value) &&
				(rawIdx == lastItemIdx || threadItemHasUnfinishedStart(wrapped.Value)) {
				ti.Status = "running"
			} else if (t.Status == protocol.TurnStatusFailed || t.Status == protocol.TurnStatusInterrupted) &&
				ti.Status == "completed" && threadItemHasUnfinishedStart(wrapped.Value) {
				ti.Status = compactionTerminalStatusFromTurn(t.Status)
			}
			ht.Items = append(ht.Items, ti)
		}
		out = append(out, ht)
	}
	return out
}

func compactionTerminalStatusFromTurn(st protocol.TurnStatus) string {
	switch st {
	case protocol.TurnStatusInterrupted:
		return "interrupted"
	case protocol.TurnStatusFailed:
		return "failed"
	default:
		return "failed"
	}
}

func threadItemHasCompletedTimestamp(raw protocol.ThreadItem) bool {
	switch it := raw.(type) {
	case *protocol.ReasoningThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.AgentMessageThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.PlanThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.WebSearchThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.ImageViewThreadItem:
		return it != nil && it.CompletedAtMs != nil
	case *protocol.ContextCompactionThreadItem:
		return it != nil && it.CompletedAtMs != nil
	default:
		return true
	}
}

func threadItemHasUnfinishedStart(raw protocol.ThreadItem) bool {
	switch it := raw.(type) {
	case *protocol.ReasoningThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.AgentMessageThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.PlanThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.WebSearchThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.ImageViewThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	case *protocol.ContextCompactionThreadItem:
		return it != nil && it.StartedAtMs != nil && it.CompletedAtMs == nil
	default:
		return false
	}
}

func convertThreadItem(raw protocol.ThreadItem) (agentproto.TurnItem, bool) {
	return convertThreadItemWithLimits(raw, maxHydrateItemTextBytes, maxItemOutputBytes)
}

func convertThreadItemWithLimits(raw protocol.ThreadItem, textCap, outputCap int) (agentproto.TurnItem, bool) {
	switch raw.(type) {
	case *protocol.UserMessageThreadItem, *protocol.ReasoningThreadItem, *protocol.AgentMessageThreadItem, *protocol.PlanThreadItem:
		return convertCodexTextualThreadItem(raw, textCap)
	case *protocol.CommandExecutionThreadItem, *protocol.FileChangeThreadItem:
		return convertCodexExecOrPatchThreadItem(raw, outputCap)
	case *protocol.McpToolCallThreadItem, *protocol.DynamicToolCallThreadItem, *protocol.WebSearchThreadItem, *protocol.ImageViewThreadItem:
		return convertCodexToolThreadItem(raw, outputCap)
	default:
		return convertCodexCollabOrMetaThreadItem(raw, outputCap)
	}
}

func convertCodexTextualThreadItem(raw protocol.ThreadItem, textCap int) (agentproto.TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.UserMessageThreadItem:
		media, attachments, skills := userInputsMediaAndSkills(it.Content)
		rawText := joinUserInputs(it.Content)
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "user",
			Text:            agentsvc.TruncateUTF8Bytes(rawText, textCap),
			Attachments:     attachments,
			Media:           media,
			Skills:          skills,
			Mentions:        extractUserInputMentions(it.Content),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(rawText) > textCap,
		}, true
	case *protocol.ReasoningThreadItem:
		rawSum := joinNonEmpty(it.Summary, "\n\n")
		rawTxt := joinNonEmpty(it.Content, "\n")
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "thought",
			ThoughtSummary:  agentsvc.TruncateUTF8Bytes(rawSum, textCap),
			ThoughtText:     agentsvc.TruncateUTF8Bytes(rawTxt, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && (len(rawSum) > textCap || len(rawTxt) > textCap),
			HasDetail:       strings.TrimSpace(rawSum) != "" || strings.TrimSpace(rawTxt) != "",
		}, true
	case *protocol.AgentMessageThreadItem:
		if source, restricted := restrictedAnswerSource(it.Moderation); restricted {
			return restrictedAnswerTurnItem(it, source), true
		}
		phase := ""
		if it.Phase != nil {
			phase = string(*it.Phase)
		}
		delivery := ""
		if it.Delivery != nil {
			delivery = string(*it.Delivery)
		}
		kind := "assistant"
		if phase == string(protocol.MessagePhaseCommentary) {
			kind = "commentary"
		}
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            kind,
			Phase:           phase,
			Delivery:        delivery,
			Source:          presentedAnswerSource(it.Moderation),
			Text:            agentsvc.TruncateUTF8Bytes(it.Text, textCap),
			Citations:       convertMemoryCitation(it.MemoryCitation),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
		}, true
	case *protocol.PlanThreadItem:
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "plan",
			Source:          "proposed",
			Text:            agentsvc.TruncateUTF8Bytes(it.Text, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
			HasDetail:       strings.TrimSpace(it.Text) != "",
		}, true
	}
	return agentproto.TurnItem{}, false
}

// restrictedAnswerTurnItem replaces a restricted answer with a notification that keeps only
// its identity and timing, so neither live events nor history hydration carry the answer text.
func restrictedAnswerTurnItem(it *protocol.AgentMessageThreadItem, source string) agentproto.TurnItem {
	return agentproto.TurnItem{
		ID:            it.ID,
		Kind:          agentproto.TurnItemKindNotification,
		Source:        source,
		StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
		CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
		DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
		Status:        "completed",
	}
}

func convertCodexExecOrPatchThreadItem(raw protocol.ThreadItem, outputCap int) (agentproto.TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.CommandExecutionThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		var exitCode *int32
		if it.ExitCode != nil {
			v := *it.ExitCode
			exitCode = &v
		}
		output := ""
		rawOut := ""
		if it.AggregatedOutput != nil {
			rawOut = *it.AggregatedOutput
			output = agentsvc.TruncateHeadTailUTF8Bytes(rawOut, outputCap)
		}
		source := ""
		if it.Source != nil {
			source = string(*it.Source)
		}
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "command",
			Source:          source,
			ProcessID:       strings.TrimSpace(derefStr(it.ProcessId)),
			Command:         agentproto.UnwrapShellCommand(it.Command),
			Cwd:             it.Cwd,
			Output:          output,
			ExitCode:        exitCode,
			Actions:         convertCommandActions(it.CommandActions),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapCommandStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(rawOut) != "",
		}, true
	case *protocol.FileChangeThreadItem:
		changes, diffTrunc := convertFileChangesWithLimit(it.Changes, outputCap)
		hasDiff := len(changes) > 1
		if !hasDiff {
			for _, ch := range changes {
				if strings.TrimSpace(ch.Diff) != "" {
					hasDiff = true
					break
				}
			}
		}
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "file_change",
			Changes:         changes,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          mapPatchStatus(it.Status),
			DetailTruncated: diffTrunc,
			HasDetail:       hasDiff,
		}, true
	}
	return agentproto.TurnItem{}, false
}

func convertCodexToolThreadItem(raw protocol.ThreadItem, outputCap int) (agentproto.TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.McpToolCallThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		text, rawText := "", ""
		if it.Error != nil && it.Error.Message != "" {
			rawText = it.Error.Message
			text = rawText
		} else if it.Result != nil {
			rawText = summarizeMcpResult(it.Result)
			text = agentsvc.TruncateHeadTailUTF8Bytes(rawText, outputCap)
		}
		query := formatToolArgumentsJSON(it.Arguments)
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			ToolServer:      it.Server,
			ToolName:        it.Tool,
			McpApp:          codexMcpAppMeta(it),
			Query:           query,
			Text:            text,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapMcpStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawText) > outputCap,
			HasDetail:       strings.TrimSpace(query) != "" || strings.TrimSpace(rawText) != "",
		}, true
	case *protocol.DynamicToolCallThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		ns := ""
		if it.Namespace != nil {
			ns = *it.Namespace
		}
		rawText := summarizeDynamicToolContent(it.ContentItems)
		query := formatToolArgumentsJSON(it.Arguments)
		media := extractDynamicToolMedia(it.ContentItems)
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			Source:          "dynamic",
			ToolServer:      ns,
			ToolName:        it.Tool,
			Query:           query,
			Text:            agentsvc.TruncateHeadTailUTF8Bytes(rawText, outputCap),
			Media:           media,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durMs,
			Status:          mapDynamicToolStatus(it.Status, it.Success),
			DetailTruncated: outputCap > 0 && len(rawText) > outputCap,
			HasDetail:       strings.TrimSpace(query) != "" || strings.TrimSpace(rawText) != "" || len(media) > 0,
		}, true
	case *protocol.WebSearchThreadItem:
		query := strings.TrimSpace(it.Query)
		if query == "" && it.Action != nil {
			query = extractWebSearchActionQuery(it.Action.Value)
		}
		rawOut := formatWebSearchDetails(it, query)
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "web_search",
			Source:          webSearchActionKind(it.Action),
			Query:           query,
			Output:          agentsvc.TruncateHeadTailUTF8Bytes(rawOut, outputCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(rawOut) != "",
		}, true
	case *protocol.ImageViewThreadItem:
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "image_view",
			Query:         it.Path,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
			HasDetail:     strings.TrimSpace(it.Path) != "",
		}, true
	}
	return agentproto.TurnItem{}, false
}

func convertCodexCollabOrMetaThreadItem(raw protocol.ThreadItem, outputCap int) (agentproto.TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.CollabAgentToolCallThreadItem:
		prompt := strings.TrimSpace(derefStr(it.Prompt))
		modelName := strings.TrimSpace(derefStr(it.Model))
		rawOut := formatCollabAgentStates(it.AgentsStates)
		subs := extractSubagentStates(it)
		return agentproto.TurnItem{
			ID:              it.ID,
			Kind:            "collab",
			ToolName:        string(it.Tool),
			Query:           modelName,
			Text:            prompt,
			Output:          agentsvc.TruncateHeadTailUTF8Bytes(rawOut, outputCap),
			Subagents:       subs,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          mapCollabToolStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       prompt != "" || strings.TrimSpace(rawOut) != "" || len(subs) > 0,
		}, true
	case *protocol.SubAgentActivityThreadItem:
		status := "completed"
		switch it.Kind {
		case protocol.SubAgentActivityKindStarted, protocol.SubAgentActivityKindInteracted:
			status = "running"
		case protocol.SubAgentActivityKindInterrupted:
			status = "interrupted"
		}
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "collab",
			ToolName:      it.AgentPath,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        status,
		}, true
	case *protocol.ContextCompactionThreadItem:
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "compaction",
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
		}, true
	default:
		return convertExtraThreadItem(raw)
	}
}

func convertExtraThreadItem(raw protocol.ThreadItem) (agentproto.TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.EnteredReviewModeThreadItem:
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "review_entered",
			Source:        "entered",
			Text:          it.Review,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
		}, true
	case *protocol.ExitedReviewModeThreadItem:
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "review_exited",
			Source:        "exited",
			Text:          it.Review,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
		}, true
	case *protocol.ImageGenerationThreadItem:
		var media []agentproto.MediaInput
		if p := strings.TrimSpace(derefStr(it.SavedPath)); p != "" {
			media = append(media, agentproto.MediaInput{
				Kind: agentproto.MediaKindLocalImage,
				Path: p,
				Name: filepath.Base(p),
			})
		} else if fid := strings.TrimSpace(derefStr(it.FileID)); fid != "" {
			media = append(media, agentproto.MediaInput{
				Kind:   agentproto.MediaKindImage,
				FileID: fid,
			})
		}
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "image_gen",
			Query:         agentsvc.FirstNonEmptyTrimmed(strings.TrimSpace(derefStr(it.SavedPath)), strings.TrimSpace(derefStr(it.FileID))),
			Text:          derefStr(it.RevisedPrompt),
			Output:        agentsvc.TruncateHeadTailUTF8Bytes(formatImageGenOutput(it), maxItemOutputBytes),
			Media:         media,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        mapImageGenStatus(it.Status, it.Failure),
		}, true
	case *protocol.HookPromptThreadItem:
		var firstRun string
		texts := make([]string, 0, len(it.Fragments))
		for _, frag := range it.Fragments {
			if firstRun == "" {
				firstRun = strings.TrimSpace(frag.HookRunID)
			}
			if strings.TrimSpace(frag.Text) != "" {
				texts = append(texts, frag.Text)
			}
		}
		return agentproto.TurnItem{
			ID:            it.ID,
			Kind:          "hook_prompt",
			Query:         firstRun,
			Text:          agentsvc.TruncateHeadTailUTF8Bytes(strings.Join(texts, "\n"), maxItemOutputBytes),
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        "completed",
		}, true
	case *protocol.SleepThreadItem:
		var dur int64
		if it.StartedAtMs != nil && it.CompletedAtMs != nil {
			dur = max(int64(0), *it.CompletedAtMs-*it.StartedAtMs)
		} else if it.DurationMs > 0 {
			dur = int64(it.DurationMs)
		}
		st := "completed"
		if it.CompletedAtMs == nil {
			st = "running"
		}
		return agentproto.TurnItem{
			ID:         it.ID,
			Kind:       "sleep",
			Query:      strconv.FormatInt(dur, 10),
			DurationMs: dur,
			Status:     st,
		}, true
	case *protocol.FunctionCallOutputThreadItem:
		return agentproto.TurnItem{
			ID:         it.ID,
			Kind:       "tool_output",
			ToolServer: derefStr(it.Namespace),
			ToolName:   it.Name,
			Output:     agentsvc.TruncateHeadTailUTF8Bytes(formatFunctionCallOutputBody(it.Output), maxItemOutputBytes),
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.UnknownThreadItem:
		if it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
			return agentproto.TurnItem{}, false
		}
		return agentproto.TurnItem{
			ID:       unknownThreadItemID(it),
			Kind:     "unknown_item",
			ToolName: it.Type,
			Output:   agentsvc.TruncateHeadTailUTF8Bytes(string(it.Raw), maxItemOutputBytes),
			Status:   "completed",
		}, true
	default:
		return agentproto.TurnItem{}, false
	}
}

func unknownThreadItemID(it *protocol.UnknownThreadItem) string {
	if it == nil || it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
		return ""
	}
	if len(it.Raw) > 0 {
		var meta struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(it.Raw, &meta) == nil && strings.TrimSpace(meta.ID) != "" {
			return strings.TrimSpace(meta.ID)
		}
	}
	return "unknown:" + it.Type
}

func threadItemID(raw protocol.ThreadItem) string {
	switch it := raw.(type) {
	case *protocol.UserMessageThreadItem:
		return it.ID
	case *protocol.ReasoningThreadItem:
		return it.ID
	case *protocol.AgentMessageThreadItem:
		return it.ID
	case *protocol.PlanThreadItem:
		return it.ID
	case *protocol.CommandExecutionThreadItem:
		return it.ID
	case *protocol.FileChangeThreadItem:
		return it.ID
	case *protocol.McpToolCallThreadItem:
		return it.ID
	case *protocol.DynamicToolCallThreadItem:
		return it.ID
	case *protocol.WebSearchThreadItem:
		return it.ID
	case *protocol.ImageViewThreadItem:
		return it.ID
	case *protocol.CollabAgentToolCallThreadItem:
		return it.ID
	case *protocol.SubAgentActivityThreadItem:
		return it.ID
	case *protocol.ContextCompactionThreadItem:
		return it.ID
	case *protocol.EnteredReviewModeThreadItem:
		return it.ID
	case *protocol.ExitedReviewModeThreadItem:
		return it.ID
	case *protocol.ImageGenerationThreadItem:
		return it.ID
	case *protocol.HookPromptThreadItem:
		return it.ID
	case *protocol.SleepThreadItem:
		return it.ID
	case *protocol.FunctionCallOutputThreadItem:
		return it.ID
	case *protocol.UnknownThreadItem:
		return unknownThreadItemID(it)
	default:
		return ""
	}
}

func userMessageClientID(raw protocol.ThreadItem) string {
	u, ok := raw.(*protocol.UserMessageThreadItem)
	if !ok || u == nil || u.ClientID == nil {
		return ""
	}
	return *u.ClientID
}

func joinUserInputs(inputs []protocol.UserInput) string {
	var parts []string
	for _, raw := range inputs {
		if t, ok := raw.(*protocol.TextUserInput); ok && t != nil && t.Text != "" {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func userInputsMediaAndSkills(inputs []protocol.UserInput) ([]agentproto.MediaInput, []string, []agentproto.SkillInput) {
	var media []agentproto.MediaInput
	var skills []agentproto.SkillInput
	for _, raw := range inputs {
		switch in := raw.(type) {
		case *protocol.LocalImageUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				m := agentproto.MediaInput{
					Kind: agentproto.MediaKindLocalImage,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				}
				if in.Detail != nil {
					m.Detail = agentproto.NormalizeImageDetail(string(*in.Detail))
				}
				media = append(media, m)
			}
		case *protocol.ImageUserInput:
			if in != nil {
				u := strings.TrimSpace(derefStr(in.URL))
				fid := strings.TrimSpace(derefStr(in.FileID))
				if u != "" || fid != "" {
					m := agentproto.MediaInput{
						Kind:   agentproto.MediaKindImage,
						URL:    u,
						FileID: fid,
					}
					if in.Detail != nil {
						m.Detail = agentproto.NormalizeImageDetail(string(*in.Detail))
					}
					media = append(media, m)
				}
			}
		case *protocol.LocalAudioUserInput:
			if in != nil && strings.TrimSpace(in.Path) != "" {
				media = append(media, agentproto.MediaInput{
					Kind: agentproto.MediaKindLocalAudio,
					Path: filepath.Clean(strings.TrimSpace(in.Path)),
				})
			}
		case *protocol.AudioUserInput:
			if in != nil {
				u := strings.TrimSpace(derefStr(in.URL))
				fid := strings.TrimSpace(derefStr(in.FileID))
				if u != "" || fid != "" {
					media = append(media, agentproto.MediaInput{
						Kind:   agentproto.MediaKindAudio,
						URL:    u,
						FileID: fid,
					})
				}
			}
		case *protocol.MentionUserInput:
			if in != nil {
				pth := cleanURIOrPath(in.Path)
				name := strings.TrimSpace(in.Name)
				if !hasURIScheme(pth) && (pth != "" || name != "") {
					media = append(media, agentproto.MediaInput{
						Kind: agentproto.MediaKindFile,
						Path: pth,
						Name: name,
					})
				}
			}
		case *protocol.SkillUserInput:
			if in != nil && (in.Name != "" || in.Path != "") {
				skills = append(skills, agentproto.SkillInput{Name: in.Name, Path: in.Path})
			}
		}
	}
	var attachments []string
	for _, m := range media {
		if m.Path != "" {
			attachments = append(attachments, m.Path)
		}
	}
	return media, attachments, skills
}

func extractUserInputMentions(inputs []protocol.UserInput) []agentproto.MentionInput {
	var mentions []agentproto.MentionInput
	for _, raw := range inputs {
		if in, ok := raw.(*protocol.MentionUserInput); ok && in != nil {
			pth := cleanURIOrPath(in.Path)
			name := strings.TrimSpace(in.Name)
			if name == "" && pth != "" {
				name = baseNameURI(pth)
			}
			if name != "" || pth != "" {
				mentions = append(mentions, agentproto.MentionInput{Name: name, Path: pth})
			}
		}
	}
	return mentions
}

func extractSubagentStates(it *protocol.CollabAgentToolCallThreadItem) []agentproto.SubagentStateMeta {
	if it == nil {
		return nil
	}
	seen := make(map[string]agentproto.SubagentStateMeta, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	order := make([]string, 0, len(it.AgentsStates)+len(it.ReceiverThreadIds))
	for _, rcv := range it.ReceiverThreadIds {
		id := strings.TrimSpace(rcv)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = agentproto.SubagentStateMeta{ThreadID: id, Status: "running"}
			order = append(order, id)
		}
	}
	if len(it.AgentsStates) > 0 {
		extra := make([]string, 0, len(it.AgentsStates))
		for k := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			if _, ok := seen[id]; !ok {
				extra = append(extra, id)
			}
		}
		sort.Strings(extra)
		order = append(order, extra...)
		for k, st := range it.AgentsStates {
			id := strings.TrimSpace(k)
			if id == "" {
				continue
			}
			seen[id] = agentproto.SubagentStateMeta{
				ThreadID: id,
				Status:   string(st.Status),
				Message:  strings.TrimSpace(derefStr(st.Message)),
			}
		}
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]agentproto.SubagentStateMeta, 0, len(order))
	for _, id := range order {
		out = append(out, seen[id])
	}
	return out
}
