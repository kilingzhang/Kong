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
	defaultSystemOneURL          = "http://127.0.0.1:3425/v1/systemone"
	defaultSystemOneToken        = "magpie"
	systemOneModel               = "typesafe/jev-latest"
	systemOneTimeout             = 1800 * time.Millisecond
	systemOneCircuitCooldown     = 5 * time.Minute
	systemOneNoulTrueThreshold   = 0.7
	systemOneNoulFalseThreshold  = 0.3
	triageSummaryMaxLines        = 3
	triageSummaryMaxRunes        = 220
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
	files, added, deleted := agentproto.ParseDiffLineStats(outcome.UnifiedDiff)
	if files == 0 && len(outcome.TouchedFiles) > 0 {
		files = len(outcome.TouchedFiles)
	}
	testStatus := detectTurnTestStatus(outcome.RecentCommands)
	summary := summarizeAssistantForTriage(outcome.AssistantText, triageSummaryMaxRunes)
	if summary == "" && outcome.ErrorText != "" {
		summary = summarizeAssistantForTriage(outcome.ErrorText, triageSummaryMaxRunes)
	}

	var existingLoop *agentproto.SessionLoopAlert
	if sess.Triage != nil && sess.Triage.LoopAlert != nil {
		la := *sess.Triage.LoopAlert
		existingLoop = &la
	}

	tier := classifyTurnTriageBaseline(outcome, files, testStatus, existingLoop)
	state := agentproto.SessionTriageState{
		Tier:         tier,
		Summary:      summary,
		ChangedFiles: files,
		AddedLines:   added,
		DeletedLines: deleted,
		TestStatus:   testStatus,
		Source:       "heuristic",
		TurnID:       outcome.TurnID,
		UpdatedAtMs:  now.UnixMilli(),
		LoopAlert:    existingLoop,
	}
	if state.LoopAlert != nil && strings.TrimSpace(state.LoopAlert.Reason) != "" {
		state.Summary = state.LoopAlert.Reason
	}

	if _, snap, err := t.svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		if st.Triage != nil && st.Triage.LoopAlert != nil && state.LoopAlert == nil {
			la := *st.Triage.LoopAlert
			state.LoopAlert = &la
			state.Tier = agentproto.TriageTierDecision
			if strings.TrimSpace(la.Reason) != "" {
				state.Summary = la.Reason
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
				"instructions": "Does `assistant_reply` ask the user a question, present options to choose between, or ask for approval before continuing?",
				"criteria": map[string]any{
					"true":  "The assistant asks the user to pick an approach, clarify a requirement, or confirm an action.",
					"false": "The assistant only reports completed results or answers a factual question without asking the user to decide.",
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

func assistantAsksForDecision(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	lines := strings.Split(trimmed, "\n")
	lastNonEmpty := ""
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasPrefix(line, "```") {
			lastNonEmpty = line
			break
		}
	}
	if strings.HasSuffix(lastNonEmpty, "?") || strings.HasSuffix(lastNonEmpty, "？") {
		return true
	}
	low := strings.ToLower(lastNonEmpty)
	for _, cue := range []string{
		"which option", "would you like", "please confirm", "let me know which",
		"do you want me to", "how should i proceed", "choose between",
		"请确认", "你更倾向", "需要你决定", "选哪个", "要我继续", "是否需要",
	} {
		if strings.Contains(low, cue) {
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

func detectTurnTestStatus(commands []agentproto.CommandSummary) string {
	seenPass := false
	for i := len(commands) - 1; i >= 0; i-- {
		cmd := strings.ToLower(strings.TrimSpace(commands[i].Command))
		if !isVerificationCommand(cmd) {
			continue
		}
		if commands[i].ExitCode != 0 {
			return "failed"
		}
		seenPass = true
	}
	if seenPass {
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
