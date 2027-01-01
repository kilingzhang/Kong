package chat

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/genui"
	sidebarui "kong/internal/ui/chat/sidebar"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
)

const (
	attentionRankPendingApproval = iota
	attentionRankAwaitingInput
	attentionRankStall
	attentionRankError
	attentionRankPlanReady
	attentionRankUnread
	attentionRankNone = 99
)

func (a *Controller) sessionEffectivePendingCounts(sess agentproto.Session) (total, approvals int) {
	total = sess.PendingCount
	approvals = sess.PendingApprovalCount
	if sv := a.State.Sessions[sess.ID]; sv != nil && len(sv.PendingRequests) > 0 {
		svApprovals := 0
		for _, req := range sv.PendingRequests {
			if !agentproto.PendingRequestIsUserInput(req) {
				svApprovals++
			}
		}
		if len(sv.PendingRequests) >= total {
			total = len(sv.PendingRequests)
			approvals = svApprovals
		} else if svApprovals > approvals {
			approvals = svApprovals
		}
	}
	return total + sess.FlowsWaiting, approvals
}

func (a *Controller) attentionRank(sess agentproto.Session) (int, bool) {
	pending, approvals := a.sessionEffectivePendingCounts(sess)
	if pending > 0 {
		if kit.SessionHasPendingApproval(sess, pending, approvals) {
			return attentionRankPendingApproval, true
		}
		return attentionRankAwaitingInput, true
	}
	if (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0) ||
		kit.SessionHasActiveTurnStall(sess) {
		return attentionRankStall, true
	}
	if !sess.HasActiveWork() && sess.HasUnread && sess.Status == "error" {
		return attentionRankError, true
	}
	if kit.SessionHasPlanReady(sess) {
		return attentionRankPlanReady, true
	}
	if !sess.HasActiveWork() && sess.HasUnread {
		return attentionRankUnread, true
	}
	return attentionRankNone, false
}

// RankedAttentionSessions exports sessions needing user attention sorted by triage priority.
func (a *Controller) RankedAttentionSessions() []agentproto.Session {
	return a.rankedAttentionSessions()
}

func (a *Controller) rankedAttentionSessions() []agentproto.Session {
	type rankedSess struct {
		sess agentproto.Session
		rank int
	}
	var ranked []rankedSess
	rows := a.AgentSessionRows()
	for sess := range a.AgentRowSessions() {
		if sess.SettledAt != nil || IsUntouchedEmptySession(*sess) || !a.AgentIsSessionInScope(*sess) {
			continue
		}
		best, rank, asks := *sess, attentionRankNone, false
		if r, ok := a.attentionRank(*sess); ok {
			rank, asks = r, true
		}
		// A question of a helper counts for the row, and is the chat to open.
		if helper, ok := a.AgentFindSession(rows.Helpers(sess.ID).WaitingID); ok {
			if r, ok := a.attentionRank(helper); ok && r < rank {
				best, rank, asks = helper, r, true
			}
		}
		if asks {
			ranked = append(ranked, rankedSess{sess: best, rank: rank})
		}
	}
	slices.SortStableFunc(ranked, func(x, y rankedSess) int {
		if x.rank != y.rank {
			return x.rank - y.rank
		}
		ax, ay := max(x.sess.UpdatedAt, x.sess.CreatedAt), max(y.sess.UpdatedAt, y.sess.CreatedAt)
		if ax != ay {
			if ax > ay {
				return -1
			}
			return 1
		}
		return strings.Compare(x.sess.ID, y.sess.ID)
	})
	out := make([]agentproto.Session, len(ranked))
	for i := range ranked {
		out[i] = ranked[i].sess
	}
	return out
}

func (a *Controller) nextTriageTargetAfterSettle(skipIDs []string) string {
	skip := make(map[string]bool, len(skipIDs))
	for _, id := range skipIDs {
		skip[id] = true
	}
	for _, cand := range a.rankedAttentionSessions() {
		if !skip[cand.ID] {
			return cand.ID
		}
	}
	var fallback []agentproto.Session
	for sess := range a.AgentRowSessions() {
		if skip[sess.ID] || sess.SettledAt != nil || IsUntouchedEmptySession(*sess) || !a.AgentIsSessionInScope(*sess) {
			continue
		}
		fallback = append(fallback, *sess)
	}
	if len(fallback) == 0 {
		return ""
	}
	slices.SortStableFunc(fallback, func(x, y agentproto.Session) int {
		ax, ay := max(x.UpdatedAt, x.CreatedAt), max(y.UpdatedAt, y.CreatedAt)
		if ax != ay {
			if ax > ay {
				return -1
			}
			return 1
		}
		return strings.Compare(x.ID, y.ID)
	})
	return fallback[0].ID
}

func (a *Controller) targetSessionForTriageShortcut() (agentproto.Session, bool) {
	if hoveredID := a.State.SidebarShelves.HoveredSessionID; hoveredID != "" {
		if sess, ok := a.AgentFindSession(hoveredID); ok {
			return sess, true
		}
	}
	win := a.Host.EnsureLayout().ActiveWindow()
	if win == nil {
		return agentproto.Session{}, false
	}
	blk := a.Host.EnsureLayout().Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != kit.BlockKindAgentChat {
		if blk != nil && blk.AgentSessionID != "" {
			return a.AgentFindSession(blk.AgentSessionID)
		}
		blk = a.PrimaryChatBlockInWindow(win)
	}
	if blk != nil && blk.SessionID != "" {
		return a.AgentFindSession(blk.SessionID)
	}
	return agentproto.Session{}, false
}

// SettleActiveOrSelectedAndAdvance settles or reopens the hovered/active session,
// advancing the active pane to the next session needing attention when settling the active thread.
func (a *Controller) SettleActiveOrSelectedAndAdvance() bool {
	sess, ok := a.targetSessionForTriageShortcut()
	if !ok {
		return false
	}
	if sess.HasActiveWork() {
		a.Host.ActionBlockedToast(a.Host.Msg().AgentSettleSession(), a.Host.Msg().SidebarSettleBlockedRunning())
		return true
	}
	if sess.SettledAt != nil {
		a.AgentSetSessionSettled(sess.ID, false)
		return true
	}
	activeID := a.ActiveSidebarSessionID(a.Host.EnsureLayout())
	settlingIDs := agentproto.ResolveSessionFamilySettleIDs(a.State.Index.Sessions, a.AgentSidebarSessionGroups(), sess.ID)
	nextID := ""
	activeSettled := activeID != "" && slices.Contains(settlingIDs, activeID)
	if activeSettled {
		nextID = a.nextTriageTargetAfterSettle(settlingIDs)
	}
	a.AgentSetSessionSettled(sess.ID, true)
	if activeSettled && nextID != "" {
		a.BindActivePaneToSession(nextID)
	}
	return true
}

// JumpNextAttentionSession focuses the next visible session awaiting confirmation, stalled, or unread.
func (a *Controller) JumpNextAttentionSession() bool {
	cands := a.rankedAttentionSessions()
	if len(cands) == 0 {
		a.Host.QueueToast("info", a.Host.Msg().SidebarNoAttentionToast(), "")
		return true
	}
	curID := a.ActiveSidebarSessionID(a.Host.EnsureLayout())
	nextIdx := 0
	for i, cand := range cands {
		if cand.ID == curID {
			nextIdx = (i + 1) % len(cands)
			break
		}
	}
	target := cands[nextIdx]
	if a.State.SidebarShelves.Triage.ProjectCollapsed != nil {
		delete(a.State.SidebarShelves.Triage.ProjectCollapsed, target.ProjectID)
	}
	a.BindActivePaneToSession(target.ID)
	if a.Host.UsesPhoneSessionRoot() {
		a.Host.EnterPhoneThreadView()
	}
	return true
}

// AgentSessionPreviewInfo summarizes in-memory session state and persisted triage metadata
// for the sidebar hover card, Decision Deck, and menu bar mini-triage strip.
func (a *Controller) AgentSessionPreviewInfo(sessionID string) sidebarui.SessionPreview {
	tx := a.Host.Msg()
	sess, ok := a.AgentFindSession(sessionID)
	sv := a.State.Sessions[sessionID]
	var (
		changedFiles int
		addedLines   int
		deletedLines int
		testStatus   string
		planReady    bool
		summary      string
		digestMd     string
	)
	if ok && sess.Triage != nil {
		changedFiles = sess.Triage.ChangedFiles
		addedLines = sess.Triage.AddedLines
		deletedLines = sess.Triage.DeletedLines
		testStatus = sess.Triage.TestStatus
		planReady = sess.Triage.PlanReady
		summary = strings.TrimSpace(previewDisplayText(agentproto.PlainDigestText(sess.Triage.Summary)))
		digestMd = previewDisplayText(sess.Triage.SummaryMarkdown)
	}
	if sv != nil {
		if sv.TurnDiff != "" {
			df, da, dd := agentproto.ParseDiffLineStats(sv.TurnDiff)
			if df > changedFiles || (da+dd) > (addedLines+deletedLines) {
				changedFiles, addedLines, deletedLines = df, da, dd
			}
		}
		if changedFiles == 0 {
			changedFiles = countPreviewFileChangeItems(sv)
		}
	}
	// A session whose transcript is not loaded previews from the persisted
	// digest; once items are in memory they are the newer source.
	if sv != nil && len(sv.Items) > 0 {
		digestMd = ""
	}

	var topSum *agentproto.PendingRequestSummary
	var pendingSnippet, pendingMarkdown string
	if sv != nil && len(sv.PendingRequests) > 0 {
		topSum = agentproto.SummarizePendingRequestForIndex(sv.PendingRequests[0])
		var enabled bool
		var mode string
		if a.Host != nil {
			if tr := a.Host.Translation(); tr != nil {
				tp := tr.PrefsForSession(sess.ID)
				enabled, mode = tp.Enabled, tp.ReadingMode
			}
		}
		pendingSnippet, pendingMarkdown = summarizePreviewPendingRequest(enabled, mode, sv.PendingRequests[0])
	} else if ok && sess.TopPending != nil {
		topSum = agentproto.ClonePendingRequestSummary(sess.TopPending)
		pendingSnippet, pendingMarkdown = summarizePendingSummary(topSum)
	}
	if topSum != nil {
		statusTitle := tx.SidebarPreviewPending()
		if agentproto.PendingSummaryIsUserInput(topSum) {
			statusTitle = tx.SidebarStatusAwaitingInput()
		}
		return sidebarui.SessionPreview{
			StatusKind:         "pending",
			StatusTitle:        statusTitle,
			Snippet:            pendingSnippet,
			SnippetMarkdown:    pendingMarkdown,
			ChangedFiles:       changedFiles,
			AddedLines:         addedLines,
			DeletedLines:       deletedLines,
			TestStatus:         testStatus,
			RiskLevel:          topSum.RiskLevel,
			RiskReason:         topSum.RiskReason,
			PendingRequestID:   topSum.ID,
			PendingRulePattern: topSum.RulePattern,
			CanQuickApprove:    topSum.CanQuickApprove,
			CanRememberRule:    topSum.CanRememberRule,
		}
	}

	canRetry := ok && !sess.HasActiveWork() && !sess.IsProviderNativeSubagent()
	canSettle := ok && !sess.HasActiveWork() && a.AgentSessionRows().Helpers(sess.ID).Working == 0 && sess.SettledAt == nil
	if ok && (kit.SessionHasActiveTurnStall(sess) || (sess.BackgroundTaskCount > 0 && sess.BackgroundTaskStalledSinceMs > 0)) {
		title := tx.SidebarPreviewStalled()
		snippet, snippetMarkdown := previewRunningSnippet(sv, summary, digestMd)
		if sess.TurnStall != nil {
			if formatted := FormatAgentTurnStallText(tx, time.Now(), sess.TurnStall); formatted != "" {
				title = formatted
			}
		}
		return sidebarui.SessionPreview{
			StatusKind:      "stalled",
			StatusTitle:     title,
			Snippet:         snippet,
			SnippetMarkdown: snippetMarkdown,
			ChangedFiles:    changedFiles,
			AddedLines:      addedLines,
			DeletedLines:    deletedLines,
			TestStatus:      testStatus,
		}
	}
	if ok && sess.HasActiveWork() {
		snippet, snippetMarkdown := previewRunningSnippet(sv, summary, digestMd)
		return sidebarui.SessionPreview{
			StatusKind:      "running",
			StatusTitle:     tx.SidebarPreviewRunning(),
			Snippet:         snippet,
			SnippetMarkdown: snippetMarkdown,
			ChangedFiles:    changedFiles,
			AddedLines:      addedLines,
			DeletedLines:    deletedLines,
			TestStatus:      testStatus,
		}
	}
	if (ok && sess.Status == "error") || (sv != nil && strings.TrimSpace(sv.TurnError) != "") {
		errText := sess.LastError
		if sv != nil && strings.TrimSpace(sv.TurnError) != "" {
			errText = sv.TurnError
		}
		return sidebarui.SessionPreview{
			StatusKind:   "error",
			StatusTitle:  tx.SidebarPreviewFailed(),
			Snippet:      collapsePreviewText(kit.FirstNonEmptyString(errText, summary), 160),
			ChangedFiles: changedFiles,
			AddedLines:   addedLines,
			DeletedLines: deletedLines,
			TestStatus:   testStatus,
			CanRetry:     canRetry,
			CanSettle:    canSettle,
		}
	}
	reply, replyMarkdown := previewLatestReply(sv)
	replyMarkdown = kit.FirstNonEmptyString(replyMarkdown, digestMd)
	reply = kit.FirstNonEmptyString(reply, summary)
	if reply != "" || changedFiles > 0 || testStatus != "" || (ok && sess.HasUnread) {
		kind, title := a.settledPreviewStatus(ok && sess.HasUnread, planReady)
		return sidebarui.SessionPreview{
			StatusKind:      kind,
			StatusTitle:     title,
			Snippet:         reply,
			SnippetMarkdown: replyMarkdown,
			ChangedFiles:    changedFiles,
			AddedLines:      addedLines,
			DeletedLines:    deletedLines,
			TestStatus:      testStatus,
			CanRetry:        canRetry,
			CanSettle:       canSettle,
		}
	}
	return sidebarui.SessionPreview{}
}

// settledPreviewStatus names the status a settled session's preview shows
// based on structured unread and proposed-plan state.
func (a *Controller) settledPreviewStatus(unread, planReady bool) (kind, title string) {
	tx := a.Host.Msg()
	if !unread {
		return "idle", tx.SidebarPreviewLatestReply()
	}
	if planReady {
		return "plan_ready", tx.SidebarStatusPlanReady()
	}
	return "idle", tx.SidebarUnreadResult()
}

func summarizePendingSummary(sum *agentproto.PendingRequestSummary) (snippet, markdown string) {
	if sum == nil {
		return "", ""
	}
	if sum.Command != "" {
		return "$ " + sum.Command, ""
	}
	if sum.Reason != "" {
		return sum.Reason, agentproto.PreviewMarkdownSource(sum.Reason)
	}
	if sum.ToolName != "" {
		return sum.ToolName, ""
	}
	if sum.TargetPath != "" {
		return filepath.Base(sum.TargetPath), ""
	}
	return "", ""
}

// AgentQuickRespondPending submits an approval/denial decision without switching the active workspace pane,
// optionally saving a project allowlist rule or sending a follow-up redirect turn after declining.
func (a *Controller) AgentQuickRespondPending(req sidebarui.QuickRespondRequest) {
	sessionID := strings.TrimSpace(req.SessionID)
	requestID := strings.TrimSpace(req.RequestID)
	if sessionID == "" {
		return
	}
	if requestID == "" {
		if sv := a.State.Sessions[sessionID]; sv != nil && len(sv.PendingRequests) > 0 {
			requestID = sv.PendingRequests[0].ID
		} else if sess, ok := a.AgentFindSession(sessionID); ok && sess.TopPending != nil {
			requestID = sess.TopPending.ID
		}
	}
	if requestID == "" {
		return
	}
	steer := strings.TrimSpace(req.SteerNote)
	action := strings.TrimSpace(req.Action)
	if action == "" {
		action = "accept"
	}
	decision := agentproto.RequestDecision{
		Action:             action,
		RememberForProject: req.RememberForProject,
		RulePattern:        strings.TrimSpace(req.RulePattern),
		HandlerAttribution: "user",
	}
	if steer == "" || !strings.EqualFold(action, "decline") {
		a.AgentRespondRequest(sessionID, requestID, decision)
		return
	}

	if a.State.ReqInFlight == nil {
		a.State.ReqInFlight = make(map[string]bool)
	}
	if a.State.ReqInFlight[requestID] {
		return
	}
	a.State.ReqInFlight[requestID] = true
	a.Host.InvalidateAllWindows()

	sv := a.State.EnsureSessionView(sessionID)
	sid, _ := kit.SplitServerEntityID(sessionID)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := a.chatPort().RespondRequest(ctx, sid, sessionID, requestID, decision)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			delete(a.State.ReqInFlight, requestID)
			if err != nil {
				a.ShowAgentActionFailure(sessionID, err.Error())
				a.Host.InvalidateAllWindows()
				return
			}
			a.applyAgentRequestResolved(sv, agentproto.SessionEvent{SessionID: sessionID, RequestID: requestID})
			a.AgentQuickSendTurn(sessionID, steer, "", "")
			a.Host.InvalidateAllWindows()
		})
	})
}

// AgentQuickSendTurn sends a prompt (with optional engine/model override) on sessionID without changing panes.
func (a *Controller) AgentQuickSendTurn(sessionID, prompt, engine, model string) {
	sid := strings.TrimSpace(sessionID)
	text := strings.TrimSpace(prompt)
	if sid == "" || text == "" {
		return
	}
	if sess, ok := a.AgentFindSession(sid); ok {
		a.noteProjectUsed(sess.ProjectID)
	}
	a.SubmitAgentTurn(AgentTurnSubmitRequest{
		SessionID:     sid,
		Prompt:        text,
		Engine:        strings.TrimSpace(engine),
		Model:         strings.TrimSpace(model),
		PreserveDraft: true,
	})
}

// AgentRetrySession retries or continues sessionID (optionally switching engine/model) without switching panes.
func (a *Controller) AgentRetrySession(sessionID, engine, model, prompt string) {
	text := strings.TrimSpace(prompt)
	if text == "" {
		text = a.Host.Msg().AgentContinuePrompt()
	}
	a.AgentQuickSendTurn(sessionID, text, engine, model)
}

// AgentAlternateModelsForSession returns up to 6 distinct alternate engine/model choices for session retry.
func (a *Controller) AgentAlternateModelsForSession(sess agentproto.Session) []sidebarui.RetryModelOption {
	sid := kit.AgentSessionServerID(sess)
	tx := a.Host.Msg()
	curEng := sess.EffectiveUserSelectionEngine()
	curModel := strings.TrimSpace(sess.EffectiveUserSelection().Model)
	seen := make(map[string]bool)
	var out []sidebarui.RetryModelOption

	addOpt := func(eng, slug string) {
		if len(out) >= 6 || eng == "" || slug == "" {
			return
		}
		if eng == curEng && strings.EqualFold(slug, curModel) {
			return
		}
		if inst, known := a.Host.EngineInstalledStatusForServer(sid, eng); known && !inst {
			return
		}
		key := eng + ":" + strings.ToLower(slug)
		if seen[key] {
			return
		}
		seen[key] = true
		engLbl := a.Host.EngineDisplayLabel(tx, eng)
		modLbl := a.Host.ModelDisplayLabelForEngine(tx, sid, eng, slug)
		if strings.TrimSpace(modLbl) == "" {
			modLbl = slug
		}
		out = append(out, sidebarui.RetryModelOption{
			Engine: eng,
			Model:  slug,
			Label:  engLbl + " · " + modLbl,
		})
	}

	for _, raw := range a.gwMgr.FavoriteModelsForServer(sid) {
		if eng, slug, ok := prefs.ParseFavoriteModelEntry(raw); ok && slug != "" {
			addOpt(eng, slug)
		}
	}
	for _, eng := range []string{curEng, agentproto.EngineClaude, agentproto.EngineCodex, agentproto.EngineAntigravity} {
		for _, opt := range a.Host.ModelsForEngine(sid, eng) {
			addOpt(eng, kit.FirstNonEmptyString(strings.TrimSpace(opt.Model), strings.TrimSpace(opt.ID)))
		}
	}
	return out
}

// AgentRemoveProjectApprovalRule deletes a learned project auto-approve rule and refreshes the local index.
func (a *Controller) AgentRemoveProjectApprovalRule(projectID, ruleID string) {
	pid := strings.TrimSpace(projectID)
	rid := strings.TrimSpace(ruleID)
	if pid == "" || rid == "" {
		return
	}
	sid, _ := kit.SplitServerEntityID(pid)
	gen := a.gwMgr.ServerGenFor(sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()
		var out struct {
			Index *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, sid, "agent.project.approval_rule.remove", map[string]any{
			"project_id": pid,
			"rule_id":    rid,
		}, &out)
		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				a.Host.QueueErrorToast(err)
				return
			}
			if out.Index != nil {
				a.gwMgr.RecordMutationAgentIndex(sid, out.Index)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func previewDisplayText(raw string) string {
	return genui.StripReferences(raw)
}

func collapsePreviewText(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), maxRunes*3))
	inSpace := false
	runes := 0
	for _, r := range trimmed {
		if unicode.IsSpace(r) {
			if !inSpace && runes > 0 {
				b.WriteByte(' ')
				inSpace = true
				runes++
			}
			continue
		}
		inSpace = false
		if runes >= maxRunes {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

func countPreviewFileChangeItems(sv *SessionView) int {
	if sv == nil || len(sv.Items) == 0 {
		return 0
	}
	targetTurn := sv.ActiveTurnID
	if targetTurn == "" {
		targetTurn = sv.LatestTurnID
	}
	seen := make(map[string]bool)
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || it.Kind != "file_change" {
			continue
		}
		if targetTurn != "" && it.TurnID != "" && it.TurnID != targetTurn {
			continue
		}
		for _, ch := range it.Changes {
			if ch.Path != "" {
				seen[ch.Path] = true
			}
		}
	}
	return len(seen)
}

func summarizePreviewPendingRequest(transEnabled bool, readingMode string, req agentproto.PendingRequest) (snippet, markdown string) {
	if cmd := collapsePreviewText(req.Command, 130); cmd != "" {
		return "$ " + cmd, ""
	}
	qText, rText := translationui.PendingRequestDisplaySummary(transEnabled, readingMode, req)
	if len(req.Questions) > 0 && qText != "" {
		return collapsePreviewText(qText, 130), agentproto.PreviewMarkdownSource(qText)
	}
	if rText != "" {
		return collapsePreviewText(rText, 130), agentproto.PreviewMarkdownSource(rText)
	}
	if req.ToolName != "" {
		if req.ServerName != "" {
			return collapsePreviewText(req.ServerName+"/"+req.ToolName, 130), ""
		}
		return collapsePreviewText(req.ToolName, 130), ""
	}
	if len(req.Changes) > 0 && req.Changes[0].Path != "" {
		return filepath.Base(req.Changes[0].Path), ""
	}
	return "", ""
}

func previewItemSnippet(it *AgentRenderItem) (snippet, markdown string) {
	if it == nil {
		return "", ""
	}
	switch it.Kind {
	case "command":
		if cmd := collapsePreviewText(it.Command, 120); cmd != "" {
			return "$ " + cmd, ""
		}
	case "mcp_tool":
		lbl := it.ToolName
		if it.ToolServer != "" && lbl != "" {
			lbl = it.ToolServer + "/" + lbl
		}
		return collapsePreviewText(lbl, 120), ""
	case "file_change":
		if len(it.Changes) > 0 && it.Changes[0].Path != "" {
			return filepath.Base(it.Changes[0].Path), ""
		}
	case "web_search":
		return collapsePreviewText(it.Query, 120), ""
	case "subagent":
		if len(it.Subagents) > 0 {
			sa := it.Subagents[0]
			if raw := strings.TrimSpace(sa.Progress); raw != "" {
				raw = previewDisplayText(raw)
				return collapsePreviewText(raw, 120), agentproto.PreviewMarkdownSource(raw)
			}
			if s := collapsePreviewText(kit.FirstNonEmptyString(sa.Title, sa.Role), 120); s != "" {
				return s, ""
			}
		}
		if raw := strings.TrimSpace(it.Text); raw != "" {
			raw = previewDisplayText(raw)
			return collapsePreviewText(raw, 120), agentproto.PreviewMarkdownSource(raw)
		}
	case "thought":
		if raw := strings.TrimSpace(kit.FirstNonEmptyString(it.ThoughtSummary, it.ThoughtText)); raw != "" {
			raw = previewDisplayText(raw)
			return collapsePreviewText(raw, 130), agentproto.PreviewMarkdownSource(raw)
		}
	case "commentary", "assistant":
		if raw := strings.TrimSpace(it.Text); raw != "" {
			raw = previewDisplayText(raw)
			return collapsePreviewText(raw, 140), agentproto.PreviewMarkdownSource(raw)
		}
	}
	return "", ""
}

func previewRunningStepSnippet(sv *SessionView) (snippet, markdown string) {
	if sv == nil || len(sv.Items) == 0 {
		return "", ""
	}
	for pass := 0; pass < 2; pass++ {
		for i := len(sv.Items) - 1; i >= 0; i-- {
			it := sv.Items[i]
			if it == nil || it.Kind == "user" {
				continue
			}
			if pass == 0 && it.Status != "running" {
				continue
			}
			if snippet, markdown := previewItemSnippet(it); snippet != "" {
				return snippet, markdown
			}
		}
	}
	return "", ""
}

// previewLatestReply returns the latest assistant reply, or the latest
// commentary when a turn has none yet, as a plain snippet for surfaces that
// show text only and as Markdown source cut to agentproto.PreviewMarkdownBudget
// for surfaces that render it as the transcript does.
func previewLatestReply(sv *SessionView) (snippet, markdown string) {
	if sv == nil || len(sv.Items) == 0 {
		return "", ""
	}
	for _, kind := range []string{"assistant", "commentary"} {
		for i := len(sv.Items) - 1; i >= 0; i-- {
			it := sv.Items[i]
			if it == nil || it.Kind != kind {
				continue
			}
			raw := previewDisplayText(it.Text)
			if snippet = collapsePreviewText(raw, 140); snippet != "" {
				return snippet, agentproto.PreviewMarkdownSource(raw)
			}
		}
	}
	return "", ""
}

// previewRunningSnippet describes what a running session is doing as the
// transcript shows it, and otherwise falls back to the persisted digest.
func previewRunningSnippet(sv *SessionView, summary, summaryMarkdown string) (string, string) {
	if step, markdown := previewRunningStepSnippet(sv); step != "" {
		return step, markdown
	}
	return summary, summaryMarkdown
}
