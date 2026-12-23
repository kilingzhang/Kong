package chat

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
	AgentPendingFork     = "fork"
	AgentPendingRewind   = "rewind"
	AgentPendingSync     = "sync"
	AgentPendingReview   = "review"
	AgentPendingSideChat = "sidechat"
	// AgentPendingCheckReply is Have another agent check on a last reply.
	AgentPendingCheckReply = "check_reply"

	// Each client wait is at least the server's own budget for the call: a 30s
	// thread resume for fork/rewind/review plus its follow-up work, and 20s for
	// the thread list scan behind a history sync.
	agentForkOpTimeout     = 45 * time.Second
	agentRewindOpTimeout   = 75 * time.Second
	agentSyncOpTimeout     = 25 * time.Second
	agentReviewOpTimeout   = 35 * time.Second
	agentSideChatOpTimeout = 30 * time.Second
	// Starting the checker's session, within the server's 30s for the call.
	agentCheckReplyOpTimeout = 35 * time.Second
)

// codexPendingOp is one in-flight slow RPC. until is the RPC's own client
// timeout: the record expires then even when its completion callback never
// runs, for example when a reconnect moved the app to a new server generation.
// detail names the exact turn the action targets so only that turn's footer
// swaps to the spinner; an empty detail means "the session as a whole".
type agentPendingOp struct {
	Until  time.Time
	Detail string
}

func AgentPendingOpKey(op, id string) string {
	if op == "" || id == "" {
		return ""
	}
	return op + ":" + id
}

// beginCodexPendingOp marks op as running and reports whether it was free to
// start. A duplicate click returns false and must be ignored; finishing is
// idempotent so both the RPC callback and any guard may clear the same key.
func (a *Controller) BeginAgentPendingOp(key string, timeout time.Duration, detail string) bool {
	if key == "" {
		return false
	}
	if a.AgentPendingOpActive(nil, key) {
		return false
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if a.State.PendingOps == nil {
		a.State.PendingOps = make(map[string]agentPendingOp)
	}
	// A retry replaces the previous failure instead of letting the old error
	// reappear once the new attempt settles.
	if _, id, ok := strings.Cut(key, ":"); ok && id != "" {
		delete(a.State.ActionNotices, id)
	}
	a.State.PendingOps[key] = agentPendingOp{Until: time.Now().Add(timeout), Detail: detail}
	a.Host.InvalidateAllWindows()
	return true
}

func (a *Controller) FinishAgentPendingOp(key string) {
	if key == "" || a.State.PendingOps == nil {
		return
	}
	if _, ok := a.State.PendingOps[key]; !ok {
		return
	}
	delete(a.State.PendingOps, key)
	a.Host.InvalidateAllWindows()
}

func (a *Controller) clearAgentPendingOps() {
	if len(a.State.PendingOps) == 0 {
		return
	}
	clear(a.State.PendingOps)
	a.Host.InvalidateAllWindows()
}

// codexPendingOpActive reports whether op is still running and drops an expired
// record. With a live context it also schedules the redraw that retires a
// spinner whose completion callback never ran, with no extra timer at rest.
func (a *Controller) AgentPendingOpActive(c *ui.Context, key string) bool {
	if key == "" || a.State.PendingOps == nil {
		return false
	}
	op, ok := a.State.PendingOps[key]
	if !ok {
		return false
	}
	remain := time.Until(op.Until)
	if remain <= 0 {
		delete(a.State.PendingOps, key)
		return false
	}
	if c != nil {
		c.After(remain)
	}
	return true
}

// codexPendingOpDetail returns the turn a pending action targets, or "" when
// it applies to the whole session.
func (a *Controller) AgentPendingOpDetail(key string) string {
	if key == "" || a.State.PendingOps == nil {
		return ""
	}
	return a.State.PendingOps[key].Detail
}

// codexPendingOverlayLabel names the floating chip for a slow session action.
// Dialogs and popovers that already show their own progress keep that in-place
// state instead of duplicating it with a second surface.
func (a *Controller) agentPendingOverlayLabel(c *ui.Context, tx locales.Messages, pv *PaneView, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	if a.AgentPendingOpActive(c, AgentPendingOpKey(AgentPendingFork, sessionID)) {
		return tx.AgentForkingAction()
	}
	if a.AgentPendingOpActive(c, AgentPendingOpKey(AgentPendingSideChat, sessionID)) {
		return tx.AgentSideChatStarting()
	}
	if !a.State.MediaModals.RollbackConfirm.Open && a.AgentPendingOpActive(c, AgentPendingOpKey(AgentPendingRewind, sessionID)) {
		return tx.AgentRollingBackAction()
	}
	if (pv == nil || !pv.ReqDeck.ReviewPopoverOpen) && a.AgentPendingOpActive(c, AgentPendingOpKey(AgentPendingReview, sessionID)) {
		return tx.AgentReviewStartingAction()
	}
	sv := a.State.EnsureSessionView(sessionID)
	if (pv == nil || !pv.ReqDeck.ContextPopoverOpen) && sv.Compacting && !sv.HasRunningCompactionItem() {
		return tx.AgentCompactingAction()
	}
	return ""
}

// codexActionNotice is a short-lived failure chip for a session action whose
// own surface may be out of view: the trigger scrolled away, the dialog
// closed, or the action started from another pane. The full error still lands
// in the transcript's turn-error banner; the chip exists so the failure is
// visible where the user is looking when the action settles.
type AgentActionNotice struct {
	Text  string
	Until time.Time
}

const (
	agentActionNoticeTTL      = 8 * time.Second
	AgentActionNoticeMaxRunes = 110
)

// showCodexActionFailure records a one-line failure summary for a session.
// Callers keep their existing turnError write so the transcript keeps the
// full, copyable detail.
func (a *Controller) ShowAgentActionFailure(sessionID, raw string) {
	if sessionID == "" {
		return
	}
	// Prefer the localized gateway summary the transcript banner also uses;
	// fall back to the first line of the raw error.
	text := agentActionNoticeText(agentchat.SummarizeTurnError(a.Host.Msg(), raw))
	if text == "" {
		text = agentActionNoticeText(raw)
	}
	if text == "" {
		return
	}
	if a.State.ActionNotices == nil {
		a.State.ActionNotices = make(map[string]AgentActionNotice)
	}
	a.State.ActionNotices[sessionID] = AgentActionNotice{Text: text, Until: time.Now().Add(agentActionNoticeTTL)}
	a.Host.InvalidateAllWindows()
}

// codexActionNoticeActive returns the failure text while it is still fresh and
// schedules the redraw that retires it, with no timer at rest.
func (a *Controller) AgentActionNoticeActive(c *ui.Context, sessionID string) string {
	if sessionID == "" || a.State.ActionNotices == nil {
		return ""
	}
	notice, ok := a.State.ActionNotices[sessionID]
	if !ok {
		return ""
	}
	remain := time.Until(notice.Until)
	if remain <= 0 {
		delete(a.State.ActionNotices, sessionID)
		return ""
	}
	if c != nil {
		c.After(remain)
	}
	return notice.Text
}

func (a *Controller) ClearAgentActionNotices() {
	if len(a.State.ActionNotices) == 0 {
		return
	}
	clear(a.State.ActionNotices)
	a.Host.InvalidateAllWindows()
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
		if len(runes) > AgentActionNoticeMaxRunes {
			line = string(runes[:AgentActionNoticeMaxRunes-1]) + "…"
		}
		return line
	}
	return ""
}
