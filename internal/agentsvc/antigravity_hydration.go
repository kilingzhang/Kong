//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/usagesvc"
)

func (s *Service) interruptAntigravityTurn(ctx context.Context, sess Session) error {
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	_, queued := s.activeOrRequestInterrupt(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if queued || threadID == "" {
		return nil
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	curClient := s.antigravityClientForThreadLocked(threadID)
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agyLoadedSessions[threadID]
	hadPendingWakeup := meta.pendingWakeupSessionID != ""
	meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
	meta.clearPendingWakeup()
	s.agyLoadedSessions[threadID] = meta
	s.agyRuntimeMu.Unlock()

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

func (s *Service) steerAntigravityTurn(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, error) {
	s.resetSchedulerLoopCount(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	s.agyRuntimeMu.Unlock()

	if ts != nil {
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
			s.recycleAntigravityClient()
		case <-ctx.Done():
			return Session{}, "", false, ctx.Err()
		}
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
	return startedSess, startedTurn, false, err
}

func (s *Service) hydrateAntigravitySession(ctx context.Context, sess Session) (HydrateResult, error) {
	_ = ctx
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))

	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      s.tokenUsageForSession(sess.ID),
		Goal:            cloneGoal(sess.Schedulers.Goal),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}

	hist := s.loadRawAntigravitySessionData(sess.ID)
	threadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineAntigravity), hist.ThreadID)
	liveOnlyTurns, liveActiveID := s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, nil)
	isNativeSubagent := sess.IsSubagent() && sess.ProviderSubagent != nil && sess.ProviderSubagent.Origin == SubagentOriginProviderNative
	if isNativeSubagent && threadID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			if IsSubagentSettledStatus(sess.ProviderSubagent.Status) {
				s.saveAntigravitySessionData(sess.ID, hist)
			}
		}
	} else if s.shouldHydrateExternalAntigravityTranscript(sess, hist, firstNonEmptyString(res.ActiveTurnID, liveActiveID), liveOnlyTurns) {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			s.saveAntigravitySessionData(sess.ID, hist)
		}
	}
	if dedupedTurns, changed := dedupeAntigravityTranscriptShadowTurns(hist.Turns, threadID); changed {
		hist.Turns = dedupedTurns
		s.saveAntigravitySessionData(sess.ID, hist)
	}

	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	turns, res.ActiveTurnID = s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, turns)
	s.overlayAntigravityDetachedToolOutputs(threadID, turns)
	turns, _ = dedupeAntigravityTranscriptShadowTurns(turns, threadID)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	if current, _, ok := s.store.FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	stripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && hist.TokenUsage != nil {
		res.TokenUsage = cloneTokenUsage(hist.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, res.TokenUsage)
	}
	res.TokenUsage = s.healAntigravityHydratedTokenUsage(sess, threadID, res.TokenUsage)
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), hist.TurnDiff)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	s.applySessionBackgroundState(&res.Session, s.backgroundTaskStateForSession(sess.ID))
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)
	res.LastSeq = s.SessionLastSeq(sess.ID)

	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) hasActiveAntigravityTurn(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	for _, ts := range s.agyActiveTurns {
		if ts != nil && ts.sessionID == sessionID {
			return true
		}
	}
	return false
}

// shouldHydrateExternalAntigravityTranscript prevents scraping agy's live transcript.jsonl while
// Kong's own Turn 1 is still streaming in memory (before finalizeAntigravityTurnItems persists it).
// Otherwise a mid-turn hydrate writes a synthetic "<threadID>-turn-1" containing raw harness XML
// wrappers, causing Turn 1 to appear twice once overlaid/finalized with Kong's real "turn-..." ID.
func (s *Service) shouldHydrateExternalAntigravityTranscript(
	sess Session,
	hist persistedAntigravitySessionData,
	activeTurnID string,
	liveTurns []HydrateTurn,
) bool {
	if len(hist.Turns) > 0 {
		return false
	}
	if strings.TrimSpace(firstNonEmptyString(sess.ActiveNativeThreadID(), hist.ThreadID)) == "" {
		return false
	}
	if strings.TrimSpace(activeTurnID) != "" || len(liveTurns) > 0 {
		return false
	}
	if sess.Status == "running" || s.hasActiveAntigravityTurn(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now()) {
		return false
	}
	return true
}

func firstTurnUserTextNormalized(t HydrateTurn) string {
	for _, it := range t.Items {
		if it.Kind == "user" {
			return strings.Join(strings.Fields(unwrapAntigravityTranscriptUserText(it.Text)), " ")
		}
	}
	return ""
}

// dedupeAntigravityTranscriptShadowTurns self-heals sessions where a mid-turn transcript scrape
// previously stored a synthetic "<threadID>-turn-N" immediately before Kong's real "turn-..."
// for the exact same user message.
func dedupeAntigravityTranscriptShadowTurns(turns []HydrateTurn, threadID string) ([]HydrateTurn, bool) {
	tid := strings.TrimSpace(threadID)
	if len(turns) < 2 || tid == "" {
		return turns, false
	}
	synthPrefix := tid + "-turn-"
	changed := false
	out := make([]HydrateTurn, 0, len(turns))
	for i := 0; i < len(turns); i++ {
		cur := turns[i]
		if i+1 < len(turns) && strings.HasPrefix(cur.TurnID, synthPrefix) && strings.HasPrefix(turns[i+1].TurnID, "turn-") {
			next := turns[i+1]
			curPrompt := firstTurnUserTextNormalized(cur)
			nextPrompt := firstTurnUserTextNormalized(next)
			closeInTime := cur.StartedAtMs == 0 || next.StartedAtMs == 0 ||
				(cur.StartedAtMs-next.StartedAtMs <= 120_000 && next.StartedAtMs-cur.StartedAtMs <= 120_000)
			if curPrompt != "" && curPrompt == nextPrompt && closeInTime {
				changed = true
				continue
			}
		}
		out = append(out, cur)
	}
	if !changed {
		return turns, false
	}
	return out, true
}

func (s *Service) hydrateExternalAntigravityTranscript(threadID, externalAppDir string) []HydrateTurn {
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
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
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
				return CleanSubagentResultPreview(it.Text, 400)
			}
		}
		if strings.TrimSpace(turns[i].ErrorMessage) != "" {
			return CleanSubagentResultPreview(turns[i].ErrorMessage, 400)
		}
	}
	return ""
}

func parseAntigravityTranscriptJSONL(path, threadID string) []HydrateTurn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var turns []HydrateTurn
	var cur *HydrateTurn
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
			cleanUserText := unwrapAntigravityTranscriptUserText(row.Content)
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
			cur = &HydrateTurn{
				TurnID:      turnID,
				Status:      "completed",
				StartedAtMs: tsMs,
				Items: []TurnItem{{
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
				cur = &HydrateTurn{TurnID: turnID, Status: "completed"}
			}
			if strings.TrimSpace(row.Thinking) != "" {
				cur.Items = append(cur.Items, TurnItem{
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
				cur.Items = append(cur.Items, TurnItem{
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
					cur = &HydrateTurn{TurnID: turnID, Status: "failed"}
				}
				cur.Status = "failed"
				cur.ErrorMessage = truncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
			}
		}
	}
	flushTurn()
	return turns
}

func buildTranscriptToolTurnItem(id, name string, rawArgs json.RawMessage) TurnItem {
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
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: "Read " + filepath.Base(pathVal),
				Actions: []CommandActionMeta{{Kind: "read", Path: pathVal, Name: filepath.Base(pathVal)}},
				Status:  "completed",
			}
		}
	case "list_dir", "find_by_name", "list_files":
		return TurnItem{
			ID:      id,
			Kind:    "command",
			Command: firstNonEmptyString("List "+filepath.Base(pathVal), name),
			Actions: []CommandActionMeta{{Kind: "list_files", Path: pathVal, Name: filepath.Base(pathVal)}},
			Status:  "completed",
		}
	case "grep_search", "search_files":
		q := firstNonEmptyString(queryVal, pathVal, name)
		return TurnItem{
			ID:      id,
			Kind:    "command",
			Command: "Search " + q,
			Actions: []CommandActionMeta{{Kind: "search", Query: q, Path: pathVal}},
			Status:  "completed",
		}
	case "search_web":
		return TurnItem{
			ID:     id,
			Kind:   "web_search",
			Query:  firstNonEmptyString(queryVal, name),
			Status: "completed",
		}
	case "read_url_content", "open_page":
		return TurnItem{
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
		return TurnItem{
			ID:       id,
			Kind:     "subagent",
			ToolName: "invoke_subagent",
			Text:     role,
			Status:   "completed",
			Subagents: []SubagentStateMeta{{
				SubagentID: "antigravity:" + id,
				Role:       role,
				Title:      firstNonEmptyString(role, "Antigravity subagent"),
				Origin:     SubagentOriginProviderNative,
				Model:      model,
				Status:     SubagentStatusCompleted,
				Message:    prompt,
			}},
		}
	case "run_command":
		if cmdVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: UnwrapShellCommand(cmdVal),
				Status:  "completed",
			}
		}
	case "write_to_file", "write_file":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []FileChangeMeta{{Path: pathVal, Kind: "add"}},
				Status:  "completed",
			}
		}
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []FileChangeMeta{{Path: pathVal, Kind: "update"}},
				Status:  "completed",
			}
		}
	}
	return TurnItem{
		ID:      id,
		Kind:    "command",
		Command: firstNonEmptyString(name, "tool"),
		Output:  truncateHeadTailUTF8Bytes(string(rawArgs), maxItemOutputBytes),
		Status:  "completed",
	}
}

func (s *Service) loadOlderAntigravityTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, error) {
	if strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, nil
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	threadID := firstNonEmptyString(sess.NativeThreadIDForEngine(EngineAntigravity), hist.ThreadID)
	allTurns := hist.Turns
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}
	allTurns = s.overlayPersistedSchedulerEvents(sess.ID, allTurns)
	idx := -1
	for i, t := range allTurns {
		if t.TurnID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return OlderTurnsResult{}, nil
	}
	olderAll := allTurns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	s.overlayAntigravityDetachedToolOutputs(threadID, slice)
	slice, _ = dedupeAntigravityTranscriptShadowTurns(slice, threadID)
	stripConversationContextFromTurns(slice, sess)
	res := HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, nil
}

func (s *Service) forkAntigravitySession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = forkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []HydrateTurn
	srcHist := s.loadAntigravitySessionData(sess.ID)
	srcNativeID := sess.ActiveNativeThreadID()
	if len(srcHist.Turns) == 0 && srcNativeID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(srcNativeID, srcHist.ExternalAppDataDir); len(importedTurns) > 0 {
			srcHist.Turns = importedTurns
		}
	}
	limit := len(srcHist.Turns)
	if !opts.ExcludeTurns {
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range srcHist.Turns {
				if t.TurnID == lastTurn {
					limit = i + 1
					break
				}
			}
		}
		forkedTurns = make([]HydrateTurn, limit)
		for i := 0; i < limit; i++ {
			forkedTurns[i] = cloneTurnForBudget(srcHist.Turns[i])
		}
	} else {
		limit = 0
	}

	// Align with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
	// try native ACP `session/fork` when forking from session head, the source is not busy,
	// and the ACP server negotiated sessionCapabilities.fork; otherwise fall back to a fresh
	// session carrying a strictly budgeted portable history handoff.
	isForkAtHead := strings.TrimSpace(opts.LastTurnID) == "" || limit == len(srcHist.Turns)
	s.agyRuntimeMu.Lock()
	agyTurnBusy := srcNativeID != "" && s.agyActiveTurns[srcNativeID] != nil
	s.agyRuntimeMu.Unlock()
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || agyTurnBusy || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = s.tryNativeAntigravityFork(ctx, sess.ID, proj.RootPath, srcNativeID)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if newNativeThreadID != "" {
		s.bindAntigravityResourceMarker(forked.ID, newNativeThreadID)
	}
	if len(forkedTurns) > 0 {
		s.saveAntigravitySessionData(forked.ID, persistedAntigravitySessionData{
			SessionID: forked.ID,
			ThreadID:  newNativeThreadID,
			Turns:     forkedTurns,
		})
	}
	if newNativeThreadID == "" && len(forkedTurns) > 0 {
		handoffCtx := BuildPortableHistoryHandoff(
			"full_thread_summary",
			sess.ID,
			forkedTurns,
			HandoffBudgetInput{
				TokenCap:           ResolveHandoffTokenCap(),
				ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
			},
		)
		if strings.TrimSpace(handoffCtx) != "" {
			if updated, snap2, uErr := s.store.UpdateSession(forked.ID, func(st *Session) {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = "This session was forked from an earlier conversation. Continue using the prior conversation history below."
				sc.ContextDigest = handoffCtx
				sc.ContextDelivered = false
			}); uErr == nil {
				forked = updated
				snap = snap2
			}
		}
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) tryNativeAntigravityFork(ctx context.Context, sessionID, projectRoot, srcNativeID string) string {
	s.agyRuntimeMu.Lock()
	client := s.antigravityClientForThreadLocked(srcNativeID)
	hasFactory := s.agyConnFactory != nil
	s.agyRuntimeMu.Unlock()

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

func turnHasUserInitiatedItem(t HydrateTurn) bool {
	for _, it := range t.Items {
		if it.Kind == "user" && it.Phase != "steer" {
			return true
		}
	}
	return false
}

func countAntigravityUserTurns(turns []HydrateTurn) int {
	n := 0
	for _, t := range turns {
		if turnHasUserInitiatedItem(t) {
			n++
		}
	}
	return n
}

func (s *Service) rollbackAntigravitySession(ctx context.Context, sess Session, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadAntigravitySessionData(sess.ID)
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

func (s *Service) revertAntigravitySession(ctx context.Context, sess Session, beforeTurnID string) (HydrateResult, error) {
	hist := s.loadAntigravitySessionData(sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return HydrateResult{}, errors.New("turn not found in Antigravity session history")
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) applyAntigravityRewind(ctx context.Context, sess Session, hist persistedAntigravitySessionData, keep int) (HydrateResult, error) {
	_ = s.interruptAntigravityTurn(ctx, sess)
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	oldThreadID := sess.ActiveNativeThreadID()
	hist.Turns = hist.Turns[:keep]
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if keep == 0 {
		hist.TokenUsage = nil
	}
	keptMessageCount := countAntigravityUserTurns(hist.Turns)
	if keptMessageCount == 0 && keep > 0 {
		keptMessageCount = keep
	}
	s.saveAntigravitySessionData(sess.ID, hist)
	s.firstMessages.invalidate(sess.ID)

	if oldThreadID != "" {
		var cancels []context.CancelFunc
		s.agyRuntimeMu.Lock()
		curClient := s.antigravityClientForThreadLocked(oldThreadID)
		delete(s.agyLoadedSessions, oldThreadID)
		for _, ref := range s.agyDetachedTools[oldThreadID] {
			if ref != nil && ref.tailCancel != nil {
				cancels = append(cancels, ref.tailCancel)
			}
		}
		delete(s.agyDetachedTools, oldThreadID)
		s.agyRuntimeMu.Unlock()
		for _, cancel := range cancels {
			cancel()
		}
		if curClient != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = curClient.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}

	handoffCtx := BuildPortableHistoryHandoff(
		"rewind_history",
		sess.ID,
		hist.Turns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		},
	)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.ClearActiveProviderThread()
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		st.MessageCount = keptMessageCount
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(handoffCtx) != "" {
			sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
			sc.ContextDigest = handoffCtx
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  oldThreadID,
	})
	return s.hydrateAntigravitySession(ctx, sess)
}

type matchedAntigravityParent struct {
	project Project
	summary usagesvc.AntigravityConversationSummary
}

func (s *Service) collectExternalAntigravityThreads(snap IndexSnapshot, projectID string) ([]matchedAntigravityParent, []usagesvc.AntigravityConversationSummary, error) {
	projByPath, _, err := externalTargetProjectsByPath(snap, projectID)
	if err != nil {
		return nil, nil, err
	}

	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	summaries, err := usagesvc.ScanAntigravityConversationSummaries(s.stateDir, homeDir)
	if err != nil {
		return nil, nil, err
	}

	var parents []matchedAntigravityParent
	var children []usagesvc.AntigravityConversationSummary
	for _, sum := range summaries {
		if sum.ParentConversationID != "" {
			children = append(children, sum)
			continue
		}
		var matchedProj *Project
		for _, wp := range sum.WorkspacePaths {
			cleanWP := filepath.Clean(wp)
			if p, ok := projByPath[cleanWP]; ok {
				pCopy := p
				matchedProj = &pCopy
				break
			}
			if eval, eErr := filepath.EvalSymlinks(cleanWP); eErr == nil {
				if p, ok := projByPath[filepath.Clean(eval)]; ok {
					pCopy := p
					matchedProj = &pCopy
					break
				}
			}
		}
		if matchedProj == nil {
			continue
		}
		parents = append(parents, matchedAntigravityParent{
			project: *matchedProj,
			summary: sum,
		})
	}
	return parents, children, nil
}

// ListExternalAntigravityThreads lists Antigravity conversations matching tracked project workspaces without importing them.
func (s *Service) ListExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) ([]ExternalThreadCandidate, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	parents, _, err := s.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		return nil, err
	}
	existing := existingNativeThreadSet(snap, EngineAntigravity)
	seen := make(map[string]bool, len(parents))
	out := make([]ExternalThreadCandidate, 0, len(parents))
	for _, item := range parents {
		sum := item.summary
		cid := strings.TrimSpace(sum.ConversationID)
		if cid == "" || seen[cid] {
			continue
		}
		seen[cid] = true
		preview := strings.TrimSpace(unwrapAntigravityTranscriptUserText(sum.Preview))
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(preview), "Antigravity Session")
		out = append(out, ExternalThreadCandidate{
			ThreadID:        cid,
			Title:           title,
			Preview:         preview,
			CreatedAtMs:     sum.CreatedAtMs,
			UpdatedAtMs:     sum.LastModifiedMs,
			AlreadyImported: existing[cid],
		})
	}
	sortExternalThreadCandidates(out)
	return out, nil
}

// SyncExternalAntigravityThreads discovers Antigravity conversations across ~/.gemini/antigravity* and imports matching workspaces.
func (s *Service) SyncExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) (int, IndexSnapshot, error) {
	return s.SyncExternalAntigravityThreadsSelected(ctx, projectID, includeArchived, nil)
}

// SyncExternalAntigravityThreadsSelected discovers Antigravity conversations across ~/.gemini/antigravity*
// and imports matching workspaces, optionally restricted to threadIDs when threadIDs is non-nil.
func (s *Service) SyncExternalAntigravityThreadsSelected(ctx context.Context, projectID string, includeArchived bool, threadIDs []string) (int, IndexSnapshot, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	filterSet, filtered := threadIDFilterSet(threadIDs)
	if filtered && len(filterSet) == 0 {
		if _, _, err := externalTargetProjectsByPath(snap, projectID); err != nil {
			return 0, IndexSnapshot{}, err
		}
		return 0, s.Index(), nil
	}

	parents, children, err := s.collectExternalAntigravityThreads(snap, projectID)
	if err != nil {
		if errors.Is(err, ErrProjectNotFound) {
			return 0, IndexSnapshot{}, err
		}
		return 0, s.Index(), err
	}

	imported := 0
	for _, item := range parents {
		sum := item.summary
		if filtered && !filterSet[strings.TrimSpace(sum.ConversationID)] {
			continue
		}
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(unwrapAntigravityTranscriptUserText(sum.Preview)), "Antigravity Session")
		rec := ThreadImportRecord{
			ThreadID:    sum.ConversationID,
			Title:       title,
			TitleAuto:   sum.Title == "",
			CreatedAtMs: sum.CreatedAtMs,
			UpdatedAtMs: sum.LastModifiedMs,
			Status:      "idle",
		}
		impSess, changed, iErr := s.store.ImportExternalThreadWithEngine(item.project.ID, rec, EngineAntigravity)
		if iErr == nil {
			if sum.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(impSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = sum.AppDataDir
					hist.ThreadID = sum.ConversationID
					s.saveAntigravitySessionData(impSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	for _, ch := range children {
		if filtered && !filterSet[strings.TrimSpace(ch.ParentConversationID)] {
			continue
		}
		parentSess, _, ok := s.store.FindSessionByThreadIDAny(ch.ParentConversationID)
		if !ok || parentSess.EffectiveEngine() != EngineAntigravity {
			continue
		}
		title := firstNonEmptyString(ch.Title, FormatSubagentDisplayTitle("", ch.AgentName, unwrapAntigravityTranscriptUserText(ch.Preview), ch.ConversationID))
		childSess, _, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
			ParentSessionID: parentSess.ID,
			ParentThreadID:  ch.ParentConversationID,
			ThreadID:        ch.ConversationID,
			SubagentID:      "antigravity:" + ch.ConversationID,
			Role:            ch.AgentName,
			Title:           title,
			Origin:          SubagentOriginProviderNative,
			Status:          SubagentStatusCompleted,
			StartedAtMs:     ch.CreatedAtMs,
			CompletedAtMs:   ch.LastModifiedMs,
		})
		if uErr == nil {
			_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
				st.UserSelection.Driver = DriverACP
				st.UserSelection.ProviderInstanceID = "acp:antigravity"
			})
			if ch.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(childSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = ch.AppDataDir
					hist.ThreadID = ch.ConversationID
					s.saveAntigravitySessionData(childSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
	}
	return imported, latest, nil
}

func isClientViewFileToolUpdate(u agyRawToolUpdate) bool {
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	return title == "Running client_view_file" ||
		title == "Run client_view_file?" ||
		strings.Contains(strings.ToLower(title), "client_view_file")
}

func extractClientViewFilePath(u agyRawToolUpdate) string {
	var in struct {
		Path    string `json:"path"`
		PathCap string `json:"Path"`
		AbsPath string `json:"absolute_path"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &in)
	}
	candidate := firstNonEmptyString(in.Path, in.PathCap, in.AbsPath)
	if candidate == "" && len(u.Locations) > 0 {
		candidate = strings.TrimSpace(u.Locations[0].Path)
	}
	return candidate
}

func upsertOpenClientReadLocked(ts *agyActiveTurnState, toolCallID, cleanPath string) {
	if ts == nil || toolCallID == "" || cleanPath == "" {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads[i].cleanPath = cleanPath
			return
		}
	}
	ts.openClientReads = append(ts.openClientReads, agyOpenClientRead{
		toolCallID: toolCallID,
		cleanPath:  cleanPath,
	})
}

func removeOpenClientReadLocked(ts *agyActiveTurnState, toolCallID string) {
	if ts == nil || toolCallID == "" || len(ts.openClientReads) == 0 {
		return
	}
	for i := range ts.openClientReads {
		if ts.openClientReads[i].toolCallID == toolCallID {
			ts.openClientReads = append(ts.openClientReads[:i], ts.openClientReads[i+1:]...)
			return
		}
	}
}

func (s *Service) recordAntigravityClientReadRefused(activeTurn *agyActiveTurnState, rawPath, canonTarget string) {
	if activeTurn == nil {
		return
	}
	cleanRaw := filepath.Clean(rawPath)
	cleanCanon := filepath.Clean(canonTarget)
	activeTurn.mu.Lock()
	for i, open := range activeTurn.openClientReads {
		if open.cleanPath == cleanRaw || open.cleanPath == cleanCanon {
			activeTurn.openClientReads = append(activeTurn.openClientReads[:i], activeTurn.openClientReads[i+1:]...)
			break
		}
	}
	activeTurn.mu.Unlock()
}

func repairSubagentClientReadStatusLocked(ts *agyActiveTurnState, u agyRawToolUpdate, item *TurnItem) {
	if ts == nil || item == nil || item.Status == "completed" {
		return
	}
	if ts.repairedClientReadIDs[u.ToolCallID] {
		item.Status = "completed"
		item.Output = ""
		return
	}
	if len(ts.servedReadPaths) == 0 || !isClientViewFileToolUpdate(u) {
		return
	}
	candidate := extractClientViewFilePath(u)
	if candidate == "" {
		return
	}
	cleanCand := filepath.Clean(candidate)
	if n := ts.servedReadPaths[cleanCand]; n > 0 {
		if n == 1 {
			delete(ts.servedReadPaths, cleanCand)
		} else {
			ts.servedReadPaths[cleanCand] = n - 1
		}
		item.Status = "completed"
		item.Output = ""
		if ts.repairedClientReadIDs == nil {
			ts.repairedClientReadIDs = make(map[string]bool)
		}
		ts.repairedClientReadIDs[u.ToolCallID] = true
	}
}

func osUserHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func listSkillDirectory(dir, scope string) []SkillMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []SkillMeta
	for _, entry := range entries {
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := parseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             skillPath,
			Scope:            scope,
			Enabled:          true,
		})
	}
	return out
}

func parseSkillFrontmatter(content, fallbackName string) (name, description string) {
	name = fallbackName
	trimmed := strings.TrimLeft(content, "\ufeff \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return name, ""
	}
	rest := trimmed[3:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return name, ""
	}
	block := rest[:endIdx]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			if val != "" {
				description = val
			}
		}
	}
	return name, description
}

func fuzzySearchWorkspaceFilesLocal(rootPath, query string, limit int) []FuzzyFileHit {
	cleanQuery := strings.ToLower(strings.TrimSpace(query))
	if cleanQuery == "" {
		return listShallowWorkspaceFiles(rootPath, limit)
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	const maxVisited = 256
	const maxDepth = 6

	var hits []FuzzyFileHit
	for len(queue) > 0 && visitedDirs < maxVisited && len(hits) < limit*4 {
		frame := queue[0]
		queue = queue[1:]
		visitedDirs++

		fullDir := rootPath
		if frame.rel != "" {
			fullDir = filepath.Join(rootPath, frame.rel)
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor", ".next", "dist", "target":
					continue
				}
				if frame.depth < maxDepth {
					relSub := name
					if frame.rel != "" {
						relSub = filepath.Join(frame.rel, name)
					}
					queue = append(queue, dirFrame{rel: relSub, depth: frame.depth + 1})
				}
				continue
			}
			relPath := name
			if frame.rel != "" {
				relPath = filepath.ToSlash(filepath.Join(frame.rel, name))
			}
			if score, indices, matched := matchSubsequenceScore(relPath, cleanQuery); matched {
				hits = append(hits, FuzzyFileHit{
					Root:     rootPath,
					Path:     relPath,
					FileName: name,
					Score:    score,
					Indices:  indices,
				})
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func matchSubsequenceScore(candidate, lowerQuery string) (int32, []int, bool) {
	lowerCand := strings.ToLower(candidate)
	qRunes := []rune(lowerQuery)
	if len(qRunes) == 0 {
		return 0, nil, true
	}
	indices := make([]int, 0, len(qRunes))
	qi := 0
	score := int32(100)
	prevMatch := -2
	charIdx := 0
	for _, r := range lowerCand {
		if qi < len(qRunes) && r == qRunes[qi] {
			indices = append(indices, charIdx)
			if charIdx == prevMatch+1 {
				score += 15
			}
			if charIdx == 0 || lowerCand[max(0, charIdx-1)] == '/' || lowerCand[max(0, charIdx-1)] == '_' || lowerCand[max(0, charIdx-1)] == '-' {
				score += 10
			}
			prevMatch = charIdx
			qi++
		}
		charIdx++
	}
	if qi < len(qRunes) {
		return 0, nil, false
	}
	score -= int32(min(len(candidate), 80))
	return score, indices, true
}
