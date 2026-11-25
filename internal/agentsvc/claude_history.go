//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ExternalClaudeThreadSummary describes one Claude Code session discovered under <configDir>/projects/.
type ExternalClaudeThreadSummary struct {
	SessionID          string
	Cwd                string
	Title              string
	Model              string
	ProviderInstanceID string
	UpdatedAtMs        int64
	FilePath           string
}

const (
	claudeToolRejectedPrefix    = "The user doesn't want to proceed with this tool use."
	claudeTailInitialReadBytes  = 2 * 1024 * 1024
	claudeTailExpandedReadBytes = 32 * 1024 * 1024
)

var (
	claudeUIOutputTagRE    = regexp.MustCompile(`(?s)<(?:task-notification|local-command-stdout|local-command-stderr|local-command-caveat|bash-stdout|bash-stderr|system-reminder)>.*?</(?:task-notification|local-command-stdout|local-command-stderr|local-command-caveat|bash-stdout|bash-stderr|system-reminder)>`)
	claudeBashInputStartRE = regexp.MustCompile(`(?s)^\s*<bash-input>\s*(.*?)\s*</bash-input>\s*$`)
	claudeCmdNameStartRE   = regexp.MustCompile(`(?s)^\s*(?:<command-message>.*?</command-message>\s*)?<command-name>\s*(.*?)\s*</command-name>`)
	claudeCmdArgsRE        = regexp.MustCompile(`(?s)<command-args>\s*(.*?)\s*</command-args>`)
	claudeUUIDRE           = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// locateClaudeTranscriptFile finds the newest matching `<configDir>/projects/*/<nativeSessionID>.jsonl`
// by modification time (matching T3 Code when a session exists across multiple project dirs).
func locateClaudeTranscriptFile(configDir, nativeSessionID string) string {
	sid := strings.TrimSpace(nativeSessionID)
	if sid == "" || strings.TrimSpace(configDir) == "" {
		return ""
	}
	projectsDir := filepath.Join(configDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	fileName := sid + ".jsonl"
	bestPath := ""
	var bestMtime time.Time
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(projectsDir, entry.Name(), fileName)
		if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() {
			if bestPath == "" || info.ModTime().After(bestMtime) {
				bestPath = candidate
				bestMtime = info.ModTime()
			}
		}
	}
	return bestPath
}

type claudeTranscriptLine struct {
	Type             string `json:"type"`
	Subtype          string `json:"subtype,omitempty"`
	UUID             string `json:"uuid,omitempty"`
	ParentUUID       string `json:"parentUuid,omitempty"`
	SessionID        string `json:"sessionId,omitempty"`
	Cwd              string `json:"cwd,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	IsMeta           bool   `json:"isMeta,omitempty"`
	IsSidechain      bool   `json:"isSidechain,omitempty"`
	IsCompactSummary bool   `json:"isCompactSummary,omitempty"`
	CustomTitle      string `json:"customTitle,omitempty"`
	AITitle          string `json:"aiTitle,omitempty"`
	Message          *struct {
		Role    string          `json:"role"`
		Model   string          `json:"model,omitempty"`
		Content json.RawMessage `json:"content"`
	} `json:"message,omitempty"`
	ToolUseResult json.RawMessage `json:"toolUseResult,omitempty"`
}

func isHiddenClaudeTranscriptRecord(rec claudeTranscriptLine) bool {
	return rec.IsMeta || rec.IsSidechain || rec.IsCompactSummary
}

func isClaudeInterruptedUserText(s string) bool {
	t := strings.TrimSpace(s)
	return t == "[Request interrupted by user]" || t == "[Request interrupted by user for tool use]"
}

func isClaudeInterruptedToolUseText(s string) bool {
	return strings.TrimSpace(s) == "[Request interrupted by user for tool use]"
}

func isClaudeSyntheticModel(model string) bool {
	return strings.EqualFold(strings.TrimSpace(model), "<synthetic>")
}

// cleanClaudeTranscriptUserText strips Claude CLI UI wrappers (<task-notification>, <local-command-*>,
// <bash-stdout/stderr>) and converts anchored <bash-input> / <command-name> into readable !cmd / /cmd forms
// (matching T3 Code AgentSessionScanner.ts). Also reports whether the text was a bare slash command.
func cleanClaudeTranscriptUserTextWithKind(raw string) (cleaned string, isBareCommand bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if m := claudeBashInputStartRE.FindStringSubmatch(s); len(m) == 2 {
		cmd := strings.TrimSpace(m[1])
		if cmd != "" {
			return "!" + cmd, false
		}
	}
	if m := claudeCmdNameStartRE.FindStringSubmatch(s); len(m) == 2 {
		name := strings.TrimSpace(m[1])
		if name != "" {
			if !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			args := ""
			if am := claudeCmdArgsRE.FindStringSubmatch(s); len(am) == 2 {
				args = strings.TrimSpace(am[1])
			}
			if args != "" {
				return name + " " + args, false
			}
			return name, true
		}
	}
	out := strings.TrimSpace(claudeUIOutputTagRE.ReplaceAllString(s, ""))
	if strings.HasPrefix(out, "/") && !strings.ContainsAny(out, " \t\n\r") {
		return out, true
	}
	return out, false
}

func cleanClaudeTranscriptUserText(raw string) string {
	out, _ := cleanClaudeTranscriptUserTextWithKind(raw)
	return out
}

// parseClaudeAttachedFilesPrompt reverses the "Attached files:" block that
// Kong injects into the provider prompt. The provider history only stores the
// flattened text, so restoring it verbatim would show raw paths instead of the
// image gallery and file chips the user saw before restarting.
func parseClaudeAttachedFilesPrompt(text string) (string, []MediaInput) {
	lines := strings.Split(text, "\n")
	for headerIdx := range lines {
		if !strings.EqualFold(strings.TrimSpace(lines[headerIdx]), "Attached files:") {
			continue
		}
		listEnd := headerIdx + 1
		for listEnd < len(lines) {
			line := strings.TrimSpace(lines[listEnd])
			if strings.HasPrefix(line, "- ") || line == "-" {
				listEnd++
				continue
			}
			break
		}
		if listEnd == headerIdx+1 {
			continue
		}

		media := make([]MediaInput, 0, listEnd-headerIdx-1)
		seen := make(map[string]bool, listEnd-headerIdx-1)
		for _, line := range lines[headerIdx+1 : listEnd] {
			item, ok := parseClaudeAttachedFileRef(line)
			if !ok || seen[item.Path] {
				continue
			}
			seen[item.Path] = true
			media = append(media, item)
		}
		if len(media) == 0 {
			continue
		}

		removeStart, removeEnd := headerIdx, listEnd
		hasFollowingContent := false
		for i := listEnd; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) != "" {
				hasFollowingContent = true
				break
			}
		}
		if hasFollowingContent {
			if removeEnd < len(lines) && strings.TrimSpace(lines[removeEnd]) == "" {
				removeEnd++
			}
		} else if removeStart > 0 && strings.TrimSpace(lines[removeStart-1]) == "" {
			removeStart--
		}
		bodyLines := make([]string, 0, len(lines)-(removeEnd-removeStart))
		bodyLines = append(bodyLines, lines[:removeStart]...)
		bodyLines = append(bodyLines, lines[removeEnd:]...)
		body := strings.TrimRight(strings.Join(bodyLines, "\n"), " \t\r\n")
		return body, media
	}
	return text, nil
}

func parseClaudeAttachedFileRef(line string) (MediaInput, bool) {
	ref := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "-"))
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "[") && !strings.HasPrefix(strings.ToLower(ref), "[attached ") {
		return MediaInput{}, false
	}

	kind := ""
	for _, prefix := range []struct {
		text string
		kind string
	}{
		{"[attached image is saved at:", MediaKindLocalImage},
		{"[attached pdf is saved at:", MediaKindFile},
	} {
		lower := strings.ToLower(ref)
		if strings.HasPrefix(lower, prefix.text) && strings.HasSuffix(ref, "]") {
			ref = strings.TrimSpace(ref[len(prefix.text) : len(ref)-1])
			kind = prefix.kind
			break
		}
	}
	if kind == "" {
		if idx := strings.LastIndex(ref, " (extracted text saved at: "); idx >= 0 && strings.HasSuffix(ref, ")") {
			ref = strings.TrimSpace(ref[:idx])
		}
	}
	if ref == "" || !filepath.IsAbs(ref) {
		return MediaInput{}, false
	}
	if kind == "" {
		kind = claudeAttachmentMediaKind(ref)
	}
	return MediaInput{
		Kind: kind,
		Path: ref,
		Name: filepath.Base(ref),
	}, true
}

func claudeAttachmentMediaKind(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic", ".heif", ".tif", ".tiff", ".bmp":
		return MediaKindLocalImage
	case ".wav", ".mp3", ".m4a", ".aac", ".ogg", ".oga", ".flac", ".webm", ".opus":
		return MediaKindLocalAudio
	default:
		return MediaKindFile
	}
}

type transcriptUUIDEntry struct {
	uuid string
	kind string // "user" | "assistant" | "tool_result" | "rejected_tool" | "interrupted_user" | "interrupted_tool_use"
}

// unwindTrailingClaudeAborts mirrors T3 Code's `claudeMessagesBeforeTrailingAborts`:
// strips trailing interrupted user markers, and only unwinds a rejected tool_result + its
// paired assistant message when paired with `[Request interrupted by user for tool use]`.
func unwindTrailingClaudeAborts(stack []transcriptUUIDEntry) []transcriptUUIDEntry {
	for len(stack) > 0 {
		last := stack[len(stack)-1]
		switch last.kind {
		case "interrupted_user":
			stack = stack[:len(stack)-1]
		case "interrupted_tool_use":
			stack = stack[:len(stack)-1]
			if len(stack) > 0 && stack[len(stack)-1].kind == "rejected_tool" {
				stack = stack[:len(stack)-1]
				if len(stack) > 0 && stack[len(stack)-1].kind == "assistant" {
					stack = stack[:len(stack)-1]
				}
			}
		case "rejected_tool":
			// Only unwind a lone trailing rejected_tool if it is immediately at the end of a turn
			// (some Claude CLI versions write the rejection tool_result without the trailing text marker).
			stack = stack[:len(stack)-1]
			if len(stack) > 0 && stack[len(stack)-1].kind == "assistant" {
				stack = stack[:len(stack)-1]
			}
		default:
			return stack
		}
	}
	return stack
}

// ReadClaudeTranscriptTurns reconstructs chronological Kong HydrateTurns from a native
// Claude Code `.jsonl` session transcript, following the active `parentUuid` branch when present,
// preserving exact thought/tool/text interleaving with unique item IDs, supporting string assistant
// content and media-only user turns, filtering hidden/sidechain/synthetic records, and unwinding
// trailing user-aborted tool_result blocks.
func ReadClaudeTranscriptTurns(configDir, nativeSessionID string) ([]HydrateTurn, []string) {
	filePath := locateClaudeTranscriptFile(configDir, nativeSessionID)
	if filePath == "" {
		return nil, nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, nil
	}
	defer f.Close()

	var allRecords []claudeTranscriptLine
	hasParentLinks := false
	byUUID := make(map[string]claudeTranscriptLine)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 32*1024*1024)
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec claudeTranscriptLine
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		if rec.ParentUUID != "" {
			hasParentLinks = true
		}
		if rec.UUID != "" {
			byUUID[rec.UUID] = rec
		}
		allRecords = append(allRecords, rec)
	}

	// Follow the active parentUuid branch from the latest visible user/assistant record so rolled-back
	// branches in the JSONL file are never resurrected.
	var records []claudeTranscriptLine
	if hasParentLinks {
		tipUUID := ""
		for i := len(allRecords) - 1; i >= 0; i-- {
			rec := allRecords[i]
			if isHiddenClaudeTranscriptRecord(rec) || rec.UUID == "" {
				continue
			}
			if rec.Type == "user" || (rec.Type == "assistant" && (rec.Message == nil || !isClaudeSyntheticModel(rec.Message.Model))) {
				tipUUID = rec.UUID
				break
			}
		}
		if tipUUID != "" {
			activeUUIDs := make(map[string]bool)
			cur := tipUUID
			for cur != "" && !activeUUIDs[cur] {
				activeUUIDs[cur] = true
				rec, ok := byUUID[cur]
				if !ok {
					break
				}
				cur = rec.ParentUUID
			}
			records = make([]claudeTranscriptLine, 0, len(activeUUIDs))
			for _, rec := range allRecords {
				if rec.UUID != "" {
					if activeUUIDs[rec.UUID] {
						records = append(records, rec)
					}
				} else if rec.ParentUUID == "" || activeUUIDs[rec.ParentUUID] {
					records = append(records, rec)
				}
			}
		} else {
			records = allRecords
		}
	} else {
		records = allRecords
	}

	var (
		turns        []HydrateTurn
		turnHeadUUID []string // last non-interrupted message UUID per turn (for resumeSessionAt)
		curTurn      *HydrateTurn
		curUUIDStack []transcriptUUIDEntry
		toolIndex    = make(map[string]int)
		itemSeq      int
	)

	flushTurn := func() {
		if curTurn == nil {
			return
		}
		if curTurn.Status == "" {
			curTurn.Status = "completed"
		}
		if curTurn.DurationMs <= 0 && curTurn.StartedAtMs > 0 && curTurn.CompletedAtMs > curTurn.StartedAtMs {
			curTurn.DurationMs = curTurn.CompletedAtMs - curTurn.StartedAtMs
		}
		unwound := unwindTrailingClaudeAborts(curUUIDStack)
		head := ""
		for i := len(unwound) - 1; i >= 0; i-- {
			if unwound[i].uuid != "" {
				head = unwound[i].uuid
				break
			}
		}
		turns = append(turns, *curTurn)
		turnHeadUUID = append(turnHeadUUID, head)
		curTurn = nil
		curUUIDStack = nil
		toolIndex = make(map[string]int)
	}

	for _, rec := range records {
		tsMs := int64(0)
		if rec.Timestamp != "" {
			if t, pErr := time.Parse(time.RFC3339Nano, rec.Timestamp); pErr == nil {
				tsMs = t.UnixMilli()
			}
		}

		switch rec.Type {
		case "user":
			if isHiddenClaudeTranscriptRecord(rec) || rec.Message == nil {
				continue
			}
			trimmedContent := bytes.TrimSpace(rec.Message.Content)
			if len(trimmedContent) == 0 {
				continue
			}
			if trimmedContent[0] == '[' {
				var blocks []struct {
					Type      string          `json:"type"`
					ToolUseID string          `json:"tool_use_id"`
					Text      string          `json:"text"`
					Content   json.RawMessage `json:"content"`
					IsError   bool            `json:"is_error"`
				}
				if json.Unmarshal(trimmedContent, &blocks) == nil {
					hasToolResult := false
					hasRejectedTool := false
					hasMedia := false
					var userTexts []string
					for _, blk := range blocks {
						switch blk.Type {
						case "tool_result":
							hasToolResult = true
							outText := extractClaudeTranscriptContent(blk.Content)
							if blk.IsError && strings.HasPrefix(strings.TrimSpace(outText), claudeToolRejectedPrefix) {
								hasRejectedTool = true
							}
							if curTurn != nil {
								if tsMs > curTurn.CompletedAtMs {
									curTurn.CompletedAtMs = tsMs
								}
								if idx, ok := toolIndex[blk.ToolUseID]; ok && idx < len(curTurn.Items) {
									curTurn.Items[idx].Output = outText
									if tsMs > 0 {
										curTurn.Items[idx].CompletedAtMs = tsMs
										if curTurn.Items[idx].StartedAtMs > 0 && tsMs > curTurn.Items[idx].StartedAtMs {
											curTurn.Items[idx].DurationMs = tsMs - curTurn.Items[idx].StartedAtMs
										}
									}
									if blk.IsError {
										curTurn.Items[idx].Status = "failed"
									} else {
										curTurn.Items[idx].Status = "completed"
									}
								}
							}
						case "text":
							if strings.TrimSpace(blk.Text) != "" {
								userTexts = append(userTexts, blk.Text)
							}
						case "image", "document":
							hasMedia = true
						}
					}
					if hasToolResult {
						kind := "tool_result"
						if hasRejectedTool {
							kind = "rejected_tool"
						}
						curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: kind})
						// If the same user message also carries `[Request interrupted by user for tool use]`, record it too.
						for _, ut := range userTexts {
							if isClaudeInterruptedToolUseText(ut) {
								curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
							}
						}
						continue
					}
					joined := cleanClaudeTranscriptUserText(strings.Join(userTexts, "\n"))
					if isClaudeInterruptedToolUseText(joined) {
						curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
						continue
					}
					if isClaudeInterruptedUserText(joined) {
						curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_user"})
						continue
					}
					joined, media := parseClaudeAttachedFilesPrompt(joined)
					if joined == "" && !hasMedia && len(media) == 0 {
						continue
					}
					flushTurn()
					itemSeq++
					turnID := rec.UUID
					if turnID == "" {
						turnID = fmt.Sprintf("claude-hist-%d-%d", tsMs, itemSeq)
					}
					curTurn = &HydrateTurn{
						TurnID:      turnID,
						Status:      "completed",
						StartedAtMs: tsMs,
						Items: []TurnItem{{
							ID:          fmt.Sprintf("%s-user-%d", turnID, itemSeq),
							Kind:        "user",
							Text:        joined,
							Media:       media,
							StartedAtMs: tsMs,
							Status:      "completed",
						}},
					}
					if rec.UUID != "" {
						curUUIDStack = []transcriptUUIDEntry{{uuid: rec.UUID, kind: "user"}}
					}
					continue
				}
			}
			if trimmedContent[0] == '"' {
				var txt string
				if json.Unmarshal(trimmedContent, &txt) == nil {
					txt = cleanClaudeTranscriptUserText(txt)
					if isClaudeInterruptedToolUseText(txt) {
						curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
						continue
					}
					if isClaudeInterruptedUserText(txt) {
						curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_user"})
						continue
					}
					txt, media := parseClaudeAttachedFilesPrompt(txt)
					if txt == "" && len(media) == 0 {
						continue
					}
					flushTurn()
					itemSeq++
					turnID := rec.UUID
					if turnID == "" {
						turnID = fmt.Sprintf("claude-hist-%d-%d", tsMs, itemSeq)
					}
					curTurn = &HydrateTurn{
						TurnID:      turnID,
						Status:      "completed",
						StartedAtMs: tsMs,
						Items: []TurnItem{{
							ID:          fmt.Sprintf("%s-user-%d", turnID, itemSeq),
							Kind:        "user",
							Text:        txt,
							Media:       media,
							StartedAtMs: tsMs,
							Status:      "completed",
						}},
					}
					if rec.UUID != "" {
						curUUIDStack = []transcriptUUIDEntry{{uuid: rec.UUID, kind: "user"}}
					}
				}
			}

		case "assistant":
			if isHiddenClaudeTranscriptRecord(rec) || rec.Message == nil || isClaudeSyntheticModel(rec.Message.Model) {
				continue
			}
			if curTurn == nil {
				itemSeq++
				curTurn = &HydrateTurn{
					TurnID:      firstNonEmptyString(rec.UUID, fmt.Sprintf("claude-hist-turn-%d", itemSeq)),
					Status:      "completed",
					StartedAtMs: tsMs,
				}
			}
			if tsMs > curTurn.CompletedAtMs {
				curTurn.CompletedAtMs = tsMs
			}
			if rec.UUID != "" {
				curUUIDStack = append(curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "assistant"})
			}
			trimmedContent := bytes.TrimSpace(rec.Message.Content)
			if len(trimmedContent) == 0 {
				continue
			}
			// Support string assistant content as well as content-block arrays.
			if trimmedContent[0] == '"' {
				var s string
				if json.Unmarshal(trimmedContent, &s) == nil && strings.TrimSpace(s) != "" {
					itemSeq++
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:            fmt.Sprintf("%s-assistant-%d", curTurn.TurnID, itemSeq),
						Kind:          "assistant",
						Text:          s,
						StartedAtMs:   tsMs,
						CompletedAtMs: tsMs,
						Status:        "completed",
					})
				}
				continue
			}
			var blocks []struct {
				Type     string          `json:"type"`
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
			}
			if json.Unmarshal(trimmedContent, &blocks) != nil {
				continue
			}
			for _, blk := range blocks {
				itemSeq++
				switch blk.Type {
				case "thinking":
					if strings.TrimSpace(blk.Thinking) == "" {
						continue
					}
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:          firstNonEmptyString(blk.ID, fmt.Sprintf("%s-thought-%d", curTurn.TurnID, itemSeq)),
						Kind:        "thought",
						ThoughtText: blk.Thinking,
						StartedAtMs: tsMs,
						Status:      "completed",
					})
				case "text":
					if strings.TrimSpace(blk.Text) == "" {
						continue
					}
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:            firstNonEmptyString(blk.ID, fmt.Sprintf("%s-assistant-%d", curTurn.TurnID, itemSeq)),
						Kind:          "assistant",
						Text:          blk.Text,
						StartedAtMs:   tsMs,
						CompletedAtMs: tsMs,
						Status:        "completed",
					})
				case "tool_use":
					kind := "mcp_tool"
					cmdStr := ""
					switch strings.ToLower(blk.Name) {
					case "bash":
						kind = "command"
						var in struct {
							Command string `json:"command"`
						}
						if json.Unmarshal(blk.Input, &in) == nil {
							cmdStr = in.Command
						}
					case "edit", "write", "multiedit", "notebookedit":
						kind = "file_change"
					case "websearch", "webfetch":
						kind = "web_search"
					}
					toolID := firstNonEmptyString(blk.ID, fmt.Sprintf("%s-tool-%d", curTurn.TurnID, itemSeq))
					toolIndex[toolID] = len(curTurn.Items)
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:          toolID,
						Kind:        kind,
						ToolName:    blk.Name,
						Command:     cmdStr,
						StartedAtMs: tsMs,
						Status:      "completed",
					})
				}
			}

		case "system":
			if rec.Subtype == "compact_boundary" && curTurn != nil {
				itemSeq++
				curTurn.Items = append(curTurn.Items, TurnItem{
					ID:          firstNonEmptyString(rec.UUID, fmt.Sprintf("%s-compact-%d", curTurn.TurnID, itemSeq)),
					Kind:        "compaction",
					StartedAtMs: tsMs,
					Status:      "completed",
				})
			}
		}
	}
	flushTurn()
	return turns, turnHeadUUID
}

func extractClaudeTranscriptContent(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" && (p.Type == "" || p.Type == "text") {
					lines = append(lines, p.Text)
				}
			}
			return strings.Join(lines, "\n")
		}
	}
	return string(trimmed)
}

// ResolveClaudeResumeSessionAt returns the last non-interrupted message UUID preceding the
// rolled-back turns (matching T3 Code's claudeResumeSessionAt).
func ResolveClaudeResumeSessionAt(configDir, nativeSessionID string, keepTurns int) string {
	_, heads := ReadClaudeTranscriptTurns(configDir, nativeSessionID)
	if keepTurns <= 0 || len(heads) == 0 {
		return ""
	}
	if keepTurns > len(heads) {
		keepTurns = len(heads)
	}
	for i := keepTurns - 1; i >= 0; i-- {
		if id := strings.TrimSpace(heads[i]); id != "" {
			return id
		}
	}
	return ""
}

// TranscriptHasUnseenMessages inspects the tail of a Claude `.jsonl` transcript (2 MiB,
// widening to 32 MiB if anchor is not in the last 2 MiB) to detect messages appended outside
// Kong (e.g. via `claude --resume` in a terminal), matching T3 Code #38528.
// Ignores trailing incomplete lines (without `\n`) and trailing aborted/interrupted user messages.
func TranscriptHasUnseenMessages(configDir, nativeSessionID string, emittedUUIDs map[string]struct{}) bool {
	if len(emittedUUIDs) == 0 {
		return false
	}
	filePath := locateClaudeTranscriptFile(configDir, nativeSessionID)
	if filePath == "" {
		return false
	}
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}

	checkWindow := func(windowBytes int64) (anchored bool, unseen bool) {
		size := info.Size()
		start := int64(0)
		if size > windowBytes {
			start = size - windowBytes
		}
		if _, sErr := f.Seek(start, io.SeekStart); sErr != nil {
			return false, false
		}
		r := bufio.NewReaderSize(f, 64*1024)
		if start > 0 {
			// Skip partial first line when seeking mid-file.
			_, _ = r.ReadBytes('\n')
		}
		var rows []transcriptUUIDEntry
		for {
			line, rErr := r.ReadBytes('\n')
			// Drop trailing incomplete line still being flushed by another process.
			if rErr == io.EOF && len(line) > 0 && line[len(line)-1] != '\n' {
				break
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 && trimmed[0] == '{' {
				var rec claudeTranscriptLine
				if json.Unmarshal(trimmed, &rec) == nil {
					if (rec.Type == "user" || rec.Type == "assistant") && !isHiddenClaudeTranscriptRecord(rec) && rec.UUID != "" {
						if rec.Type == "assistant" && rec.Message != nil && isClaudeSyntheticModel(rec.Message.Model) {
							// skip synthetic error frames
						} else {
							kind := rec.Type
							if rec.Type == "user" && rec.Message != nil {
								txt := extractClaudeTranscriptContent(rec.Message.Content)
								if isClaudeInterruptedToolUseText(txt) {
									kind = "interrupted_tool_use"
								} else if isClaudeInterruptedUserText(txt) {
									kind = "interrupted_user"
								}
							}
							rows = append(rows, transcriptUUIDEntry{uuid: rec.UUID, kind: kind})
						}
					}
				}
			}
			if rErr != nil {
				break
			}
		}
		rows = unwindTrailingClaudeAborts(rows)
		lastAnchorIdx := -1
		for i, row := range rows {
			if _, known := emittedUUIDs[row.uuid]; known {
				lastAnchorIdx = i
			}
		}
		if lastAnchorIdx < 0 {
			return false, false
		}
		return true, lastAnchorIdx < len(rows)-1
	}

	anchored, unseen := checkWindow(claudeTailInitialReadBytes)
	if anchored {
		return unseen
	}
	if info.Size() > claudeTailInitialReadBytes {
		anchored, unseen = checkWindow(claudeTailExpandedReadBytes)
		if anchored {
			return unseen
		}
	}
	return false
}

// ListExternalClaudeTranscripts scans `<configDir>/projects/*/*.jsonl` for Claude Code sessions
// whose working directory (or linked git worktree main checkout root) matches targetCwd.
func ListExternalClaudeTranscripts(configDir, targetCwd string) []ExternalClaudeThreadSummary {
	if strings.TrimSpace(configDir) == "" {
		return nil
	}
	cleanTarget := ""
	targetMainRoot := ""
	if strings.TrimSpace(targetCwd) != "" {
		cleanTarget = filepath.Clean(targetCwd)
		if resolved, err := filepath.EvalSymlinks(cleanTarget); err == nil {
			cleanTarget = resolved
		}
		targetMainRoot = claudeMainCheckoutRoot(cleanTarget)
	}
	projectsDir := filepath.Join(configDir, "projects")
	projEntries, err := os.ReadDir(projectsDir)
	if err != nil {
		return nil
	}
	var out []ExternalClaudeThreadSummary
	for _, pe := range projEntries {
		if !pe.IsDir() {
			continue
		}
		pDir := filepath.Join(projectsDir, pe.Name())
		files, err := os.ReadDir(pDir)
		if err != nil {
			continue
		}
		for _, fe := range files {
			if fe.IsDir() || !strings.HasSuffix(fe.Name(), ".jsonl") {
				continue
			}
			sid := strings.TrimSuffix(fe.Name(), ".jsonl")
			full := filepath.Join(pDir, fe.Name())
			info, stErr := fe.Info()
			if stErr != nil || info.Size() == 0 {
				continue
			}
			summary, ok := inspectClaudeTranscriptHeader(full, sid, info.ModTime().UnixMilli())
			if !ok {
				continue
			}
			if cleanTarget != "" {
				c := filepath.Clean(summary.Cwd)
				if resolved, rErr := filepath.EvalSymlinks(c); rErr == nil {
					c = resolved
				}
				cMain := claudeMainCheckoutRoot(c)
				matches := c == cleanTarget ||
					(targetMainRoot != "" && cMain != "" && targetMainRoot == cMain)
				if !matches {
					continue
				}
			}
			out = append(out, summary)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAtMs > out[j].UpdatedAtMs
	})
	return out
}

// inspectClaudeTranscriptHeader scans the FULL transcript using a byte-level O(1)-memory JSON
// scanner that skips arbitrarily large strings (e.g. multi-MB base64 images) without heap
// allocation, so EOF `customTitle` (`/rename`), `aiTitle`, `model`, and `sessionId` are never missed.
func inspectClaudeTranscriptHeader(filePath, fileSessionID string, modTimeMs int64) (ExternalClaudeThreadSummary, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return ExternalClaudeThreadSummary{}, false
	}
	defer f.Close()

	var (
		sessionID      string
		cwd            string
		customTitle    string
		aiTitle        string
		firstTitle     string
		model          string
		hasRealMsg     bool
		hasNonBareUser bool
		hasRealAssist  bool
	)

	r := bufio.NewReaderSize(f, 32*1024)
	for {
		rec, ok, eof := readProjectedClaudeHeaderLine(r)
		if ok {
			if sessionID == "" && claudeUUIDRE.MatchString(rec.sessionID) {
				sessionID = rec.sessionID
			}
			if cwd == "" && rec.cwd != "" {
				cwd = rec.cwd
			}
			if rec.customTitle != "" {
				customTitle = rec.customTitle
			}
			if rec.aiTitle != "" {
				aiTitle = rec.aiTitle
			}
			if rec.model != "" && !isClaudeSyntheticModel(rec.model) {
				model = rec.model
			}
			if !rec.hidden {
				switch rec.typ {
				case "user":
					cleaned, isBare := cleanClaudeTranscriptUserTextWithKind(rec.userText)
					if cleaned != "" && !isClaudeInterruptedUserText(cleaned) {
						if !isBare {
							hasNonBareUser = true
							hasRealMsg = true
							if firstTitle == "" {
								firstTitle = deriveSessionTitle(cleaned)
							}
						}
					} else if rec.hasMedia {
						hasNonBareUser = true
						hasRealMsg = true
					}
				case "assistant":
					if !isClaudeSyntheticModel(rec.model) {
						hasRealAssist = true
						hasRealMsg = true
					}
				}
			}
		}
		if eof {
			break
		}
	}
	// Reject empty, bare-command-only, or `<synthetic>`-only transcripts.
	if !hasRealMsg || (!hasNonBareUser && !hasRealAssist) {
		return ExternalClaudeThreadSummary{}, false
	}
	effSID := sessionID
	if effSID == "" {
		effSID = fileSessionID
	}
	title := firstNonEmptyString(customTitle, aiTitle, firstTitle)
	return ExternalClaudeThreadSummary{
		SessionID:   effSID,
		Cwd:         cwd,
		Title:       title,
		Model:       model,
		UpdatedAtMs: modTimeMs,
		FilePath:    filePath,
	}, true
}

type projectedHeaderLine struct {
	typ         string
	sessionID   string
	cwd         string
	customTitle string
	aiTitle     string
	model       string
	userText    string
	hasMedia    bool
	hidden      bool
}

// Byte-level O(1)-memory JSON line projector: skips huge base64 strings directly from *bufio.Reader
// without allocating them on the Go heap (unlike encoding/json.Decoder.Token which allocates strings).
type jsonLineScanner struct {
	r   *bufio.Reader
	eof bool
	eol bool
}

func (s *jsonLineScanner) readByte() (byte, bool) {
	if s.eol || s.eof {
		return 0, false
	}
	b, err := s.r.ReadByte()
	if err != nil {
		s.eof = true
		s.eol = true
		return 0, false
	}
	if b == '\n' {
		s.eol = true
		return 0, false
	}
	return b, true
}

func (s *jsonLineScanner) unreadByte() {
	if !s.eol && !s.eof {
		_ = s.r.UnreadByte()
	}
}

func (s *jsonLineScanner) drainLine() {
	for !s.eol && !s.eof {
		_, _ = s.readByte()
	}
}

func (s *jsonLineScanner) skipWS() (byte, bool) {
	for {
		b, ok := s.readByte()
		if !ok {
			return 0, false
		}
		if b == ' ' || b == '\t' || b == '\r' {
			continue
		}
		return b, true
	}
}

// readString reads a JSON string up to maxBytes (dropping excess bytes in O(1) memory).
// Expects the opening '"' to have already been consumed.
func (s *jsonLineScanner) readString(maxBytes int) (string, bool) {
	var buf []byte
	if maxBytes > 0 {
		buf = make([]byte, 0, min(maxBytes, 256))
	}
	truncated := false
	for {
		b, ok := s.readByte()
		if !ok {
			return "", false
		}
		if b == '"' {
			if maxBytes <= 0 {
				return "", true
			}
			if !truncated {
				// Use json.Unmarshal on the quoted slice for exact UTF-8 / \uXXXX handling.
				quoted := make([]byte, 0, len(buf)+2)
				quoted = append(quoted, '"')
				quoted = append(quoted, buf...)
				quoted = append(quoted, '"')
				var out string
				if json.Unmarshal(quoted, &out) == nil {
					return out, true
				}
			}
			return string(buf), true
		}
		if b == '\\' {
			esc, ok := s.readByte()
			if !ok {
				return "", false
			}
			if maxBytes > 0 && !truncated {
				if len(buf)+2 <= maxBytes {
					buf = append(buf, '\\', esc)
				} else {
					truncated = true
				}
			}
			continue
		}
		if maxBytes > 0 && !truncated {
			if len(buf) < maxBytes {
				buf = append(buf, b)
			} else {
				truncated = true
			}
		}
	}
}

// skipValue skips any JSON value in O(1) memory without heap allocation.
func (s *jsonLineScanner) skipValue(first byte) bool {
	switch first {
	case '"':
		_, ok := s.readString(0)
		return ok
	case '{', '[':
		depth := 1
		for depth > 0 {
			b, ok := s.readByte()
			if !ok {
				return false
			}
			switch b {
			case '"':
				if _, sok := s.readString(0); !sok {
					return false
				}
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		return true
	default:
		// number, true, false, null
		for {
			b, ok := s.readByte()
			if !ok {
				return true
			}
			if b == ',' || b == '}' || b == ']' || b == ' ' || b == '\t' || b == '\r' {
				s.unreadByte()
				return true
			}
		}
	}
}

func (s *jsonLineScanner) readBool(first byte) (bool, bool) {
	if first == 't' {
		for _, want := range []byte("rue") {
			b, ok := s.readByte()
			if !ok || b != want {
				return false, false
			}
		}
		return true, true
	}
	if first == 'f' {
		for _, want := range []byte("alse") {
			b, ok := s.readByte()
			if !ok || b != want {
				return false, false
			}
		}
		return false, true
	}
	return false, s.skipValue(first)
}

func readProjectedClaudeHeaderLine(r *bufio.Reader) (projectedHeaderLine, bool, bool) {
	// Skip leading whitespace / blank lines.
	for {
		b, err := r.ReadByte()
		if err != nil {
			return projectedHeaderLine{}, false, true
		}
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			continue
		}
		if b != '{' {
			for {
				c, lErr := r.ReadByte()
				if lErr != nil {
					return projectedHeaderLine{}, false, true
				}
				if c == '\n' {
					break
				}
			}
			return projectedHeaderLine{}, false, false
		}
		break
	}

	sc := &jsonLineScanner{r: r}
	var out projectedHeaderLine
	const maxFieldBytes = 4096

	for {
		b, ok := sc.skipWS()
		if !ok || b == '}' {
			break
		}
		if b == ',' {
			continue
		}
		if b != '"' {
			sc.drainLine()
			break
		}
		key, kok := sc.readString(128)
		if !kok {
			sc.drainLine()
			break
		}
		colon, cok := sc.skipWS()
		if !cok || colon != ':' {
			sc.drainLine()
			break
		}
		valStart, vok := sc.skipWS()
		if !vok {
			sc.drainLine()
			break
		}
		switch key {
		case "type":
			if valStart == '"' {
				if v, sok := sc.readString(64); sok {
					out.typ = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "sessionId":
			if valStart == '"' {
				if v, sok := sc.readString(128); sok {
					out.sessionID = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "cwd":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.cwd = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "customTitle":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.customTitle = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "aiTitle":
			if valStart == '"' {
				if v, sok := sc.readString(maxFieldBytes); sok {
					out.aiTitle = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "isMeta", "isSidechain", "isCompactSummary":
			if bv, bok := sc.readBool(valStart); bok && bv {
				out.hidden = true
			}
		case "message":
			if valStart == '{' {
				scanProjectedMessageObject(sc, &out)
			} else {
				sc.skipValue(valStart)
			}
		default:
			if !sc.skipValue(valStart) {
				sc.drainLine()
				return out, out.typ != "" || out.cwd != "" || out.customTitle != "" || out.aiTitle != "", sc.eof
			}
		}
	}
	sc.drainLine()
	return out, out.typ != "" || out.cwd != "" || out.customTitle != "" || out.aiTitle != "", sc.eof
}

func scanProjectedMessageObject(sc *jsonLineScanner, out *projectedHeaderLine) {
	for {
		b, ok := sc.skipWS()
		if !ok || b == '}' {
			return
		}
		if b == ',' {
			continue
		}
		if b != '"' {
			return
		}
		key, kok := sc.readString(64)
		if !kok {
			return
		}
		colon, cok := sc.skipWS()
		if !cok || colon != ':' {
			return
		}
		valStart, vok := sc.skipWS()
		if !vok {
			return
		}
		switch key {
		case "model":
			if valStart == '"' {
				if v, sok := sc.readString(256); sok {
					out.model = strings.TrimSpace(v)
				}
			} else {
				sc.skipValue(valStart)
			}
		case "content":
			if valStart == '"' {
				if v, sok := sc.readString(4096); sok {
					out.userText = v
				}
			} else if valStart == '[' {
				scanProjectedMessageContentArray(sc, out)
			} else {
				sc.skipValue(valStart)
			}
		default:
			if !sc.skipValue(valStart) {
				return
			}
		}
	}
}

func scanProjectedMessageContentArray(sc *jsonLineScanner, out *projectedHeaderLine) {
	var texts []string
	for {
		b, ok := sc.skipWS()
		if !ok || b == ']' {
			break
		}
		if b == ',' {
			continue
		}
		if b != '{' {
			if !sc.skipValue(b) {
				break
			}
			continue
		}
		var bType, bText string
		for {
			kb, kok := sc.skipWS()
			if !kok || kb == '}' {
				break
			}
			if kb == ',' {
				continue
			}
			if kb != '"' {
				break
			}
			key, keok := sc.readString(64)
			if !keok {
				break
			}
			colon, cok := sc.skipWS()
			if !cok || colon != ':' {
				break
			}
			valStart, vok := sc.skipWS()
			if !vok {
				break
			}
			switch key {
			case "type":
				if valStart == '"' {
					if v, sok := sc.readString(64); sok {
						bType = v
					}
				} else {
					sc.skipValue(valStart)
				}
			case "text":
				if valStart == '"' {
					if v, sok := sc.readString(4096); sok {
						bText = v
					}
				} else {
					sc.skipValue(valStart)
				}
			default:
				// Skip `source.data` base64 payloads directly in O(1) memory!
				if !sc.skipValue(valStart) {
					return
				}
			}
		}
		if bType == "text" && strings.TrimSpace(bText) != "" {
			texts = append(texts, bText)
		} else if bType == "image" || bType == "document" {
			out.hasMedia = true
		}
	}
	if len(texts) > 0 {
		out.userText = strings.Join(texts, "\n")
	}
}

var _ = strconv.Itoa
