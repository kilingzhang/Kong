//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/transport/relay"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (p *liveActivityPusher) flush() {
	p.mu.Lock()
	if p.closed || len(p.devices) == 0 || !p.hasSnap {
		p.mu.Unlock()
		return
	}
	snap := p.lastSnap
	now := p.nowFn()
	var (
		jobs          []liveActivityDispatchJob
		nextRetryWait time.Duration
		needSave      bool
	)

	for _, rec := range p.devices {
		relayURL, relayTok := p.resolveRelayLocked(rec)
		if relayURL == "" {
			continue
		}
		state, hasActive := p.computeContentState(snap, rec, now)
		hash := hashContentState(state)

		if !rec.nextRetryAt.IsZero() && now.Before(rec.nextRetryAt) {
			if rec.lastFailedHash == hash {
				wait := rec.nextRetryAt.Sub(now)
				if nextRetryWait == 0 || wait < nextRetryWait {
					nextRetryWait = wait
				}
				continue
			}
			// State changed since the failed attempt; clear backoff and try immediately.
			rec.nextRetryAt = time.Time{}
			rec.retryAttempt = 0
			rec.lastFailedHash = ""
		}

		if !hasActive {
			if rec.PushToken != "" && rec.hadActiveOrAttention && !rec.ending {
				if rec.lastContentHash == hash {
					continue
				}
				rec.lastContentHash = hash
				rec.ending = true
				if rec.MultiHost {
					// In multi-host setups, keep the shared Live Activity alive so
					// other hosts with active sessions are not dismissed; push a
					// completed snapshot for this host instead of event="end".
					// Leave StaleDate unset so an idle completed card does not flip
					// into "Out of date" 30 minutes later.
					jobs = append(jobs, liveActivityDispatchJob{
						deviceID:     rec.DeviceID,
						tokenKind:    "update",
						contentHash:  hash,
						isCompletion: true,
						relayURL:     relayURL,
						relayTok:     relayTok,
						req: relay.APNSLiveActivityRequest{
							Token:        rec.PushToken,
							Environment:  rec.Environment,
							Event:        "update",
							Timestamp:    now.Unix(),
							Priority:     10,
							ContentState: state,
						},
					})
				} else {
					// Single-host mode: transition cleanly to completed and end the remote Live Activity.
					// Keep PushToken until APNs confirms HTTP 200 (or 410) so transient failures can retry.
					dismissAt := now.Unix() + liveActivityDismissDelaySec
					if rec.lastPhase == "failed" {
						dismissAt = now.Unix()
					}
					jobs = append(jobs, liveActivityDispatchJob{
						deviceID:     rec.DeviceID,
						tokenKind:    "update",
						contentHash:  hash,
						isCompletion: true,
						relayURL:     relayURL,
						relayTok:     relayTok,
						req: relay.APNSLiveActivityRequest{
							Token:         rec.PushToken,
							Environment:   rec.Environment,
							Event:         "end",
							Timestamp:     now.Unix(),
							DismissalDate: dismissAt,
							Priority:      10,
							ContentState:  state,
						},
					})
				}
			}
			continue
		}

		rec.ending = false
		if rec.PushToken != "" {
			staleRefreshDue := rec.lastUpdatePushUnix > 0 && now.Unix()-rec.lastUpdatePushUnix >= liveActivityStaleRefreshSec
			if rec.lastContentHash == hash && !staleRefreshDue {
				continue
			}
			rec.lastContentHash = hash
			rec.lastUpdatePushUnix = now.Unix()
			rec.hadActiveOrAttention = true
			rec.lastHeadline = state.Headline
			rec.lastSessionID = state.SessionID
			rec.lastDeepLink = state.DeepLink
			rec.lastPhase = state.Phase
			jobs = append(jobs, liveActivityDispatchJob{
				deviceID:    rec.DeviceID,
				tokenKind:   "update",
				contentHash: hash,
				relayURL:    relayURL,
				relayTok:    relayTok,
				req: relay.APNSLiveActivityRequest{
					Token:        rec.PushToken,
					Environment:  rec.Environment,
					Event:        "update",
					Timestamp:    now.Unix(),
					StaleDate:    now.Unix() + liveActivityStaleTTLSeconds,
					Priority:     10,
					ContentState: state,
				},
			})
			continue
		}

		remoteStartAllowed := rec.RemoteStartSentAtUnix <= 0 || now.Unix()-rec.RemoteStartSentAtUnix >= liveActivityRemoteStartTTLSec
		if rec.PushToStartToken != "" && remoteStartAllowed {
			rec.RemoteStartSentAtUnix = now.Unix()
			needSave = true
			rec.lastContentHash = hash
			rec.hadActiveOrAttention = true
			rec.lastHeadline = state.Headline
			rec.lastSessionID = state.SessionID
			rec.lastDeepLink = state.DeepLink
			rec.lastPhase = state.Phase
			jobs = append(jobs, liveActivityDispatchJob{
				deviceID:    rec.DeviceID,
				tokenKind:   "start",
				contentHash: hash,
				relayURL:    relayURL,
				relayTok:    relayTok,
				req: relay.APNSLiveActivityRequest{
					Token:          rec.PushToStartToken,
					Environment:    rec.Environment,
					Event:          "start",
					Timestamp:      now.Unix(),
					StaleDate:      now.Unix() + liveActivityStaleTTLSeconds,
					Priority:       10,
					AttributesType: "KongAgentActivityAttributes",
					Attributes:     map[string]string{"label": "Kong"},
					Alert: &relay.APNSLiveActivityAlert{
						Title: state.Headline,
						Body:  state.Subtitle,
					},
					ContentState: state,
				},
			})
		}
	}
	if needSave {
		p.saveLocked()
	}
	if nextRetryWait > 0 {
		p.scheduleRetryLocked(nextRetryWait)
	}
	ctx := p.pushCtx
	p.mu.Unlock()

	for _, job := range jobs {
		p.dispatchJob(ctx, job)
	}
}

func (p *liveActivityPusher) dispatchJob(ctx context.Context, job liveActivityDispatchJob) {
	body, err := json.Marshal(job.req)
	if err != nil {
		p.handleJobFailure(job, false)
		return
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, job.relayURL, bytes.NewReader(body))
	if err != nil {
		p.handleJobFailure(job, false)
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if job.relayTok != "" {
		httpReq.Header.Set("Authorization", "Bearer "+job.relayTok)
	}
	resp, err := p.client.Do(httpReq)
	if err != nil {
		p.handleJobFailure(job, ctx.Err() == nil)
		p.recordPushOutcome("", err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var out relay.APNSResponse
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode == http.StatusOK && out.OK {
		p.handleJobSuccess(job)
		p.recordPushOutcome(out.APNSID, "")
		return
	}
	if resp.StatusCode == http.StatusGone || out.Unregistered {
		p.evictDeadToken(job.deviceID, job.tokenKind, job.req.Token)
	} else {
		p.handleJobFailure(job, relayMayRecover(resp.StatusCode))
	}
	errMsg := out.Reason
	if errMsg == "" {
		errMsg = fmt.Sprintf("relay_status_%d", resp.StatusCode)
	}
	p.recordPushOutcome("", errMsg)
}

func (p *liveActivityPusher) handleJobSuccess(job liveActivityDispatchJob) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := p.devices[job.deviceID]
	if rec == nil {
		return
	}
	rec.retryAttempt = 0
	rec.nextRetryAt = time.Time{}
	rec.lastFailedHash = ""
	if job.isCompletion && rec.ending && rec.lastContentHash == job.contentHash {
		rec.ending = false
		rec.hadActiveOrAttention = false
		rec.lastPhase = ""
		if job.req.Event == "end" && rec.PushToken == job.req.Token {
			// Clear ended activity token; keep PushToStartToken for future sessions.
			rec.PushToken = ""
			rec.ActivityID = ""
			rec.RemoteStartSentAtUnix = 0
			rec.lastUpdatePushUnix = 0
			p.saveLocked()
		}
	}
}

func (p *liveActivityPusher) handleJobFailure(job liveActivityDispatchJob, retryable bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	rec := p.devices[job.deviceID]
	if rec == nil {
		return
	}
	if rec.lastContentHash == job.contentHash {
		rec.lastContentHash = ""
	}
	if job.tokenKind == "start" && rec.PushToStartToken == job.req.Token {
		rec.RemoteStartSentAtUnix = 0
		p.saveLocked()
	} else if job.tokenKind != "start" && rec.PushToken == job.req.Token {
		rec.lastUpdatePushUnix = 0
	}
	if job.isCompletion {
		rec.ending = false
	}
	if !retryable {
		rec.retryAttempt = 0
		rec.nextRetryAt = time.Time{}
		rec.lastFailedHash = ""
		return
	}
	backoffs := p.retryBackoffs
	if len(backoffs) == 0 {
		backoffs = defaultLiveActivityRetryBackoffs
	}
	rec.lastFailedHash = job.contentHash
	if rec.retryAttempt >= len(backoffs) {
		// Exhausted bounded retries: drop to 0 background timers until the next
		// real session transition triggers a fresh flush.
		rec.nextRetryAt = time.Time{}
		return
	}
	delay := backoffs[rec.retryAttempt]
	rec.retryAttempt++
	rec.nextRetryAt = p.nowFn().Add(delay)
	p.scheduleRetryLocked(delay)
}

func (p *liveActivityPusher) scheduleRetryLocked(delay time.Duration) {
	if p.closed {
		return
	}
	if delay <= 0 {
		delay = time.Millisecond
	}
	target := p.nowFn().Add(delay)
	if p.retryTimer != nil && !p.retryTimerAt.IsZero() && !target.Before(p.retryTimerAt) {
		return
	}
	if p.retryTimer != nil {
		p.retryTimer.Stop()
	}
	p.retryTimerAt = target
	p.retryTimer = time.AfterFunc(delay, func() {
		p.mu.Lock()
		p.retryTimer = nil
		p.retryTimerAt = time.Time{}
		closed := p.closed
		p.mu.Unlock()
		if !closed {
			p.flush()
		}
	})
}

func (p *liveActivityPusher) recordPushOutcome(_ string, errMsg string) {
	p.mu.Lock()
	p.lastPushAt = p.nowFn().Unix()
	p.lastPushErr = errMsg
	p.mu.Unlock()
}

// relayMayRecover reports whether the same push could get through later.
func relayMayRecover(status int) bool {
	return status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500
}

// sessionDeepLink is the link that opens a session on the phone, which knows
// this computer as serverID.
func sessionDeepLink(serverID, sessionID string) string {
	if serverID != "" && !strings.EqualFold(serverID, "local") && !strings.EqualFold(serverID, "self") && !strings.HasPrefix(sessionID, "@") {
		sessionID = "@" + serverID + "/" + sessionID
	}
	return "kong://session/" + url.PathEscape(sessionID)
}

func (p *liveActivityPusher) evictDeadToken(deviceID, tokenKind, deadToken string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rec := p.devices[deviceID]
	if rec == nil {
		return
	}
	switch tokenKind {
	case "alert":
		if rec.AlertToken == deadToken {
			rec.AlertToken = ""
		}
	case "start":
		if rec.PushToStartToken == deadToken {
			rec.PushToStartToken = ""
			rec.RemoteStartSentAtUnix = 0
		}
	default:
		if rec.PushToken == deadToken {
			rec.PushToken = ""
			rec.ActivityID = ""
			rec.RemoteStartSentAtUnix = 0
			rec.lastUpdatePushUnix = 0
			rec.lastContentHash = ""
			rec.hadActiveOrAttention = false
			rec.lastPhase = ""
			rec.ending = false
		}
	}
	rec.retryAttempt = 0
	rec.nextRetryAt = time.Time{}
	rec.lastFailedHash = ""
	if !rec.hasToken() {
		delete(p.devices, deviceID)
	}
	p.saveLocked()
}

func hashContentState(s relay.APNSLiveActivityContentState) string {
	// Exclude UpdatedAtUnix from dirty-check hash so wall-clock ticks don't cause redundant pushes.
	cp := s
	cp.UpdatedAtUnix = 0
	raw, _ := json.Marshal(cp)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type liveActivityStrings struct {
	approvalLong  string
	inputLong     string
	failedLong    string
	running       string
	completed     string
	approvalShort string
	inputShort    string
	failedShort   string
	doneShort     string
	outOfDate     string
	untitled      string
	activeCount   func(n int) string
	needAttention func(n int) string
	othersSuffix  func(n int) string
}

func stringsForLiveActivityLocale(locale string) liveActivityStrings {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh") {
		return liveActivityStrings{
			approvalLong:  "等待批准",
			inputLong:     "等待回复",
			failedLong:    "执行失败",
			running:       "正在处理",
			completed:     "已完成",
			approvalShort: "待审批",
			inputShort:    "待回复",
			failedShort:   "失败",
			doneShort:     "完成",
			outOfDate:     "状态已过期",
			untitled:      "未命名会话",
			activeCount:   func(n int) string { return fmt.Sprintf("%d 个活跃会话", n) },
			needAttention: func(n int) string { return fmt.Sprintf("%d 个待处理", n) },
			othersSuffix:  func(n int) string { return fmt.Sprintf("另有 %d 个会话", n) },
		}
	}
	return liveActivityStrings{
		approvalLong:  "Approval needed",
		inputLong:     "Waiting for reply",
		failedLong:    "Turn failed",
		running:       "Working",
		completed:     "Finished",
		approvalShort: "Approval",
		inputShort:    "Reply",
		failedShort:   "Failed",
		doneShort:     "Done",
		outOfDate:     "Out of date",
		untitled:      "Untitled thread",
		activeCount: func(n int) string {
			if n == 1 {
				return "1 active agent"
			}
			return fmt.Sprintf("%d active agents", n)
		},
		needAttention: func(n int) string {
			if n == 1 {
				return "1 needs attention"
			}
			return fmt.Sprintf("%d need attention", n)
		},
		othersSuffix: func(n int) string { return fmt.Sprintf("+%d more", n) },
	}
}

type liveActivityCandidate struct {
	sess      agentproto.Session
	opens     string // the chat to open: the one that asks, else sess
	priority  int    // 4=approval, 3=input, 2=failed, 1=running
	phase     string
	startedAt int64
}

func (p *liveActivityPusher) computeContentState(
	snap agentproto.IndexSnapshot,
	rec *liveActivityDeviceRecord,
	now time.Time,
) (relay.APNSLiveActivityContentState, bool) {
	str := stringsForLiveActivityLocale(rec.Locale)
	projNames := make(map[string]string, len(snap.Projects))
	for _, pr := range snap.Projects {
		projNames[pr.ID] = strings.TrimSpace(pr.Name)
	}

	var elsewhere []agentproto.Session
	if p.server.agent != nil {
		elsewhere = p.server.agent.SessionsElsewhere()
	}
	cands, activeCount, attentionCount := p.collectLiveActivityCandidates(snap, elsewhere)
	if len(cands) == 0 {
		return buildCompletedLiveActivityState(rec, str, now), false
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].priority != cands[j].priority {
			return cands[i].priority > cands[j].priority
		}
		if cands[i].sess.UpdatedAt != cands[j].sess.UpdatedAt {
			return cands[i].sess.UpdatedAt > cands[j].sess.UpdatedAt
		}
		return cands[i].sess.ID < cands[j].sess.ID
	})

	shortLabel := func(phase string) string {
		switch phase {
		case "waiting_for_approval":
			return str.approvalShort
		case "waiting_for_input":
			return str.inputShort
		case "failed":
			return str.failedShort
		default:
			return str.running
		}
	}
	longLabel := func(phase string) string {
		switch phase {
		case "waiting_for_approval":
			return str.approvalLong
		case "waiting_for_input":
			return str.inputLong
		case "failed":
			return str.failedLong
		default:
			return str.running
		}
	}

	rowCount := min(len(cands), liveActivityMaxRows)
	rows := make([]relay.APNSLiveActivityRow, 0, rowCount)
	for _, cand := range cands[:rowCount] {
		// A stored title can open with a serialized session reference; the
		// lock screen row must name the referenced session, not its payload.
		title := strings.TrimSpace(agentproto.CleanSubagentResultPreview(citation.PromptDisplayText(cand.sess.Title), 0))
		if title == "" {
			title = str.untitled
		}
		rows = append(rows, relay.APNSLiveActivityRow{
			SessionID:   cand.sess.ID,
			Title:       title,
			Project:     projNames[cand.sess.ProjectID],
			Phase:       cand.phase,
			StatusLabel: shortLabel(cand.phase),
			DeepLink:    sessionDeepLink(rec.ServerID, cand.opens),
		})
	}

	best := cands[0]
	subtitleParts := []string{longLabel(best.phase)}
	if rows[0].Project != "" {
		subtitleParts = append(subtitleParts, rows[0].Project)
	}
	if other := len(cands) - 1; other > 0 {
		subtitleParts = append(subtitleParts, str.othersSuffix(other))
	}

	attentionLabel := ""
	compactLabel := ""
	if attentionCount > 0 {
		attentionLabel = str.needAttention(attentionCount)
		if attentionCount == 1 {
			compactLabel = shortLabel(best.phase)
		} else {
			compactLabel = strconv.Itoa(attentionCount)
		}
	}

	headerTitle := str.activeCount(len(cands))
	if rec.MultiHost {
		if hostLabel := pathfmt.DisplayHostLabel(rec.HostLabel); hostLabel != "" {
			headerTitle = headerTitle + " · " + hostLabel
		}
	}

	return relay.APNSLiveActivityContentState{
		ActiveCount:    activeCount,
		AttentionCount: attentionCount,
		Phase:          best.phase,
		Headline:       rows[0].Title,
		Subtitle:       strings.Join(subtitleParts, " · "),
		SessionID:      best.sess.ID,
		DeepLink:       rows[0].DeepLink,
		StartedAtUnix:  best.startedAt,
		UpdatedAtUnix:  now.Unix(),
		HeaderTitle:    headerTitle,
		AttentionLabel: attentionLabel,
		CompactLabel:   compactLabel,
		StaleLabel:     str.outOfDate,
		DoneLabel:      str.doneShort,
		Rows:           rows,
	}, true
}

// collectLiveActivityCandidates finds what works or needs the user here, one for
// each row of the session list: a helper counts for the chat, the run, or the
// schedule it works for (docs/specs/session-list.md 4), also when that one is on
// another computer.
func (p *liveActivityPusher) collectLiveActivityCandidates(snap agentproto.IndexSnapshot, elsewhere []agentproto.Session) (cands []liveActivityCandidate, activeCount, attentionCount int) {
	all := slices.Concat(snap.Sessions, elsewhere)
	rows := agentproto.RowsOf(all)
	byID := make(map[string]int, len(all))
	for i := range all {
		byID[all[i].ID] = i
	}
	type row struct {
		liveActivityCandidate
		runs, asks bool
	}
	found := map[string]*row{}
	var order []string
	for _, sess := range snap.Sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() {
			continue
		}
		rowID := rows.Row(sess.ID)
		if rowID == "" {
			continue
		}
		hasApproval := sess.PendingApprovalCount > 0
		hasInput := sess.FlowsWaiting > 0
		if p.server.agent != nil && (sess.PendingCount > 0 || sess.PendingApprovalCount > 0) {
			for _, req := range p.server.agent.PendingRequests(sess.ID) {
				if req.Kind == "user_input" || req.Kind == "ask_user" {
					hasInput = true
				} else {
					hasApproval = true
				}
			}
		} else if sess.PendingCount > 0 && !hasApproval {
			hasInput = true
		}

		isRunning := sess.Status == "running" || sess.HasActiveWork()
		// What a helper failed at is told by what it works for.
		isFailed := !isRunning && sess.SettledAt == nil && sess.HasUnread && sess.Status == "error" && rowID == sess.ID

		var prio int
		var phase string
		switch {
		case hasApproval:
			prio, phase = 4, "waiting_for_approval"
		case hasInput:
			prio, phase = 3, "waiting_for_input"
		case isFailed:
			prio, phase = 2, "failed"
		case isRunning:
			prio, phase = 1, "running"
		default:
			continue
		}

		startSec := int64(0)
		if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
			startSec = *sess.TurnStartedAt / 1000
		} else if sess.UpdatedAt > 0 {
			startSec = sess.UpdatedAt / 1000
		}
		r := found[rowID]
		if r == nil {
			r = &row{}
			found[rowID] = r
			order = append(order, rowID)
		}
		r.runs = r.runs || isRunning
		r.asks = r.asks || prio > 1
		if prio > r.priority {
			// The row is named after its owner, and opens what asks. An owner on
			// another computer lends its name only: the link leads to this one.
			chat, opens := all[byID[rowID]], rowID
			if away := byID[rowID] >= len(snap.Sessions); away {
				chat.ID, chat.ProjectID = sess.ID, sess.ProjectID
			}
			if prio > 2 || chat.ID != rowID {
				opens = sess.ID
			}
			r.liveActivityCandidate = liveActivityCandidate{sess: chat, opens: opens, priority: prio, phase: phase, startedAt: startSec}
		}
	}
	for _, id := range order {
		r := found[id]
		if r.runs {
			activeCount++
		}
		if r.asks {
			attentionCount++
		}
		cands = append(cands, r.liveActivityCandidate)
	}
	return cands, activeCount, attentionCount
}

func buildCompletedLiveActivityState(rec *liveActivityDeviceRecord, str liveActivityStrings, now time.Time) relay.APNSLiveActivityContentState {
	headline := strings.TrimSpace(agentproto.CleanSubagentResultPreview(rec.lastHeadline, 0))
	if headline == "" {
		headline = str.completed
	}
	completedHeader := str.completed
	if rec.MultiHost {
		if hostLabel := pathfmt.DisplayHostLabel(rec.HostLabel); hostLabel != "" {
			completedHeader = completedHeader + " · " + hostLabel
		}
	}
	return relay.APNSLiveActivityContentState{
		ActiveCount:    0,
		AttentionCount: 0,
		Phase:          "completed",
		Headline:       headline,
		Subtitle:       str.completed,
		SessionID:      rec.lastSessionID,
		DeepLink:       rec.lastDeepLink,
		UpdatedAtUnix:  now.Unix(),
		HeaderTitle:    completedHeader,
		StaleLabel:     str.outOfDate,
		DoneLabel:      str.doneShort,
		Rows:           []relay.APNSLiveActivityRow{},
	}
}
