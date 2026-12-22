//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"slices"
	"strings"
	"time"
)

const sideChatContextMaxChars = 8000

func sideChatDigestHeader() string {
	return "Main thread activity since this side chat's starting point:"
}

func sideChatFooter(parentSessionID string) string {
	return fmt.Sprintf("The parent session is %s. Use the main thread's history above as context, or call session_read({session_id:%q,view:\"activity\"}) to inspect the main thread's live state or omitted items.", parentSessionID, parentSessionID)
}

// CreateSideChat opens a hidden side chat beside opts.ParentSessionID.
func (s *Service) CreateSideChat(opts agentproto.CreateSideChatOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if err := s.checkSessionCreationPolicy(strings.TrimSpace(opts.ParentSessionID)); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	parentID := strings.TrimSpace(opts.ParentSessionID)
	reject := func(stage string, parent agentproto.Session, err error) (agentproto.Session, agentproto.IndexSnapshot, error) {
		s.diagOperationFailure("sidechat.create_failed", stage, agentproto.Session{
			Lineage: agentproto.SessionLineage{ParentSessionID: parent.ID},
		}, err)
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if parentID == "" {
		return reject("missing_parent_id", agentproto.Session{}, errors.New("parent_session_id is required"))
	}
	parent, proj, ok := s.store.FindSession(parentID)
	if !ok {
		return reject("find_parent", agentproto.Session{}, ErrSessionNotFound)
	}
	if parent.IsHiddenChild() {
		return reject("nested_sidechat", parent, errors.New("a side chat or subagent cannot start another side chat"))
	}
	if parent.ArchivedAt != nil {
		return reject("archived_parent", parent, errors.New("the parent session is archived"))
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return reject("project_stat", parent, fmt.Errorf("project directory unavailable: %w", err))
	}
	sess, snap, err := s.store.CreateSideChatSession(parent, opts.Title, sideChatSelection(parent, opts), opts.RuntimeMode)
	if err != nil {
		return reject("persist_session", parent, err)
	}
	if s.diag != nil {
		s.diagEvent("agent", "sidechat.created", map[string]any{
			"session_id": sess.ID, "parent_session_id": parent.ID,
		})
	}
	s.notifyIndexChanged(snap)
	return sess, s.withPendingCounts(snap), nil
}

// sideChatSelection is the parent's selection with the side chat's own choices.
func sideChatSelection(parent agentproto.Session, opts agentproto.CreateSideChatOptions) agentproto.ExecutionProfile {
	sel := parent.EffectiveUserSelection()
	selectProfileEngine(&sel, opts.Engine)
	sel.ProviderInstanceID = firstNonEmptyString(opts.ProviderInstanceID, sel.ProviderInstanceID)
	sel.Model = firstNonEmptyString(opts.Model, sel.Model)
	sel.Effort = firstNonEmptyString(opts.ReasoningEffort, sel.Effort)
	if strings.TrimSpace(opts.Engine) != "" {
		sel.ServiceTier = opts.ServiceTier
		sel.ContextWindow = opts.ContextWindow
		sel.AlwaysThinking = cloneOptionalBool(opts.AlwaysThinking)
		sel.Ultracode = opts.Ultracode
	}
	return agentproto.NormalizeExecutionProfile(sel)
}

// SideChatIDs returns the sessions that will be removed with their parent.
func (s *Service) SideChatIDs(parentID string) []string {
	return s.store.SideChatIDs(parentID)
}

// ChildSessionIDs returns direct hidden children (side chats, subagents) owned by parentID.
func (s *Service) ChildSessionIDs(parentID string) []string {
	return s.store.ChildSessionIDs(parentID)
}

// DescendantSessionIDs returns all nested hidden descendants beneath parentID, children before parents.
func (s *Service) DescendantSessionIDs(parentID string) []string {
	return s.store.DescendantSessionIDs(parentID)
}

// PromoteSideChat detaches a side chat into a standalone top-level session in place,
// preserving the same session ID and history while recording ForkedFromID for lineage.
func (s *Service) PromoteSideChat(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if !sess.IsSideChat() {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session is not a side chat")
	}
	var seededFraming, seededDigest string
	if sess.ActiveNativeThreadID() == "" &&
		(sess.SideChat == nil || (!sess.SideChat.ContextDelivered && strings.TrimSpace(sess.SideChat.ContextDigest) == "")) {
		seededFraming, seededDigest = s.buildSideChatContext(ctx, sess)
	}
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *agentproto.Session) {
		parentID := strings.TrimSpace(st.Lineage.ParentSessionID)
		st.Lineage.Kind = agentproto.LineageKindRoot
		st.Lineage.ParentSessionID = ""
		if parentID != "" && strings.TrimSpace(st.Lineage.ForkedFromID) == "" {
			st.Lineage.ForkedFromID = parentID
		}
		if st.SideChat != nil {
			st.SideChat.ForkPending = false
		}
		if seededDigest != "" {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = seededFraming
			sc.ContextDigest = seededDigest
			sc.ForkPending = false
		}
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if s.diag != nil {
		s.diagEvent("agent", "sidechat.promoted", map[string]any{
			"session_id": updated.ID, "forked_from_id": updated.Lineage.ForkedFromID,
		})
	}
	s.notifyIndexChanged(snap)
	return updated, s.withPendingCounts(snap), nil
}

// CloseSideChat deletes an unused side chat. Side chats with messages stay available under their parent.
func (s *Service) CloseSideChat(ctx context.Context, sessionID string) (agentproto.IndexSnapshot, bool, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.IndexSnapshot{}, false, ErrSessionNotFound
	}
	var ownTurnCount int
	if sess.SideChat != nil {
		ownTurnCount = len(sess.SideChat.OwnTurnIDs)
	}
	if !sess.IsSideChat() || sess.MessageCount > 0 || ownTurnCount > 0 || sess.Status == "running" || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
		return agentproto.IndexSnapshot{}, false, nil
	}
	snap, err := s.DeleteSession(ctx, sessionID)
	if err != nil {
		return agentproto.IndexSnapshot{}, false, err
	}
	return snap, true, nil
}

// MergeBackSideChat queues the side chat's visible delta for the parent's next turn.
func (s *Service) MergeBackSideChat(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	side, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if !side.IsSideChat() || strings.TrimSpace(side.Lineage.ParentSessionID) == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session is not a side chat")
	}
	parent, _, ok := s.store.FindSession(side.Lineage.ParentSessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if err := mergeBackTargetError(parent, side.ID); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if side.Status == "running" || s.hasBackgroundWorkForSession(side.ID, time.Now()) || side.ActiveNativeThreadID() == "" || s.hasQueuedTurns(side.ID) {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errSideChatNeedsCompletedTurn
	}
	hyd, err := s.HydrateSession(ctx, side.ID)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	turns := hyd.Turns
	lastCompleted := latestSideChatCompletedTurn(turns)
	if lastCompleted < 0 || hyd.ActiveTurnID != "" || hyd.Session.HasActiveWork() || len(hyd.QueuedTurns) > 0 || len(hyd.PendingSystemEvents) > 0 {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errSideChatNeedsCompletedTurn
	}
	digest := buildMergeBackDigest(turns[:lastCompleted+1])
	if strings.TrimSpace(digest) == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("the side chat has no visible messages to bring back")
	}
	now := time.Now().UnixMilli()
	var blocked error
	updated, snap, _, err := s.store.UpdateSessionAny(parent.ID, true, func(st *agentproto.Session) bool {
		blocked = mergeBackTargetError(*st, side.ID)
		if blocked != nil {
			return false
		}
		sc := st.EnsureSideChatState()
		sc.MergeBackPending = true
		sc.MergeBackDigest = digest
		sc.MergeBackSourceSessionID = side.ID
		sc.MergedBackAt = &now
		return true
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if blocked != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, blocked
	}
	_, sideSnap, err := s.store.UpdateSession(side.ID, func(st *agentproto.Session) {
		st.EnsureSideChatState().MergedBackAt = &now
	})
	if err == nil {
		snap = sideSnap
	}
	s.notifyIndexChanged(snap)
	return updated, s.withPendingCounts(snap), nil
}

// CancelMergeBackSideChat clears a pending merge-back that side chat sessionID
// queued on its parent. It is idempotent once the parent consumes the context.
func (s *Service) CancelMergeBackSideChat(ctx context.Context, sessionID string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	side, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	parentID := strings.TrimSpace(side.Lineage.ParentSessionID)
	if !side.IsSideChat() || parentID == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, errors.New("session is not a side chat")
	}
	parent, _, ok := s.store.FindSession(parentID)
	if !ok {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrSessionNotFound
	}
	if parent.SideChat == nil || !parent.SideChat.MergeBackPending || parent.SideChat.MergeBackSourceSessionID != side.ID {
		return parent, s.withPendingCounts(s.store.Snapshot()), nil
	}
	updated, snap, err := s.store.UpdateSession(parentID, func(st *agentproto.Session) {
		if st.SideChat == nil || !st.SideChat.MergeBackPending || st.SideChat.MergeBackSourceSessionID != side.ID {
			return
		}
		st.SideChat.MergeBackPending = false
		st.SideChat.MergeBackDigest = ""
		st.SideChat.MergeBackSourceSessionID = ""
		st.SideChat.MergedBackAt = nil
	})
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if _, _, err := s.store.UpdateSession(side.ID, func(st *agentproto.Session) {
		if st.SideChat != nil {
			st.SideChat.MergedBackAt = nil
		}
	}); err != nil {
		s.diagOperationFailure("sidechat.merge_back_cancel", "clear_side_marker", side, err)
	}
	if s.diag != nil {
		s.diagEvent("agent", "sidechat.merge_back_canceled", map[string]any{
			"session_id": side.ID, "parent_session_id": parentID,
		})
	}
	s.notifyIndexChanged(snap)
	return updated, s.withPendingCounts(snap), nil
}

var errSideChatNeedsCompletedTurn = errors.New("Available after a finished reply.")

func mergeBackTargetError(parent agentproto.Session, sourceID string) error {
	if parent.ArchivedAt != nil {
		return ErrSessionNotFound
	}
	if parent.SideChat != nil && parent.SideChat.MergeBackPending && parent.SideChat.MergeBackSourceSessionID != sourceID {
		return errors.New("the main thread already has side chat context waiting; send a message there first")
	}
	return nil
}

func latestSideChatCompletedTurn(turns []agentproto.HydrateTurn) int {
	for index := len(turns) - 1; index >= 0; index-- {
		if turns[index].Status == "completed" {
			return index
		}
	}
	return -1
}

func (s *Service) buildSideChatContext(ctx context.Context, sess agentproto.Session) (framing, full string) {
	framing = agentproto.SideChatFraming
	parentID := strings.TrimSpace(sess.Lineage.ParentSessionID)
	if parentID == "" {
		return framing, framing
	}
	digest := ""
	if _, _, ok := s.store.FindSession(parentID); ok {
		if hyd, err := s.HydrateSession(ctx, parentID); err == nil {
			digest = buildSideChatDigest(hyd.Turns)
		} else {
			s.diagOperationFailure("sidechat.context_unavailable", "hydrate_parent", sess, err)
		}
	} else {
		s.diagOperationFailure("sidechat.context_unavailable", "find_parent", sess, ErrSessionNotFound)
	}
	return framing, makeSideChatContext(framing, digest, parentID)
}

func makeSideChatContext(framing, digest, parentSessionID string) string {
	if strings.TrimSpace(framing) == "" {
		framing = agentproto.SideChatFraming
	}
	header := sideChatDigestHeader()
	truncated := "- Earlier items truncated."
	footer := sideChatFooter(parentSessionID)
	lines := splitSideChatDigest(digest)
	kept := []string{}
	omitted := false
	remaining := sideChatContextMaxChars - len(strings.Join([]string{framing, "", header, truncated, "", footer}, "\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if line == "" {
			continue
		}
		if len(line)+1 > remaining {
			omitted = true
			break
		}
		kept = append([]string{line}, kept...)
		remaining -= len(line) + 1
	}
	parts := []string{framing}
	if len(kept) > 0 {
		parts = append(parts, "", header)
		if omitted {
			parts = append(parts, truncated)
		}
		parts = append(parts, kept...)
	}
	parts = append(parts, "", footer)
	return strings.Join(parts, "\n")
}

func splitSideChatDigest(digest string) []string {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return nil
	}
	return strings.Split(digest, "\n")
}

func buildSideChatDigest(turns []agentproto.HydrateTurn) string {
	return strings.Join(sideChatDigestLines(turns), "\n")
}

func sideChatDigestLines(turns []agentproto.HydrateTurn) []string {
	var lines []string
	for _, turn := range turns {
		for _, item := range turn.Items {
			if line := summarizeSideChatItem(item); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

func buildMergeBackDigest(turns []agentproto.HydrateTurn) string {
	lines := sideChatDigestLines(turns)
	kept := []string{}
	omitted := false
	remaining := sideChatContextMaxChars
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if len(line)+1 > remaining {
			omitted = true
			break
		}
		kept = append([]string{line}, kept...)
		remaining -= len(line) + 1
	}
	if omitted {
		kept = append([]string{"- Earlier items truncated."}, kept...)
	}
	return strings.Join(kept, "\n")
}

func summarizeSideChatItem(item agentproto.TurnItem) string {
	switch item.Kind {
	case "user":
		if compacted := compactSideChatText(agentproto.StripHandoffContext(item.Text)); compacted != "" {
			return "- User: " + compacted
		}
	case "assistant":
		if compacted := compactSideChatText(item.Text); compacted != "" {
			return "- Assistant: " + compacted
		}
	case "command":
		if compacted := compactSideChatText(item.Command); compacted != "" {
			return "- Command: " + compacted
		}
	case "file_change":
		paths := make([]string, 0, len(item.Changes))
		for _, change := range item.Changes {
			if path := strings.TrimSpace(change.Path); path != "" {
				paths = append(paths, path)
			}
		}
		if len(paths) == 0 {
			return ""
		}
		return "- File change: " + compactSideChatText(strings.Join(paths, ", "))
	}
	return ""
}

func compactSideChatText(text string) string {
	compacted := strings.Join(strings.Fields(text), " ")
	runes := []rune(compacted)
	if len(runes) <= 240 {
		return compacted
	}
	return string(runes[:237]) + "..."
}

func stripConversationContextFromTurns(turns []agentproto.HydrateTurn, sess agentproto.Session) {
	for turnIndex := range turns {
		kept := turns[turnIndex].Items[:0]
		for itemIndex := range turns[turnIndex].Items {
			item := turns[turnIndex].Items[itemIndex]
			if item.Kind == "user" {
				raw := strings.TrimSpace(item.Text)
				item.Text = agentproto.StripConversationContext(item.Text, sess)
				if strings.HasPrefix(raw, schedulerContextOpenTag) &&
					strings.TrimSpace(item.Text) == "" &&
					len(item.Media) == 0 &&
					len(item.Attachments) == 0 &&
					len(item.Skills) == 0 &&
					len(item.Mentions) == 0 {
					continue
				}
			}
			kept = append(kept, item)
		}
		turns[turnIndex].Items = kept
	}
}

func filterSideChatTurns(turns []agentproto.HydrateTurn, sess agentproto.Session) []agentproto.HydrateTurn {
	return slices.DeleteFunc(turns, func(turn agentproto.HydrateTurn) bool {
		return !sideChatOwnsTurn(sess, turn.TurnID)
	})
}

func sideChatOwnsTurn(sess agentproto.Session, turnID string) bool {
	var ownTurnIDs []string
	if sess.SideChat != nil {
		ownTurnIDs = sess.SideChat.OwnTurnIDs
	}
	if slices.Contains(ownTurnIDs, turnID) {
		return true
	}
	if sess.MessageCount <= len(ownTurnIDs) {
		return false
	}
	forkTime := agentUUIDv7Time(sess.ActiveNativeThreadID())
	return forkTime > 0 && agentUUIDv7Time(turnID) > forkTime
}

func agentUUIDv7Time(id string) uint64 {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return 0
	}
	bytes, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err != nil || len(bytes) != 16 || bytes[6]>>4 != 7 || bytes[8]>>6 != 2 {
		return 0
	}
	return binary.BigEndian.Uint64(bytes) >> 16
}
