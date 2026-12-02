//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
	"unicode/utf8"
)

type sessionWakeTarget struct {
	parentSessionID string
	childTitle      string
}

func (s *Service) registerSessionWakeOnDone(childSessionID, parentSessionID, childTitle string) {
	cid := strings.TrimSpace(childSessionID)
	pid := strings.TrimSpace(parentSessionID)
	if cid == "" || pid == "" || cid == pid {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	if ps.wakeByChild == nil {
		ps.wakeByChild = make(map[string]sessionWakeTarget)
	}
	ps.wakeByChild[cid] = sessionWakeTarget{
		parentSessionID: pid,
		childTitle:      strings.TrimSpace(childTitle),
	}
	ps.mu.Unlock()
	if s.store != nil {
		_, _, _, _ = s.store.UpdateSessionAny(cid, false, func(st *agentproto.Session) bool {
			if st.Lineage.WakeParentSessionID == pid {
				return false
			}
			st.Lineage.WakeParentSessionID = pid
			return true
		})
	}
}

func (s *Service) clearSessionWakeWatcher(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	delete(ps.wakeByChild, sid)
	for childID, target := range ps.wakeByChild {
		if target.parentSessionID == sid {
			delete(ps.wakeByChild, childID)
		}
	}
	ps.mu.Unlock()
	if s.store != nil {
		_, _, _, _ = s.store.UpdateSessionAny(sid, false, func(st *agentproto.Session) bool {
			if st.Lineage.WakeParentSessionID == "" {
				return false
			}
			st.Lineage.WakeParentSessionID = ""
			return true
		})
		snap := s.store.Snapshot()
		for _, sess := range snap.Sessions {
			if strings.TrimSpace(sess.Lineage.WakeParentSessionID) == sid {
				_, _, _, _ = s.store.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
					if st.Lineage.WakeParentSessionID != sid {
						return false
					}
					st.Lineage.WakeParentSessionID = ""
					return true
				})
			}
		}
	}
}

// triggerSessionWakeOnDone pops any one-shot wake_when_done watcher registered for childSessionID
// and enqueues a concise completion notification turn onto the parent session.
func (s *Service) triggerSessionWakeOnDone(childSessionID, status, summaryText string) {
	cid := strings.TrimSpace(childSessionID)
	if cid == "" || s.closed.Load() {
		return
	}
	ps := s.proposalStore()
	ps.mu.Lock()
	target, ok := ps.wakeByChild[cid]
	if ok {
		delete(ps.wakeByChild, cid)
	}
	ps.mu.Unlock()
	persistedParentID := ""
	if s.store != nil {
		_, _, _, _ = s.store.UpdateSessionAny(cid, false, func(st *agentproto.Session) bool {
			p := strings.TrimSpace(st.Lineage.WakeParentSessionID)
			if p == "" {
				return false
			}
			persistedParentID = p
			st.Lineage.WakeParentSessionID = ""
			return true
		})
	}
	if !ok {
		if persistedParentID == "" || persistedParentID == cid {
			return
		}
		target = sessionWakeTarget{parentSessionID: persistedParentID}
	}
	if target.parentSessionID == "" {
		return
	}
	parent, _, exists := s.store.FindSession(target.parentSessionID)
	if !exists || parent.ArchivedAt != nil || parent.Status == "archived" {
		return
	}

	title := target.childTitle
	if title == "" {
		if child, _, found := s.store.FindSessionAny(cid); found {
			title = strings.TrimSpace(child.Title)
		}
	}
	normStatus := strings.TrimSpace(status)
	if normStatus == "" {
		normStatus = "completed"
	}
	snippet := truncateRunes(strings.TrimSpace(summaryText), 800)
	var b strings.Builder
	if snippet != "" {
		b.WriteString(snippet)
		b.WriteString("\n\n")
	}
	fmt.Fprintf(&b, "Use session_read(session_id=%q) if you need the full transcript.", cid)
	wakePrompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionWake,
		Status:          normStatus,
		Title:           firstNonEmptyString(title, cid),
		SourceSessionID: cid,
		Detail:          normStatus,
		Body:            b.String(),
	})

	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		if ctx.Err() != nil {
			return
		}
		_, _ = s.EnqueueTurn(ctx, agentproto.StartTurnOptions{
			SessionID: target.parentSessionID,
			Prompt:    wakePrompt,
		})
	}()
}

func truncateRunes(text string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxRunes]) + "..."
}

// ClearSessionContext resets a session's active provider thread and transient runtime state so
// the next turn starts with a fresh provider context while preserving persisted history and metadata.
func (s *Service) ClearSessionContext(ctx context.Context, sessionID string) (agentproto.Session, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return agentproto.Session{}, ErrSessionNotFound
	}
	sess, _, ok := s.store.FindSession(sid)
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	if s.hasActiveOrStartingTurn(sid) || s.hasBackgroundWorkForSession(sid, time.Now()) {
		return sess, errors.New("cannot clear context while the session has an active turn or running background work")
	}
	s.closeLiveProviderSession(sid)
	updated, snap, err := s.store.UpdateSession(sid, func(st *agentproto.Session) {
		st.ActiveThreadRef = ""
		st.ProviderThreads = []agentproto.ProviderThreadBinding{}
	})
	if err != nil {
		return agentproto.Session{}, err
	}
	s.ClearSessionRuntimeMeta(sid)
	s.ClearSessionTurnDiff(sid)
	s.notifyIndexChanged(s.withPendingCounts(snap))
	return updated, nil
}

// ExportSessionTranscript builds a complete Markdown or JSON transcript for targetID from persisted turns.
func (s *Service) ExportSessionTranscript(ctx context.Context, targetID, format string) (json.RawMessage, error) {
	target, proj, ok := s.store.FindSessionAny(targetID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	fmtMode := strings.ToLower(strings.TrimSpace(format))
	if fmtMode == "" {
		fmtMode = "markdown"
	}
	if fmtMode != "markdown" && fmtMode != "json" {
		return nil, fmt.Errorf("unsupported export format %q (expected markdown or json)", fmtMode)
	}
	turns, err := s.loadTurnsForThreadRead(ctx, target)
	if err != nil {
		return nil, err
	}
	messages := HistoricalMessagesFromTurns(target.ID, turns)
	usage := s.TokenUsageForSession(target.ID)

	if fmtMode == "json" {
		return json.Marshal(map[string]any{
			"session_id":    target.ID,
			"project_id":    target.ProjectID,
			"project_root":  proj.RootPath,
			"title":         target.Title,
			"status":        target.Status,
			"engine":        target.EffectiveEngine(),
			"model":         target.UserSelection.Model,
			"runtime_mode":  agentproto.NormalizeRuntimeMode(target.RuntimeMode),
			"format":        "json",
			"turn_count":    len(turns),
			"message_count": len(messages),
			"token_usage":   usage,
			"messages":      messages,
		})
	}

	var b strings.Builder
	title := strings.TrimSpace(target.Title)
	if title == "" {
		title = target.ID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "- Session ID: `%s`\n", target.ID)
	if proj.RootPath != "" {
		fmt.Fprintf(&b, "- Project: `%s`\n", proj.RootPath)
	}
	fmt.Fprintf(&b, "- Engine: `%s`", target.EffectiveEngine())
	if target.UserSelection.Model != "" {
		fmt.Fprintf(&b, " | Model: `%s`", target.UserSelection.Model)
	}
	fmt.Fprintf(&b, " | Mode: `%s`\n", agentproto.NormalizeRuntimeMode(target.RuntimeMode))
	if usage != nil && usage.TotalTokens > 0 {
		fmt.Fprintf(&b, "- Tokens: %d total (%d input, %d output)\n", usage.TotalTokens, usage.InputTokens, usage.OutputTokens)
	}
	b.WriteString("\n---\n\n")
	for _, msg := range messages {
		roleLabel := "Assistant"
		if strings.EqualFold(msg.Role, "user") {
			roleLabel = "User"
		}
		fmt.Fprintf(&b, "## %s\n\n", roleLabel)
		if text := strings.TrimSpace(msg.Text); text != "" {
			b.WriteString(text)
			b.WriteString("\n\n")
		}
	}

	return json.Marshal(map[string]any{
		"session_id":    target.ID,
		"title":         target.Title,
		"format":        "markdown",
		"turn_count":    len(turns),
		"message_count": len(messages),
		"transcript":    b.String(),
	})
}

// sessionsLinkedFamily returns all session IDs connected to anchorID through parent or fork edges.
func sessionsLinkedFamily(sessions []agentproto.Session, anchorID string) map[string]bool {
	anchor := strings.TrimSpace(anchorID)
	if anchor == "" {
		return nil
	}
	adj := make(map[string][]string, len(sessions))
	addEdge := func(a, b string) {
		a = strings.TrimSpace(a)
		b = strings.TrimSpace(b)
		if a == "" || b == "" || a == b {
			return
		}
		adj[a] = append(adj[a], b)
		adj[b] = append(adj[b], a)
	}
	for _, sess := range sessions {
		addEdge(sess.ID, sess.Lineage.ParentSessionID)
		addEdge(sess.ID, sess.Lineage.ForkedFromID)
	}
	visited := map[string]bool{anchor: true}
	queue := []string{anchor}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range adj[cur] {
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return visited
}

func (s *Service) launchForkedSessionInWorktree(
	_ context.Context,
	forked agentproto.Session,
	branchName, sourceBranch, initialPrompt string,
	turnOpts agentproto.TurnOptions,
) (agentproto.Session, error) {
	proj, ok := s.store.FindProject(forked.ProjectID)
	if !ok {
		return forked, ErrProjectNotFound
	}
	snap := s.Index()
	if strings.TrimSpace(forked.WorktreePath) != "" || strings.TrimSpace(forked.WorktreeLeaseID) != "" {
		empty := ""
		var err error
		forked, snap, err = s.UpdateSessionWorkspace(forked.ID, agentproto.SessionWorkspacePatch{
			WorktreePath:    &empty,
			WorktreeLeaseID: &empty,
		})
		if err != nil {
			return forked, err
		}
	}
	launched, _, err := s.beginAsyncWorktreeSetup(forked, snap, proj, agentproto.WorkspaceStrategy{
		Type:    agentproto.WorkspaceStrategyWorktree,
		BaseRef: strings.TrimSpace(sourceBranch),
		Branch:  strings.TrimSpace(branchName),
	}, initialPrompt, turnOpts)
	return launched, err
}
