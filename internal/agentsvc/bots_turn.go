//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"slices"
	"strings"
)

// Turn origins: who started a turn. Only the user's own messages instruct a bot.
const (
	TurnOriginUser    = "user"
	TurnOriginCheckIn = "check_in"
	TurnOriginSystem  = "system"
	// TurnOriginFollowUp is a turn in which a bot keeps a promise it made the
	// user.
	TurnOriginFollowUp = "follow_up"
	// TurnOriginWorkDone is a turn in which a bot brings the user the answer
	// of work they asked for.
	TurnOriginWorkDone = "work_done"
	// TurnOriginNews is a turn in which Kong brings a bot something nobody
	// asked it about: what happened in the user's sessions, a message of its
	// own that was not sent, or the answer of work it began itself. Like a
	// check-in, what the bot says there it says of its own accord.
	TurnOriginNews = "news"
	// TurnOriginHello is a new primary bot's first turn: Kong starts it, but
	// it is a chat message, not a report.
	TurnOriginHello = "hello"
)

// turnOriginForPrompt classifies who started a turn from its first prompt.
func turnOriginForPrompt(prompt string, isSchedulerTurn bool) string {
	if evs, ok := agentproto.ParseSystemEventPrompts(prompt); ok && len(evs) > 0 {
		for _, ev := range evs {
			switch ev.Kind {
			case agentproto.TurnItemSourceBotCheckIn:
				return TurnOriginCheckIn
			case agentproto.TurnItemSourceBotFollowup:
				switch {
				case slices.Contains(unaskedWakes, ev.Title):
					return TurnOriginNews
				case slices.Contains(askedWakes, ev.Title):
					return TurnOriginWorkDone
				}
				return TurnOriginFollowUp
			case agentproto.TurnItemSourceBotHello:
				return TurnOriginHello
			}
		}
		return TurnOriginSystem
	}
	if isSchedulerTurn {
		return TurnOriginSystem
	}
	return TurnOriginUser
}

// What Kong wakes a bot's chat with, as the titles of the events. The ones in
// unaskedWakes begin a turn nobody asked for.
const (
	wakeFollowUp       = "Follow up"
	wakeHelperAnswered = "Your helper answered"
	wakeNews           = "News"
	wakeCameBack       = "A message of yours came back"
	wakeOwnWorkEnded   = "Work you began yourself has answered"
	wakeRunNews        = "Your Workflow run"
	wakeOwnRunNews     = "A Workflow run you began yourself"
	wakeUndecided      = "You decided nothing"
)

var (
	unaskedWakes = []string{wakeNews, wakeCameBack, wakeOwnWorkEnded, wakeOwnRunNews, wakeUndecided}
	// askedWakes bring the user what they asked the bot for.
	askedWakes = []string{wakeHelperAnswered, wakeRunNews}
)

// unaskedOrigin reports a turn of a bot's chat that no message of the user
// began: what the bot says in it, it says of its own accord.
func unaskedOrigin(origin string) bool {
	return origin == TurnOriginCheckIn || origin == TurnOriginNews
}

// turnRefsForPrompt lists what the events that started a turn are tracked by.
func turnRefsForPrompt(prompt string) []string {
	evs, _ := agentproto.ParseSystemEventPrompts(prompt)
	var refs []string
	for _, ev := range evs {
		if ev.Ref != "" {
			refs = append(refs, ev.Ref)
		}
	}
	return refs
}

// botTurnKeepsUnread reports whether a turn starting in sess leaves its
// unread state alone. Starting a turn normally reads a session, but an
// automated turn of a bot chat must not read what still waits for the user.
func botTurnKeepsUnread(sess agentproto.Session, origin string) bool {
	return sess.IsBotChat() && origin != "" && origin != TurnOriginUser
}

// BotTurnKeepsUnread reports whether the turn starting in sess leaves its
// unread state alone, for drivers that start turns outside this package.
func (s *Service) BotTurnKeepsUnread(sess agentproto.Session) bool {
	return botTurnKeepsUnread(sess, s.TurnOrigin(sess.ID))
}

// TurnOrigin returns the origin of the session's active turn, or "" without one.
func (s *Service) TurnOrigin(sessionID string) string {
	s.sched.schedMu.Lock()
	defer s.sched.schedMu.Unlock()
	if tr := s.sched.turnTrackBySess[strings.TrimSpace(sessionID)]; tr != nil {
		return tr.direction.origin
	}
	return ""
}

// TurnUserDirected reports whether the user is directing the session's active
// turn: the user started it, or steered a message into it, or it is the turn
// of a helper that works on what the user asked their bot for.
func (s *Service) TurnUserDirected(sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sessionID]
	running := tr != nil
	directed := running && (tr.direction.origin == TurnOriginUser || tr.direction.userSteered)
	s.sched.schedMu.Unlock()
	if directed || !running || s.store == nil {
		return directed
	}
	sess, _, ok := s.store.FindSession(sessionID)
	return ok && sess.Helper != nil && sess.Helper.ForUser
}

func (s *Service) markTurnUserSteered(sessionID string) {
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sessionID]; tr != nil {
		tr.direction.userSteered = true
	}
	s.sched.schedMu.Unlock()
}
