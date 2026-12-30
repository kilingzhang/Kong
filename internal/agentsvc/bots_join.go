//go:build !ios && !android

package agentsvc

import (
	"context"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// What the user waits for does not wait for the end of the turn a bot is in: it
// goes into that turn. The rest of what Kong has for a bot (news, a check-in, a
// text to decide about) gets a turn of its own, because the way such a turn
// ends decides whether the user hears anything at all.

const (
	// botJoinNote goes to the bot with a notice that joins its turn.
	botJoinNote = "This came in while you were at work, and it is part of this turn now: deal with it in this turn as well. If you were in the middle of writing to the user, what you had written has reached them: go on right where it broke off, and do not start over or write any of it again."
	// botBackNote goes to the bot with a notice whose turn broke off.
	botBackNote = "This came into your last turn, which broke off. If the user has it from you already, call say with \"nothing\". Otherwise deal with it now."
)

// joinedNotice is a notice that went into a running turn of a bot's chat. It is
// kept past the end of that turn: only then the engine says that it never read
// it.
type joinedNotice struct {
	id     string // what the engine knows it by
	turnID string
	rec    pendingSystemEventRecord
	over   bool // its turn has ended
	back   bool // it waits in the queue again
}

// joinsBotTurns reports a notice that goes into the turn under way: the answer
// of what the user asked their bot for, and what another chat said or brought
// back.
func joinsBotTurns(rec pendingSystemEventRecord) bool {
	switch rec.Event.Kind {
	case agentproto.TurnItemSourceSessionMessage, agentproto.TurnItemSourceSessionWake:
	case agentproto.TurnItemSourceBotFollowup:
		if turnOriginForPrompt(rec.Prompt, false) != TurnOriginWorkDone {
			return false
		}
	default:
		return false
	}
	return canBatchPendingSystemEvent(rec)
}

// joinBotTurn has a notice join the turn a bot's chat is in, and reports whether
// Kong has it off its hands. It waits for the end of the turn as before when the
// turn is one nobody asked for, where the answer would be lost with what the bot
// leaves unsaid, when the turn itself waits for the user, and on an engine that
// takes a message in only by breaking off what it does.
func (s *Service) joinBotTurn(ctx context.Context, sessionID string, rec pendingSystemEventRecord) (turnID string, joined bool) {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsBotChat() || sess.Status != "running" || !joinsBotTurns(rec) {
		return "", false
	}
	turnID = s.activeTurn(sessionID)
	origin := s.TurnOrigin(sessionID)
	if turnID == "" || origin == "" || unaskedOrigin(origin) && !s.TurnUserDirected(sessionID) || s.WaitsOnUser(sessionID) {
		return "", false
	}
	live := s.liveProviderSelection(sess)
	drv, ok := s.DriverForProfile(live.profile)
	if !live.available || !ok || !CapabilitiesForDriver(drv).SupportsNonDestructiveSteer {
		return "", false
	}
	opts := agentproto.StartTurnOptions{SessionID: sessionID, Prompt: rec.Prompt, RuntimeMode: rec.Opts.RuntimeMode, SkipTranslation: true}
	opts = startTurnOptionsWithSelection(opts, live.profile)
	as := &steeredAs{id: newID("steer"), atMs: time.Now().UnixMilli(), note: botJoinNote, notice: true}
	if rec.Event.Kind == agentproto.TurnItemSourceBotFollowup {
		// What sets a bot to work never shows in its chat.
		as.id, as.note = newID("internal-steer"), ""
		opts.Prompt = WrapSchedulerContext(botJoinNote + "\n\n" + strings.ReplaceAll(rec.Event.Body, schedulerContextCloseTag, ""))
	}

	// On record before it goes out: the turn may break off before the engine
	// says that it has it.
	s.queue.queueMu.Lock()
	if s.queue.joined == nil {
		s.queue.joined = make(map[string][]*joinedNotice)
	}
	n := &joinedNotice{id: as.id, turnID: turnID, rec: rec}
	s.queue.joined[sessionID] = append(s.queue.joined[sessionID], n)
	s.queue.queueMu.Unlock()

	steerCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	_, took, _, handled, err := s.steerLiveProviderSession(steerCtx, sess, opts, as)
	cancel()
	s.queue.queueMu.Lock()
	joined = err == nil && handled || n.back
	if !joined {
		s.queue.joined[sessionID] = slices.DeleteFunc(s.queue.joined[sessionID], func(x *joinedNotice) bool { return x == n })
	} else if !n.over && took != "" {
		n.turnID, turnID = took, took
	}
	s.queue.queueMu.Unlock()
	if !joined {
		return "", false
	}
	// The turn that took an ask in answers it.
	s.noteAskTurnStarted(sessionID, TurnOriginSystem, turnRefsForPrompt(rec.Prompt))
	return turnID, true
}

// endJoinedNotices settles what went into a turn that has ended. After one that
// failed or was stopped it waits for a turn of its own, ahead of the rest. So
// does what went into a turn that is gone without a word about its end.
func (s *Service) endJoinedNotices(sessionID, turnID, status string) {
	active := s.activeTurn(sessionID)
	s.queue.queueMu.Lock()
	var kept, back []*joinedNotice
	for _, n := range s.queue.joined[sessionID] {
		ends := n.turnID == turnID
		if !ends && (n.over || n.turnID == active) {
			if !n.over {
				kept = append(kept, n)
			}
			continue
		}
		n.over = true
		kept = append(kept, n)
		if (!ends || status != "completed") && !n.back {
			back = append(back, n)
		}
	}
	if len(kept) == 0 {
		delete(s.queue.joined, sessionID)
	} else {
		s.queue.joined[sessionID] = kept
	}
	s.putBackLocked(sessionID, back)
	s.queue.queueMu.Unlock()
	if len(back) > 0 {
		s.showPutBack(sessionID)
	}
}

// putBackLocked queues notices again that no turn has dealt with. Callers hold
// queueMu.
func (s *Service) putBackLocked(sessionID string, back []*joinedNotice) {
	if len(back) == 0 {
		return
	}
	recs := make([]pendingSystemEventRecord, 0, len(back))
	for _, n := range back {
		n.back = true
		rec := n.rec
		rec.Opts.UserTurnContext = []string{botBackNote}
		recs = append(recs, rec)
	}
	if s.queue.pendingSysEvents == nil {
		s.queue.pendingSysEvents = make(map[string][]pendingSystemEventRecord)
	}
	s.queue.pendingSysEvents[sessionID] = append(recs, s.queue.pendingSysEvents[sessionID]...)
}

func (s *Service) showPutBack(sessionID string) {
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		s.emitSystemEventsUpdated(sessionID, sess.ActiveNativeThreadID())
	}
}

// TakeBackNotice is for an engine that ended a turn without reading what went
// into it. id is the ClientMessageID of that message. It reports whether it was
// a notice of Kong's, which then waits for a turn of its own; anything else is
// the engine's to deal with.
func (s *Service) TakeBackNotice(sessionID, id string) bool {
	if id = strings.TrimSpace(id); id == "" {
		return false
	}
	s.queue.queueMu.Lock()
	at := slices.IndexFunc(s.queue.joined[sessionID], func(n *joinedNotice) bool { return n.id == id })
	if at < 0 {
		s.queue.queueMu.Unlock()
		return false
	}
	n := s.queue.joined[sessionID][at]
	again := !n.back
	if again {
		s.putBackLocked(sessionID, []*joinedNotice{n})
	}
	s.queue.queueMu.Unlock()
	if again {
		s.showPutBack(sessionID)
		s.goOnAtRest(sessionID)
	}
	return true
}
