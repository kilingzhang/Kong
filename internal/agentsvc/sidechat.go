//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const sideChatContextMaxChars = 8000

func sideChatDigestHeader() string {
	return "Main thread activity since this side chat's starting point:"
}

func sideChatFooter(parentSessionID string) string {
	return fmt.Sprintf("The parent session is %s. Use the main thread's history above as context.", parentSessionID)
}

// CreateSideChat opens a hidden side chat beside opts.ParentSessionID. The
// Codex thread is created on the first message, so the parent may be running.
func (s *Service) CreateSideChat(opts CreateSideChatOptions) (Session, IndexSnapshot, error) {
	parentID := strings.TrimSpace(opts.ParentSessionID)
	reject := func(stage string, parent Session, err error) (Session, IndexSnapshot, error) {
		s.diagOperationFailure("sidechat.create_failed", stage, Session{ParentSessionID: parent.ID}, err)
		return Session{}, IndexSnapshot{}, err
	}
	if parentID == "" {
		return reject("missing_parent_id", Session{}, errors.New("parent_session_id is required"))
	}
	parent, proj, ok := s.store.FindSession(parentID)
	if !ok {
		return reject("find_parent", Session{}, ErrSessionNotFound)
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
	model := firstNonEmptyString(opts.Model, parent.Model)
	effort := firstNonEmptyString(opts.ReasoningEffort, parent.ReasoningEffort)
	sandbox := firstNonEmptyString(opts.SandboxMode, parent.SandboxMode)
	sess, snap, err := s.store.CreateSideChatSession(parent, opts.Title, model, effort, sandbox)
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

// SideChatIDs returns the sessions that will be removed with their parent.
func (s *Service) SideChatIDs(parentID string) []string {
	return s.store.SideChatIDs(parentID)
}

// ChildSessionIDs returns direct hidden children (side chats and subagents) owned by parentID.
func (s *Service) ChildSessionIDs(parentID string) []string {
	return s.store.ChildSessionIDs(parentID)
}

// DescendantSessionIDs returns all nested hidden descendants beneath parentID, children before parents.
func (s *Service) DescendantSessionIDs(parentID string) []string {
	return s.store.DescendantSessionIDs(parentID)
}

// PromoteSideChat turns a fleeting side chat into a kept branch in place.
func (s *Service) PromoteSideChat(sessionID string) (Session, IndexSnapshot, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if !sess.SideChat {
		return Session{}, IndexSnapshot{}, errors.New("session is not a side chat")
	}
	updated, snap, err := s.store.UpdateSession(sessionID, func(st *Session) {
		st.SideChatRetained = true
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return updated, s.withPendingCounts(snap), nil
}

// CloseSideChat deletes an unused, unretained side chat. Other side chats
// stay available under their parent.
func (s *Service) CloseSideChat(ctx context.Context, sessionID string) (IndexSnapshot, bool, error) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return IndexSnapshot{}, false, ErrSessionNotFound
	}
	if !sess.SideChat || sess.SideChatRetained || sess.MessageCount > 0 || len(sess.SideChatOwnTurnIDs) > 0 || sess.Status == "running" {
		return IndexSnapshot{}, false, nil
	}
	snap, err := s.DeleteSession(ctx, sessionID)
	if err != nil {
		return IndexSnapshot{}, false, err
	}
	return snap, true, nil
}

// MergeBackSideChat queues the side chat's visible delta for the parent's next
// turn. The current turn keeps the context it had when it started.
func (s *Service) MergeBackSideChat(ctx context.Context, sessionID string) (Session, IndexSnapshot, error) {
	side, _, ok := s.store.FindSession(sessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if !side.SideChat || strings.TrimSpace(side.ParentSessionID) == "" {
		return Session{}, IndexSnapshot{}, errors.New("session is not a side chat")
	}
	parent, _, ok := s.store.FindSession(side.ParentSessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if err := mergeBackTargetError(parent, side.ID); err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if side.Status == "running" || side.ThreadID == "" || s.hasQueuedTurns(side.ID) {
		return Session{}, IndexSnapshot{}, errSideChatNeedsCompletedTurn
	}
	hyd, err := s.HydrateSession(ctx, side.ID)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	turns := hyd.Turns
	lastCompleted := latestSideChatCompletedTurn(turns)
	if lastCompleted < 0 || hyd.ActiveTurnID != "" || hyd.Session.Status == "running" || len(hyd.QueuedTurns) > 0 {
		return Session{}, IndexSnapshot{}, errSideChatNeedsCompletedTurn
	}
	digest := buildMergeBackDigest(turns[:lastCompleted+1])
	if strings.TrimSpace(digest) == "" {
		return Session{}, IndexSnapshot{}, errors.New("the side chat has no visible messages to bring back")
	}
	now := time.Now().UnixMilli()
	// Recheck after loading history, so two side chats cannot both claim the pending slot.
	var blocked error
	updated, snap, _, err := s.store.UpdateSessionAny(parent.ID, true, func(st *Session) bool {
		blocked = mergeBackTargetError(*st, side.ID)
		if blocked != nil {
			return false
		}
		st.MergeBackPending = true
		st.MergeBackDigest = digest
		st.MergeBackSourceSessionID = side.ID
		st.MergedBackAt = &now
		return true
	})
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if blocked != nil {
		return Session{}, IndexSnapshot{}, blocked
	}
	_, sideSnap, err := s.store.UpdateSession(side.ID, func(st *Session) {
		st.MergedBackAt = &now
	})
	if err == nil {
		snap = sideSnap
	}
	s.notifyIndexChanged(snap)
	return updated, s.withPendingCounts(snap), nil
}

var errSideChatNeedsCompletedTurn = errors.New("Available after a finished reply.")

func mergeBackTargetError(parent Session, sourceID string) error {
	if parent.ArchivedAt != nil {
		return ErrSessionNotFound
	}
	if parent.MergeBackPending && parent.MergeBackSourceSessionID != sourceID {
		return errors.New("the main thread already has side chat context waiting; send a message there first")
	}
	return nil
}

func latestSideChatCompletedTurn(turns []HydrateTurn) int {
	for index := len(turns) - 1; index >= 0; index-- {
		if turns[index].Status == string(protocol.TurnStatusCompleted) {
			return index
		}
	}
	return -1
}

// buildSideChatContext snapshots the parent's visible activity. The framing is
// used for a native fork, which already inherits the parent history; the full
// digest is used when the side chat starts a fresh thread.
func (s *Service) buildSideChatContext(ctx context.Context, sess Session) (framing, full string) {
	framing = sideChatFraming
	parentID := strings.TrimSpace(sess.ParentSessionID)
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

// makeSideChatContext assembles the fixed framing, the parent delta, and the
// parent reference. The cap covers the whole block, so fixed lines are
// reserved before any digest line.
func makeSideChatContext(framing, digest, parentSessionID string) string {
	if strings.TrimSpace(framing) == "" {
		framing = sideChatFraming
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

// buildSideChatDigest summarizes visible parent items oldest first. The caller
// applies the character cap when assembling the context.
func buildSideChatDigest(turns []HydrateTurn) string {
	return strings.Join(sideChatDigestLines(turns), "\n")
}

func sideChatDigestLines(turns []HydrateTurn) []string {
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

// buildMergeBackDigest caps the delta on its own because it is prepended to a
// user prompt rather than assembled with the side-chat framing.
func buildMergeBackDigest(turns []HydrateTurn) string {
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

func summarizeSideChatItem(item TurnItem) string {
	switch item.Kind {
	case "user":
		if compacted := compactSideChatText(item.Text); compacted != "" {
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

func stripConversationContextFromTurns(turns []HydrateTurn, sess Session) {
	for turnIndex := range turns {
		for itemIndex := range turns[turnIndex].Items {
			item := &turns[turnIndex].Items[itemIndex]
			if item.Kind == "user" {
				item.Text = StripConversationContext(item.Text, sess)
			}
		}
	}
}

func filterSideChatTurns(turns []HydrateTurn, sess Session) []HydrateTurn {
	return slices.DeleteFunc(turns, func(turn HydrateTurn) bool {
		return !sideChatOwnsTurn(sess, turn.TurnID)
	})
}

func sideChatOwnsTurn(sess Session, turnID string) bool {
	if slices.Contains(sess.SideChatOwnTurnIDs, turnID) {
		return true
	}
	if sess.MessageCount <= len(sess.SideChatOwnTurnIDs) {
		return false
	}
	// Older native forks recorded accepted turn counts, but not the IDs. Codex
	// assigns UUIDv7 IDs to the fork and user turns. An inherited turn predates
	// the fork. Strict ordering excludes unrecognizable or same-ms IDs, and
	// avoids guessing a suffix from counts that can outlive a rewind.
	forkTime := agentUUIDv7Time(sess.ThreadID)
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
