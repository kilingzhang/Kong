//go:build !ios && !android

package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type cachedAgyTranscript struct {
	size            int64
	modTimeUnixNano int64
	turns           []agentproto.HydrateTurn
}

var (
	agyTranscriptCacheMu sync.Mutex
	//archlint:allow ARCH-GLOBAL-MAP bounded file stat cache for external Antigravity transcripts
	agyTranscriptCache = make(map[string]cachedAgyTranscript)
)

func cloneAgyTurns(turns []agentproto.HydrateTurn) []agentproto.HydrateTurn {
	if len(turns) == 0 {
		return nil
	}
	out := make([]agentproto.HydrateTurn, len(turns))
	for i, t := range turns {
		out[i] = agentsvc.CloneTurnForBudget(t)
	}
	return out
}

func (d *Driver) interruptAntigravityTurn(ctx context.Context, sess agentproto.Session) error {
	d.svc.CancelPendingRequestsForSession(sess.ID, "cancelled")
	_, queued := d.svc.ActiveOrRequestInterrupt(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if queued || threadID == "" {
		return nil
	}

	d.agy.rt.mu.Lock()
	ts := d.agy.rt.activeTurns[threadID]
	curClient := d.antigravityClientForThreadLocked(threadID)
	if d.agy.rt.loadedSessions == nil {
		d.agy.rt.loadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := d.agy.rt.loadedSessions[threadID]
	hadPendingWakeup := meta.pendingWakeupSessionID != "" || meta.heldPromptSessionID != ""
	meta.suppressOutOfTurnUntil = time.Now().Add(3 * time.Second)
	meta.clearPendingWakeup()
	meta.heldPromptSessionID = ""
	d.agy.rt.loadedSessions[threadID] = meta
	d.agy.rt.mu.Unlock()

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
		d.settleAntigravityDetachedTools(threadID, "interrupted")
		return nil
	}
	d.settleAntigravityDetachedTools(threadID, "interrupted")
	d.clearIdleAntigravityCycles([]string{sess.ID})
	if hadPendingWakeup {
		d.svc.NotifyBackgroundWorkChanged()
	}
	if curClient != nil {
		return curClient.SessionCancel(threadID)
	}
	return nil
}

func (d *Driver) steerAntigravityTurn(ctx context.Context, sess agentproto.Session, opts agentproto.StartTurnOptions) (agentproto.Session, string, bool, error) {
	if d.svc.PendingCountForSession(sess.ID) > 0 {
		return agentproto.Session{}, "", false, errors.New("cannot steer while waiting for a permission or question answer; answer it or stop the turn first")
	}
	d.svc.ResetSchedulerLoopCount(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	d.agy.rt.mu.Lock()
	ts := d.agy.rt.activeTurns[threadID]
	d.agy.rt.mu.Unlock()

	if ts != nil {
		if !ts.isOutOfTurn && ts.client != nil && antigravitySupportsSkipPermissions(ts.client.runtimeVersion) {
			steeredSess, steeredTurn, err := d.steerAntigravityTurnNonDestructive(ctx, sess, ts, opts)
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
			d.recycleAntigravityClientIf(ts.client, threadID)
		case <-ctx.Done():
			return agentproto.Session{}, "", false, ctx.Err()
		}
	}
	startedSess, startedTurn, err := d.svc.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.ToTurnOptions())
	return startedSess, startedTurn, false, err
}

func (d *Driver) loadAntigravityPersistedHistory(sess agentproto.Session) agentsvc.HistorySnapshot {
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	threadID := agentsvc.FirstNonEmptyString(sess.NativeThreadIDForEngine(agentproto.EngineAntigravity), hist.ThreadID)
	isNativeSubagent := sess.IsSubagent() && sess.ProviderSubagent != nil && sess.ProviderSubagent.Origin == agentproto.SubagentOriginProviderNative
	if isNativeSubagent && threadID != "" {
		if importedTurns := d.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			sanitizeAntigravityTurnsControlComments(importedTurns)
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			if agentproto.IsSubagentSettledStatus(sess.ProviderSubagent.Status) {
				d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID, hist)
			}
		}
	}
	turns := hist.Turns
	sanitizeAntigravityTurnsControlComments(turns)
	d.overlayAntigravityDetachedToolOutputs(threadID, turns)
	return agentsvc.HistorySnapshot{
		Turns:      turns,
		ThreadID:   threadID,
		TokenUsage: agentsvc.CloneTokenUsage(hist.TokenUsage),
		TurnDiff:   hist.TurnDiff,
	}
}

func (d *Driver) hydrateAntigravitySession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	_ = ctx
	d.svc.FlushSession(sess.ID)
	sess.PendingCount = d.svc.PendingCountForSession(sess.ID)
	d.svc.ApplySessionBackgroundState(&sess, d.svc.BackgroundTaskStateForSession(sess.ID))

	res := agentproto.HydrateResult{
		Session:         sess,
		ActiveTurnID:    d.svc.ActiveTurnForSession(sess.ID),
		PendingRequests: d.svc.PendingRequests(sess.ID),
		AnsweredInputs:  d.svc.AnsweredInputsForSession(sess.ID),
		QueuedTurns:         d.svc.QueuedTurns(sess.ID),
		PendingSystemEvents: d.svc.PendingSystemEvents(sess.ID),
		TokenUsage:          d.svc.TokenUsageForSession(sess.ID),
		Goal:            agentproto.CloneGoal(sess.Schedulers.Goal),
		LastSeq:         d.svc.SessionLastSeq(sess.ID),
	}

	preSeq := d.svc.SessionLastSeq(sess.ID)
	preActive := res.ActiveTurnID
	snap := d.loadAntigravityPersistedHistory(sess)
	turns := snap.Turns
	turns, res.ActiveTurnID, res.LastSeq = d.svc.OverlayLiveStreamOnHydrateWithSeq(sess.ID, res.ActiveTurnID, turns, preSeq, preActive)
	d.overlayAntigravityDetachedToolOutputs(snap.ThreadID, turns)
	turns = d.svc.OverlayPersistedSchedulerEvents(sess.ID, turns)
	if current, _, ok := d.svc.Store().FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	agentsvc.StripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && snap.TokenUsage != nil {
		res.TokenUsage = agentsvc.CloneTokenUsage(snap.TokenUsage)
		d.svc.SeedTokenUsageIfAbsent(sess.ID, res.TokenUsage)
	}
	res.TokenUsage = d.healAntigravityHydratedTokenUsage(sess, snap.ThreadID, res.TokenUsage)
	res.TurnDiff = agentsvc.FirstNonEmptyString(d.svc.SessionTurnDiff(sess.ID), snap.TurnDiff)
	res.Session.PendingCount = d.svc.PendingCountForSession(sess.ID)
	d.svc.ApplySessionBackgroundState(&res.Session, d.svc.BackgroundTaskStateForSession(sess.ID))
	res.PendingRequests = d.svc.PendingRequests(sess.ID)
	res.AnsweredInputs = d.svc.AnsweredInputsForSession(sess.ID)
	res.QueuedTurns = d.svc.QueuedTurns(sess.ID)
	res.PendingSystemEvents = d.svc.PendingSystemEvents(sess.ID)
	res.Warnings = d.svc.SessionWarnings(sess.ID)

	agentsvc.TrimHydrateResultToBudget(&res, agentsvc.HydrateBudgetBytes())
	return res, nil
}

func (d *Driver) hydrateExternalAntigravityTranscript(threadID, externalAppDir string) []agentproto.HydrateTurn {
	if !isSafeAntigravityThreadID(threadID) {
		return nil
	}
	var dirs []string
	if strings.TrimSpace(externalAppDir) != "" {
		dirs = append(dirs, externalAppDir)
	}
	if acpDir := d.antigravityACPDataDir(); acpDir != "" {
		dirs = append(dirs, acpDir)
	}
	homeDir := d.svc.ConfiguredHomeDir()
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !d.svc.PurePATHOnly() {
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

func (d *Driver) summarizeAntigravitySubagentTranscript(conversationID string) string {
	turns := d.hydrateExternalAntigravityTranscript(conversationID, "")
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
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return nil
	}
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil
	}
	size := st.Size()
	mtime := st.ModTime().UnixNano()
	cacheKey := cleanPath + "\x00" + threadID
	agyTranscriptCacheMu.Lock()
	if hit, ok := agyTranscriptCache[cacheKey]; ok && hit.size == size && hit.modTimeUnixNano == mtime {
		out := cloneAgyTurns(hit.turns)
		agyTranscriptCacheMu.Unlock()
		return out
	}
	agyTranscriptCacheMu.Unlock()

	f, err := os.Open(cleanPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, 64*1024)

	var turns []agentproto.HydrateTurn
	var cur *agentproto.HydrateTurn
	stepSeq := 0

	flushTurn := func() {
		if cur != nil && len(cur.Items) > 0 {
			turns = append(turns, *cur)
		}
		cur = nil
	}

	for {
		line, readErr := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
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
			if json.Unmarshal(line, &row) == nil {
				stepSeq++
				switch strings.ToUpper(strings.TrimSpace(row.Type)) {
				case "SYSTEM_MESSAGE":
					// Skip opening launch-prompt envelope (step_index 0), matching T3 Code AntigravityChildWork.ts.
				case "USER_INPUT":
					cleanUserText := agentproto.UnwrapAntigravityTranscriptUserText(row.Content)
					cleanUserText, media := agentsvc.ExtractInlineTranscriptAttachments(cleanUserText)
					if strings.TrimSpace(cleanUserText) == "" && len(media) == 0 {
						break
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
							Text:        agentsvc.TruncateUTF8Bytes(cleanUserText, agentsvc.MaxHydrateItemTextBytes()),
							Attachments: agentsvc.SyncAttachmentsFromMedia(media),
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
							ThoughtText: agentsvc.TruncateUTF8Bytes(row.Thinking, agentsvc.MaxHydrateItemTextBytes()),
							Status:      "completed",
						})
					}
					for tcIdx, tc := range row.ToolCalls {
						tcID := agentsvc.FirstNonEmptyString(tc.ID, fmt.Sprintf("%s-tc-%d-%d", cur.TurnID, stepSeq, tcIdx))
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
							Text:   agentsvc.TruncateUTF8Bytes(cleanContent, agentsvc.MaxHydrateItemTextBytes()),
							Status: "completed",
						})
					}
					if strings.TrimSpace(row.Error) != "" {
						cur.Status = "failed"
						cur.ErrorMessage = agentsvc.TruncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
					}
				default:
					if strings.TrimSpace(row.Error) != "" {
						if cur == nil {
							turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
							cur = &agentproto.HydrateTurn{TurnID: turnID, Status: "failed"}
						}
						cur.Status = "failed"
						cur.ErrorMessage = agentsvc.TruncateUTF8Bytes(strings.TrimSpace(row.Error), 2048)
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			break
		}
	}
	flushTurn()
	agyTranscriptCacheMu.Lock()
	if len(agyTranscriptCache) >= 64 {
		clear(agyTranscriptCache)
	}
	agyTranscriptCache[cacheKey] = cachedAgyTranscript{
		size:            size,
		modTimeUnixNano: mtime,
		turns:           cloneAgyTurns(turns),
	}
	agyTranscriptCacheMu.Unlock()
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
			Command: agentsvc.FirstNonEmptyString("List "+filepath.Base(pathVal), name),
			Actions: []agentproto.CommandActionMeta{{Kind: "list_files", Path: pathVal, Name: filepath.Base(pathVal)}},
			Status:  "completed",
		}
	case "grep_search", "search_files":
		q := agentsvc.FirstNonEmptyString(queryVal, pathVal, name)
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
			Query:  agentsvc.FirstNonEmptyString(queryVal, name),
			Status: "completed",
		}
	case "read_url_content", "open_page":
		return agentproto.TurnItem{
			ID:     id,
			Kind:   "web_search",
			Source: "open_page",
			Query:  agentsvc.FirstNonEmptyString(urlVal, queryVal, name),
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
				Title:      agentsvc.FirstNonEmptyString(role, "Antigravity subagent"),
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
		Command: agentsvc.FirstNonEmptyString(name, "tool"),
		Output:  agentsvc.TruncateHeadTailUTF8Bytes(string(rawArgs), agentsvc.MaxItemOutputBytes),
		Status:  "completed",
	}
}

func (d *Driver) forkAntigravitySession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" && sess.EffectiveEngine() == agentproto.EngineAntigravity {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = agentsvc.ForkPlaceholderTitle(sess.Title)
	}

	srcHist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	sanitizeAntigravityTurnsControlComments(srcHist.Turns)
	srcNativeID := sess.ActiveNativeThreadID()
	forkedTurns, isForkAtHead := agentsvc.SliceTurnsForFork(srcHist.Turns, opts)

	// Align with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
	// try native ACP `session/fork` when forking from session head, the source is not busy,
	// and the ACP server negotiated sessionCapabilities.fork; otherwise fall back to a fresh
	// session carrying a strictly budgeted portable history handoff.
	d.agy.rt.mu.Lock()
	agyTurnBusy := srcNativeID != "" && d.agy.rt.activeTurns[srcNativeID] != nil
	d.agy.rt.mu.Unlock()
	sourceBusy := sess.Status == "running" || d.svc.IsTurnActive(sess.ID) || agyTurnBusy || d.svc.HasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = d.tryNativeAntigravityFork(ctx, sess.ID, proj.RootPath, srcNativeID)
	}

	forked, snap, err := d.svc.Store().CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if newNativeThreadID != "" {
		d.svc.BindAntigravityResourceMarker(forked.ID, newNativeThreadID)
	}
	forked, snap = d.svc.FinalizeForkedLocalHistory(sess.ID, forked, snap, agentsvc.LocalHistoryNamespaceAntigravity, newNativeThreadID, forkedTurns)
	d.svc.NotifyIndexChanged(snap)
	return forked, d.svc.WithPendingCounts(snap), nil
}

func (d *Driver) tryNativeAntigravityFork(ctx context.Context, sessionID, projectRoot, srcNativeID string) string {
	d.agy.rt.mu.Lock()
	client := d.antigravityClientForThreadLocked(srcNativeID)
	hasFactory := d.agy.rt.connFactory != nil
	d.agy.rt.mu.Unlock()

	if client == nil && hasFactory {
		c, err := d.ensureAntigravityClient(ctx, projectRoot)
		if err != nil {
			return ""
		}
		client = c
	}
	if client == nil || !client.SupportsFork() {
		return ""
	}
	var additionalDirs []string
	if mediaDir := d.antigravitySessionMediaDir(sessionID); mediaDir != "" {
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

func (d *Driver) rollbackAntigravitySession(ctx context.Context, sess agentproto.Session, numTurns uint32) (agentproto.HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceAntigravity, sess.ID)
	sanitizeAntigravityTurnsControlComments(hist.Turns)
	if len(hist.Turns) == 0 {
		return d.hydrateAntigravitySession(ctx, sess)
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
	return d.applyAntigravityRewind(ctx, sess, hist, keep)
}
