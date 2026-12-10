//go:build !ios && !android

package codex

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func convertMemoryCitation(mc *protocol.MemoryCitation) *agentproto.MemoryCitationMeta {
	if mc == nil || (len(mc.Entries) == 0 && len(mc.ThreadIDs) == 0) {
		return nil
	}
	out := &agentproto.MemoryCitationMeta{}
	for _, e := range mc.Entries {
		p := strings.TrimSpace(e.Path)
		note := strings.TrimSpace(e.Note)
		if p == "" && note == "" {
			continue
		}
		out.Entries = append(out.Entries, agentproto.MemoryCitationEntryMeta{
			Path:      p,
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
	default:
		return "search"
	}
}

func extractDynamicToolMedia(items []protocol.DynamicToolCallOutputContentItemWrapper) []agentproto.MediaInput {
	if len(items) == 0 {
		return nil
	}
	var out []agentproto.MediaInput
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
			if strings.HasPrefix(low, "data:") {
				out = append(out, agentproto.MediaInput{
					Kind:   agentproto.MediaKindImage,
					Detail: formatStrippedDataMediaDetail("image", len(u)),
				})
			} else if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
				out = append(out, agentproto.MediaInput{Kind: agentproto.MediaKindImage, URL: u})
			} else {
				out = append(out, agentproto.MediaInput{Kind: agentproto.MediaKindLocalImage, Path: u, Name: baseNameURI(u)})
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
			if strings.HasPrefix(low, "data:") {
				out = append(out, agentproto.MediaInput{
					Kind:   agentproto.MediaKindAudio,
					Detail: formatStrippedDataMediaDetail("audio", len(u)),
				})
			} else if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
				out = append(out, agentproto.MediaInput{Kind: agentproto.MediaKindAudio, URL: u})
			} else {
				out = append(out, agentproto.MediaInput{Kind: agentproto.MediaKindLocalAudio, Path: u, Name: baseNameURI(u)})
			}
		}
	}
	return out
}

func formatStrippedDataMediaDetail(mediaKind string, rawBytes int) string {
	return fmt.Sprintf("inline %s stripped (%d bytes)", mediaKind, rawBytes)
}

func convertCommandActions(actions []protocol.CommandActionWrapper) []agentproto.CommandActionMeta {
	if len(actions) == 0 {
		return nil
	}
	out := make([]agentproto.CommandActionMeta, 0, len(actions))
	for _, w := range actions {
		switch a := w.Value.(type) {
		case *protocol.ReadCommandAction:
			out = append(out, agentproto.CommandActionMeta{
				Kind:    "read",
				Name:    a.Name,
				Path:    a.Path,
				Command: agentproto.UnwrapShellCommand(a.Command),
			})
		case *protocol.ListFilesCommandAction:
			out = append(out, agentproto.CommandActionMeta{
				Kind:    "list_files",
				Path:    derefStr(a.Path),
				Command: agentproto.UnwrapShellCommand(a.Command),
			})
		case *protocol.SearchCommandAction:
			out = append(out, agentproto.CommandActionMeta{
				Kind:    "search",
				Query:   derefStr(a.Query),
				Path:    derefStr(a.Path),
				Command: agentproto.UnwrapShellCommand(a.Command),
			})
		case *protocol.UnknownCommandAction:
			out = append(out, agentproto.CommandActionMeta{
				Kind:    "unknown",
				Command: agentproto.UnwrapShellCommand(a.Command),
			})
		}
	}
	return out
}

func convertFileChanges(changes []protocol.FileUpdateChange) []agentproto.FileChangeMeta {
	out, _ := convertFileChangesWithLimit(changes, maxItemOutputBytes)
	return out
}

func convertFileChangesWithLimit(changes []protocol.FileUpdateChange, diffCap int) ([]agentproto.FileChangeMeta, bool) {
	if len(changes) == 0 {
		return nil, false
	}
	out := make([]agentproto.FileChangeMeta, 0, len(changes))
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
			movePath = derefStr(k.MovePath)
		}
		diff, add, del, trunc := agentsvc.NormalizeFileChangeDiffForPathWithLimit(ch.Path, kind, ch.Diff, false, diffCap)
		if trunc {
			anyTrunc = true
		}
		out = append(out, agentproto.FileChangeMeta{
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
		return agentsvc.TruncateHeadTailUTF8Bytes(trimmed, maxItemOutputBytes)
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
			return agentsvc.TruncateHeadTailUTF8Bytes(string(indented), maxItemOutputBytes)
		}
	}
	return agentsvc.TruncateHeadTailUTF8Bytes(raw, maxItemOutputBytes)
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
			if u := strings.TrimSpace(derefStr(act.URL)); u != "" && u != primaryQuery {
				lines = append(lines, u)
			}
		case *protocol.FindInPageWebSearchAction:
			if u := strings.TrimSpace(derefStr(act.URL)); u != "" && u != primaryQuery {
				lines = append(lines, u)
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
					if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
						return v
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
		if msg := strings.TrimSpace(derefStr(st.Message)); msg != "" {
			lines = append(lines, head+" — "+msg)
		} else {
			lines = append(lines, head)
		}
	}
	return strings.Join(lines, "\n")
}

func extractWebSearchActionQuery(act protocol.WebSearchAction) string {
	switch a := act.(type) {
	case *protocol.SearchWebSearchAction:
		if q := strings.TrimSpace(derefStr(a.Query)); q != "" {
			return q
		}
		if a.Queries != nil && len(*a.Queries) > 0 {
			return strings.TrimSpace((*a.Queries)[0])
		}
	case *protocol.OpenPageWebSearchAction:
		return strings.TrimSpace(derefStr(a.URL))
	case *protocol.FindInPageWebSearchAction:
		if p := strings.TrimSpace(derefStr(a.Pattern)); p != "" {
			return p
		}
		return strings.TrimSpace(derefStr(a.URL))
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

func mapImageGenStatus(raw string, failure *protocol.ImageGenerationFailureWrapper) string {
	if failure != nil && failure.Value != nil {
		return "failed"
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error":
		return "failed"
	case "inprogress", "in_progress", "running":
		return "running"
	default:
		return "completed"
	}
}

func formatImageGenOutput(it *protocol.ImageGenerationThreadItem) string {
	if it == nil {
		return ""
	}
	if it.Failure != nil && it.Failure.Value != nil {
		if lim, ok := it.Failure.Value.(protocol.UsageLimitExceededImageGenerationFailure); ok {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		if lim, ok := it.Failure.Value.(*protocol.UsageLimitExceededImageGenerationFailure); ok && lim != nil {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		return "image generation failed"
	}
	if s := derefStr(it.SavedPath); s != "" {
		return s
	}
	if s := derefStr(it.FileID); s != "" {
		return "fileId:" + s
	}
	if it.Result != nil && *it.Result != "" {
		return fmt.Sprintf("inline image (%d bytes)", len(*it.Result))
	}
	return ""
}

func formatFunctionCallOutputBody(body protocol.FunctionCallOutputBody) string {
	if body.Text != nil {
		return *body.Text
	}
	if len(body.Content) == 0 {
		return ""
	}
	var parts []string
	for _, w := range body.Content {
		switch item := w.Value.(type) {
		case *protocol.InputTextFunctionCallOutputContentItem:
			if item != nil && item.Text != "" {
				parts = append(parts, item.Text)
			}
		case *protocol.InputImageFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, agentsvc.FirstNonEmptyTrimmed(derefStr(item.ImageURL), derefStr(item.FileID), "[image]"))
			}
		case *protocol.InputAudioFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, agentsvc.FirstNonEmptyTrimmed(derefStr(item.AudioURL), derefStr(item.FileID), "[audio]"))
			}
		case *protocol.EncryptedContentFunctionCallOutputContentItem:
			if item != nil && item.EncryptedContent != "" {
				parts = append(parts, "[encrypted content]")
			}
		}
	}
	return strings.Join(parts, "\n")
}

func joinNonEmpty(parts []string, sep string) string {
	var non []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			non = append(non, p)
		}
	}
	return strings.Join(non, sep)
}

func derefInt64Ptr(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func durationFromMsPtrs(start, end *int64) int64 {
	if start == nil || end == nil || *end <= *start {
		return 0
	}
	return *end - *start
}

func hasURIScheme(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	idx := strings.Index(trimmed, "://")
	if idx <= 0 {
		return false
	}
	for _, r := range trimmed[:idx] {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func cleanURIOrPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasURIScheme(trimmed) {
		return trimmed
	}
	return filepath.Clean(trimmed)
}

func baseNameURI(raw string) string {
	cleaned := cleanURIOrPath(raw)
	if hasURIScheme(cleaned) {
		if slash := strings.Index(cleaned, "://"); slash >= 0 {
			rest := strings.TrimRight(cleaned[slash+3:], "/")
			if b := path.Base(rest); b != "." && b != "/" && b != "" {
				return b
			}
		}
		return cleaned
	}
	return filepath.Base(cleaned)
}
