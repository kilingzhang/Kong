//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"time"
)

// Claude session forking. Claude Code only writes a forked session's transcript once that session
// receives its first user message, so forking never spawns a process. The fork is recorded as a
// PendingNativeFork on the forked session's local history and launched on its first turn by
// PrepareClaudeTurnOpen.

// PrepareClaudeTurnOpen cancels pending Claude idle compaction timers, resolves the deferred
// native fork recorded when the session was forked, repairs forked sessions whose native thread ID
// Claude never persisted, and populates ResumeAtTurnID on cfg when resuming an existing native
// Claude thread.
func (d *Driver) PrepareClaudeTurnOpen(sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.rt == nil {
		return
	}
	d.cancelClaudeIdleCompactionTimer(sess.ID)
	if cfg == nil {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	if resumeID := strings.TrimSpace(cfg.ResumeNativeThreadID); resumeID != "" {
		if hist.PendingNativeFork != nil {
			// A bound native thread means the deferred fork was materialized and dispatched.
			hist.PendingNativeFork = nil
			d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
		}
		if strings.TrimSpace(cfg.ResumeAtTurnID) == "" {
			cfg.ResumeAtTurnID = strings.TrimSpace(hist.ResumeSessionAt)
		}
		d.repairDanglingClaudeFork(sess, cfg, hist)
		return
	}
	d.applyPendingClaudeFork(cfg, hist)
	if strings.TrimSpace(cfg.ForkFromNativeThreadID) == "" {
		d.tryForkClaudeSideChat(sess, cfg)
	}
}

func (d *Driver) tryForkClaudeSideChat(sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig) {
	if d == nil || d.svc == nil || cfg == nil || !sess.IsSideChat() || sess.SideChat == nil || !sess.SideChat.ForkPending {
		return
	}
	if strings.TrimSpace(cfg.ResumeNativeThreadID) != "" || strings.TrimSpace(sess.Lineage.ParentSessionID) == "" {
		return
	}
	parent, _, found := d.svc.FindSessionByID(sess.Lineage.ParentSessionID)
	if !found || parent.EffectiveEngine() != agentproto.EngineClaude ||
		agentproto.NormalizeExecutionProfile(parent.UserSelection).ProviderInstanceID != agentproto.NormalizeExecutionProfile(sess.UserSelection).ProviderInstanceID || parent.Status == "running" || d.svc.HasBackgroundWorkOrQueuedTurns(parent.ID) {
		return
	}
	srcNativeID, anchor := d.claudeBranchPoint(parent, d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, parent.ID), -1)
	if srcNativeID == "" || anchor == "" {
		return
	}
	cfg.ForkFromNativeThreadID = srcNativeID
	cfg.ResumeAtTurnID = anchor
	_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
		sc := st.EnsureSideChatState()
		sc.ForkPending = false
		sc.ForkedFromParent = true
		sc.ContextFraming = agentproto.SideChatFraming
		return true
	})
}

// claudeBranchPoint returns the native thread and message at which a branch holds exactly the first
// keep turns of sess (all of them when keep is negative). The message is "" when Claude's saved
// conversation cannot prove the point; the branch then needs a summary instead.
func (d *Driver) claudeBranchPoint(sess agentproto.Session, hist agentsvc.PersistedSessionHistory, keep int) (threadID, resumeAt string) {
	whole := keep < 0 || keep >= len(hist.Turns)
	kept := hist.Turns
	if !whole {
		kept = hist.Turns[:keep]
	}
	cfgDir := d.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
	if nativeID := sess.NativeThreadIDForEngine(agentproto.EngineClaude); nativeID != "" {
		if at := strings.TrimSpace(hist.ResumeSessionAt); whole && at != "" {
			return nativeID, at // rolled back and not continued yet
		}
		if whole && (len(kept) == 0 || kept[len(kept)-1].Anchor == nil) {
			// Nothing is removed, so the end of the saved conversation is the point.
			turns, heads := ReadClaudeTranscriptTurns(cfgDir, nativeID)
			return nativeID, claudeTurnHead(turns, heads, len(heads)-1)
		}
		return nativeID, claudeResumeAt(cfgDir, nativeID, kept, len(hist.Turns))
	}
	pending := hist.PendingNativeFork
	if pending == nil {
		return "", ""
	}
	if whole {
		return pending.ParentThreadID, pending.ResumeAt
	}
	return pending.ParentThreadID, claudeResumeAt(cfgDir, pending.ParentThreadID, kept, pending.ParentTurns)
}

var _ agentsvc.SessionHistoryCutter = (*Driver)(nil)

// CutHistory shortens a chat to its first keep turns. Claude continues its own thread from the last
// kept message, so the removed ones stay in the saved conversation and undo only needs the old record.
func (d *Driver) CutHistory(sess agentproto.Session, hist agentsvc.PersistedSessionHistory, keep int) (agentsvc.PersistedSessionHistory, bool) {
	nativeID := sess.NativeThreadIDForEngine(agentproto.EngineClaude)
	resumeAt := ""
	if keep > 0 {
		_, resumeAt = d.claudeBranchPoint(sess, hist, keep)
	}
	cut := hist
	cut.Turns = slices.Clone(hist.Turns[:min(keep, len(hist.Turns))])
	cut.ResumeSessionAt, cut.TurnDiff, cut.PendingNativeFork = "", "", nil
	if keep == 0 {
		cut.TokenUsage = nil
	}
	switch {
	case resumeAt == "":
		cut.ThreadID = ""
		return cut, false
	case nativeID != "":
		cut.ResumeSessionAt = resumeAt
		return cut, true
	default: // a branch that no message has made yet
		pending := *hist.PendingNativeFork
		pending.ResumeAt = resumeAt
		cut.PendingNativeFork = &pending
		cut.ThreadID = ""
		return cut, false
	}
}

// applyPendingClaudeFork turns the recorded branch into the launch config of the turn that makes it.
// When the parent transcript is gone Claude rejects the branch and startProcess falls back to a fresh
// conversation that carries the local history as an inline summary.
func (d *Driver) applyPendingClaudeFork(cfg *agentsvc.ProviderSessionConfig, hist agentsvc.PersistedSessionHistory) {
	if pending := hist.PendingNativeFork; cfg != nil && pending != nil && pending.ResumeAt != "" {
		cfg.ForkFromNativeThreadID = pending.ParentThreadID
		cfg.ResumeAtTurnID = pending.ResumeAt
	}
}

// repairDanglingClaudeFork converts a forked session whose native thread ID Claude never persisted
// (forked eagerly by an older Kong build, then closed before its first message) back into a
// deferred fork anchored at the turns it inherited from its parent. It only applies when every
// local turn is an inherited one, which is the signature of a fork that never produced a turn of
// its own; anything else is left to the generic missing-transcript fallback.
func (d *Driver) repairDanglingClaudeFork(sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig, hist agentsvc.PersistedSessionHistory) {
	danglingID := strings.TrimSpace(cfg.ResumeNativeThreadID)
	if danglingID == "" || strings.TrimSpace(sess.Lineage.ForkedFromID) == "" || len(hist.Turns) == 0 {
		return
	}
	if locateClaudeTranscriptFile(d.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID), danglingID) != "" {
		return
	}
	parent, _, ok := d.svc.FindSessionByIDAny(sess.Lineage.ForkedFromID)
	if !ok {
		return
	}
	parentNativeID := parent.ActiveNativeThreadID()
	if parentNativeID == "" || parentNativeID == danglingID {
		return
	}
	parentHist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, parent.ID)
	keep := inheritedClaudeForkTurnCount(hist.Turns, parentHist.Turns)
	if keep != len(hist.Turns) {
		return
	}
	parentNativeID, resumeAt := d.claudeBranchPoint(parent, parentHist, keep)
	if resumeAt == "" {
		return
	}
	hist.PendingNativeFork = &agentsvc.PendingNativeFork{ParentThreadID: parentNativeID, ResumeAt: resumeAt, ParentTurns: len(parentHist.Turns)}
	hist.ThreadID = ""
	hist.ResumeSessionAt = ""
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
	if _, _, err := d.svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.DropProviderThreadByNativeID(danglingID)
	}); err != nil {
		return
	}
	cfg.ResumeNativeThreadID = ""
	cfg.ResumeAtTurnID = ""
	d.applyPendingClaudeFork(cfg, hist)
}

// inheritedClaudeForkTurnCount returns how many leading turns of a forked session's local history
// were copied from its parent, matching by turn ID.
func inheritedClaudeForkTurnCount(forkTurns, parentTurns []agentproto.HydrateTurn) int {
	parentTurnIDs := make(map[string]struct{}, len(parentTurns))
	for _, t := range parentTurns {
		if id := strings.TrimSpace(t.TurnID); id != "" {
			parentTurnIDs[id] = struct{}{}
		}
	}
	keep := 0
	for _, t := range forkTurns {
		if _, inherited := parentTurnIDs[strings.TrimSpace(t.TurnID)]; !inherited {
			break
		}
		keep++
	}
	return keep
}

// buildClaudeFallbackPrefix renders the portable summary of a session's local history that is
// prepended to the next user message when its native conversation cannot be restored.
func (d *Driver) buildClaudeFallbackPrefix(sessionID string) string {
	if d == nil || d.svc == nil {
		return ""
	}
	if sess, _, ok := d.svc.FindSessionByID(sessionID); ok && sess.IsSideChat() && sess.SideChat != nil && sess.SideChat.ForkedFromParent {
		framing, full := d.svc.BuildSideChatContext(context.Background(), sess)
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			sc := st.EnsureSideChatState()
			sc.ForkedFromParent = false
			sc.ContextFraming = framing
			sc.ContextDigest = full
			sc.ContextDelivered = false
			return true
		})
		return strings.TrimSpace(full)
	}
	turns := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID).Turns
	if len(turns) == 0 {
		return ""
	}
	return agentsvc.BuildPortableHistoryHandoff("full_thread_summary", sessionID, turns, agentsvc.HandoffBudgetInput{
		TokenCap:           agentsvc.ResolveHandoffTokenCap(),
		ModelContextWindow: d.svc.ResolveSessionModelContextWindow(sessionID),
	})
}

// completeClaudeFallback records that a session which could not resume or fork natively continues
// as the fresh conversation nativeThreadID. Nothing was inherited natively, so a pending deferred
// fork is dropped.
func (d *Driver) completeClaudeFallback(sessionID, nativeThreadID string) {
	if d == nil || d.svc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID)
	if hist.PendingNativeFork == nil {
		return
	}
	hist.PendingNativeFork = nil
	if strings.TrimSpace(nativeThreadID) != "" {
		hist.ThreadID = strings.TrimSpace(nativeThreadID)
	}
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID, hist)
}

func (d *Driver) forkClaudeSession(_ context.Context, sess agentproto.Session, _ agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = agentsvc.ForkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []agentproto.HydrateTurn
	srcHist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID)
	allTurns := srcHist.Turns
	keepCount := len(allTurns)
	lastTurn := strings.TrimSpace(opts.LastTurnID)
	if !opts.ExcludeTurns {
		if lastTurn != "" {
			for i, t := range allTurns {
				if t.TurnID == lastTurn {
					keepCount = i + 1
					break
				}
			}
		}
		forkedTurns = make([]agentproto.HydrateTurn, keepCount)
		for i := 0; i < keepCount; i++ {
			forkedTurns[i] = agentsvc.CloneTurnForBudget(allTurns[i])
		}
	} else {
		keepCount = 0
	}

	// Claude Code only writes a forked session's transcript once that session receives a user
	// message. Forking eagerly here would hand back a session ID that `--resume` cannot find until
	// a message is sent on it, so the native fork is deferred to the forked session's first turn
	// and recorded as PendingNativeFork instead.
	var pendingFork *agentsvc.PendingNativeFork
	var fallbackHandoff *agentproto.PendingHandoffState
	if keepCount > 0 {
		if threadID, resumeAt := d.claudeBranchPoint(sess, srcHist, keepCount); resumeAt != "" {
			parentTurns := len(allTurns)
			if srcHist.PendingNativeFork != nil && srcHist.PendingNativeFork.ParentThreadID == threadID {
				parentTurns = srcHist.PendingNativeFork.ParentTurns
			}
			pendingFork = &agentsvc.PendingNativeFork{ParentThreadID: threadID, ResumeAt: resumeAt, ParentTurns: parentTurns}
		}
	}
	if pendingFork == nil && len(forkedTurns) > 0 {
		// No native context can be inherited (no native thread, or no proven point in its transcript):
		// preserve portable conversation context via PendingHandoffState (`full_thread_summary`)
		// instead of silently starting empty.
		fallbackHandoff = &agentproto.PendingHandoffState{
			FromEngine:  agentproto.EngineClaude,
			ToEngine:    agentproto.EngineClaude,
			Strategy:    "full_thread_summary",
			CreatedAtMs: time.Now().UnixMilli(),
		}
	}

	forked, snap, err := d.svc.CreateForkedSession(sess, "", title, opts.Model, opts.ReasoningEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if fallbackHandoff != nil {
		if u, uSnap, uErr := d.svc.UpdateSessionWithIndex(forked.ID, func(st *agentproto.Session) {
			st.PendingHandoff = fallbackHandoff
		}); uErr == nil {
			forked = u
			snap = uSnap
		}
	}
	if len(forkedTurns) > 0 {
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, forked.ID, agentsvc.PersistedSessionHistory{
			SessionID:         forked.ID,
			PendingNativeFork: pendingFork,
			Turns:             forkedTurns,
		})
	}
	d.svc.NotifyIndexChanged(snap)
	return forked, d.svc.WithPendingCounts(snap), nil
}
