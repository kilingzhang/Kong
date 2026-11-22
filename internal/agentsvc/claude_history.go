//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ExternalClaudeThreadSummary describes one Claude Code session discovered under <configDir>/projects/.
type ExternalClaudeThreadSummary struct {
	SessionID   string
	Cwd         string
	Title       string
	UpdatedAtMs int64
	FilePath    string
}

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
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		candidate := filepath.Join(projectsDir, entry.Name(), fileName)
		if info, stErr := os.Stat(candidate); stErr == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

type claudeTranscriptLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype,omitempty"`
	UUID      string `json:"uuid,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	IsMeta    bool   `json:"isMeta,omitempty"`
	Message   *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message,omitempty"`
	ToolUseResult json.RawMessage `json:"toolUseResult,omitempty"`
}

func isClaudeInterruptedUserText(s string) bool {
	t := strings.TrimSpace(s)
	return t == "[Request interrupted by user]" || t == "[Request interrupted by user for tool use]"
}

// ReadClaudeTranscriptTurns reconstructs chronological Kong HydrateTurns from a native
// Claude Code `.jsonl` session transcript, preserving exact thought/tool/text interleaving.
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

	var (
		turns        []HydrateTurn
		turnHeadUUID []string // last non-interrupted message UUID per turn (for resumeSessionAt)
		curTurn      *HydrateTurn
		curHeadUUID  string
		toolIndex    = make(map[string]int) // tool_use_id -> item idx in curTurn.Items
		itemSeq      int
	)

	flushTurn := func() {
		if curTurn == nil {
			return
		}
		if curTurn.Status == "" {
			curTurn.Status = "completed"
		}
		turns = append(turns, *curTurn)
		turnHeadUUID = append(turnHeadUUID, curHeadUUID)
		curTurn = nil
		curHeadUUID = ""
		toolIndex = make(map[string]int)
	}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec claudeTranscriptLine
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		tsMs := int64(0)
		if rec.Timestamp != "" {
			if t, pErr := time.Parse(time.RFC3339Nano, rec.Timestamp); pErr == nil {
				tsMs = t.UnixMilli()
			}
		}

		switch rec.Type {
		case "user":
			if rec.IsMeta || rec.Message == nil {
				continue
			}
			trimmedContent := bytes.TrimSpace(rec.Message.Content)
			if len(trimmedContent) == 0 {
				continue
			}
			// Check if this user record contains tool_result blocks (belongs to current turn).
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
					var userTexts []string
					for _, blk := range blocks {
						if blk.Type == "tool_result" {
							hasToolResult = true
							if curTurn != nil {
								if idx, ok := toolIndex[blk.ToolUseID]; ok && idx < len(curTurn.Items) {
									curTurn.Items[idx].Output = extractClaudeTranscriptContent(blk.Content)
									if blk.IsError {
										curTurn.Items[idx].Status = "failed"
									} else {
										curTurn.Items[idx].Status = "completed"
									}
								}
							}
						} else if blk.Type == "text" && strings.TrimSpace(blk.Text) != "" {
							userTexts = append(userTexts, blk.Text)
						}
					}
					if hasToolResult {
						if rec.UUID != "" {
							curHeadUUID = rec.UUID
						}
						continue
					}
					joined := strings.TrimSpace(strings.Join(userTexts, "\n"))
					if joined == "" || isClaudeInterruptedUserText(joined) {
						continue
					}
					flushTurn()
					turnID := rec.UUID
					if turnID == "" {
						itemSeq++
						turnID = "claude-hist-" + string(rune('0'+itemSeq%10))
					}
					curTurn = &HydrateTurn{
						TurnID:      turnID,
						Status:      "completed",
						StartedAtMs: tsMs,
						Items: []TurnItem{{
							ID:     turnID + "-user",
							Kind:   "user",
							Text:   joined,
							Status: "completed",
						}},
					}
					curHeadUUID = rec.UUID
					continue
				}
			}
			if trimmedContent[0] == '"' {
				var txt string
				if json.Unmarshal(trimmedContent, &txt) == nil {
					txt = strings.TrimSpace(txt)
					if txt == "" || isClaudeInterruptedUserText(txt) {
						continue
					}
					flushTurn()
					itemSeq++
					turnID := rec.UUID
					if turnID == "" {
						turnID = "claude-hist-" + time.UnixMilli(tsMs).Format("150405.000")
					}
					curTurn = &HydrateTurn{
						TurnID:      turnID,
						Status:      "completed",
						StartedAtMs: tsMs,
						Items: []TurnItem{{
							ID:     turnID + "-user",
							Kind:   "user",
							Text:   txt,
							Status: "completed",
						}},
					}
					curHeadUUID = rec.UUID
				}
			}

		case "assistant":
			if rec.Message == nil {
				continue
			}
			if curTurn == nil {
				itemSeq++
				curTurn = &HydrateTurn{
					TurnID:      firstNonEmptyString(rec.UUID, "claude-hist-turn"),
					Status:      "completed",
					StartedAtMs: tsMs,
				}
			}
			if tsMs > 0 {
				curTurn.CompletedAtMs = tsMs
			}
			if rec.UUID != "" {
				curHeadUUID = rec.UUID
			}
			var blocks []struct {
				Type     string          `json:"type"`
				ID       string          `json:"id"`
				Name     string          `json:"name"`
				Input    json.RawMessage `json:"input"`
				Text     string          `json:"text"`
				Thinking string          `json:"thinking"`
			}
			if json.Unmarshal(rec.Message.Content, &blocks) != nil {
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
						ID:          firstNonEmptyString(blk.ID, curTurn.TurnID+"-thought"),
						Kind:        "thought",
						ThoughtText: blk.Thinking,
						Status:      "completed",
					})
				case "text":
					if strings.TrimSpace(blk.Text) == "" {
						continue
					}
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:     firstNonEmptyString(blk.ID, curTurn.TurnID+"-assistant"),
						Kind:   "assistant",
						Text:   blk.Text,
						Status: "completed",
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
					toolID := firstNonEmptyString(blk.ID, curTurn.TurnID+"-tool")
					toolIndex[toolID] = len(curTurn.Items)
					curTurn.Items = append(curTurn.Items, TurnItem{
						ID:       toolID,
						Kind:     kind,
						ToolName: blk.Name,
						Command:  cmdStr,
						Status:   "completed",
					})
				}
			}

		case "system":
			if rec.Subtype == "compact_boundary" && curTurn != nil {
				curTurn.Items = append(curTurn.Items, TurnItem{
					ID:     firstNonEmptyString(rec.UUID, curTurn.TurnID+"-compact"),
					Kind:   "compaction",
					Status: "completed",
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
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &parts) == nil {
			var lines []string
			for _, p := range parts {
				if p.Text != "" {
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

// ListExternalClaudeTranscripts scans `<configDir>/projects/*/*.jsonl` for Claude Code sessions
// whose working directory matches targetCwd (or all sessions if targetCwd is empty).
func ListExternalClaudeTranscripts(configDir, targetCwd string) []ExternalClaudeThreadSummary {
	if strings.TrimSpace(configDir) == "" {
		return nil
	}
	cleanTarget := ""
	if strings.TrimSpace(targetCwd) != "" {
		cleanTarget = filepath.Clean(targetCwd)
		if resolved, err := filepath.EvalSymlinks(cleanTarget); err == nil {
			cleanTarget = resolved
		}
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
				if c != cleanTarget {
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

func inspectClaudeTranscriptHeader(filePath, sessionID string, modTimeMs int64) (ExternalClaudeThreadSummary, bool) {
	f, err := os.Open(filePath)
	if err != nil {
		return ExternalClaudeThreadSummary{}, false
	}
	defer f.Close()

	var (
		cwd        string
		firstTitle string
		hasMsg     bool
	)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 32*1024), 4*1024*1024)
	for lines := 0; lines < 60 && sc.Scan(); lines++ {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec claudeTranscriptLine
		if json.Unmarshal(raw, &rec) != nil {
			continue
		}
		if cwd == "" && strings.TrimSpace(rec.Cwd) != "" {
			cwd = strings.TrimSpace(rec.Cwd)
		}
		if rec.Type == "user" && !rec.IsMeta && rec.Message != nil {
			txt := extractClaudeTranscriptContent(rec.Message.Content)
			txt = strings.TrimSpace(txt)
			if txt != "" && !isClaudeInterruptedUserText(txt) {
				hasMsg = true
				if firstTitle == "" {
					firstTitle = deriveSessionTitle(txt)
				}
			}
		} else if rec.Type == "assistant" {
			hasMsg = true
		}
		if cwd != "" && firstTitle != "" && hasMsg {
			break
		}
	}
	if !hasMsg {
		return ExternalClaudeThreadSummary{}, false
	}
	return ExternalClaudeThreadSummary{
		SessionID:   sessionID,
		Cwd:         cwd,
		Title:       firstTitle,
		UpdatedAtMs: modTimeMs,
		FilePath:    filePath,
	}, true
}
