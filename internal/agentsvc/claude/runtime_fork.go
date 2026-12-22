//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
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
	d.applyPendingClaudeFork(sess, cfg, hist)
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
	srcNativeID := parent.ActiveNativeThreadID()
	var (
		turns []agentproto.HydrateTurn
		heads []string
		keep  int
	)
	if srcNativeID != "" {
		turns, heads = d.claudeTranscriptTurnsAndHeads(parent.UserSelection.ProviderInstanceID, srcNativeID)
		keep = len(heads)
	} else {
		parentHist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, parent.ID)
		if pnf := parentHist.PendingNativeFork; pnf != nil && strings.TrimSpace(pnf.ParentThreadID) != "" && pnf.InheritedTurns > 0 {
			srcNativeID = strings.TrimSpace(pnf.ParentThreadID)
			turns, heads = d.claudeTranscriptTurnsAndHeads(parent.UserSelection.ProviderInstanceID, srcNativeID)
			keep = min(pnf.InheritedTurns, len(heads))
		}
	}
	anchor := resolveClaudeResumeAtFromTurnsAndHeads(turns, heads, keep)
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

func (d *Driver) claudeTranscriptTurnsAndHeads(providerInstanceID, nativeThreadID string) ([]agentproto.HydrateTurn, []string) {
	if strings.TrimSpace(nativeThreadID) == "" {
		return nil, nil
	}
	return ReadClaudeTranscriptTurns(d.ResolveClaudeConfigDirForInstance(providerInstanceID), nativeThreadID)
}

// claudeTranscriptHeads returns the last chain-entry UUID of every turn in a native Claude
// transcript, or nil when the transcript cannot be read.
func (d *Driver) claudeTranscriptHeads(providerInstanceID, nativeThreadID string) []string {
	_, heads := d.claudeTranscriptTurnsAndHeads(providerInstanceID, nativeThreadID)
	return heads
}

// applyPendingClaudeFork turns the deferred fork recorded at fork time into the launch config of
// the forked session's first turn. The chain anchor is resolved from the parent transcript for the
// inherited turns still present in the local history, so rewinds before the first turn stay
// aligned with what the native fork inherits.
func (d *Driver) applyPendingClaudeFork(sess agentproto.Session, cfg *agentsvc.ProviderSessionConfig, hist agentsvc.PersistedSessionHistory) {
	pending := hist.PendingNativeFork
	if cfg == nil || pending == nil {
		return
	}
	keep := pending.InheritedTurns
	if keep > len(hist.Turns) {
		keep = len(hist.Turns)
	}
	turns, heads := d.claudeTranscriptTurnsAndHeads(sess.UserSelection.ProviderInstanceID, pending.ParentThreadID)
	anchor := resolveClaudeResumeAtFromTurnsAndHeads(turns, heads, keep)
	if keep <= 0 {
		// Every inherited turn was rewound away: the session starts fresh.
		hist.PendingNativeFork = nil
		hist.ForkHeadUUID = ""
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
		return
	}
	if anchor != "" && hist.ForkHeadUUID != anchor {
		hist.ForkHeadUUID = anchor
		d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
	}
	// When the parent transcript is gone Claude rejects the fork and startProcess falls back to a
	// fresh conversation that carries the local history as an inline summary.
	cfg.ForkFromNativeThreadID = pending.ParentThreadID
	cfg.ResumeAtTurnID = anchor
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
	if keep != len(hist.Turns) || len(d.claudeTranscriptHeads(parent.UserSelection.ProviderInstanceID, parentNativeID)) == 0 {
		return
	}
	hist.PendingNativeFork = &agentsvc.PendingNativeFork{ParentThreadID: parentNativeID, InheritedTurns: keep}
	hist.ThreadID = ""
	hist.ForkHeadUUID = ""
	hist.ResumeSessionAt = ""
	d.svc.SaveLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID, hist)
	if _, _, err := d.svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.DropProviderThreadByNativeID(danglingID)
	}); err != nil {
		return
	}
	cfg.ResumeNativeThreadID = ""
	cfg.ResumeAtTurnID = ""
	d.applyPendingClaudeFork(sess, cfg, hist)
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
// fork and its rewind anchor are dropped.
func (d *Driver) completeClaudeFallback(sessionID, nativeThreadID string) {
	if d == nil || d.svc == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	hist := d.svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sessionID)
	if hist.PendingNativeFork == nil && strings.TrimSpace(hist.ForkHeadUUID) == "" {
		return
	}
	hist.PendingNativeFork = nil
	hist.ForkHeadUUID = ""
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
	srcNativeID := sess.ActiveNativeThreadID()
	if keepCount > 0 {
		switch {
		case srcNativeID != "" && len(d.claudeTranscriptHeads(sess.UserSelection.ProviderInstanceID, srcNativeID)) > 0:
			pendingFork = &agentsvc.PendingNativeFork{ParentThreadID: srcNativeID, InheritedTurns: keepCount}
		case srcHist.PendingNativeFork != nil:
			// The source itself is still an unmaterialized (or transcript-less) fork: branch from
			// the same grandparent for the inherited prefix this fork keeps.
			pendingFork = &agentsvc.PendingNativeFork{
				ParentThreadID: srcHist.PendingNativeFork.ParentThreadID,
				InheritedTurns: min(keepCount, srcHist.PendingNativeFork.InheritedTurns),
			}
		}
	}
	if pendingFork == nil && len(forkedTurns) > 0 {
		// No native context can be inherited (no native thread, or its transcript is gone):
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
