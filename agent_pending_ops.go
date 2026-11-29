package main

import (
	"kong/internal/client/agentchat"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// Slow user-triggered Codex RPCs run behind one shared in-flight record so
// every surface that can launch them shows the same inline loading state. A
// button reads the same key the action writes, so a fork started from the
// footer, the context menu, or /fork swaps the same icon for the shared
// spinner and cannot be fired twice while the server works.
const (
	agentPendingFork     = "fork"
	agentPendingRewind   = "rewind"
	agentPendingSync     = "sync"
	agentPendingReview   = "review"
	agentPendingSideChat = "sidechat"

	// Each client wait is at least the server's own budget for the call: a 30s
	// thread resume for fork/rewind/review plus its follow-up work, and 20s for
	// the thread list scan behind a history sync.
	agentForkOpTimeout     = 45 * time.Second
	agentRewindOpTimeout   = 45 * time.Second
	agentSyncOpTimeout     = 25 * time.Second
	agentReviewOpTimeout   = 35 * time.Second
	agentSideChatOpTimeout = 30 * time.Second
)

// codexPendingOp is one in-flight slow RPC. until is the RPC's own client
// timeout: the record expires then even when its completion callback never
// runs, for example when a reconnect moved the app to a new server generation.
// detail names the exact turn the action targets so only that turn's footer
// swaps to the spinner; an empty detail means "the session as a whole".
type agentPendingOp struct {
	until  time.Time
	detail string
}

func agentPendingOpKey(op, id string) string {
	if op == "" || id == "" {
		return ""
	}
	return op + ":" + id
}

// beginCodexPendingOp marks op as running and reports whether it was free to
// start. A duplicate click returns false and must be ignored; finishing is
// idempotent so both the RPC callback and any guard may clear the same key.
func (a *app) beginAgentPendingOp(key string, timeout time.Duration, detail string) bool {
	if key == "" {
		return false
	}
	if a.agentPendingOpActive(nil, key) {
		return false
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if a.agent.pendingOps == nil {
		a.agent.pendingOps = make(map[string]agentPendingOp)
	}
	// A retry replaces the previous failure instead of letting the old error
	// reappear once the new attempt settles.
	if _, id, ok := strings.Cut(key, ":"); ok && id != "" {
		delete(a.agent.actionNotices, id)
	}
	a.agent.pendingOps[key] = agentPendingOp{until: time.Now().Add(timeout), detail: detail}
	a.invalidateAllWindows()
	return true
}

func (a *app) finishAgentPendingOp(key string) {
	if key == "" || a.agent.pendingOps == nil {
		return
	}
	if _, ok := a.agent.pendingOps[key]; !ok {
		return
	}
	delete(a.agent.pendingOps, key)
	a.invalidateAllWindows()
}

func (a *app) clearAgentPendingOps() {
	if len(a.agent.pendingOps) == 0 {
		return
	}
	clear(a.agent.pendingOps)
	a.invalidateAllWindows()
}

// codexPendingOpActive reports whether op is still running and drops an expired
// record. With a live context it also schedules the redraw that retires a
// spinner whose completion callback never ran, with no extra timer at rest.
func (a *app) agentPendingOpActive(c *ui.Context, key string) bool {
	if key == "" || a.agent.pendingOps == nil {
		return false
	}
	op, ok := a.agent.pendingOps[key]
	if !ok {
		return false
	}
	remain := time.Until(op.until)
	if remain <= 0 {
		delete(a.agent.pendingOps, key)
		return false
	}
	if c != nil {
		c.After(remain)
	}
	return true
}

// codexPendingOpDetail returns the turn a pending action targets, or "" when
// it applies to the whole session.
func (a *app) agentPendingOpDetail(key string) string {
	if key == "" || a.agent.pendingOps == nil {
		return ""
	}
	return a.agent.pendingOps[key].detail
}

// codexPendingOverlayLabel names the floating chip for a slow session action.
// Dialogs and popovers that already show their own progress keep that in-place
// state instead of duplicating it with a second surface.
func (a *app) agentPendingOverlayLabel(c *ui.Context, tx locales.Messages, pv *agentPaneView, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if a.agentPendingOpActive(c, agentPendingOpKey(agentPendingFork, sessionID)) {
		return tx.AgentForkingAction()
	}
	if a.agentPendingOpActive(c, agentPendingOpKey(agentPendingSideChat, sessionID)) {
		return tx.AgentSideChatStarting()
	}
	if !a.agent.mediaModals.rollbackConfirm.open && a.agentPendingOpActive(c, agentPendingOpKey(agentPendingRewind, sessionID)) {
		return tx.AgentRollingBackAction()
	}
	if (pv == nil || !pv.reqDeck.reviewPopoverOpen) && a.agentPendingOpActive(c, agentPendingOpKey(agentPendingReview, sessionID)) {
		return tx.AgentReviewStartingAction()
	}
	sv := a.agent.ensureSessionView(sessionID)
	if (pv == nil || !pv.reqDeck.contextPopoverOpen) && sv.Compacting && !sv.HasRunningCompactionItem() {
		return tx.AgentCompactingAction()
	}
	return ""
}

// codexActionNotice is a short-lived failure chip for a session action whose
// own surface may be out of view: the trigger scrolled away, the dialog
// closed, or the action started from another pane. The full error still lands
// in the transcript's turn-error banner; the chip exists so the failure is
// visible where the user is looking when the action settles.
type agentActionNotice struct {
	text  string
	until time.Time
}

const (
	agentActionNoticeTTL      = 8 * time.Second
	agentActionNoticeMaxRunes = 110
)

// showCodexActionFailure records a one-line failure summary for a session.
// Callers keep their existing turnError write so the transcript keeps the
// full, copyable detail.
func (a *app) showAgentActionFailure(sessionID, raw string) {
	if sessionID == "" {
		return
	}
	// Prefer the localized gateway summary the transcript banner also uses;
	// fall back to the first line of the raw error.
	text := agentActionNoticeText(agentchat.SummarizeTurnError(a.msg(), raw))
	if text == "" {
		text = agentActionNoticeText(raw)
	}
	if text == "" {
		return
	}
	if a.agent.actionNotices == nil {
		a.agent.actionNotices = make(map[string]agentActionNotice)
	}
	a.agent.actionNotices[sessionID] = agentActionNotice{text: text, until: time.Now().Add(agentActionNoticeTTL)}
	a.invalidateAllWindows()
}

// codexActionNoticeActive returns the failure text while it is still fresh and
// schedules the redraw that retires it, with no timer at rest.
func (a *app) agentActionNoticeActive(c *ui.Context, sessionID string) string {
	if sessionID == "" || a.agent.actionNotices == nil {
		return ""
	}
	notice, ok := a.agent.actionNotices[sessionID]
	if !ok {
		return ""
	}
	remain := time.Until(notice.until)
	if remain <= 0 {
		delete(a.agent.actionNotices, sessionID)
		return ""
	}
	if c != nil {
		c.After(remain)
	}
	return notice.text
}

func (a *app) clearAgentActionNotices() {
	if len(a.agent.actionNotices) == 0 {
		return
	}
	clear(a.agent.actionNotices)
	a.invalidateAllWindows()
}

// codexActionNoticeText keeps the first meaningful line of an error so a
// multi-line RPC dump stays readable inside a single-line chip.
func agentActionNoticeText(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > agentActionNoticeMaxRunes {
			line = string(runes[:agentActionNoticeMaxRunes-1]) + "…"
		}
		return line
	}
	return ""
}
