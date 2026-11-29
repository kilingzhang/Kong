//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Service) interruptAntigravityTurn(ctx context.Context, sess agentproto.Session) error {
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	_, queued := s.activeOrRequestInterrupt(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if queued || threadID == "" {
		return nil
	}

	s.agy.rt.mu.Lock()
	ts := s.agy.rt.activeTurns[threadID]
	curClient := s.antigravityClientForThreadLocked(threadID)
	if s.agy.rt.loadedSessions == nil {
		s.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agy.rt.loadedSessions[threadID]
	hadPendingWakeup := meta.pendingWakeupSessionID != ""
	meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
	meta.clearPendingWakeup()
	s.agy.rt.loadedSessions[threadID] = meta
	s.agy.rt.mu.Unlock()

	if ts != nil {
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		select {
		case <-ts.doneCh:
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
		s.settleAntigravityDetachedTools(threadID, "interrupted")
		return nil
	}
	s.settleAntigravityDetachedTools(threadID, "interrupted")
	s.clearIdleAntigravityCycles([]string{sess.ID})
	if hadPendingWakeup {
		s.notifyBackgroundWorkChanged()
	}
	if curClient != nil {
		return curClient.SessionCancel(threadID)
	}
	return nil
}

func (s *Service) steerAntigravityTurn(ctx context.Context, sess agentproto.Session, opts agentproto.StartTurnOptions) (agentproto.Session, string, bool, error) {
	s.resetSchedulerLoopCount(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	s.agy.rt.mu.Lock()
	ts := s.agy.rt.activeTurns[threadID]
	s.agy.rt.mu.Unlock()

	if ts != nil {
		if !ts.isOutOfTurn && ts.client != nil && antigravitySupportsSkipPermissions(ts.client.runtimeVersion) {
			steeredSess, steeredTurn, err := s.steerAntigravityTurnNonDestructive(ctx, sess, ts, opts)
			return steeredSess, steeredTurn, err == nil, err
		}
		if ts.isOutOfTurn {
			ts.requestOutOfTurnFinish("interrupted")
		}
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		waitGrace := agyPromptCancelGrace + 500*time.Millisecond
		if waitGrace < 2*time.Second {
			waitGrace = 2 * time.Second
		}
		select {
		case <-ts.doneCh:
		case <-time.After(waitGrace):
			s.recycleAntigravityClientIf(ts.client, threadID)
		case <-ctx.Done():
			return agentproto.Session{}, "", false, ctx.Err()
		}
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.ToTurnOptions())
	return startedSess, startedTurn, false, err
}

func (s *Service) loadAntigravityPersistedHistory(sess agentproto.Session) HistorySnapshot {
	hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	threadID := firstNonEmptyString(sess.NativeThreadIDForEngine(agentproto.EngineAntigravity), hist.ThreadID)
	isNativeSubagent := sess.IsSubagent() && sess.ProviderSubagent != nil && sess.ProviderSubagent.Origin == agentproto.SubagentOriginProviderNative
	if isNativeSubagent && threadID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			sanitizeAntigravityTurnsControlComments(importedTurns)
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			if agentproto.IsSubagentSettledStatus(sess.ProviderSubagent.Status) {
				s.saveLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID, hist)
			}
		}
	}
	turns := make([]agentproto.HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	sanitizeAntigravityTurnsControlComments(turns)
	s.overlayAntigravityDetachedToolOutputs(threadID, turns)
	return HistorySnapshot{
		Turns:      turns,
		ThreadID:   threadID,
		TokenUsage: cloneTokenUsage(hist.TokenUsage),
		TurnDiff:   hist.TurnDiff,
	}
}

func (s *Service) hydrateAntigravitySession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	_ = ctx
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))

	res := agentproto.HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      s.tokenUsageForSession(sess.ID),
		Goal:            agentproto.CloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}

	preSeq := s.SessionLastSeq(sess.ID)
	preActive := res.ActiveTurnID
	snap := s.loadAntigravityPersistedHistory(sess)
	turns := snap.Turns
	turns, res.ActiveTurnID, res.LastSeq = s.overlayLiveStreamOnHydrateWithSeq(sess.ID, res.ActiveTurnID, turns, preSeq, preActive)
	s.overlayAntigravityDetachedToolOutputs(snap.ThreadID, turns)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	if current, _, ok := s.store.FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	stripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && snap.TokenUsage != nil {
		res.TokenUsage = cloneTokenUsage(snap.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, res.TokenUsage)
	}
	res.TokenUsage = s.healAntigravityHydratedTokenUsage(sess, snap.ThreadID, res.TokenUsage)
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), snap.TurnDiff)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&res.Session, s.backgroundTaskStateForSession(sess.ID))
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)

	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) hydrateExternalAntigravityTranscript(threadID, externalAppDir string) []agentproto.HydrateTurn {
	if !isSafeAntigravityThreadID(threadID) {
		return nil
	}
	var dirs []string
	if strings.TrimSpace(externalAppDir) != "" {
		dirs = append(dirs, externalAppDir)
	}
	if acpDir := s.antigravityACPDataDir(); acpDir != "" {
		dirs = append(dirs, acpDir)
	}
	homeDir := s.kongCLI.homeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.envProbes.purePATHOnly {
		for _, name := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
			dirs = append(dirs, filepath.Join(homeDir, ".gemini", name))
		}
	}

	for _, dir := range dirs {
		for _, fileName := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			p := filepath.Join(dir, "brain", threadID, ".system_generated", "logs", fileName)
			if turns := parseAntigravityTranscriptJSONL(p, threadID); len(turns) > 0 {
				return turns
			}
		}
	}
	return nil
}

func (s *Service) summarizeAntigravitySubagentTranscript(conversationID string) string {
	turns := s.hydrateExternalAntigravityTranscript(conversationID, "")
	for i := len(turns) - 1; i >= 0; i-- {
		for j := len(turns[i].Items) - 1; j >= 0; j-- {
			it := turns[i].Items[j]
			if it.Kind == "assistant" && strings.TrimSpace(it.Text) != "" {
				return agentproto.CleanSubagentResultPreview(it.Text, 400)
			}
		}
		if strings.TrimSpace(turns[i].ErrorMessage) != "" {
			return agentproto.CleanSubagentResultPreview(turns[i].ErrorMessage, 400)
		}
	}
	return ""
}

func parseAntigravityTranscriptJSONL(path, threadID string) []agentproto.HydrateTurn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var turns []agentproto.HydrateTurn
	var cur *agentproto.HydrateTurn
	stepSeq := 0

	flushTurn := func() {
		if cur != nil && len(cur.Items) > 0 {
			turns = append(turns, *cur)
		}
		cur = nil
	}

	for scanner.Scan() {
		var row struct {
			StepIndex int    `json:"step_index"`
			Type      string `json:"type"`
			Status    string `json:"status"`
			CreatedAt string `json:"created_at"`
			Content   string `json:"content"`
			Thinking  string `json:"thinking"`
			Error     string `json:"error"`
			ToolCalls []struct {
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Args      json.RawMessage `json:"args"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		stepSeq++
		switch strings.ToUpper(strings.TrimSpace(row.Type)) {
		case "SYSTEM_MESSAGE":
			// Skip opening launch-prompt envelope (step_index 0), matching T3 Code AntigravityChildWork.ts.
			continue
		case "USER_INPUT":
			cleanUserText := agentproto.UnwrapAntigravityTranscriptUserText(row.Content)
			cleanUserText, media := extractInlineTranscriptAttachments(cleanUserText)
			if strings.TrimSpace(cleanUserText) == "" && len(media) == 0 {
				continue
			}
			flushTurn()
			tsMs := int64(0)
			if t, tErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(row.CreatedAt)); tErr == nil {
				tsMs = t.UnixMilli()
			}
			turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
			cur = &agentproto.HydrateTurn{
				TurnID:      turnID,
				Status:      "completed",
				StartedAtMs: tsMs,
				Items: []agentproto.TurnItem{{
					ID:          fmt.Sprintf("%s-u-%d", turnID, stepSeq),
					Kind:        "user",
					Text:        truncateUTF8Bytes(cleanUserText, maxHydrateItemTextBytes),
					Attachments: syncAttachmentsFromMedia(media),
					Media:       media,
					Status:      "completed",
				}},
			}
		case "PLANNER_RESPONSE":
			if cur == nil {
				turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
				cur = &agentproto.HydrateTurn{TurnID: turnID, Status: "completed"}
			}
			if strings.TrimSpace(row.Thinking) != "" {
				cur.Items = append(cur.Items, agentproto.TurnItem{
					ID:          fmt.Sprintf("%s-th-%d", cur.TurnID, stepSeq),
					Kind:        "thought",
					ThoughtText: truncateUTF8Bytes(row.Thinking, maxHydrateItemTextBytes),
					Status:      "completed",
				})
			}
			for tcIdx, tc := range row.ToolCalls {
				tcID := firstNonEmptyString(tc.ID, fmt.Sprintf("%s-tc-%d-%d", cur.TurnID, stepSeq, tcIdx))
				rawArgs := tc.Args
				if len(rawArgs) == 0 {
					rawArgs = tc.Arguments
				}
				cur.Items = append(cur.Items, buildTranscriptToolTurnItem(tcID, tc.Name, rawArgs))
			}
			if cleanContent := stripAntigravityControlComments(row.Content); strings.TrimSpace(cleanContent) != "" {
				cur.Items = append(cur.Items, agentproto.TurnItem{
					ID:     fmt.Sprintf("%s-a-%d", cur.TurnID, stepSeq),
					Kind:   "assistant",
					Text:   truncateUTF8Bytes(cleanContent, maxHydrateItemTextBytes),
					Status: "completed",
				})
			}
			if strings.TrimSpace(row.Error) != "" {
				cur.Status = "failed"
				cur.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
			}
		default:
			if strings.TrimSpace(row.Error) != "" {
				if cur == nil {
					turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
					cur = &agentproto.HydrateTurn{TurnID: turnID, Status: "failed"}
				}
				cur.Status = "failed"
				cur.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
			}
		}
	}
	flushTurn()
	return turns
}

func buildTranscriptToolTurnItem(id, name string, rawArgs json.RawMessage) agentproto.TurnItem {
	decoded := decodeAntigravityTranscriptArgs(rawArgs)
	argVal := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(decoded[k]); v != "" {
				return v
			}
		}
		return ""
	}
	pathVal := argVal("AbsolutePath", "absolute_path", "TargetFile", "target_file", "Path", "path", "DirectoryPath", "directory_path", "SearchDirectory", "search_directory")
	cmdVal := argVal("CommandLine", "command_line", "commandLine", "command")
	queryVal := argVal("Query", "query", "Pattern", "pattern")
	urlVal := argVal("Url", "url", "URL")
	lower := strings.ToLower(strings.TrimSpace(name))

	switch lower {
	case "read_file", "view_file", "client_view_file":
		if pathVal != "" {
			return agentproto.TurnItem{
				ID:      id,
				Kind:    "command",
				Command: "Read " + filepath.Base(pathVal),
				Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: pathVal, Name: filepath.Base(pathVal)}},
				Status:  "completed",
			}
		}
	case "list_dir", "find_by_name", "list_files":
		return agentproto.TurnItem{
			ID:      id,
			Kind:    "command",
			Command: firstNonEmptyString("List "+filepath.Base(pathVal), name),
			Actions: []agentproto.CommandActionMeta{{Kind: "list_files", Path: pathVal, Name: filepath.Base(pathVal)}},
			Status:  "completed",
		}
	case "grep_search", "search_files":
		q := firstNonEmptyString(queryVal, pathVal, name)
		return agentproto.TurnItem{
			ID:      id,
			Kind:    "command",
			Command: "Search " + q,
			Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: q, Path: pathVal}},
			Status:  "completed",
		}
	case "search_web":
		return agentproto.TurnItem{
			ID:     id,
			Kind:   "web_search",
			Query:  firstNonEmptyString(queryVal, name),
			Status: "completed",
		}
	case "read_url_content", "open_page":
		return agentproto.TurnItem{
			ID:     id,
			Kind:   "web_search",
			Source: "open_page",
			Query:  firstNonEmptyString(urlVal, queryVal, name),
			Status: "completed",
		}
	case "invoke_subagent", "start_subagent":
		role := argVal("Role", "role")
		prompt := argVal("Prompt", "prompt")
		model := argVal("Model", "model")
		return agentproto.TurnItem{
			ID:       id,
			Kind:     "subagent",
			ToolName: "invoke_subagent",
			Text:     role,
			Status:   "completed",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: "antigravity:" + id,
				Role:       role,
				Title:      firstNonEmptyString(role, "Antigravity subagent"),
				Origin:     agentproto.SubagentOriginProviderNative,
				Model:      model,
				Status:     agentproto.SubagentStatusCompleted,
				Message:    prompt,
			}},
		}
	case "run_command":
		if cmdVal != "" {
			return agentproto.TurnItem{
				ID:      id,
				Kind:    "command",
				Command: agentproto.UnwrapShellCommand(cmdVal),
				Status:  "completed",
			}
		}
	case "write_to_file", "write_file":
		if pathVal != "" {
			return agentproto.TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []agentproto.FileChangeMeta{{Path: pathVal, Kind: "add"}},
				Status:  "completed",
			}
		}
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		if pathVal != "" {
			return agentproto.TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []agentproto.FileChangeMeta{{Path: pathVal, Kind: "update"}},
				Status:  "completed",
			}
		}
	case "update_steps":
		if entries, ok := extractAntigravityUpdateStepsPlan(rawArgs); ok {
			if planText := formatAntigravityPlanLines(entries); planText != "" {
				return agentproto.TurnItem{
					ID:     id,
					Kind:   "plan",
					Source: "checklist",
					Text:   planText,
					Status: "completed",
				}
			}
		}
	}
	return agentproto.TurnItem{
		ID:      id,
		Kind:    "command",
		Command: firstNonEmptyString(name, "tool"),
		Output:  truncateHeadTailUTF8Bytes(string(rawArgs), maxItemOutputBytes),
		Status:  "completed",
	}
}

func (s *Service) forkAntigravitySession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = ForkPlaceholderTitle(sess.Title)
	}

	srcHist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	sanitizeAntigravityTurnsControlComments(srcHist.Turns)
	srcNativeID := sess.ActiveNativeThreadID()
	forkedTurns, isForkAtHead := sliceTurnsForFork(srcHist.Turns, opts)

	// Align with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
	// try native ACP `session/fork` when forking from session head, the source is not busy,
	// and the ACP server negotiated sessionCapabilities.fork; otherwise fall back to a fresh
	// session carrying a strictly budgeted portable history handoff.
	s.agy.rt.mu.Lock()
	agyTurnBusy := srcNativeID != "" && s.agy.rt.activeTurns[srcNativeID] != nil
	s.agy.rt.mu.Unlock()
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || agyTurnBusy || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = s.tryNativeAntigravityFork(ctx, sess.ID, proj.RootPath, srcNativeID)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if newNativeThreadID != "" {
		s.bindAntigravityResourceMarker(forked.ID, newNativeThreadID)
	}
	forked, snap = s.finalizeForkedLocalHistory(sess.ID, forked, snap, LocalHistoryNamespaceAntigravity, newNativeThreadID, forkedTurns)
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) tryNativeAntigravityFork(ctx context.Context, sessionID, projectRoot, srcNativeID string) string {
	s.agy.rt.mu.Lock()
	client := s.antigravityClientForThreadLocked(srcNativeID)
	hasFactory := s.agy.rt.connFactory != nil
	s.agy.rt.mu.Unlock()

	if client == nil && hasFactory {
		c, err := s.ensureAntigravityClient(ctx, projectRoot)
		if err != nil {
			return ""
		}
		client = c
	}
	if client == nil || !client.SupportsFork() {
		return ""
	}
	var additionalDirs []string
	if mediaDir := s.antigravitySessionMediaDir(sessionID); mediaDir != "" {
		additionalDirs = append(additionalDirs, mediaDir)
	}
	forkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := client.SessionFork(forkCtx, srcNativeID, projectRoot, additionalDirs, nil, nil)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res.SessionID)
}

func turnHasUserInitiatedItem(t agentproto.HydrateTurn) bool {
	for _, it := range t.Items {
		if it.Kind == "user" && it.Phase != "steer" {
			return true
		}
	}
	return false
}

func countAntigravityUserTurns(turns []agentproto.HydrateTurn) int {
	n := 0
	for _, t := range turns {
		if turnHasUserInitiatedItem(t) {
			n++
		}
	}
	return n
}

func (s *Service) rollbackAntigravitySession(ctx context.Context, sess agentproto.Session, numTurns uint32) (agentproto.HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadLocalHistory(LocalHistoryNamespaceAntigravity, sess.ID)
	sanitizeAntigravityTurnsControlComments(hist.Turns)
	if len(hist.Turns) == 0 {
		return s.hydrateAntigravitySession(ctx, sess)
	}
	keep := 0
	seenUserTurns := uint32(0)
	hasAnyUserTurn := false
	for i := len(hist.Turns) - 1; i >= 0; i-- {
		if turnHasUserInitiatedItem(hist.Turns[i]) {
			hasAnyUserTurn = true
			seenUserTurns++
			if seenUserTurns == numTurns {
				keep = i
				break
			}
		}
	}
	if !hasAnyUserTurn {
		keep = len(hist.Turns) - int(numTurns)
		if keep < 0 {
			keep = 0
		}
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}
