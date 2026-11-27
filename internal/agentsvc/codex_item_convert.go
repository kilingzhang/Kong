//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"sort"
	"strings"
)

func convertTurnsWithLimits(turns []protocol.Turn, textCap, outputCap int) []HydrateTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]HydrateTurn, 0, len(turns))
	for _, t := range turns {
		ht := HydrateTurn{
			TurnID: t.ID,
			Status: string(t.Status),
		}
		if t.StartedAt != nil && *t.StartedAt > 0 {
			// Turn.StartedAt is Unix seconds in Codex Thread payloads.
			ht.StartedAtMs = *t.StartedAt * 1000
		}
		if t.CompletedAt != nil && *t.CompletedAt > 0 {
			ht.CompletedAtMs = *t.CompletedAt * 1000
		}
		if t.DurationMs != nil && *t.DurationMs > 0 {
			ht.DurationMs = *t.DurationMs
		} else if t.StartedAt != nil && t.CompletedAt != nil && *t.CompletedAt > *t.StartedAt {
			// Turn.StartedAt / CompletedAt are Unix seconds in Codex Thread payloads.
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
				ti.Kind == "compaction" && threadItemHasUnfinishedStart(wrapped.Value) {
				ti.Status = compactionTerminalStatusFromTurn(t.Status)
			}
			ht.Items = append(ht.Items, ti)
		}
		out = append(out, ht)
	}
	return out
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

func convertThreadItem(raw protocol.ThreadItem) (TurnItem, bool) {
	return convertThreadItemWithLimits(raw, maxHydrateItemTextBytes, maxItemOutputBytes)
}

func convertThreadItemWithLimits(raw protocol.ThreadItem, textCap, outputCap int) (TurnItem, bool) {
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

func convertCodexTextualThreadItem(raw protocol.ThreadItem, textCap int) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.UserMessageThreadItem:
		media, attachments, skills := userInputsMediaAndSkills(it.Content)
		rawText := joinUserInputs(it.Content)
		return TurnItem{
			ID:              it.ID,
			Kind:            "user",
			Text:            truncateUTF8Bytes(rawText, textCap),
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
		return TurnItem{
			ID:              it.ID,
			Kind:            "thought",
			ThoughtSummary:  truncateUTF8Bytes(rawSum, textCap),
			ThoughtText:     truncateUTF8Bytes(rawTxt, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && (len(rawSum) > textCap || len(rawTxt) > textCap),
			HasDetail:       strings.TrimSpace(rawSum) != "" || strings.TrimSpace(rawTxt) != "",
		}, true
	case *protocol.AgentMessageThreadItem:
		phase := ""
		if it.Phase != nil {
			phase = string(*it.Phase)
		}
		kind := "assistant"
		if phase == string(protocol.MessagePhaseCommentary) {
			kind = "commentary"
		}
		return TurnItem{
			ID:              it.ID,
			Kind:            kind,
			Phase:           phase,
			Text:            truncateUTF8Bytes(it.Text, textCap),
			Citations:       convertMemoryCitation(it.MemoryCitation),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
		}, true
	case *protocol.PlanThreadItem:
		return TurnItem{
			ID:              it.ID,
			Kind:            "plan",
			Source:          "proposed",
			Text:            truncateUTF8Bytes(it.Text, textCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: textCap > 0 && len(it.Text) > textCap,
			HasDetail:       strings.TrimSpace(it.Text) != "",
		}, true
	}
	return TurnItem{}, false
}

func convertCodexExecOrPatchThreadItem(raw protocol.ThreadItem, outputCap int) (TurnItem, bool) {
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
			output = truncateHeadTailUTF8Bytes(rawOut, outputCap)
		}
		source := ""
		if it.Source != nil {
			source = string(*it.Source)
		}
		return TurnItem{
			ID:              it.ID,
			Kind:            "command",
			Source:          source,
			ProcessID:       strings.TrimSpace(derefString(it.ProcessId)),
			Command:         unwrapShellCommand(it.Command),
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
		return TurnItem{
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
	return TurnItem{}, false
}

func convertCodexToolThreadItem(raw protocol.ThreadItem, outputCap int) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.McpToolCallThreadItem:
		durMs := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs)
		if it.DurationMs != nil && *it.DurationMs > 0 {
			durMs = *it.DurationMs
		}
		text := ""
		rawText := ""
		if it.Error != nil && it.Error.Message != "" {
			rawText = it.Error.Message
			text = rawText
		} else if it.Result != nil {
			rawText = summarizeMcpResult(it.Result)
			text = truncateHeadTailUTF8Bytes(rawText, outputCap)
		}
		query := formatToolArgumentsJSON(it.Arguments)
		return TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			ToolServer:      it.Server,
			ToolName:        it.Tool,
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
		return TurnItem{
			ID:              it.ID,
			Kind:            "mcp_tool",
			Source:          "dynamic",
			ToolServer:      ns,
			ToolName:        it.Tool,
			Query:           query,
			Text:            truncateHeadTailUTF8Bytes(rawText, outputCap),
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
		return TurnItem{
			ID:              it.ID,
			Kind:            "web_search",
			Source:          webSearchActionKind(it.Action),
			Query:           query,
			Output:          truncateHeadTailUTF8Bytes(rawOut, outputCap),
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          "completed",
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(rawOut) != "",
		}, true
	case *protocol.ImageViewThreadItem:
		return TurnItem{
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
	return TurnItem{}, false
}

func convertCodexCollabOrMetaThreadItem(raw protocol.ThreadItem, outputCap int) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.CollabAgentToolCallThreadItem:
		prompt := ""
		if it.Prompt != nil {
			prompt = *it.Prompt
		}
		modelName := ""
		if it.Model != nil {
			modelName = strings.TrimSpace(*it.Model)
		}
		rawOut := formatCollabAgentStates(it.AgentsStates)
		subs := extractSubagentStates(it)
		return TurnItem{
			ID:              it.ID,
			Kind:            "collab",
			ToolName:        string(it.Tool),
			Query:           modelName,
			Text:            prompt,
			Output:          truncateHeadTailUTF8Bytes(rawOut, outputCap),
			Subagents:       subs,
			StartedAtMs:     derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs:   derefInt64Ptr(it.CompletedAtMs),
			DurationMs:      durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:          mapCollabToolStatus(it.Status),
			DetailTruncated: outputCap > 0 && len(rawOut) > outputCap,
			HasDetail:       strings.TrimSpace(prompt) != "" || strings.TrimSpace(rawOut) != "" || len(subs) > 0,
		}, true
	case *protocol.SubAgentActivityThreadItem:
		status := "completed"
		switch it.Kind {
		case protocol.SubAgentActivityKindStarted, protocol.SubAgentActivityKindInteracted:
			status = "running"
		case protocol.SubAgentActivityKindInterrupted:
			status = "interrupted"
		}
		return TurnItem{
			ID:            it.ID,
			Kind:          "collab",
			ToolName:      it.AgentPath,
			StartedAtMs:   derefInt64Ptr(it.StartedAtMs),
			CompletedAtMs: derefInt64Ptr(it.CompletedAtMs),
			DurationMs:    durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:        status,
		}, true
	case *protocol.ContextCompactionThreadItem:
		return TurnItem{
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

func convertMemoryCitation(mc *protocol.MemoryCitation) *MemoryCitationMeta {
	if mc == nil || (len(mc.Entries) == 0 && len(mc.ThreadIDs) == 0) {
		return nil
	}
	out := &MemoryCitationMeta{}
	for _, e := range mc.Entries {
		path := strings.TrimSpace(e.Path)
		note := strings.TrimSpace(e.Note)
		if path == "" && note == "" {
			continue
		}
		out.Entries = append(out.Entries, MemoryCitationEntryMeta{
			Path:      path,
			LineStart: int(e.LineStart),
			LineEnd:   int(e.LineEnd),
			Note:      note,
		})
	}
	for _, tid := range mc.ThreadIDs {
		if s := strings.TrimSpace(tid); s != "" {
			out.ThreadIDs = append(out.ThreadIDs, s)
		}
	}
	if len(out.Entries) == 0 && len(out.ThreadIDs) == 0 {
		return nil
	}
	return out
}

func webSearchActionKind(wrapper *protocol.WebSearchActionWrapper) string {
	if wrapper == nil || wrapper.Value == nil {
		return "search"
	}
	switch wrapper.Value.(type) {
	case *protocol.OpenPageWebSearchAction:
		return "open_page"
	case *protocol.FindInPageWebSearchAction:
		return "find_in_page"
	case *protocol.SearchWebSearchAction:
		return "search"
	default:
		return "search"
	}
}

func extractDynamicToolMedia(items []protocol.DynamicToolCallOutputContentItemWrapper) []MediaInput {
	if len(items) == 0 {
		return nil
	}
	var out []MediaInput
	for _, w := range items {
		switch v := w.Value.(type) {
		case *protocol.InputImageDynamicToolCallOutputContentItem:
			if v == nil {
				continue
			}
			u := strings.TrimSpace(v.ImageURL)
			if u == "" {
				continue
			}
			low := strings.ToLower(u)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
				out = append(out, MediaInput{Kind: MediaKindImage, URL: u})
			} else {
				out = append(out, MediaInput{Kind: MediaKindLocalImage, Path: u, Name: baseNamePreservingURI(u)})
			}
		case *protocol.InputAudioDynamicToolCallOutputContentItem:
			if v == nil {
				continue
			}
			u := strings.TrimSpace(v.AudioURL)
			if u == "" {
				continue
			}
			low := strings.ToLower(u)
			if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:") {
				out = append(out, MediaInput{Kind: MediaKindAudio, URL: u})
			} else {
				out = append(out, MediaInput{Kind: MediaKindLocalAudio, Path: u, Name: baseNamePreservingURI(u)})
			}
		}
	}
	return out
}

func convertCommandActions(actions []protocol.CommandActionWrapper) []CommandActionMeta {
	if len(actions) == 0 {
		return nil
	}
	out := make([]CommandActionMeta, 0, len(actions))
	for _, w := range actions {
		switch a := w.Value.(type) {
		case *protocol.ReadCommandAction:
			out = append(out, CommandActionMeta{
				Kind:    "read",
				Name:    a.Name,
				Path:    a.Path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.ListFilesCommandAction:
			path := ""
			if a.Path != nil {
				path = *a.Path
			}
			out = append(out, CommandActionMeta{
				Kind:    "list_files",
				Path:    path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.SearchCommandAction:
			path, query := "", ""
			if a.Path != nil {
				path = *a.Path
			}
			if a.Query != nil {
				query = *a.Query
			}
			out = append(out, CommandActionMeta{
				Kind:    "search",
				Query:   query,
				Path:    path,
				Command: unwrapShellCommand(a.Command),
			})
		case *protocol.UnknownCommandAction:
			out = append(out, CommandActionMeta{
				Kind:    "unknown",
				Command: unwrapShellCommand(a.Command),
			})
		}
	}
	return out
}

func convertFileChanges(changes []protocol.FileUpdateChange) []FileChangeMeta {
	out, _ := convertFileChangesWithLimit(changes, maxItemOutputBytes)
	return out
}

func convertFileChangesWithLimit(changes []protocol.FileUpdateChange, diffCap int) ([]FileChangeMeta, bool) {
	if len(changes) == 0 {
		return nil, false
	}
	out := make([]FileChangeMeta, 0, len(changes))
	anyTrunc := false
	for _, ch := range changes {
		kind := "update"
		movePath := ""
		switch k := ch.Kind.Value.(type) {
		case *protocol.AddPatchChangeKind:
			kind = "add"
		case *protocol.DeletePatchChangeKind:
			kind = "delete"
		case *protocol.UpdatePatchChangeKind:
			kind = "update"
			if k.MovePath != nil {
				movePath = *k.MovePath
			}
		}
		diff, add, del, trunc := normalizeFileChangeDiffWithLimit(kind, ch.Diff, false, diffCap)
		if trunc {
			anyTrunc = true
		}
		out = append(out, FileChangeMeta{
			Path:      ch.Path,
			Kind:      kind,
			MovePath:  movePath,
			Additions: add,
			Deletions: del,
			Diff:      diff,
		})
	}
	return out, anyTrunc
}

func summarizeMcpResult(res *protocol.McpToolCallResult) string {
	if res == nil {
		return ""
	}
	var parts []string
	for _, item := range res.Content {
		if m, ok := item.(map[string]any); ok {
			if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
				parts = append(parts, txt)
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if res.StructuredContent != nil {
		if s := formatToolArgumentsJSON(res.StructuredContent); s != "" {
			return s
		}
	}
	if len(res.Content) > 0 {
		return formatToolArgumentsJSON(res.Content)
	}
	return ""
}

func formatToolArgumentsJSON(args any) string {
	if args == nil {
		return ""
	}
	if s, ok := args.(string); ok {
		trimmed := strings.TrimSpace(s)
		switch trimmed {
		case "", "{}", "[]", "null":
			return ""
		}
		var parsed any
		if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed != nil {
			if pretty := formatToolArgumentsJSON(parsed); pretty != "" {
				return pretty
			}
		}
		return truncateHeadTailUTF8Bytes(trimmed, maxItemOutputBytes)
	}
	compact, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	raw := strings.TrimSpace(string(compact))
	switch raw {
	case "", "{}", "[]", "null":
		return ""
	}
	if len(raw) > 64 {
		if indented, err := json.MarshalIndent(args, "", "  "); err == nil {
			return truncateHeadTailUTF8Bytes(string(indented), maxItemOutputBytes)
		}
	}
	return truncateHeadTailUTF8Bytes(raw, maxItemOutputBytes)
}

func summarizeDynamicToolContent(items []protocol.DynamicToolCallOutputContentItemWrapper) string {
	if len(items) == 0 {
		return ""
	}
	var parts []string
	for _, w := range items {
		if txt, ok := w.Value.(*protocol.InputTextDynamicToolCallOutputContentItem); ok && txt != nil {
			if s := strings.TrimSpace(txt.Text); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func formatWebSearchDetails(it *protocol.WebSearchThreadItem, primaryQuery string) string {
	if it == nil {
		return ""
	}
	var lines []string
	if it.Action != nil {
		switch act := it.Action.Value.(type) {
		case *protocol.SearchWebSearchAction:
			if act.Queries != nil {
				for _, q := range *act.Queries {
					q = strings.TrimSpace(q)
					if q != "" && q != primaryQuery {
						lines = append(lines, q)
					}
				}
			}
		case *protocol.OpenPageWebSearchAction:
			if act.URL != nil {
				if u := strings.TrimSpace(*act.URL); u != "" && u != primaryQuery {
					lines = append(lines, u)
				}
			}
		case *protocol.FindInPageWebSearchAction:
			if act.URL != nil && strings.TrimSpace(*act.URL) != "" && strings.TrimSpace(*act.URL) != primaryQuery {
				lines = append(lines, strings.TrimSpace(*act.URL))
			}
		}
	}
	if it.Results != nil {
		for _, raw := range *it.Results {
			var obj map[string]any
			if json.Unmarshal(raw, &obj) != nil {
				var str string
				if json.Unmarshal(raw, &str) == nil {
					str = strings.ReplaceAll(strings.ReplaceAll(str, "\r\n", "\n"), "\r", "\n")
					for _, line := range strings.Split(str, "\n") {
						if s := strings.TrimRight(line, " \t"); strings.TrimSpace(s) != "" {
							lines = append(lines, s)
						}
					}
					continue
				}
				if s := strings.TrimSpace(string(raw)); s != "" {
					lines = append(lines, s)
				}
				continue
			}
			firstStr := func(keys ...string) string {
				for _, k := range keys {
					if v, ok := obj[k].(string); ok {
						if strings.TrimSpace(v) != "" {
							return v
						}
					}
				}
				return ""
			}
			title := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(strings.TrimSpace(firstStr("title", "name")))
			url := strings.TrimSpace(firstStr("url", "link"))
			snippet := firstStr("snippet", "description", "summary", "text", "content")
			switch {
			case title != "" && url != "":
				lines = append(lines, title+" — "+url)
			case url != "":
				lines = append(lines, url)
			case title != "":
				lines = append(lines, title)
			}
			if snippet != "" {
				norm := strings.ReplaceAll(strings.ReplaceAll(snippet, "\r\n", "\n"), "\r", "\n")
				for _, sl := range strings.Split(norm, "\n") {
					trimmedRight := strings.TrimRight(sl, " \t")
					if strings.TrimSpace(trimmedRight) != "" {
						lines = append(lines, "  "+trimmedRight)
					}
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

func formatCollabAgentStates(states map[string]protocol.CollabAgentState) string {
	if len(states) == 0 {
		return ""
	}
	keys := make([]string, 0, len(states))
	for k := range states {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		st := states[k]
		head := fmt.Sprintf("%s: %s", k, st.Status)
		if st.Message != nil && strings.TrimSpace(*st.Message) != "" {
			lines = append(lines, head+" — "+strings.TrimSpace(*st.Message))
		} else {
			lines = append(lines, head)
		}
	}
	return strings.Join(lines, "\n")
}

func extractWebSearchActionQuery(act protocol.WebSearchAction) string {
	switch a := act.(type) {
	case *protocol.SearchWebSearchAction:
		if a.Query != nil && strings.TrimSpace(*a.Query) != "" {
			return strings.TrimSpace(*a.Query)
		}
		if a.Queries != nil && len(*a.Queries) > 0 {
			return strings.TrimSpace((*a.Queries)[0])
		}
	case *protocol.OpenPageWebSearchAction:
		if a.URL != nil {
			return strings.TrimSpace(*a.URL)
		}
	case *protocol.FindInPageWebSearchAction:
		if a.Pattern != nil && strings.TrimSpace(*a.Pattern) != "" {
			return strings.TrimSpace(*a.Pattern)
		}
		if a.URL != nil {
			return strings.TrimSpace(*a.URL)
		}
	}
	return ""
}

func mapCommandStatus(st protocol.CommandExecutionStatus) string {
	switch st {
	case protocol.CommandExecutionStatusInProgress:
		return "running"
	case protocol.CommandExecutionStatusFailed:
		return "failed"
	case protocol.CommandExecutionStatusDeclined:
		return "declined"
	default:
		return "completed"
	}
}

func mapPatchStatus(st protocol.PatchApplyStatus) string {
	switch st {
	case protocol.PatchApplyStatusInProgress:
		return "running"
	case protocol.PatchApplyStatusFailed:
		return "failed"
	case protocol.PatchApplyStatusDeclined:
		return "declined"
	default:
		return "completed"
	}
}

func mapMcpStatus(st protocol.McpToolCallStatus) string {
	switch st {
	case protocol.McpToolCallStatusInProgress:
		return "running"
	case protocol.McpToolCallStatusFailed:
		return "failed"
	default:
		return "completed"
	}
}

func mapDynamicToolStatus(st protocol.DynamicToolCallStatus, success *bool) string {
	switch st {
	case protocol.DynamicToolCallStatusInProgress:
		return "running"
	case protocol.DynamicToolCallStatusFailed:
		return "failed"
	default:
		if success != nil && !*success {
			return "failed"
		}
		return "completed"
	}
}

func mapCollabToolStatus(st protocol.CollabAgentToolCallStatus) string {
	switch st {
	case protocol.CollabAgentToolCallStatusInProgress:
		return "running"
	case protocol.CollabAgentToolCallStatusFailed:
		return "failed"
	case protocol.CollabAgentToolCallStatusInterrupted:
		return "interrupted"
	default:
		return "completed"
	}
}

func countDiffLines(diff string) (add, del int) {
	if diff == "" {
		return 0, 0
	}
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			add++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			del++
		}
	}
	return add, del
}
