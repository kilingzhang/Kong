//go:build !ios && !android

package agentsvc

import (
	"context"
	"flag"
	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/internal/kongproto"
	"os"
	"strings"
	"time"
)

const (
	defaultSystemOneURL         = kongproto.DefaultSystemOneURL
	defaultSystemOneToken       = "magpie"
	systemOneModel              = kongproto.DefaultSystemOneModel
	systemOneTimeout            = kongproto.DefaultSystemOneTimeoutMs * time.Millisecond
	systemOneCircuitCooldown    = 5 * time.Minute
	systemOneNoulTrueThreshold  = 0.7
	systemOneNoulFalseThreshold = 0.3
	triageSummaryMaxLines       = 3
	triageSummaryMaxRunes       = 220
)

type turnTriageService struct {
	svc               *Service
	fallbackSystemOne *aiprovider.SystemOneProvider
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
	var fallback *aiprovider.SystemOneProvider
	if endpoint != "" {
		var hc = svc.httpClient
		if drv, err := aiprovider.NewSystemOneProvider(aiprovider.SystemOneDriverConfig{
			Endpoint:         endpoint,
			Model:            systemOneModel,
			Token:            token,
			Timeout:          systemOneTimeout,
			CircuitCooldown:  systemOneCircuitCooldown,
			ExplicitEndpoint: explicit,
			HTTPClient:       hc,
		}); err == nil {
			fallback = drv
		}
	}
	return &turnTriageService{
		svc:               svc,
		fallbackSystemOne: fallback,
	}
}

func (t *turnTriageService) currentTime() time.Time {
	if t != nil && t.svc != nil && t.svc.now != nil {
		return t.svc.now()
	}
	return time.Now()
}

func (t *turnTriageService) resolveSystemOneEvaluator() (aiprovider.NoulEvaluator, bool) {
	if t == nil {
		return nil, false
	}
	if t.svc != nil && t.svc.aiProviders != nil {
		if eval, _, ok := t.svc.aiProviders.SystemOne(); ok {
			return eval, true
		}
	}
	if t.fallbackSystemOne != nil {
		return t.fallbackSystemOne, true
	}
	return nil, false
}

func (t *turnTriageService) canQuerySystemOne(now time.Time) bool {
	eval, ok := t.resolveSystemOneEvaluator()
	if !ok {
		return false
	}
	if sys, isSys := eval.(*aiprovider.SystemOneProvider); isSys {
		return sys.CanEvaluate(now)
	}
	return true
}

func (t *turnTriageService) noteSystemOneFailure(now time.Time) {
	eval, ok := t.resolveSystemOneEvaluator()
	if !ok {
		return
	}
	if sys, isSys := eval.(*aiprovider.SystemOneProvider); isSys {
		sys.NoteFailure(now)
	}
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

	planReady := turnHasProposedPlan(outcome)

	var existingLoop *agentproto.SessionLoopAlert
	if sess.Triage != nil && sess.Triage.LoopAlert != nil &&
		!loopAlertResolvedOnCompletedTurn(sess.Triage.LoopAlert, outcome.Status, testStatus) {
		la := *sess.Triage.LoopAlert
		existingLoop = &la
	}

	// Structured runtime status derives solely from turn outcomes, pending requests,
	// loop alerts, and proposed plans; do not run reply-text heuristic or SystemOne
	// classification here (SystemOne client helpers remain retained below).
	state := agentproto.SessionTriageState{
		Summary:         summary,
		SummaryMarkdown: summaryMarkdown,
		ChangedFiles:    files,
		AddedLines:      added,
		DeletedLines:    deleted,
		TestStatus:      testStatus,
		PlanReady:       planReady,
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
		if st.Triage != nil && st.Triage.LoopAlert != nil && state.LoopAlert == nil &&
			!loopAlertResolvedOnCompletedTurn(st.Triage.LoopAlert, outcome.Status, testStatus) {
			la := *st.Triage.LoopAlert
			state.LoopAlert = &la
			if strings.TrimSpace(la.Reason) != "" {
				showLoopReason(la.Reason)
			}
		}
		st.Triage = agentproto.CloneSessionTriageState(&state)
	}); err == nil {
		t.svc.notifyIndexChanged(snap)
	}
}

//archlint:keep SystemOne client retained standalone without wiring into structured runtime status
func (t *turnTriageService) refineWithSystemOne(
	sess agentproto.Session,
	settledEpoch uint64,
	baseline agentproto.SessionTriageState,
	assistantText string,
) {
	if !t.canQuerySystemOne(t.currentTime()) {
		return
	}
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

	nonDecisionFallback := classifyTurnNonDecisionBaseline(baseline.ChangedFiles, baseline.TestStatus, assistantText)
	nextTier := applySystemOneTriageTruthTable(ans, baseline.ChangedFiles, baseline.TestStatus, baseline.Tier, nonDecisionFallback)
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
	eval, ok := t.resolveSystemOneEvaluator()
	if !ok {
		return systemOneNoulScores{}, aiprovider.ErrProviderNotFound
	}
	reply := strings.TrimSpace(in.AssistantReply)
	if len(reply) > 3000 {
		reply = agentproto.TruncateWireUTF8Bytes(reply, 3000)
	}
	in.AssistantReply = reply

	resp, err := eval.EvaluateNoul(ctx, aiprovider.NoulRequest{
		Model: systemOneModel,
		State: in,
		Questions: map[string]aiprovider.NoulQuestion{
			"needs_human_decision": {
				Type:         "noul",
				Instructions: "Does `assistant_reply` wait on the user's answer before the assistant can finish what the user asked for?",
				Criteria: map[string]string{
					"true":  "The assistant cannot complete the requested work until the user picks between approaches, answers a blocking question, or approves an action.",
					"false": "The reply finishes what was asked, and any closing question only offers optional extra work, or asks whether the finished result is acceptable.",
				},
			},
			"has_deliverable_to_review": {
				Type:         "noul",
				Instructions: "Did this turn produce concrete work results (such as code edits, test verification, or an analysis report) ready for the user to review?",
				Criteria: map[string]string{
					"true":  "The turn modified files, ran verification, or produced a structured deliverable.",
					"false": "The turn is only a brief factual lookup or quick status answer with nothing to review.",
				},
			},
			"reports_blocker_or_risk": {
				Type:         "noul",
				Instructions: "Does `assistant_reply` report an unresolved error, failed test, or blocker requiring user attention?",
				Criteria: map[string]string{
					"true":  "A command, build, or test remains broken, or a blocker prevents completion.",
					"false": "All reported checks passed or no unresolved blocker is reported.",
				},
			},
		},
	})
	if err != nil {
		return systemOneNoulScores{}, err
	}
	return systemOneNoulScores{
		NeedsHumanDecision:     resp.Answers["needs_human_decision"].Noul,
		HasDeliverableToReview: resp.Answers["has_deliverable_to_review"].Noul,
		ReportsBlockerOrRisk:   resp.Answers["reports_blocker_or_risk"].Noul,
	}, nil
}

func applySystemOneTriageTruthTable(ans systemOneNoulScores, changedFiles int, testStatus, fallbackTier, nonDecisionFallback string) string {
	if testStatus == "failed" || ans.NeedsHumanDecision >= systemOneNoulTrueThreshold || ans.ReportsBlockerOrRisk >= systemOneNoulTrueThreshold {
		return agentproto.TriageTierDecision
	}
	if ans.HasDeliverableToReview >= systemOneNoulTrueThreshold || changedFiles > 0 || testStatus == "passed" {
		return agentproto.TriageTierReview
	}
	if ans.NeedsHumanDecision <= systemOneNoulFalseThreshold &&
		ans.ReportsBlockerOrRisk <= systemOneNoulFalseThreshold {
		if ans.HasDeliverableToReview <= systemOneNoulFalseThreshold {
			return agentproto.TriageTierFYI
		}
		if fallbackTier == agentproto.TriageTierDecision {
			if nonDecisionFallback != "" {
				return nonDecisionFallback
			}
			return agentproto.TriageTierFYI
		}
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

// turnHasProposedPlan reports whether the settled turn completed with an applied proposed plan.
func turnHasProposedPlan(outcome TurnOutcome) bool {
	if !strings.EqualFold(strings.TrimSpace(outcome.Status), "completed") {
		return false
	}
	for i := range outcome.TurnItems {
		it := &outcome.TurnItems[i]
		if it.Kind == "plan" && it.Source == "proposed" && itemApplied(it.Status) && strings.TrimSpace(it.Text) != "" {
			return true
		}
	}
	return false
}

func classifyTurnNonDecisionBaseline(changedFiles int, testStatus, assistantText string) string {
	if changedFiles > 0 || testStatus == "passed" || looksLikeDeliverableReport(assistantText) {
		return agentproto.TriageTierReview
	}
	return agentproto.TriageTierFYI
}

func looksLikeDeliverableReport(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 280 {
		return false
	}
	return strings.Contains(trimmed, "\n## ") || strings.Contains(trimmed, "\n### ")
}

// loopAlertResolvedOnCompletedTurn reports whether an earlier loop alert is
// cleared once the turn finishes normally: a repeat-edit warning clears unless
// tests failed, and a repeat-command-failure alert clears when tests passed.
// Scope drift stays attached so out-of-workspace writes still get checked.
func loopAlertResolvedOnCompletedTurn(la *agentproto.SessionLoopAlert, outcomeStatus, testStatus string) bool {
	if la == nil || !strings.EqualFold(strings.TrimSpace(outcomeStatus), "completed") {
		return false
	}
	switch la.Kind {
	case agentproto.LoopAlertRepeatFileEdit:
		return testStatus != "failed"
	case agentproto.LoopAlertRepeatCommandFail:
		return testStatus == "passed"
	default:
		return false
	}
}

// detectTurnTestStatus reports the verification outcome a turn ended with.
// Each distinct verification command counts by its last run, including when
// re-run inside a passing && chain, so a test that failed and then passed
// after a fix ends the turn as passed.
func detectTurnTestStatus(commands []agentproto.CommandSummary) string {
	type cmdRunOutcome struct {
		exitCode int
		seq      int
	}
	var order []string
	lastOutcome := make(map[string]cmdRunOutcome)
	record := func(key string, code, seq int) {
		if _, seen := lastOutcome[key]; !seen {
			order = append(order, key)
		}
		lastOutcome[key] = cmdRunOutcome{exitCode: code, seq: seq}
	}
	for i, command := range commands {
		unwrapped := unwrapLoopShellWrapper(strings.TrimSpace(command.Command))
		if unwrapped == "" || isLoopReadOnlyCommand(unwrapped) {
			continue
		}
		if segs, ok := splitAndChainSegments(unwrapped); ok && len(segs) > 0 {
			var verifyKeys []string
			for _, seg := range segs {
				if key := canonicalVerificationKey(seg); key != "" {
					verifyKeys = append(verifyKeys, key)
				}
			}
			if len(verifyKeys) == 0 {
				continue
			}
			if command.ExitCode == 0 {
				for _, key := range verifyKeys {
					record(key, 0, i)
				}
				if len(verifyKeys) > 1 {
					compoundKey := strings.Join(verifyKeys, " && ")
					if _, exists := lastOutcome[compoundKey]; exists {
						record(compoundKey, 0, i)
					}
				}
			} else if len(verifyKeys) == 1 {
				record(verifyKeys[0], command.ExitCode, i)
			} else {
				record(strings.Join(verifyKeys, " && "), command.ExitCode, i)
			}
			continue
		}
		if key := canonicalVerificationKey(unwrapped); key != "" {
			record(key, command.ExitCode, i)
		}
	}
	for _, key := range order {
		out := lastOutcome[key]
		if out.exitCode == 0 {
			continue
		}
		if strings.Contains(key, " && ") {
			allResolvedAfter := true
			for _, part := range strings.Split(key, " && ") {
				po, ok := lastOutcome[part]
				if !ok || po.exitCode != 0 || po.seq <= out.seq {
					allResolvedAfter = false
					break
				}
			}
			if allResolvedAfter {
				continue
			}
		}
		return "failed"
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
