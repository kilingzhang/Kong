//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"kong/internal/agentproto"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	defaultSystemOneURL         = "http://127.0.0.1:3425/v1/systemone"
	defaultSystemOneToken       = "magpie"
	systemOneModel              = "typesafe/jev-latest"
	systemOneTimeout            = 1800 * time.Millisecond
	systemOneCircuitCooldown    = 5 * time.Minute
	systemOneNoulTrueThreshold  = 0.7
	systemOneNoulFalseThreshold = 0.3
	triageSummaryMaxLines       = 3
	triageSummaryMaxRunes       = 220
)

type turnTriageService struct {
	mu               sync.Mutex
	svc              *Service
	endpoint         string
	token            string
	explicitEndpoint bool
	circuitOpenUntil time.Time
}

func newTurnTriageService(svc *Service, opts Options) *turnTriageService {
	endpoint := strings.TrimSpace(opts.SystemOneEndpoint)
	token := strings.TrimSpace(opts.SystemOneToken)
	explicit := endpoint != ""
	if endpoint == "" {
		if envURL := strings.TrimSpace(os.Getenv("KONG_SYSTEMONE_URL")); envURL != "" {
			endpoint = envURL
			explicit = true
		}
	}
	if token == "" {
		if envTok := strings.TrimSpace(os.Getenv("KONG_SYSTEMONE_TOKEN")); envTok != "" {
			token = envTok
		}
	}
	if endpoint == "" && flag.Lookup("test.v") == nil && os.Getenv("KONG_SYSTEMONE_DISABLE") != "1" {
		endpoint = defaultSystemOneURL
	}
	if endpoint != "" && token == "" {
		token = defaultSystemOneToken
	}
	return &turnTriageService{
		svc:              svc,
		endpoint:         endpoint,
		token:            token,
		explicitEndpoint: explicit,
	}
}

func (t *turnTriageService) currentTime() time.Time {
	if t != nil && t.svc != nil && t.svc.now != nil {
		return t.svc.now()
	}
	return time.Now()
}

func (t *turnTriageService) canQuerySystemOne(now time.Time) bool {
	if t == nil || t.endpoint == "" {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.circuitOpenUntil.IsZero() && now.Before(t.circuitOpenUntil) {
		return false
	}
	return true
}

func (t *turnTriageService) noteSystemOneFailure(now time.Time) {
	if t == nil || t.explicitEndpoint {
		return
	}
	t.mu.Lock()
	t.circuitOpenUntil = now.Add(systemOneCircuitCooldown)
	t.mu.Unlock()
}

func (t *turnTriageService) updateTurnTriageOnSettled(sess agentproto.Session, settledEpoch uint64, outcome TurnOutcome) {
	if t == nil || t.svc == nil || sess.IsSubagent() || sess.IsSideChat() {
		return
	}
	if outcome.Status == "interrupted" && (sess.Triage == nil || sess.Triage.LoopAlert == nil) {
		return
	}
	now := t.currentTime()
	files, added, deleted, testStatus := turnEvidence(outcome)
	summary := summarizeAssistantForTriage(outcome.AssistantText, triageSummaryMaxRunes)
	summaryMarkdown := summarizeReplyMarkdown(outcome)
	if summary == "" && outcome.ErrorText != "" {
		summary = summarizeAssistantForTriage(outcome.ErrorText, triageSummaryMaxRunes)
		summaryMarkdown = ""
	}

	var existingLoop *agentproto.SessionLoopAlert
	if sess.Triage != nil && sess.Triage.LoopAlert != nil {
		la := *sess.Triage.LoopAlert
		existingLoop = &la
	}

	tier := classifyTurnTriageBaseline(outcome, files, testStatus, existingLoop)
	state := agentproto.SessionTriageState{
		Tier:            tier,
		Summary:         summary,
		SummaryMarkdown: summaryMarkdown,
		ChangedFiles:    files,
		AddedLines:      added,
		DeletedLines:    deleted,
		TestStatus:      testStatus,
		Source:          "heuristic",
		TurnID:          outcome.TurnID,
		UpdatedAtMs:     now.UnixMilli(),
		LoopAlert:       existingLoop,
	}
	showLoopReason := func(reason string) {
		state.Summary = reason
		state.SummaryMarkdown = ""
	}
	if state.LoopAlert != nil && strings.TrimSpace(state.LoopAlert.Reason) != "" {
		showLoopReason(state.LoopAlert.Reason)
	}

	if _, snap, err := t.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if st.Triage != nil && st.Triage.LoopAlert != nil && state.LoopAlert == nil {
			la := *st.Triage.LoopAlert
			state.LoopAlert = &la
			state.Tier = agentproto.TriageTierDecision
			if strings.TrimSpace(la.Reason) != "" {
				showLoopReason(la.Reason)
			}
		}
		st.Triage = agentproto.CloneSessionTriageState(&state)
	}); err == nil {
		t.svc.notifyIndexChanged(snap)
	}

	if existingLoop != nil || outcome.Status != "completed" || strings.TrimSpace(outcome.AssistantText) == "" {
		return
	}
	if !t.canQuerySystemOne(now) {
		return
	}
	t.svc.sched.schedWG.Add(1)
	go func() {
		defer t.svc.sched.schedWG.Done()
		t.refineWithSystemOne(sess, settledEpoch, state, outcome.AssistantText)
	}()
}

func (t *turnTriageService) refineWithSystemOne(
	sess agentproto.Session,
	settledEpoch uint64,
	baseline agentproto.SessionTriageState,
	assistantText string,
) {
	ctx := t.svc.sched.schedCtx
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, systemOneTimeout)
	defer cancel()

	ans, err := t.querySystemOneNoul(reqCtx, systemOneTriageInput{
		SessionTitle:   sess.Title,
		AssistantReply: assistantText,
		ChangedFiles:   baseline.ChangedFiles,
		AddedLines:     baseline.AddedLines,
		DeletedLines:   baseline.DeletedLines,
		TestStatus:     baseline.TestStatus,
	})
	if err != nil {
		t.noteSystemOneFailure(t.currentTime())
		t.svc.diagEvent("agent", "triage.systemone_failed", map[string]any{
			"session_id": sess.ID,
			"error":      err.Error(),
		})
		return
	}

	nextTier := applySystemOneTriageTruthTable(ans, baseline.ChangedFiles, baseline.Tier)
	if nextTier == "" {
		return
	}
	if t.svc.sessionTurnEpoch(sess.ID) != settledEpoch || t.svc.isTurnActive(sess.ID) {
		return
	}
	latest, _, ok := t.svc.store.FindSession(sess.ID)
	if !ok || !latest.HasUnread {
		return
	}
	if latest.Triage != nil && latest.Triage.LoopAlert != nil {
		return
	}
	if _, snap, uErr := t.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if st.Triage == nil || st.Triage.TurnID != baseline.TurnID || st.Triage.LoopAlert != nil {
			return
		}
		cp := agentproto.CloneSessionTriageState(st.Triage)
		cp.Tier = nextTier
		cp.Source = "systemone"
		cp.UpdatedAtMs = t.currentTime().UnixMilli()
		st.Triage = cp
	}); uErr == nil {
		t.svc.notifyIndexChanged(snap)
	}
}

type systemOneTriageInput struct {
	SessionTitle   string `json:"session_title"`
	AssistantReply string `json:"assistant_reply"`
	ChangedFiles   int    `json:"changed_files"`
	AddedLines     int    `json:"added_lines"`
	DeletedLines   int    `json:"deleted_lines"`
	TestStatus     string `json:"test_status,omitempty"`
}

type systemOneNoulScores struct {
	NeedsHumanDecision     float64
	HasDeliverableToReview float64
	ReportsBlockerOrRisk   float64
}

func (t *turnTriageService) querySystemOneNoul(ctx context.Context, in systemOneTriageInput) (systemOneNoulScores, error) {
	reply := strings.TrimSpace(in.AssistantReply)
	if len(reply) > 3000 {
		reply = agentproto.TruncateWireUTF8Bytes(reply, 3000)
	}
	in.AssistantReply = reply

	body := map[string]any{
		"model": systemOneModel,
		"state": in,
		"questions": map[string]any{
			"needs_human_decision": map[string]any{
				"type":         "noul",
				"instructions": "Does `assistant_reply` wait on the user's answer before the assistant can finish what the user asked for?",
				"criteria": map[string]any{
					"true":  "The assistant cannot complete the requested work until the user picks between approaches, answers a blocking question, or approves an action.",
					"false": "The reply finishes what was asked, and any closing question only offers optional extra work, or asks whether the finished result is acceptable.",
				},
			},
			"has_deliverable_to_review": map[string]any{
				"type":         "noul",
				"instructions": "Did this turn produce concrete work results (such as code edits, test verification, or an analysis report) ready for the user to review?",
				"criteria": map[string]any{
					"true":  "The turn modified files, ran verification, or produced a structured deliverable.",
					"false": "The turn is only a brief factual lookup or quick status answer with nothing to review.",
				},
			},
			"reports_blocker_or_risk": map[string]any{
				"type":         "noul",
				"instructions": "Does `assistant_reply` report an unresolved error, failed test, or blocker requiring user attention?",
				"criteria": map[string]any{
					"true":  "A command, build, or test remains broken, or a blocker prevents completion.",
					"false": "All reported checks passed or no unresolved blocker is reported.",
				},
			},
		},
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return systemOneNoulScores{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(payload))
	if err != nil {
		return systemOneNoulScores{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}
	client := t.svc.httpClient
	if client == nil {
		client = &http.Client{Timeout: systemOneTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return systemOneNoulScores{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if err != nil {
		return systemOneNoulScores{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return systemOneNoulScores{}, httpStatusError{code: resp.StatusCode}
	}

	var parsed struct {
		Answers map[string]struct {
			Type string  `json:"type"`
			Noul float64 `json:"noul"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return systemOneNoulScores{}, err
	}
	return systemOneNoulScores{
		NeedsHumanDecision:     parsed.Answers["needs_human_decision"].Noul,
		HasDeliverableToReview: parsed.Answers["has_deliverable_to_review"].Noul,
		ReportsBlockerOrRisk:   parsed.Answers["reports_blocker_or_risk"].Noul,
	}, nil
}

type httpStatusError struct {
	code int
}

func (e httpStatusError) Error() string {
	return http.StatusText(e.code)
}

func applySystemOneTriageTruthTable(ans systemOneNoulScores, changedFiles int, fallbackTier string) string {
	if ans.NeedsHumanDecision >= systemOneNoulTrueThreshold || ans.ReportsBlockerOrRisk >= systemOneNoulTrueThreshold {
		return agentproto.TriageTierDecision
	}
	if ans.HasDeliverableToReview >= systemOneNoulTrueThreshold || changedFiles > 0 {
		return agentproto.TriageTierReview
	}
	if ans.NeedsHumanDecision <= systemOneNoulFalseThreshold &&
		ans.HasDeliverableToReview <= systemOneNoulFalseThreshold &&
		ans.ReportsBlockerOrRisk <= systemOneNoulFalseThreshold &&
		changedFiles == 0 {
		return agentproto.TriageTierFYI
	}
	return fallbackTier
}

// turnEvidence describes what the settled turn itself did. UnifiedDiff,
// TouchedFiles, and RecentCommands are handoff context for the whole session,
// so an earlier turn's edits or failed check must not decide a later turn's
// urgency. The turn's own items are the source whenever they are known.
func turnEvidence(outcome TurnOutcome) (files, added, deleted int, testStatus string) {
	if len(outcome.TurnItems) == 0 {
		files, added, deleted = agentproto.ParseDiffLineStats(outcome.UnifiedDiff)
		if files == 0 && len(outcome.TouchedFiles) > 0 {
			files = len(outcome.TouchedFiles)
		}
		return files, added, deleted, detectTurnTestStatus(outcome.RecentCommands)
	}
	changed := make(map[string]bool)
	var commands []agentproto.CommandSummary
	for i := range outcome.TurnItems {
		it := &outcome.TurnItems[i]
		switch it.Kind {
		case "file_change":
			if !itemApplied(it.Status) {
				continue
			}
			for _, ch := range it.Changes {
				if path := strings.TrimSpace(ch.Path); path != "" {
					changed[path] = true
				}
				lineAdd, lineDel := ch.Additions, ch.Deletions
				if lineAdd+lineDel == 0 {
					_, lineAdd, lineDel = agentproto.ParseDiffLineStats(ch.Diff)
				}
				added += lineAdd
				deleted += lineDel
			}
		case "command", "commandExecution":
			if it.ExitCode != nil {
				commands = append(commands, agentproto.CommandSummary{
					Command:  it.Command,
					ExitCode: int(*it.ExitCode),
				})
			}
		}
	}
	return len(changed), added, deleted, detectTurnTestStatus(commands)
}

// itemApplied reports whether a transcript item's effect landed. A change the
// user declined or that errored is not part of the turn's work.
func itemApplied(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "completed":
		return true
	default:
		return false
	}
}

func classifyTurnTriageBaseline(
	outcome TurnOutcome,
	changedFiles int,
	testStatus string,
	loopAlert *agentproto.SessionLoopAlert,
) string {
	if loopAlert != nil || outcome.Status == "failed" || testStatus == "failed" {
		return agentproto.TriageTierDecision
	}
	if assistantAsksForDecision(outcome.AssistantText) {
		return agentproto.TriageTierDecision
	}
	if changedFiles > 0 || testStatus == "passed" || looksLikeDeliverableReport(outcome.AssistantText) {
		return agentproto.TriageTierReview
	}
	return agentproto.TriageTierFYI
}

// assistantAsksForDecision reports whether the reply ends by asking the user
// for something it cannot finish without: a choice, a clarification, or a
// confirmation. A closing offer to start optional work ("需要我按这个方向实现吗？",
// "Want me to add tests as well?") leaves the request fulfilled, so it is not
// a decision. An offer to continue is a decision only when the reply says it
// stopped short of the work ("I stopped before dropping the old column.").
func assistantAsksForDecision(raw string) bool {
	last := lastProseLine(raw)
	if last == "" {
		return false
	}
	low := strings.ToLower(last)
	for _, cue := range []string{
		"which option", "which approach", "which one do you", "which do you prefer",
		"do you prefer", "choose between", "please confirm", "confirm whether",
		"let me know which", "how should i proceed", "should we go with", "do you want to keep",
		"cannot proceed", "can't proceed", "cannot continue", "can't continue",
		"need you to", "waiting for your", "awaiting your",
		"need your approval", "need your confirmation", "need your go-ahead",
		"请确认", "请你确认", "需要你确认", "需要你决定", "需要你拍板", "需要你提供",
		"你更倾向", "你更想要", "你选哪", "你要哪", "选哪个", "选哪种", "哪个方案", "哪种方案",
		"你来定", "你决定", "要不要保留", "是否保留", "要不要删除", "是否删除",
		"无法继续", "不能继续", "等你确认", "等你批准", "等你决定", "等你回复",
	} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	asks := strings.HasSuffix(last, "?") || strings.HasSuffix(last, "？")
	if asks && replyStoppedShort(raw) {
		return true
	}
	if isClosingOffer(low) {
		return false
	}
	return asks
}

// lastProseLine returns the last non-empty line of a reply that is not a code
// fence marker.
func lastProseLine(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasPrefix(line, "```") {
			return line
		}
	}
	return ""
}

// isClosingOffer reports whether low, the lowercased last line of a reply, is
// the assistant offering optional further work instead of asking the user
// for an answer.
func isClosingOffer(low string) bool {
	for _, cue := range []string{
		"want me to", "would you like me to", "shall i ", "shall i?", "should i go ahead", "should i also",
		"i can also", "i can add", "i can help", "i can update", "i can make", "happy to",
		"if you'd like", "if you want", "anything else",
		"需要我", "要我", "要不要我", "如果需要", "需要的话", "随时告诉我",
		"还有需要调整", "还有什么需要我", "其他问题吗", "需要调整的地方吗",
	} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

// replyStoppedShort reports whether the end of a reply says the assistant
// held back part of the work. Its closing question is then an approval to
// proceed rather than an offer of extra work.
func replyStoppedShort(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	lines := strings.Split(trimmed, "\n")
	tail := make([]string, 0, 3)
	for i := len(lines) - 1; i >= 0 && len(tail) < 3; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			tail = append(tail, strings.ToLower(line))
		}
	}
	joined := strings.Join(tail, "\n")
	for _, cue := range []string{
		"i stopped", "i've stopped", "i have stopped", "i pause", "i've pause",
		"stopped before", "paused before", "halfway", "half-way", "on hold",
		"not finished", "isn't finished", "haven't finished", "hasn't finished",
		"haven't run", "hasn't run", "have not run", "haven't executed", "haven't deleted",
		"haven't removed", "haven't applied", "haven't made", "haven't changed",
		"before deleting", "before removing", "before dropping", "before applying",
		"before proceeding", "before i continue", "before continuing",
		"到一半", "了一半", "我停在", "先停", "停在这里", "已暂停",
		"未执行", "没有执行", "还没执行", "尚未执行", "先不执行",
		"未运行", "没有运行", "还没运行", "未完成", "没有完成", "还没完成", "尚未完成",
		"未删除", "没有删除", "还没删除", "未改动", "没有改动", "还没改",
	} {
		if strings.Contains(joined, cue) {
			return true
		}
	}
	return false
}

func looksLikeDeliverableReport(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 280 {
		return false
	}
	return strings.Contains(trimmed, "\n## ") || strings.Contains(trimmed, "\n### ")
}

// detectTurnTestStatus reports the verification outcome a turn ended with.
// Each distinct verification command counts by its last run, so a test that
// failed and then passed after a fix ends the turn as passed, while a command
// left failing keeps the turn failed.
func detectTurnTestStatus(commands []agentproto.CommandSummary) string {
	var order []string
	lastExit := make(map[string]int)
	for _, command := range commands {
		key := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(command.Command))), " ")
		if !isVerificationCommand(key) {
			continue
		}
		if _, seen := lastExit[key]; !seen {
			order = append(order, key)
		}
		lastExit[key] = command.ExitCode
	}
	for _, key := range order {
		if lastExit[key] != 0 {
			return "failed"
		}
	}
	if len(order) > 0 {
		return "passed"
	}
	return ""
}

func isVerificationCommand(lowCmd string) bool {
	for _, pat := range []string{
		"go test", "go vet", "mygo vet", "archlint", "swift test", "npm test",
		"pnpm test", "yarn test", "pytest", "cargo test", "xcodebuild test", "./script/test.sh",
	} {
		if strings.Contains(lowCmd, pat) {
			return true
		}
	}
	return false
}

// summarizeReplyMarkdown returns the Markdown source of the reply a turn
// settled with: the final reply item when the turn had one, which is the item
// a transcript preview shows, and otherwise every assistant text of the turn.
func summarizeReplyMarkdown(outcome TurnOutcome) string {
	if outcome.AssistantItemText != "" {
		return agentproto.PreviewMarkdownSource(outcome.AssistantItemText)
	}
	return agentproto.PreviewMarkdownSource(outcome.AssistantText)
}

func summarizeAssistantForTriage(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	inFence := false
	var kept []string
	for _, line := range strings.Split(trimmed, "\n") {
		s := strings.TrimSpace(line)
		if strings.HasPrefix(s, "```") {
			inFence = !inFence
			continue
		}
		if inFence || s == "" || s == "---" || s == "***" {
			continue
		}
		s = strings.TrimLeft(s, "#*> ")
		s = strings.TrimSpace(s)
		s = agentproto.PlainDigestText(s)
		if s == "" {
			continue
		}
		kept = append(kept, s)
		if len(kept) >= triageSummaryMaxLines {
			break
		}
	}
	if len(kept) == 0 {
		return ""
	}
	joined := strings.Join(kept, " · ")
	runes := []rune(joined)
	if maxRunes > 0 && len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes])) + "…"
	}
	return joined
}
