//go:build !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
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
	claudeLeadingUIBlockRE = regexp.MustCompile(`(?s)^<(local-command-stdout|local-command-stderr|local-command-caveat|bash-stdout|bash-stderr|task-notification|system-reminder)>`)
	claudeBashStderrJoinRE = regexp.MustCompile(`(?s)</bash-stdout>\s*<bash-stderr>`)
	claudeBashInputStartRE = regexp.MustCompile(`(?s)^\s*<bash-input>\s*(.*?)\s*</bash-input>\s*$`)
	claudeCmdBlockTagRE    = regexp.MustCompile(`(?s)^<command-(name|message|args)>`)
	claudeCmdNameRE        = regexp.MustCompile(`(?s)<command-name>\s*(.*?)\s*</command-name>`)
	claudeCmdMessageRE     = regexp.MustCompile(`(?s)<command-message>\s*(.*?)\s*</command-message>`)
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
	Type              string `json:"type"`
	Subtype           string `json:"subtype,omitempty"`
	UUID              string `json:"uuid,omitempty"`
	ParentUUID        string `json:"parentUuid,omitempty"`
	LogicalParentUUID string `json:"logicalParentUuid,omitempty"`
	SessionID         string `json:"sessionId,omitempty"`
	Cwd               string `json:"cwd,omitempty"`
	Timestamp         string `json:"timestamp,omitempty"`
	IsMeta            bool   `json:"isMeta,omitempty"`
	IsSidechain       bool   `json:"isSidechain,omitempty"`
	IsCompactSummary  bool   `json:"isCompactSummary,omitempty"`
	IsQueuedCommand   bool   `json:"isQueuedCommand,omitempty"`
	CustomTitle       string `json:"customTitle,omitempty"`
	AITitle           string `json:"aiTitle,omitempty"`
	Message           *struct {
		ID      string          `json:"id,omitempty"`
		Role    string          `json:"role"`
		Model   string          `json:"model,omitempty"`
		Content json.RawMessage `json:"content"`
	} `json:"message,omitempty"`
	onSpine bool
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

func leadingClaudeBlockEnd(text string, openRE *regexp.Regexp) int {
	pos := 0
	for pos < len(text) {
		loc := openRE.FindStringSubmatchIndex(text[pos:])
		if len(loc) < 4 || loc[0] != 0 {
			break
		}
		tag := text[pos+loc[2] : pos+loc[3]]
		closeTag := "</" + tag + ">"
		if openRE == claudeCmdBlockTagRE {
			closeTag = "</command-" + tag + ">"
		}
		afterOpen := pos + loc[1]
		closeRel := strings.Index(text[afterOpen:], closeTag)
		if closeRel < 0 {
			break
		}
		pos = afterOpen + closeRel + len(closeTag)
		for pos < len(text) && (text[pos] == ' ' || text[pos] == '\t' || text[pos] == '\r' || text[pos] == '\n') {
			pos++
		}
	}
	return pos
}

func isClaudeShellOutputEnvelope(text string) bool {
	if strings.HasPrefix(text, "<bash-stderr>") {
		return strings.HasSuffix(text, "</bash-stderr>")
	}
	if !strings.HasPrefix(text, "<bash-stdout>") {
		return false
	}
	return strings.HasSuffix(text, "</bash-stdout>") ||
		(strings.HasSuffix(text, "</bash-stderr>") && claudeBashStderrJoinRE.MatchString(text))
}

// cleanClaudeTranscriptUserTextWithKind strips Claude CLI UI wrappers (<task-notification>, <local-command-*>,
// <bash-stdout/stderr>) while preserving user prose after leading output blocks (#42674), and converts
// anchored <bash-input> / <command-name> into readable !cmd / /cmd forms.
func cleanClaudeTranscriptUserTextWithKind(raw string) (cleaned string, isBareCommand bool) {
	s := strings.TrimSpace(raw)
	if s == "" || isClaudeInterruptedUserText(s) {
		return "", false
	}
	outputEnd := leadingClaudeBlockEnd(s, claudeLeadingUIBlockRE)
	if outputEnd == len(s) || isClaudeShellOutputEnvelope(s) {
		return "", false
	}
	rem := strings.TrimSpace(s[outputEnd:])
	if rem == "" || isClaudeInterruptedUserText(rem) {
		return "", false
	}
	if m := claudeBashInputStartRE.FindStringSubmatch(rem); len(m) == 2 {
		cmd := strings.TrimSpace(m[1])
		if cmd != "" {
			return "!" + cmd, false
		}
	}
	if (strings.HasPrefix(rem, "<command-name>") || strings.HasPrefix(rem, "<command-message>")) &&
		leadingClaudeBlockEnd(rem, claudeCmdBlockTagRE) == len(rem) {
		name := ""
		if m := claudeCmdNameRE.FindStringSubmatch(rem); len(m) == 2 {
			name = strings.TrimSpace(m[1])
		}
		if name == "" {
			if m := claudeCmdMessageRE.FindStringSubmatch(rem); len(m) == 2 {
				name = strings.TrimSpace(m[1])
			}
		}
		if name != "" {
			if !strings.HasPrefix(name, "/") {
				name = "/" + name
			}
			args := ""
			if am := claudeCmdArgsRE.FindStringSubmatch(rem); len(am) == 2 {
				args = strings.TrimSpace(am[1])
			}
			if args != "" {
				return name + " " + args, false
			}
			return name, true
		}
	}
	out := strings.TrimSpace(claudeUIOutputTagRE.ReplaceAllString(rem, ""))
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

type transcriptUUIDEntry struct {
	uuid string
	kind string // "user" | "assistant" | "tool_result" | "rejected_tool" | "interrupted_user" | "interrupted_tool_use"
}

// unwindTrailingClaudeAborts mirrors T3 Code's `claudeMessagesBeforeTrailingAborts` and
// `claudeResumeSessionAt`: strips trailing interrupted user markers, only unwinds a rejected
// tool_result + its paired assistant message when paired with `[Request interrupted by user for tool use]`,
// and steps past trailing `isQueuedCommand` entries when selecting the resume UUID (#47447).
func unwindTrailingClaudeAborts(stack []transcriptUUIDEntry) []transcriptUUIDEntry {
	startLen := len(stack)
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
			if len(stack) < startLen {
				for len(stack) > 0 && stack[len(stack)-1].kind == "queued_command" {
					stack = stack[:len(stack)-1]
				}
			}
			return stack
		}
	}
	return stack
}

type claudeTranscriptParseState struct {
	turns        []agentproto.HydrateTurn
	turnHeadUUID []string
	turnUUIDs    []map[string]bool // every message of the turn, for finding it by ID
	curTurn      *agentproto.HydrateTurn
	curUUIDStack []transcriptUUIDEntry
	toolIndex    map[string]int
	itemSeq      int
}

func (st *claudeTranscriptParseState) flushTurn() {
	if st.curTurn == nil {
		return
	}
	if st.curTurn.Status == "" {
		st.curTurn.Status = "completed"
	}
	if st.curTurn.DurationMs <= 0 && st.curTurn.StartedAtMs > 0 && st.curTurn.CompletedAtMs > st.curTurn.StartedAtMs {
		st.curTurn.DurationMs = st.curTurn.CompletedAtMs - st.curTurn.StartedAtMs
	}
	own := make(map[string]bool, len(st.curUUIDStack))
	for _, e := range st.curUUIDStack {
		if e.uuid != "" {
			own[e.uuid] = true
		}
	}
	unwound := unwindTrailingClaudeAborts(st.curUUIDStack)
	for len(unwound) > 0 && unwound[len(unwound)-1].kind == "queued_command" {
		unwound = unwound[:len(unwound)-1]
	}
	head := ""
	for i := len(unwound) - 1; i >= 0; i-- {
		if unwound[i].uuid != "" {
			head = unwound[i].uuid
			break
		}
	}
	st.turns = append(st.turns, *st.curTurn)
	st.turnHeadUUID = append(st.turnHeadUUID, head)
	st.turnUUIDs = append(st.turnUUIDs, own)
	st.curTurn = nil
	st.curUUIDStack = nil
	st.toolIndex = make(map[string]int)
}

func readActiveClaudeTranscriptRecords(configDir, nativeSessionID string) []claudeTranscriptLine {
	filePath := locateClaudeTranscriptFile(configDir, nativeSessionID)
	if filePath == "" {
		return nil
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var allRecords []claudeTranscriptLine
	hasParentLinks := false
	byUUID := make(map[string]claudeTranscriptLine)

	r := bufio.NewReaderSize(f, 64*1024)
	for {
		line, rErr := r.ReadBytes('\n')
		raw := bytes.TrimSpace(line)
		if len(raw) > 0 && raw[0] == '{' {
			var rec claudeTranscriptLine
			if json.Unmarshal(raw, &rec) == nil {
				if rec.ParentUUID != "" || rec.LogicalParentUUID != "" {
					hasParentLinks = true
				}
				if rec.UUID != "" {
					byUUID[rec.UUID] = rec
				}
				allRecords = append(allRecords, rec)
			}
		}
		if rErr != nil {
			break
		}
	}
	return resolveActiveClaudeTranscriptRecords(allRecords, byUUID, hasParentLinks)
}

func resolveActiveClaudeTranscriptRecords(allRecords []claudeTranscriptLine, byUUID map[string]claudeTranscriptLine, hasParentLinks bool) []claudeTranscriptLine {
	if !hasParentLinks {
		for i := range allRecords {
			allRecords[i].onSpine = true
		}
		return allRecords
	}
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
	if tipUUID == "" {
		for i := range allRecords {
			allRecords[i].onSpine = true
		}
		return allRecords
	}
	spineUUIDs := make(map[string]bool)
	cur := tipUUID
	for cur != "" && !spineUUIDs[cur] {
		spineUUIDs[cur] = true
		rec, ok := byUUID[cur]
		if !ok {
			break
		}
		cur = rec.ParentUUID
		if cur == "" {
			cur = rec.LogicalParentUUID
		}
	}
	includedUUIDs := make(map[string]bool, len(spineUUIDs))
	for id := range spineUUIDs {
		includedUUIDs[id] = true
	}

	activeAssistantMsgIDs := make(map[string]bool)
	for _, rec := range allRecords {
		if rec.UUID == "" || !spineUUIDs[rec.UUID] || rec.Type != "assistant" || isHiddenClaudeTranscriptRecord(rec) {
			continue
		}
		if rec.Message != nil && !isClaudeSyntheticModel(rec.Message.Model) && rec.Message.ID != "" {
			activeAssistantMsgIDs[rec.Message.ID] = true
		}
	}
	if len(activeAssistantMsgIDs) > 0 {
		for _, rec := range allRecords {
			if rec.Type != "assistant" || isHiddenClaudeTranscriptRecord(rec) || rec.UUID == "" || rec.Message == nil {
				continue
			}
			if !isClaudeSyntheticModel(rec.Message.Model) && rec.Message.ID != "" && activeAssistantMsgIDs[rec.Message.ID] {
				includedUUIDs[rec.UUID] = true
			}
		}
	}

	activeToolUseIDs := collectClaudeToolUseIDs(allRecords, includedUUIDs)
	if len(activeToolUseIDs) > 0 {
		for _, rec := range allRecords {
			if rec.Type != "user" || isHiddenClaudeTranscriptRecord(rec) || rec.UUID == "" || includedUUIDs[rec.UUID] {
				continue
			}
			if rec.Message == nil || rec.ParentUUID == "" || !includedUUIDs[rec.ParentUUID] {
				continue
			}
			if claudeUserRecordMatchesActiveToolUse(rec.Message.Content, activeToolUseIDs) {
				includedUUIDs[rec.UUID] = true
			}
		}
	}

	records := make([]claudeTranscriptLine, 0, len(includedUUIDs))
	for _, rec := range allRecords {
		if rec.UUID != "" {
			if includedUUIDs[rec.UUID] {
				rec.onSpine = spineUUIDs[rec.UUID]
				records = append(records, rec)
			}
		} else if rec.ParentUUID == "" || includedUUIDs[rec.ParentUUID] {
			rec.onSpine = rec.ParentUUID == "" || spineUUIDs[rec.ParentUUID]
			records = append(records, rec)
		}
	}
	return records
}

func collectClaudeToolUseIDs(allRecords []claudeTranscriptLine, includedUUIDs map[string]bool) map[string]bool {
	toolUseIDs := make(map[string]bool)
	for _, rec := range allRecords {
		if rec.Type != "assistant" || isHiddenClaudeTranscriptRecord(rec) || rec.UUID == "" || !includedUUIDs[rec.UUID] {
			continue
		}
		if rec.Message == nil || isClaudeSyntheticModel(rec.Message.Model) {
			continue
		}
		trimmed := bytes.TrimSpace(rec.Message.Content)
		if len(trimmed) == 0 || trimmed[0] != '[' {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(trimmed, &blocks) != nil {
			continue
		}
		for _, blk := range blocks {
			if blk.Type == "tool_use" && blk.ID != "" {
				toolUseIDs[blk.ID] = true
			}
		}
	}
	return toolUseIDs
}

func claudeUserRecordMatchesActiveToolUse(raw json.RawMessage, activeToolUseIDs map[string]bool) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return false
	}
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(trimmed, &blocks) != nil {
		return false
	}
	for _, blk := range blocks {
		if blk.Type == "tool_result" && blk.ToolUseID != "" && activeToolUseIDs[blk.ToolUseID] {
			return true
		}
	}
	return false
}

func (st *claudeTranscriptParseState) startUserTurn(uuid, text string, media []agentproto.MediaInput, tsMs int64, onSpine bool) {
	st.flushTurn()
	st.itemSeq++
	turnID := uuid
	if turnID == "" {
		turnID = fmt.Sprintf("claude-hist-%d-%d", tsMs, st.itemSeq)
	}
	st.curTurn = &agentproto.HydrateTurn{
		TurnID:      turnID,
		Status:      "completed",
		StartedAtMs: tsMs,
		Items: []agentproto.TurnItem{{
			ID:          fmt.Sprintf("%s-user-%d", turnID, st.itemSeq),
			Kind:        "user",
			Text:        text,
			Media:       media,
			StartedAtMs: tsMs,
			Status:      "completed",
		}},
	}
	if uuid != "" && onSpine {
		st.curUUIDStack = []transcriptUUIDEntry{{uuid: uuid, kind: "user"}}
	}
}

func (st *claudeTranscriptParseState) applyUserRecord(rec claudeTranscriptLine, tsMs int64) {
	if isHiddenClaudeTranscriptRecord(rec) || rec.Message == nil {
		return
	}
	trimmedContent := bytes.TrimSpace(rec.Message.Content)
	if len(trimmedContent) == 0 {
		return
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
					if st.curTurn != nil {
						if tsMs > st.curTurn.CompletedAtMs {
							st.curTurn.CompletedAtMs = tsMs
						}
						if idx, ok := st.toolIndex[blk.ToolUseID]; ok && idx < len(st.curTurn.Items) {
							st.curTurn.Items[idx].Output = agentsvc.TruncateHeadTailUTF8Bytes(outText, agentsvc.MaxItemOutputBytes)
							if tsMs > 0 {
								st.curTurn.Items[idx].CompletedAtMs = tsMs
								if st.curTurn.Items[idx].StartedAtMs > 0 && tsMs > st.curTurn.Items[idx].StartedAtMs {
									st.curTurn.Items[idx].DurationMs = tsMs - st.curTurn.Items[idx].StartedAtMs
								}
							}
							if blk.IsError {
								st.curTurn.Items[idx].Status = "failed"
							} else {
								st.curTurn.Items[idx].Status = "completed"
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
				if rec.onSpine {
					kind := "tool_result"
					if hasRejectedTool {
						kind = "rejected_tool"
					}
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: kind})
					for _, ut := range userTexts {
						if isClaudeInterruptedToolUseText(ut) {
							st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
						}
					}
				}
				return
			}
			joined := cleanClaudeTranscriptUserText(strings.Join(userTexts, "\n"))
			if isClaudeInterruptedToolUseText(joined) {
				if rec.onSpine {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
				}
				return
			}
			if isClaudeInterruptedUserText(joined) {
				if rec.onSpine {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_user"})
				}
				return
			}
			if rec.IsQueuedCommand {
				if rec.onSpine && st.curTurn != nil && rec.UUID != "" {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "queued_command"})
				}
				return
			}
			joined, media := agentsvc.ParseAttachedFilesPrompt(joined)
			if joined != "" || hasMedia || len(media) > 0 {
				st.startUserTurn(rec.UUID, joined, media, tsMs, rec.onSpine)
			}
			return
		}
	}
	if trimmedContent[0] == '"' {
		var txt string
		if json.Unmarshal(trimmedContent, &txt) == nil {
			txt = cleanClaudeTranscriptUserText(txt)
			if isClaudeInterruptedToolUseText(txt) {
				if rec.onSpine {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_tool_use"})
				}
				return
			}
			if isClaudeInterruptedUserText(txt) {
				if rec.onSpine {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "interrupted_user"})
				}
				return
			}
			if rec.IsQueuedCommand {
				if rec.onSpine && st.curTurn != nil && rec.UUID != "" {
					st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "queued_command"})
				}
				return
			}
			txt, media := agentsvc.ParseAttachedFilesPrompt(txt)
			if txt != "" || len(media) > 0 {
				st.startUserTurn(rec.UUID, txt, media, tsMs, rec.onSpine)
			}
		}
	}
}

func (st *claudeTranscriptParseState) applyAssistantRecord(rec claudeTranscriptLine, tsMs int64) {
	if isHiddenClaudeTranscriptRecord(rec) || rec.Message == nil || isClaudeSyntheticModel(rec.Message.Model) {
		return
	}
	if st.curTurn == nil {
		st.itemSeq++
		st.curTurn = &agentproto.HydrateTurn{
			TurnID:      agentsvc.FirstNonEmptyString(rec.UUID, fmt.Sprintf("claude-hist-turn-%d", st.itemSeq)),
			Status:      "completed",
			StartedAtMs: tsMs,
		}
	}
	if tsMs > st.curTurn.CompletedAtMs {
		st.curTurn.CompletedAtMs = tsMs
	}
	if rec.UUID != "" && rec.onSpine {
		st.curUUIDStack = append(st.curUUIDStack, transcriptUUIDEntry{uuid: rec.UUID, kind: "assistant"})
	}
	trimmedContent := bytes.TrimSpace(rec.Message.Content)
	if len(trimmedContent) == 0 {
		return
	}
	if trimmedContent[0] == '"' {
		var s string
		if json.Unmarshal(trimmedContent, &s) == nil && strings.TrimSpace(s) != "" {
			st.itemSeq++
			st.curTurn.Items = append(st.curTurn.Items, agentproto.TurnItem{
				ID:            fmt.Sprintf("%s-assistant-%d", st.curTurn.TurnID, st.itemSeq),
				Kind:          "assistant",
				Text:          s,
				StartedAtMs:   tsMs,
				CompletedAtMs: tsMs,
				Status:        "completed",
			})
		}
		return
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
		return
	}
	for _, blk := range blocks {
		st.itemSeq++
		switch blk.Type {
		case "thinking":
			if strings.TrimSpace(blk.Thinking) == "" {
				continue
			}
			st.curTurn.Items = append(st.curTurn.Items, agentproto.TurnItem{
				ID:          agentsvc.FirstNonEmptyString(blk.ID, fmt.Sprintf("%s-thought-%d", st.curTurn.TurnID, st.itemSeq)),
				Kind:        "thought",
				ThoughtText: blk.Thinking,
				StartedAtMs: tsMs,
				Status:      "completed",
			})
		case "text":
			if strings.TrimSpace(blk.Text) == "" {
				continue
			}
			st.curTurn.Items = append(st.curTurn.Items, agentproto.TurnItem{
				ID:            agentsvc.FirstNonEmptyString(blk.ID, fmt.Sprintf("%s-assistant-%d", st.curTurn.TurnID, st.itemSeq)),
				Kind:          "assistant",
				Text:          blk.Text,
				StartedAtMs:   tsMs,
				CompletedAtMs: tsMs,
				Status:        "completed",
			})
		case "tool_use":
			toolID := agentsvc.FirstNonEmptyString(blk.ID, fmt.Sprintf("%s-tool-%d", st.curTurn.TurnID, st.itemSeq))
			item, emit, trackResult := buildClaudeTranscriptToolItem(toolID, blk.Name, blk.Input, tsMs)
			if !emit {
				continue
			}
			if trackResult {
				st.toolIndex[toolID] = len(st.curTurn.Items)
			}
			st.curTurn.Items = append(st.curTurn.Items, item)
		}
	}
}

func buildClaudeTranscriptToolItem(toolID, blkName string, rawInput json.RawMessage, tsMs int64) (item agentproto.TurnItem, emit bool, trackResult bool) {
	switch strings.ToLower(strings.TrimSpace(blkName)) {
	case "todowrite":
		var in struct {
			Todos []struct {
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(rawInput, &in) != nil || len(in.Todos) == 0 {
			return agentproto.TurnItem{}, false, false
		}
		var lines []string
		for _, td := range in.Todos {
			c := strings.TrimSpace(td.Content)
			if c == "" {
				continue
			}
			mark := "[ ]"
			switch strings.ToLower(strings.TrimSpace(td.Status)) {
			case "cancelled", "canceled", "skipped":
				continue
			case "completed", "done":
				mark = "[x]"
			case "in_progress", "inprogress", "running":
				mark = "[-]"
			}
			lines = append(lines, "- "+mark+" "+c)
		}
		if len(lines) == 0 {
			return agentproto.TurnItem{}, false, false
		}
		return agentproto.TurnItem{
			ID:            toolID,
			Kind:          "plan",
			Source:        "checklist",
			Text:          strings.Join(lines, "\n"),
			StartedAtMs:   tsMs,
			CompletedAtMs: tsMs,
			Status:        "completed",
		}, true, false
	case "exitplanmode":
		var in struct {
			Plan     string `json:"plan"`
			Markdown string `json:"markdown"`
			Content  string `json:"content"`
		}
		if json.Unmarshal(rawInput, &in) != nil {
			return agentproto.TurnItem{}, false, false
		}
		planMD := agentsvc.FirstNonEmptyString(in.Plan, in.Markdown, in.Content)
		if planMD == "" {
			return agentproto.TurnItem{}, false, false
		}
		return agentproto.TurnItem{
			ID:            toolID,
			Kind:          "plan",
			Source:        "proposed",
			Text:          planMD,
			StartedAtMs:   tsMs,
			CompletedAtMs: tsMs,
			Status:        "completed",
			HasDetail:     true,
		}, true, false
	case "taskcreate", "taskupdate", "tasklist":
		return agentproto.TurnItem{}, false, false
	}

	kind := "mcp_tool"
	cmdStr := ""
	switch strings.ToLower(blkName) {
	case "bash":
		kind = "command"
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(rawInput, &in) == nil {
			cmdStr = in.Command
		}
	case "edit", "write", "multiedit", "notebookedit":
		kind = "file_change"
	case "websearch", "webfetch":
		kind = "web_search"
	}
	return agentproto.TurnItem{
		ID:          toolID,
		Kind:        kind,
		ToolName:    blkName,
		Command:     cmdStr,
		StartedAtMs: tsMs,
		Status:      "completed",
	}, true, true
}

// ReadClaudeTranscriptTurns reconstructs chronological Kong HydrateTurns from a native
// Claude Code `.jsonl` session transcript, following the active `parentUuid` branch when present,
// preserving exact thought/tool/text interleaving with unique item IDs, supporting string assistant
// content and media-only user turns, filtering hidden/sidechain/synthetic records, and unwinding
// trailing user-aborted tool_result blocks.
func ReadClaudeTranscriptTurns(configDir, nativeSessionID string) ([]agentproto.HydrateTurn, []string) {
	st := parseClaudeTranscript(configDir, nativeSessionID)
	return st.turns, st.turnHeadUUID
}

func parseClaudeTranscript(configDir, nativeSessionID string) *claudeTranscriptParseState {
	records := readActiveClaudeTranscriptRecords(configDir, nativeSessionID)
	st := &claudeTranscriptParseState{
		toolIndex: make(map[string]int),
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
			st.applyUserRecord(rec, tsMs)
		case "assistant":
			st.applyAssistantRecord(rec, tsMs)
		case "system":
			if rec.Subtype == "compact_boundary" && st.curTurn != nil {
				st.itemSeq++
				st.curTurn.Items = append(st.curTurn.Items, agentproto.TurnItem{
					ID:          agentsvc.FirstNonEmptyString(rec.UUID, fmt.Sprintf("%s-compact-%d", st.curTurn.TurnID, st.itemSeq)),
					Kind:        "compaction",
					StartedAtMs: tsMs,
					Status:      "completed",
				})
			}
		}
	}
	st.flushTurn()
	return st
}
