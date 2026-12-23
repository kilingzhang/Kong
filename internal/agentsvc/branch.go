//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// TurnAnchorReporter is a live session that knows where a turn stands in the
// agent's own saved conversation.
type TurnAnchorReporter interface {
	TurnAnchor(turnID string) (agentproto.NativeAnchor, bool)
}

// BranchPoint names where a new native thread ends: after Keep, which is the
// same place as before Drop. Both anchors belong to ThreadID.
type BranchPoint struct {
	ThreadID string
	Keep     agentproto.NativeAnchor
	Drop     agentproto.NativeAnchor
}

// SessionBranchDriver starts a new native thread that ends at a point of an
// existing one and leaves the existing one as it is. Rollback and fork share
// it. It returns ErrUnsupportedCapability when the agent cannot branch exactly
// there; the caller then opens a new conversation with a summary.
type SessionBranchDriver interface {
	BranchAt(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at BranchPoint) (nativeThreadID string, err error)
}

// SessionRewindDriver takes the messages after a point out of a native thread
// itself, which then continues under its own ID. It cannot be undone. An error
// means that the thread may or may not have changed; the kept part is intact.
type SessionRewindDriver interface {
	RewindTo(ctx context.Context, sess agentproto.Session, proj agentproto.Project, at BranchPoint) error
}

// branchPointFor returns the point between the last kept and the first dropped
// turn of one native thread. ok is false when neither turn has an anchor there.
func branchPointFor(threadID string, kept, dropped []agentproto.HydrateTurn) (BranchPoint, bool) {
	at := BranchPoint{ThreadID: strings.TrimSpace(threadID)}
	if at.ThreadID == "" || len(kept) == 0 {
		return at, false
	}
	if a := kept[len(kept)-1].Anchor; a != nil && a.ThreadID == at.ThreadID {
		at.Keep = *a
	}
	if len(dropped) > 0 {
		if a := dropped[0].Anchor; a != nil && a.ThreadID == at.ThreadID {
			at.Drop = *a
		}
	}
	return at, at.Keep.End != "" || at.Drop.Start != ""
}

// branchTimeout bounds one agent's branch, including starting its process.
const branchTimeout = 25 * time.Second

// canRewind reports whether the agent has a rewind of its own for this point.
func (s *Service) canRewind(cut agentCut) bool {
	drv, ok := s.DriverForEngine(cut.engine)
	if !ok {
		return false
	}
	if _, ok = drv.(SessionRewindDriver); !ok {
		return false
	}
	at, ok := branchPointFor(cut.oldThread, cut.kept, cut.dropped)
	return ok && at.Drop.Start != ""
}

// rewindNative uses the agent's own rewind.
func (s *Service) rewindNative(ctx context.Context, sess agentproto.Session, cut agentCut) bool {
	at, _ := branchPointFor(cut.oldThread, cut.kept, cut.dropped)
	drv, _ := s.DriverForEngine(cut.engine)
	rd, ok := drv.(SessionRewindDriver)
	_, proj, found := s.store.FindSessionAny(sess.ID)
	if !ok || !found {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, branchTimeout)
	defer cancel()
	err := rd.RewindTo(ctx, sess, proj, at)
	if err != nil && !errors.Is(err, ErrUnsupportedCapability) {
		s.DiagOperationFailure("session.rewind_fallback", cut.engine, sess, err)
	}
	return err == nil
}

// branchForRewind makes the native thread a rewound chat continues on, or
// returns "" when the agent cannot prove the point.
func (s *Service) branchForRewind(ctx context.Context, sess agentproto.Session, engine, threadID string, kept, dropped []agentproto.HydrateTurn) string {
	at, ok := branchPointFor(threadID, kept, dropped)
	if !ok {
		return ""
	}
	drv, ok := s.DriverForEngine(engine)
	if !ok {
		return ""
	}
	bd, ok := drv.(SessionBranchDriver)
	if !ok {
		return ""
	}
	_, proj, ok := s.store.FindSessionAny(sess.ID)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, branchTimeout)
	defer cancel()
	id, err := bd.BranchAt(ctx, sess, proj, at)
	id = strings.TrimSpace(id)
	if err != nil {
		if !errors.Is(err, ErrUnsupportedCapability) {
			s.DiagOperationFailure("session.branch_fallback", engine, sess, err)
		}
		return ""
	}
	if id == at.ThreadID {
		return ""
	}
	return id
}

// BranchForFork is the same branch for a chat forked at a message.
func (s *Service) BranchForFork(ctx context.Context, sess agentproto.Session, kept, dropped []agentproto.HydrateTurn) string {
	return s.branchForRewind(ctx, sess, sess.EffectiveEngine(), sess.ActiveNativeThreadID(), kept, dropped)
}

// MoveTurnAnchors points the kept turns at the branch, which keeps the
// positions of the thread it came from.
func MoveTurnAnchors(turns []agentproto.HydrateTurn, from, to string) {
	for i := range turns {
		if a := turns[i].Anchor; a != nil && a.ThreadID == from {
			moved := *a
			moved.ThreadID = to
			turns[i].Anchor = &moved
		}
	}
}

// anchorByTurnID gives turns the anchor of an agent that names a position by the
// turn ID Kong already stores: Codex, and a session on another computer.
func anchorByTurnID(turns []agentproto.HydrateTurn, threadID string) []agentproto.HydrateTurn {
	out := slices.Clone(turns)
	for i, t := range out {
		if t.Anchor == nil && t.TurnID != "" {
			out[i].Anchor = &agentproto.NativeAnchor{ThreadID: threadID, Start: t.TurnID, End: t.TurnID}
		}
	}
	return out
}

func (s *Service) liveTurnAnchor(sessionID, turnID string) *agentproto.NativeAnchor {
	rep, ok := s.activeProviderSession(sessionID).(TurnAnchorReporter)
	if !ok {
		return nil
	}
	a, ok := rep.TurnAnchor(turnID)
	if !ok || strings.TrimSpace(a.ThreadID) == "" || (a.Start == "" && a.End == "") {
		return nil
	}
	return &a
}
