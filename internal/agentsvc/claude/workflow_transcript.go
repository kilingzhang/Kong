//go:build !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	workflowTranscriptReadByteCap = 512 * 1024
	workflowMemberFlushWait       = 400 * time.Millisecond
	workflowMaxDrainReads         = 64
)

var workflowAgentIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type workflowTranscriptCursor struct {
	offset   int64
	fileInfo os.FileInfo
}

type claudeTranscriptEntry struct {
	Type           string `json:"type"`
	UUID           string `json:"uuid,omitempty"`
	Timestamp      string `json:"timestamp,omitempty"`
	IsMeta         bool   `json:"isMeta,omitempty"`
	ToolDenialKind string `json:"toolDenialKind,omitempty"`
	Message        *struct {
		ID         string          `json:"id,omitempty"`
		Model      string          `json:"model,omitempty"`
		Effort     string          `json:"effort,omitempty"`
		Speed      string          `json:"speed,omitempty"`
		StopReason string          `json:"stop_reason,omitempty"`
		Content    json.RawMessage `json:"content,omitempty"`
	} `json:"message,omitempty"`
	ToolUseResult  json.RawMessage `json:"tool_use_result,omitempty"`
	ToolResultMeta json.RawMessage `json:"tool_result_meta,omitempty"`
}

func resolveContainedTranscriptRoot(configDir string) (string, bool) {
	cfg := strings.TrimSpace(configDir)
	if cfg == "" {
		cfg = ResolveConfigDir("", nil)
	}
	if cfg == "" {
		return "", false
	}
	projectsDir := filepath.Join(cfg, "projects")
	root, err := filepath.EvalSymlinks(projectsDir)
	if err != nil || root == "" {
		return "", false
	}
	return root, true
}

func readContainedWorkflowTranscript(
	configDir, transcriptDir, agentID string,
	cursor workflowTranscriptCursor,
) (lines []claudeTranscriptEntry, nextCursor workflowTranscriptCursor, truncated bool, ok bool) {
	cleanID := strings.TrimSpace(agentID)
	cleanDir := strings.TrimSpace(transcriptDir)
	if !workflowAgentIDRE.MatchString(cleanID) || cleanDir == "" || !filepath.IsAbs(cleanDir) {
		return nil, cursor, false, false
	}
	root, rootOK := resolveContainedTranscriptRoot(configDir)
	if !rootOK {
		return nil, cursor, false, false
	}
	target := filepath.Join(cleanDir, "agent-"+cleanID+".jsonl")
	if !strings.EqualFold(filepath.Ext(target), ".jsonl") {
		return nil, cursor, false, false
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, cursor, false, false
	}
	if resolved != root && !strings.HasPrefix(resolved, root+string(filepath.Separator)) {
		return nil, cursor, false, false
	}
	if !strings.EqualFold(filepath.Ext(resolved), ".jsonl") {
		return nil, cursor, false, false
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, cursor, false, false
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, cursor, false, false
	}
	lstat, err := os.Lstat(resolved)
	if err != nil || !os.SameFile(st, lstat) {
		return nil, cursor, false, false
	}

	var start int64
	if cursor.fileInfo != nil && os.SameFile(cursor.fileInfo, st) && cursor.offset >= 0 && cursor.offset <= st.Size() {
		start = cursor.offset
	}
	remaining := st.Size() - start
	if remaining <= 0 {
		return nil, workflowTranscriptCursor{offset: start, fileInfo: st}, false, true
	}
	toRead := remaining
	if toRead > workflowTranscriptReadByteCap {
		toRead = workflowTranscriptReadByteCap
	}
	buf := make([]byte, int(toRead))
	n := 0
	for n < len(buf) {
		readN, rErr := f.ReadAt(buf[n:], start+int64(n))
		n += readN
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return nil, cursor, false, false
		}
	}
	slice := buf[:n]
	lastNL := bytes.LastIndexByte(slice, '\n')
	consumed := lastNL + 1
	if lastNL < 0 {
		if n == workflowTranscriptReadByteCap {
			consumed = n
		} else {
			consumed = 0
		}
	}
	var complete []byte
	if lastNL >= 0 {
		complete = slice[:lastNL+1]
	}
	lines = parseWorkflowTranscriptLines(complete)
	nextCursor = workflowTranscriptCursor{
		offset:   start + int64(consumed),
		fileInfo: st,
	}
	return lines, nextCursor, remaining > workflowTranscriptReadByteCap, true
}

func parseWorkflowTranscriptLines(data []byte) []claudeTranscriptEntry {
	if len(data) == 0 {
		return nil
	}
	var out []claudeTranscriptEntry
	for _, rawLine := range bytes.Split(data, []byte{'\n'}) {
		trimmed := bytes.TrimSpace(rawLine)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}
		var entry claudeTranscriptEntry
		if json.Unmarshal(trimmed, &entry) != nil {
			continue
		}
		if entry.IsMeta || strings.TrimSpace(entry.UUID) == "" {
			continue
		}
		if entry.Type != "assistant" && entry.Type != "user" {
			continue
		}
		out = append(out, entry)
	}
	return out
}

type claudeTranscriptProjector struct {
	seenUUIDs   map[string]bool
	items       []agentsvc.TurnItem
	itemIdx     map[string]int
	openToolIDs map[string]bool
	textShown   bool
	turnEnded   bool
	resultShown bool
	model       string
	effort      string
	speed       string
	seq         int
}

func newClaudeTranscriptProjector() *claudeTranscriptProjector {
	return &claudeTranscriptProjector{
		seenUUIDs:   make(map[string]bool),
		itemIdx:     make(map[string]int),
		openToolIDs: make(map[string]bool),
	}
}

func (p *claudeTranscriptProjector) reset() {
	clear(p.seenUUIDs)
	p.items = nil
	clear(p.itemIdx)
	clear(p.openToolIDs)
	p.textShown = false
	p.turnEnded = false
	p.resultShown = false
	p.seq = 0
}

func (p *claudeTranscriptProjector) upsertItem(item agentsvc.TurnItem) {
	if item.ID == "" {
		return
	}
	if idx, ok := p.itemIdx[item.ID]; ok {
		p.items[idx] = item
		return
	}
	p.itemIdx[item.ID] = len(p.items)
	p.items = append(p.items, item)
}

func (p *claudeTranscriptProjector) ensureOpeningItem(id, text, source string, startedAtMs int64) (agentsvc.TurnItem, bool) {
	if id == "" || strings.TrimSpace(text) == "" {
		return agentsvc.TurnItem{}, false
	}
	if idx, ok := p.itemIdx[id]; ok {
		existing := p.items[idx]
		if existing.Text == text && existing.Source == source {
			return agentsvc.TurnItem{}, false
		}
	}
	it := agentsvc.TurnItem{
		ID:          id,
		Kind:        "user",
		Source:      source,
		Text:        text,
		Status:      "completed",
		StartedAtMs: startedAtMs,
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

func (p *claudeTranscriptProjector) applyEntry(entry claudeTranscriptEntry, stopRequestedAtMs int64) []agentsvc.TurnItem {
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

	var changed []agentsvc.TurnItem
	trimmed := bytes.TrimSpace(entry.Message.Content)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] == '"' {
		var txt string
		if entry.Type == "assistant" && json.Unmarshal(trimmed, &txt) == nil && strings.TrimSpace(txt) != "" {
			p.seq++
			id := firstNonEmptyString(strings.TrimSpace(entry.UUID), fmt.Sprintf("sub-asst-%d", p.seq))
			it := agentsvc.TurnItem{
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
			changed = append(changed, it)
		}
		return changed
	}
	if trimmed[0] != '[' {
		return nil
	}
	var blocks []claudeAssistantContentBlock
	if json.Unmarshal(trimmed, &blocks) != nil {
		return nil
	}

	hasToolUse := false
	for _, blk := range blocks {
		switch {
		case entry.Type == "assistant" && blk.Type == "thinking":
			if strings.TrimSpace(blk.Thinking) == "" {
				continue
			}
			p.seq++
			id := firstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("%s-think-%d", firstNonEmptyString(strings.TrimSpace(entry.UUID), "sub"), p.seq))
			it := agentsvc.TurnItem{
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
			id := firstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("%s-text-%d", firstNonEmptyString(strings.TrimSpace(entry.UUID), "sub"), p.seq))
			it := agentsvc.TurnItem{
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

		case isClaudeToolResultBlockType(blk.Type):
			toolID := firstNonEmptyString(strings.TrimSpace(blk.ToolUseID), strings.TrimSpace(blk.ID))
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

func (p *claudeTranscriptProjector) buildToolStartItem(blk claudeAssistantContentBlock, tsMs int64) agentsvc.TurnItem {
	p.seq++
	toolID := firstNonEmptyString(strings.TrimSpace(blk.ID), fmt.Sprintf("sub-tool-%d", p.seq))
	kind := "mcp_tool"
	cmdStr := ""
	queryStr := ""
	toolCwd := ""
	var changes []agentsvc.FileChangeMeta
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
		changes = extractFileChangesFromClaudeTool(blk.Name, blk.Input)
	case "websearch", "webfetch":
		kind = "web_search"
		var inObj struct {
			Query string `json:"query"`
			URL   string `json:"url"`
		}
		if json.Unmarshal(blk.Input, &inObj) == nil {
			queryStr = firstNonEmptyString(strings.TrimSpace(inObj.Query), strings.TrimSpace(inObj.URL))
		}
	}
	return agentsvc.TurnItem{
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
	blk claudeAssistantContentBlock,
	entry claudeTranscriptEntry,
	tsMs, stopRequestedAtMs int64,
) agentsvc.TurnItem {
	var cur agentsvc.TurnItem
	if idx, ok := p.itemIdx[toolID]; ok {
		cur = p.items[idx]
	} else {
		cur = agentsvc.TurnItem{
			ID:          toolID,
			Kind:        "mcp_tool",
			StartedAtMs: tsMs,
		}
	}
	if patchDiff := ExtractStructuredPatchDiff(entry.ToolUseResult); patchDiff != "" && len(cur.Changes) > 0 {
		adds, dels := countUnifiedDiffLines(patchDiff)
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
	contentText := extractClaudeToolContent(blk.Content)
	stdoutText, stderrText, explicitExit := parseClaudeToolUseResult(entry.ToolUseResult)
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
	nonExecKind := strings.ToLower(ParseToolResultNonExecutionKind(entry.ToolResultMeta))
	stoppedDenial := stopRequestedAtMs > 0 && strings.TrimSpace(entry.ToolDenialKind) != "" && tsMs >= stopRequestedAtMs
	isInterrupted := stoppedDenial || nonExecKind == "user-rejected" || nonExecKind == "interrupted"
	isErr := blk.IsError || isClaudeToolResultContentError(blk.Content)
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

func (p *claudeTranscriptProjector) settleOpenTools(completedAtMs int64, status string) []agentsvc.TurnItem {
	if len(p.openToolIDs) == 0 {
		return nil
	}
	if status == "" {
		status = "interrupted"
	}
	var updated []agentsvc.TurnItem
	for id := range p.openToolIDs {
		idx, ok := p.itemIdx[id]
		if !ok {
			delete(p.openToolIDs, id)
			continue
		}
		it := p.items[idx]
		it.Status = status
		if completedAtMs > 0 {
			it.CompletedAtMs = completedAtMs
			if it.StartedAtMs > 0 && completedAtMs > it.StartedAtMs {
				it.DurationMs = completedAtMs - it.StartedAtMs
			}
		}
		p.items[idx] = it
		delete(p.openToolIDs, id)
		updated = append(updated, it)
	}
	return updated
}

func (p *claudeTranscriptProjector) ensureFallbackResult(id, text string, atMs int64) (agentsvc.TurnItem, bool) {
	if p.textShown || p.resultShown || strings.TrimSpace(text) == "" {
		return agentsvc.TurnItem{}, false
	}
	p.resultShown = true
	it := agentsvc.TurnItem{
		ID:            id,
		Kind:          "assistant",
		Text:          strings.TrimSpace(text),
		Status:        "completed",
		StartedAtMs:   atMs,
		CompletedAtMs: atMs,
	}
	p.upsertItem(it)
	return it, true
}

func (p *claudeTranscriptProjector) buildHydrateTurns(turnID, status string, startedAtMs, completedAtMs int64) []agentsvc.HydrateTurn {
	items := make([]agentsvc.TurnItem, len(p.items))
	copy(items, p.items)
	var durMs int64
	if startedAtMs > 0 && completedAtMs > startedAtMs {
		durMs = completedAtMs - startedAtMs
	}
	return []agentsvc.HydrateTurn{{
		TurnID:        turnID,
		Status:        status,
		StartedAtMs:   startedAtMs,
		CompletedAtMs: completedAtMs,
		DurationMs:    durMs,
		Items:         items,
	}}
}

func projectClaudeTranscriptFileInto(txPath string, proj *claudeTranscriptProjector) []agentsvc.TurnItem {
	p := strings.TrimSpace(txPath)
	if p == "" || proj == nil {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var changed []agentsvc.TurnItem
	for sc.Scan() {
		raw := bytes.TrimSpace(sc.Bytes())
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var entry claudeTranscriptEntry
		if json.Unmarshal(raw, &entry) != nil || entry.IsMeta || strings.TrimSpace(entry.UUID) == "" {
			continue
		}
		if entry.Type != "assistant" && entry.Type != "user" {
			continue
		}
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
	cursor                 workflowTranscriptCursor
	transcriptRead         bool
	finalTranscriptRead    bool
	transcriptReadAttempts int
	projector              *claudeTranscriptProjector
}

func resolveEffectiveWorkflowMemberStatus(coordStatus, memberState string, stopRequestedAtMs int64, prevStatus string) string {
	normCoord := workflowCoordStateToMemberState(coordStatus)
	if (memberState == "queued" || memberState == "running") && !agentsvc.IsSubagentActiveStatus(coordStatus) {
		return normCoord
	}
	if memberState == "failed" && stopRequestedAtMs > 0 && prevStatus != "failed" {
		return "cancelled"
	}
	return memberState
}

func workflowCoordStateToMemberState(coordStatus string) string {
	switch coordStatus {
	case agentsvc.SubagentStatusFailed:
		return "failed"
	case agentsvc.SubagentStatusInterrupted:
		return "cancelled"
	default:
		return "completed"
	}
}

func (s *Session) effectiveConfigDirForSubagent(procEnv []string) string {
	fallbackCfgDir := ""
	if s.driver != nil {
		fallbackCfgDir = s.driver.configDirForInstance(s.providerInstanceID)
	}
	return ResolveConfigDir(fallbackCfgDir, procEnv)
}

type workflowMemberTranscriptDrainOpts struct {
	cfgDir            string
	transcriptDir     string
	agentID           string
	memberState       *claudeWorkflowMemberState
	coordSettled      bool
	memberSettled     bool
	stopRequestedAtMs int64
	completedAtMs     int64
	resultPreview     string
}

func (s *Session) drainWorkflowMemberTranscript(opts workflowMemberTranscriptDrainOpts) ([]agentsvc.TurnItem, bool) {
	ms := opts.memberState
	if opts.transcriptDir == "" || opts.agentID == "" || ms == nil {
		return nil, true
	}
	var changed []agentsvc.TurnItem
	drained := false
	drainOnce := func() {
		for i := 0; i < workflowMaxDrainReads; i++ {
			lines, nextCursor, truncated, ok := readContainedWorkflowTranscript(opts.cfgDir, opts.transcriptDir, opts.agentID, ms.cursor)
			if !ok {
				break
			}
			ms.transcriptRead = true
			advanced := nextCursor.offset != ms.cursor.offset
			ms.cursor = nextCursor
			for _, ln := range lines {
				changed = append(changed, ms.projector.applyEntry(ln, opts.stopRequestedAtMs)...)
			}
			if !truncated || !advanced {
				drained = true
				break
			}
		}
	}
	drainOnce()

	if opts.coordSettled && opts.memberSettled && ms.transcriptRead && !ms.projector.turnEnded && !ms.projector.resultShown && strings.TrimSpace(opts.resultPreview) != "" {
		endAt := time.Now()
		if opts.completedAtMs > 0 {
			endAt = time.UnixMilli(opts.completedAtMs)
		}
		waitLeft := workflowMemberFlushWait - time.Since(endAt)
		if waitLeft > workflowMemberFlushWait {
			waitLeft = workflowMemberFlushWait
		}
		if waitLeft > 0 {
			time.Sleep(waitLeft)
			drainOnce()
		}
	}
	return changed, drained
}

func (s *Session) upsertWorkflowMemberChildSession(
	coordSessionID, coordNativeID, coordModel string,
	member agentsvc.SubagentWorkflowAgent,
	effStatus string,
	restarted bool,
) string {
	if s.driver == nil || s.driver.svc == nil || coordSessionID == "" {
		return member.ChildSessionID
	}
	subID := fmt.Sprintf("claude-wf-member:%s:%d", coordSessionID, member.Index)
	prompt := firstNonEmptyString(member.Prompt, member.Label)
	model := firstNonEmptyString(member.Model, coordModel)
	childSess, _, _, err := s.driver.svc.UpsertSubagentSession(agentsvc.UpsertSubagentSessionOptions{
		ParentSessionID: coordSessionID,
		ParentThreadID:  coordNativeID,
		SubagentID:      subID,
		TaskType:        "workflow_member",
		Title:           member.Label,
		Origin:          agentsvc.SubagentOriginProviderNative,
		Status:          workflowMemberStatusToSubagentStatus(effStatus),
		Model:           model,
		ReasoningEffort: member.Effort,
		Prompt:          prompt,
		Result:          member.Result,
		StartedAtMs:     member.StartedAtMs,
		CompletedAtMs:   member.CompletedAtMs,
		AllowReopen:     restarted,
	})
	if err == nil && childSess.ID != "" {
		return childSess.ID
	}
	return member.ChildSessionID
}

type workflowMemberProjectContext struct {
	tid               string
	coordSessionID    string
	coordNativeID     string
	coordModel        string
	coordStatus       string
	coordSettled      bool
	stopRequestedAtMs int64
	cfgDir            string
	transcriptDir     string
}

func (s *Session) projectOneClaudeWorkflowMember(
	ctx workflowMemberProjectContext,
	member *agentsvc.SubagentWorkflowAgent,
	prev *claudeWorkflowMemberState,
) *claudeWorkflowMemberState {
	prevStatus := ""
	prevAttempt := 1
	if prev != nil {
		prevStatus = prev.status
		prevAttempt = max(1, prev.attempt)
	}
	effStatus := resolveEffectiveWorkflowMemberStatus(ctx.coordStatus, member.State, ctx.stopRequestedAtMs, prevStatus)
	member.State = effStatus
	memberSettled := agentsvc.IsWorkflowMemberSettled(effStatus)
	attempt := max(1, member.Attempt)
	restarted := prev != nil && attempt > prevAttempt
	agentChanged := prev != nil && member.AgentID != "" && prev.agentID != "" && prev.agentID != member.AgentID
	projectorReset := restarted || agentChanged
	if restarted {
		member.CompletedAtMs = 0
	} else if memberSettled && member.CompletedAtMs <= 0 {
		member.CompletedAtMs = time.Now().UnixMilli()
	}

	var ms *claudeWorkflowMemberState
	if prev == nil || projectorReset {
		ms = &claudeWorkflowMemberState{
			projector: newClaudeTranscriptProjector(),
		}
		if prev != nil {
			ms.childSessionID = prev.childSessionID
		}
	} else {
		ms = prev
		if ms.projector == nil {
			ms.projector = newClaudeTranscriptProjector()
		}
	}

	childID := s.upsertWorkflowMemberChildSession(ctx.coordSessionID, ctx.coordNativeID, ctx.coordModel, *member, effStatus, projectorReset)
	if childID != "" {
		member.ChildSessionID = childID
		ms.childSessionID = childID
	}

	prompt := firstNonEmptyString(member.Prompt, member.Label)
	var liveItems []agentsvc.TurnItem
	if openIt, openChanged := ms.projector.ensureOpeningItem(fmt.Sprintf("wf-member-%d-prompt-%d", member.Index, attempt), prompt, "", member.StartedAtMs); openChanged {
		liveItems = append(liveItems, openIt)
	}

	needTranscript := ctx.transcriptDir != "" && member.AgentID != "" &&
		(!memberSettled ||
			(!ctx.coordSettled && (restarted || ms.transcriptReadAttempts < 3)) ||
			(ctx.coordSettled && (restarted || !ms.finalTranscriptRead)))
	drained := true
	if needTranscript {
		if memberSettled {
			ms.transcriptReadAttempts++
		}
		txChanged, txDrained := s.drainWorkflowMemberTranscript(workflowMemberTranscriptDrainOpts{
			cfgDir:            ctx.cfgDir,
			transcriptDir:     ctx.transcriptDir,
			agentID:           member.AgentID,
			memberState:       ms,
			coordSettled:      ctx.coordSettled,
			memberSettled:     memberSettled,
			stopRequestedAtMs: ctx.stopRequestedAtMs,
			completedAtMs:     member.CompletedAtMs,
			resultPreview:     member.Result,
		})
		liveItems = append(liveItems, txChanged...)
		drained = txDrained
		if ms.projector.effort != "" && member.Effort == "" {
			member.Effort = ms.projector.effort
		}
		if ms.projector.model != "" && member.Model == "" {
			member.Model = ms.projector.model
		}
	}
	if memberSettled {
		toolEndStatus := "interrupted"
		if effStatus == "failed" {
			toolEndStatus = "failed"
		}
		liveItems = append(liveItems, ms.projector.settleOpenTools(member.CompletedAtMs, toolEndStatus)...)
		if trimmedRes := strings.TrimSpace(member.Result); trimmedRes != "" {
			if fbIt, fbAdded := ms.projector.ensureFallbackResult(fmt.Sprintf("wf-member-%d-result-%d", member.Index, attempt), "Partial answer from workflow progress:\n\n"+trimmedRes, member.CompletedAtMs); fbAdded {
				liveItems = append(liveItems, fbIt)
			}
		}
	}

	if ms.childSessionID != "" && s.driver != nil && s.driver.svc != nil {
		turnID := fmt.Sprintf("wf-member-%d", member.Index)
		turnStatus := "inProgress"
		if memberSettled {
			turnStatus = effStatus
		}
		turns := ms.projector.buildHydrateTurns(turnID, turnStatus, member.StartedAtMs, member.CompletedAtMs)
		liveEvents := buildChildTranscriptEvents(turnID, liveItems, memberSettled, effStatus, projectorReset)
		s.driver.svc.SyncSubagentChildTranscript(ms.childSessionID, turns, liveEvents)
	}

	ms.status = effStatus
	ms.attempt = attempt
	ms.agentID = member.AgentID
	ms.label = member.Label
	ms.prompt = prompt
	ms.model = firstNonEmptyString(member.Model, ctx.coordModel)
	ms.result = member.Result
	if memberSettled && ms.transcriptRead && drained && ms.projector.textShown && ctx.coordSettled {
		ms.finalTranscriptRead = true
	}
	return ms
}

func (s *Session) applyProjectedWorkflowMembersLocked(tid string, wf *agentsvc.SubagentWorkflowMeta, updatedStates map[int]*claudeWorkflowMemberState) {
	cur := s.tasks.subagents[tid]
	if cur == nil || cur.workflow == nil {
		return
	}
	for _, ag := range wf.Agents {
		for j := range cur.workflow.Agents {
			if cur.workflow.Agents[j].Index == ag.Index {
				if ag.ChildSessionID != "" {
					cur.workflow.Agents[j].ChildSessionID = ag.ChildSessionID
				}
				if ag.Effort != "" && cur.workflow.Agents[j].Effort == "" {
					cur.workflow.Agents[j].Effort = ag.Effort
				}
				if ag.Model != "" && cur.workflow.Agents[j].Model == "" {
					cur.workflow.Agents[j].Model = ag.Model
				}
				if cur.workflow.Agents[j].State == "queued" || cur.workflow.Agents[j].State == "running" || ag.State == "cancelled" {
					cur.workflow.Agents[j].State = ag.State
				}
				if ag.CompletedAtMs > 0 && cur.workflow.Agents[j].CompletedAtMs <= 0 {
					cur.workflow.Agents[j].CompletedAtMs = ag.CompletedAtMs
				}
				break
			}
		}
	}
	if cur.members == nil {
		cur.members = make(map[int]*claudeWorkflowMemberState, len(updatedStates))
	}
	for idx, ms := range updatedStates {
		cur.members[idx] = ms
	}
}

func (s *Session) projectClaudeWorkflowMembers(taskID string) {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return
	}
	s.tasks.wfProjectMu.Lock()
	defer s.tasks.wfProjectMu.Unlock()

	s.mu.Lock()
	sub := s.tasks.subagents[tid]
	if sub == nil || sub.workflow == nil || len(sub.workflow.Agents) == 0 {
		s.mu.Unlock()
		return
	}
	ctx := workflowMemberProjectContext{
		tid:               tid,
		coordSessionID:    sub.childSessionID,
		coordNativeID:     firstNonEmptyString(sub.nativeSessionID, s.nativeThreadID),
		coordModel:        firstNonEmptyString(sub.model, s.model),
		coordStatus:       firstNonEmptyString(sub.status, agentsvc.SubagentStatusRunning),
		stopRequestedAtMs: sub.stopRequestedAtMs,
	}
	ctx.coordSettled = agentsvc.IsSubagentSettledStatus(ctx.coordStatus)
	wf := sub.workflow.Clone()
	procEnv := s.procState.procEnv
	if sub.members == nil {
		sub.members = make(map[int]*claudeWorkflowMemberState)
	}
	prevStates := make(map[int]*claudeWorkflowMemberState, len(sub.members))
	for idx, ms := range sub.members {
		cp := *ms
		prevStates[idx] = &cp
	}
	s.mu.Unlock()

	ctx.cfgDir = s.effectiveConfigDirForSubagent(procEnv)
	if wf.RunHandles != nil {
		ctx.transcriptDir = strings.TrimSpace(wf.RunHandles.TranscriptDir)
	}

	updatedStates := make(map[int]*claudeWorkflowMemberState, len(wf.Agents))
	for i := range wf.Agents {
		updatedStates[wf.Agents[i].Index] = s.projectOneClaudeWorkflowMember(ctx, &wf.Agents[i], prevStates[wf.Agents[i].Index])
	}

	s.mu.Lock()
	s.applyProjectedWorkflowMembersLocked(tid, wf, updatedStates)
	s.mu.Unlock()
}

func buildChildTranscriptEvents(turnID string, changedItems []agentsvc.TurnItem, settled bool, settledStatus string, reset bool) []agentsvc.SessionEvent {
	if reset {
		return []agentsvc.SessionEvent{{
			Type:   "session_history_refreshed",
			TurnID: turnID,
		}}
	}
	if len(changedItems) == 0 && !settled {
		return nil
	}
	evs := make([]agentsvc.SessionEvent, 0, len(changedItems)+1)
	for i := range changedItems {
		it := changedItems[i]
		evType := "item_completed"
		if it.Status == "running" {
			evType = "item_started"
		}
		evs = append(evs, agentsvc.SessionEvent{
			Type:       evType,
			TurnID:     turnID,
			ItemID:     it.ID,
			Status:     it.Status,
			Text:       it.Text,
			DurationMs: it.DurationMs,
			Item:       &it,
		})
	}
	if settled {
		turnStatus := "completed"
		switch settledStatus {
		case agentsvc.SubagentStatusFailed:
			turnStatus = "failed"
		case agentsvc.SubagentStatusInterrupted, "cancelled":
			turnStatus = "interrupted"
		}
		evs = append(evs, agentsvc.SessionEvent{
			Type:   "turn_completed",
			TurnID: turnID,
			Status: turnStatus,
		})
	}
	return evs
}
