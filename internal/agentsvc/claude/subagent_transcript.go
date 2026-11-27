//go:build !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var claudeProjectSlugUnsafeRE = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

type taskStartedFramePayload struct {
	TaskID         string `json:"task_id"`
	ToolUseID      string `json:"tool_use_id"`
	SessionID      string `json:"session_id"`
	TaskType       string `json:"task_type"`
	Description    string `json:"description"`
	Prompt         string `json:"prompt"`
	SubagentType   string `json:"subagent_type"`
	SpawnDepth     *int   `json:"spawn_depth,omitempty"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	OutputFile     string `json:"output_file"`
}

type claudeSubagentRecord struct {
	taskID            string
	toolUseID         string
	launchTurnID      string
	nativeSessionID   string
	title             string
	role              string
	model             string
	prompt            string
	progress          string
	result            string
	lastAssistantText string
	lastMessageID     string
	startedAtMs       int64
	completedAtMs     int64
	isForkedSkill     bool
}

func detectForkedSkillToolUseID(taskType, toolUseID, description string, spawnDepth *int) (string, bool) {
	if strings.TrimSpace(toolUseID) != "" {
		return strings.TrimSpace(toolUseID), strings.HasPrefix(strings.TrimSpace(toolUseID), "forked-command-")
	}
	if taskType != "local_agent" {
		return "", false
	}
	if spawnDepth != nil && *spawnDepth > 1 {
		return "", false
	}
	desc := strings.TrimSpace(description)
	if len(desc) > 1 && strings.HasPrefix(desc, "/") {
		return "forked-command-" + desc[1:], true
	}
	return "", false
}

// ReadClaudeSubagentModelFromTranscript reads the first non-synthetic assistant model recorded
// inside a Claude subagent transcript JSONL file (#39729).
func ReadClaudeSubagentModelFromTranscript(transcriptPath string) string {
	model, _ := readClaudeSubagentTranscriptMeta(transcriptPath)
	return model
}

func readClaudeSubagentTranscriptMeta(transcriptPath string) (model, lastAssistantText string) {
	p := strings.TrimSpace(transcriptPath)
	if p == "" {
		return "", ""
	}
	f, err := os.Open(p)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var lastMsgID string
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var rec struct {
			Type    string `json:"type"`
			IsMeta  bool   `json:"isMeta,omitempty"`
			Message *struct {
				ID      string          `json:"id,omitempty"`
				Model   string          `json:"model,omitempty"`
				Content json.RawMessage `json:"content,omitempty"`
			} `json:"message,omitempty"`
		}
		if json.Unmarshal(raw, &rec) != nil || rec.IsMeta || rec.Type != "assistant" || rec.Message == nil {
			continue
		}
		m := strings.TrimSpace(rec.Message.Model)
		if strings.EqualFold(m, "<synthetic>") {
			continue
		}
		if model == "" && m != "" {
			model = m
		}
		txt := extractClaudeTranscriptAssistantText(rec.Message.Content)
		if txt != "" {
			msgID := strings.TrimSpace(rec.Message.ID)
			if msgID != "" && msgID == lastMsgID && lastAssistantText != "" {
				lastAssistantText += "\n" + txt
			} else {
				lastAssistantText = txt
			}
			lastMsgID = msgID
		}
	}
	return model, lastAssistantText
}

func extractClaudeTranscriptAssistantText(rawContent json.RawMessage) string {
	trimmed := bytes.TrimSpace(rawContent)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return strings.TrimSpace(s)
		}
		return ""
	}
	if trimmed[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(trimmed, &blocks) == nil {
			var parts []string
			for _, b := range blocks {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					parts = append(parts, strings.TrimSpace(b.Text))
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func locateClaudeSubagentTranscriptPath(procEnv []string, fallbackCfgDir, cwd, nativeSessionID, taskID, outputFile string) string {
	if out := strings.TrimSpace(outputFile); out != "" && strings.HasSuffix(strings.ToLower(out), ".jsonl") {
		if info, err := os.Stat(out); err == nil && !info.IsDir() {
			return out
		}
	}
	tid := strings.TrimSpace(taskID)
	sid := strings.TrimSpace(nativeSessionID)
	if tid == "" || sid == "" {
		return ""
	}
	cfgDir := ResolveConfigDir(fallbackCfgDir, procEnv)
	if strings.TrimSpace(cfgDir) == "" {
		return ""
	}
	fileName := "agent-" + tid + ".jsonl"
	if strings.TrimSpace(cwd) != "" {
		slug := claudeProjectSlugUnsafeRE.ReplaceAllString(cwd, "-")
		cand := filepath.Join(cfgDir, "projects", slug, sid, "subagents", fileName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	projectsDir := filepath.Join(cfgDir, "projects")
	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		cand := filepath.Join(projectsDir, entry.Name(), sid, "subagents", fileName)
		if info, stErr := os.Stat(cand); stErr == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cloneClaudeSubagentSnapshot(sub *claudeSubagentRecord, status string) (turnID, nativeID string, item *agentsvc.TurnItem) {
	if sub == nil {
		return "", "", nil
	}
	summaryText := firstNonEmptyString(sub.result, sub.progress)
	title := strings.TrimSpace(sub.title)
	if title == "" {
		title = sub.role
	}
	meta := agentsvc.SubagentStateMeta{
		SubagentID:    "claude:" + sub.taskID,
		ThreadID:      sub.taskID,
		Role:          sub.role,
		Title:         title,
		Origin:        agentsvc.SubagentOriginProviderNative,
		Model:         sub.model,
		Status:        status,
		Message:       sub.prompt,
		Result:        sub.result,
		Progress:      sub.progress,
		StartedAtMs:   sub.startedAtMs,
		CompletedAtMs: sub.completedAtMs,
	}
	it := &agentsvc.TurnItem{
		ID:            "subagent:" + sub.taskID,
		Kind:          "subagent",
		Status:        status,
		StartedAtMs:   sub.startedAtMs,
		CompletedAtMs: sub.completedAtMs,
		Text:          summaryText,
		Subagents:     []agentsvc.SubagentStateMeta{meta},
	}
	return sub.launchTurnID, sub.nativeSessionID, it
}

func (s *Session) emitClaudeSubagentSnapshot(turnID, nativeID string, item *agentsvc.TurnItem) {
	if item == nil {
		return
	}
	if strings.TrimSpace(nativeID) == "" {
		s.mu.Lock()
		nativeID = s.nativeThreadID
		s.mu.Unlock()
	}
	s.emitEvent(agentsvc.SessionEvent{
		Type:      "subagent_updated",
		SessionID: s.sessionID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    item.ID,
		Status:    item.Status,
		Text:      item.Text,
		Item:      item,
	})
}

func (s *Session) registerClaudeSubagentStart(turnID, nativeID, effToolUseID string, isForked bool, ts taskStartedFramePayload) {
	taskID := strings.TrimSpace(ts.TaskID)
	if taskID == "" {
		return
	}
	s.mu.Lock()
	if s.tasks.subagents == nil {
		s.tasks.subagents = make(map[string]*claudeSubagentRecord)
	}
	nowMs := time.Now().UnixMilli()
	sub := s.tasks.subagents[taskID]
	if sub == nil {
		sub = &claudeSubagentRecord{
			taskID:          taskID,
			toolUseID:       effToolUseID,
			launchTurnID:    turnID,
			nativeSessionID: firstNonEmptyString(strings.TrimSpace(ts.SessionID), nativeID),
			title:           strings.TrimSpace(ts.Description),
			role:            strings.TrimSpace(ts.SubagentType),
			prompt:          strings.TrimSpace(ts.Prompt),
			startedAtMs:     nowMs,
			isForkedSkill:   isForked,
		}
		s.tasks.subagents[taskID] = sub
	} else {
		if sub.launchTurnID == "" || sub.completedAtMs > 0 {
			sub.launchTurnID = turnID
		}
		if effToolUseID != "" {
			sub.toolUseID = effToolUseID
		}
		if isForked {
			sub.isForkedSkill = true
		}
		if sub.title == "" {
			sub.title = strings.TrimSpace(ts.Description)
		}
		if sub.role == "" {
			sub.role = strings.TrimSpace(ts.SubagentType)
		}
		if sub.prompt == "" {
			sub.prompt = strings.TrimSpace(ts.Prompt)
		}
		sub.completedAtMs = 0
	}
	snapTurn, snapNative, snapItem := cloneClaudeSubagentSnapshot(sub, agentsvc.SubagentStatusRunning)
	s.mu.Unlock()
	s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
}

func (s *Session) resolveClaudeSubagentTurnLocked(taskID, toolUseID, fallbackTurnID string) (*claudeSubagentRecord, string) {
	tid := strings.TrimSpace(taskID)
	if tid == "" && strings.TrimSpace(toolUseID) != "" {
		tid = s.tasks.toolUseToTaskID[strings.TrimSpace(toolUseID)]
	}
	if tid != "" {
		if sub := s.tasks.subagents[tid]; sub != nil {
			t := sub.launchTurnID
			if t == "" {
				t = fallbackTurnID
			}
			return sub, t
		}
	}
	if strings.TrimSpace(toolUseID) != "" {
		if sub := s.tasks.recentForkParents[strings.TrimSpace(toolUseID)]; sub != nil {
			t := sub.launchTurnID
			if t == "" {
				t = fallbackTurnID
			}
			return sub, t
		}
	}
	return nil, fallbackTurnID
}

func (s *Session) onClaudeSubagentParentFrame(parentID, msgModel string, texts []string, fallbackTurnID string) string {
	pid := strings.TrimSpace(parentID)
	if pid == "" {
		return fallbackTurnID
	}
	cleanModel := strings.TrimSpace(msgModel)
	if strings.EqualFold(cleanModel, "<synthetic>") {
		cleanModel = ""
	}
	joinedText := strings.TrimSpace(strings.Join(texts, "\n"))

	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked("", pid, fallbackTurnID)
	if sub == nil && strings.HasPrefix(pid, "forked-command-") {
		for _, cand := range s.tasks.subagents {
			if cand != nil && cand.toolUseID == pid {
				sub = cand
				if cand.launchTurnID != "" {
					effTurn = cand.launchTurnID
				}
				break
			}
		}
	}
	if sub == nil {
		s.mu.Unlock()
		return effTurn
	}
	changed := false
	if cleanModel != "" && sub.model == "" {
		sub.model = cleanModel
		changed = true
	}
	if joinedText != "" {
		sub.lastAssistantText = joinedText
		if sub.completedAtMs > 0 {
			sub.result = joinedText
		}
		changed = true
	}
	status := agentsvc.SubagentStatusRunning
	if sub.completedAtMs > 0 {
		status = agentsvc.SubagentStatusCompleted
	}
	var snapTurn, snapNative string
	var snapItem *agentsvc.TurnItem
	if changed {
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(sub, status)
	}
	s.mu.Unlock()
	if snapItem != nil {
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	}
	return effTurn
}

func (s *Session) onClaudeTaskProgressSubagent(taskID, toolUseID, desc, fallbackTurnID string) string {
	cleanDesc := strings.TrimSpace(desc)
	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked(taskID, toolUseID, fallbackTurnID)
	var snapTurn, snapNative string
	var snapItem *agentsvc.TurnItem
	if sub != nil && cleanDesc != "" {
		sub.progress = cleanDesc
		snapTurn, snapNative, snapItem = cloneClaudeSubagentSnapshot(sub, agentsvc.SubagentStatusRunning)
	}
	s.mu.Unlock()
	if snapItem != nil {
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
	}
	return effTurn
}

func normalizeClaudeTaskNotificationStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "completed", "done":
		return agentsvc.SubagentStatusCompleted
	case "failed", "error":
		return agentsvc.SubagentStatusFailed
	case "stopped", "cancelled", "canceled", "interrupted":
		return agentsvc.SubagentStatusInterrupted
	default:
		return agentsvc.SubagentStatusCompleted
	}
}

func (s *Session) onClaudeTaskNotificationSubagent(taskID, toolUseID, rawStatus, summary, outputFile, nativeID, fallbackTurnID string) string {
	tid := strings.TrimSpace(taskID)
	s.mu.Lock()
	sub, effTurn := s.resolveClaudeSubagentTurnLocked(tid, toolUseID, fallbackTurnID)
	if sub == nil {
		s.mu.Unlock()
		return effTurn
	}
	procEnv := s.procState.procEnv
	fallbackCfgDir := ""
	if s.driver != nil {
		fallbackCfgDir = s.driver.configDirForInstance(s.providerInstanceID)
	}
	cwd := s.cwd
	sessNative := firstNonEmptyString(sub.nativeSessionID, nativeID, s.nativeThreadID)
	subToolID := sub.toolUseID
	subIsForked := sub.isForkedSkill
	subTitle := sub.title
	subModel := sub.model
	subLastReply := sub.lastAssistantText
	s.mu.Unlock()

	var txModel, txReply string
	if subModel == "" || (subIsForked && subLastReply == "") {
		if txPath := locateClaudeSubagentTranscriptPath(procEnv, fallbackCfgDir, cwd, sessNative, tid, outputFile); txPath != "" {
			txModel, txReply = readClaudeSubagentTranscriptMeta(txPath)
		}
	}

	normStatus := normalizeClaudeTaskNotificationStatus(rawStatus)
	nowMs := time.Now().UnixMilli()
	cleanSummary := strings.TrimSpace(summary)

	s.mu.Lock()
	if sub := s.tasks.subagents[tid]; sub != nil {
		if sub.model == "" && txModel != "" {
			sub.model = txModel
		}
		if sub.lastAssistantText == "" && txReply != "" {
			sub.lastAssistantText = txReply
		}
		if subIsForked {
			// A forked skill's task_notification summary is just its command name (`/skill`);
			// prefer its transcript/stream reply over repeating the command name (#43023).
			if reply := firstNonEmptyString(sub.lastAssistantText, txReply); reply != "" {
				sub.result = reply
			} else if cleanSummary != "" && cleanSummary != strings.TrimSpace(subTitle) {
				sub.result = cleanSummary
			} else {
				sub.result = ""
			}
		} else {
			sub.result = firstNonEmptyString(cleanSummary, sub.lastAssistantText, txReply)
		}
		sub.completedAtMs = nowMs
		if sub.isForkedSkill && strings.HasPrefix(subToolID, "forked-command-") {
			if s.tasks.recentForkParents == nil {
				s.tasks.recentForkParents = make(map[string]*claudeSubagentRecord)
			}
			s.tasks.recentForkParents[subToolID] = sub
		}
		delete(s.tasks.subagents, tid)
		snapTurn, snapNative, snapItem := cloneClaudeSubagentSnapshot(sub, normStatus)
		s.mu.Unlock()
		s.emitClaudeSubagentSnapshot(snapTurn, snapNative, snapItem)
		return effTurn
	}
	s.mu.Unlock()
	return effTurn
}

func (s *Session) reconcileTurnSubagentMetaLocked() {
	s.tasks.recentForkParents = nil
	for tid := range s.tasks.subagents {
		if _, isBg := s.tasks.activeBgTasks[tid]; !isBg {
			delete(s.tasks.subagents, tid)
		}
	}
}
