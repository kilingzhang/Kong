//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
)

// A bot never stops to wait for the user. An action they have to allow, or a
// question, is written down and becomes a card in the bot's chat. The bot
// hears at once that it has to do without for now, does the rest, and ends
// its turn. The answer, even hours later, starts it again (bots_answers.go).

const (
	// maxBotAsks caps the cards of one bot that wait for the user together.
	maxBotAsks = 20
	// maxBotAskTextRunes caps how an action is told to the bot.
	maxBotAskTextRunes = 2000
	// steerWait is how long a note to a running turn may take to arrive
	// before the answer it explains goes out.
	steerWait = 3 * time.Second
)

const (
	// EngineDialogPrefix begins the id of a question that an engine's own
	// program asks, and not the bot.
	EngineDialogPrefix = "user-dialog:"
	// KeepFullHistory is the answer to such a question that changes nothing.
	KeepFullHistory = "Keep full history"
)

// What the bot hears when it has to go on without the user.
const (
	askedForOK = "This is Kong, not the user. The action needs the user's OK, so it has not run yet, and they have not said no: a card in your chat with them shows exactly this action. " +
		"Do not wait for them, do not try it again, and do not get it done another way. Do everything that does not depend on it, then end your turn and say in a sentence what waits for their OK. Kong tells you when they allow it, and you do it then."
	askedQuestion = "This is Kong, not the user. They have not answered yet: a card in your chat with them shows the question. " +
		"Do not wait for them and do not ask it again. Do everything that does not depend on the answer, then end your turn. The answer comes as a message. If they write something else instead, go by what they write."
	skippedCard = "The user skipped this. Do without it, and do not ask it again until they write to you."
	askedSecret = "This is Kong, not the user. Never ask for a secret in the chat. Ask for a key with secret_request, and let them sign in to a website themselves with hand_over."
)

// botAsk is a card that waits for the user, or their answer until the bot
// has heard of it.
type botAsk struct {
	// Req is the card. Its session is the bot's chat.
	Req   agentproto.PendingRequest `json:"req"`
	BotID string                    `json:"bot_id"`
	// WorkID is the session that wants it: the chat, or a piece of work of the bot.
	WorkID string `json:"work_id"`
	// WorkHost is the computer that work is on, when it is not this one, and
	// BotHost the one the bot lives on.
	WorkHost string `json:"work_host,omitempty"`
	BotHost  string `json:"bot_host,omitempty"`
	// Twin is set on a card shown here that the work's computer keeps too. The
	// work goes on there.
	Twin bool `json:"twin,omitempty"`
	// Key recognizes the request when it comes again.
	Key string `json:"key"`
	// Answer is what the user decided, nil while the card is open. A yes lets
	// the same request through once.
	Answer     *agentproto.RequestDecision `json:"answer,omitempty"`
	AnsweredMs int64                       `json:"answered_ms,omitempty"`
	// Ended is set when the card closed without the user's answer.
	Ended string `json:"ended,omitempty"`
	// Told says that a turn was started, or has begun, that knows of the answer.
	Told bool `json:"told,omitempty"`
}

func (a botAsk) open() bool { return a.Answer == nil }

func (a botAsk) allowed() bool { return a.Answer != nil && acceptsRequest(*a.Answer) }

// text says what the bot wants, for the bot.
func (a botAsk) text() string {
	if a.Req.Kind == agentproto.PendingRequestUserInput {
		return botRequestText(a.Req)
	}
	act, _ := botaction.FromRequest(a.Req)
	title, detail := "", firstNonEmptyString(cardDetail(act, a.Req), strings.TrimSpace(a.Req.Reason))
	if a.Req.Card != nil {
		title = a.Req.Card.Title
	}
	if title != "" && detail != "" && title != detail {
		detail = title + "\n" + detail
	}
	return agentproto.TruncateRunes(firstNonEmptyString(detail, title, a.Req.ToolName), maxBotAskTextRunes)
}

// botAskKey recognizes a request when it comes again. Why the bot wants it is
// not part of it: it finds new words for the same thing every time.
func botAskKey(req agentproto.PendingRequest) string {
	if fromKongTools(req) {
		var args map[string]json.RawMessage
		if json.Unmarshal([]byte(req.ToolArguments), &args) == nil {
			delete(args, "reason")
			delete(args, "why") // what kong_api calls it
			raw, _ := json.Marshal(args)
			req.ToolArguments = string(raw)
		}
	}
	if a, ok := botaction.FromRequest(req); ok {
		return a.Key()
	}
	raw, _ := json.Marshal([]any{req.Kind, req.ServerName, req.Reason, req.ElicitationURL, req.ElicitationFields, req.Questions})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// settlingRequest is an approval Kong looks at right now.
type settlingRequest struct {
	req    agentproto.PendingRequest
	cancel context.CancelFunc
}

// resolveRequest turns a decision into what the engine or the tool waits for.
type resolveRequest = func(agentproto.RequestDecision) (any, string, error)

// answerForBot answers a request of a bot's session at once: the action runs,
// or it does not, or the user gets a card and the bot goes on without it.
func (s *Service) answerForBot(ctx context.Context, req agentproto.PendingRequest, defaultResp any, resolve resolveRequest) (any, error) {
	// Stopping the turn stops this too, up to the moment the card opens:
	// finding out about another computer takes a while.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	settling := &settlingRequest{req: clonePendingRequest(req), cancel: cancel}
	s.reqs.reqMu.Lock()
	if s.reqs.settling == nil {
		s.reqs.settling = map[*settlingRequest]struct{}{}
	}
	s.reqs.settling[settling] = struct{}{}
	s.reqs.reqMu.Unlock()
	defer func() {
		s.reqs.reqMu.Lock()
		delete(s.reqs.settling, settling)
		s.reqs.reqMu.Unlock()
	}()
	sess, ok := s.botSession(ctx, req.SessionID)
	if !ok {
		return defaultResp, nil
	}
	resp, answered := s.settleBotRequest(ctx, &req, resolve)
	if !answered && ctx.Err() == nil {
		resp, answered = s.askLater(ctx, sess, req, resolve)
	}
	if !answered || ctx.Err() != nil {
		return defaultResp, nil
	}
	return resp, nil
}

// askLater puts what a bot needs the user for on a card, and tells the bot
// to go on without it.
func (s *Service) askLater(ctx context.Context, sess agentproto.Session, req agentproto.PendingRequest, resolve resolveRequest) (resp any, answered bool) {
	if strings.HasPrefix(req.ID, EngineDialogPrefix) {
		resp, _, err := resolve(agentproto.RequestDecision{Action: "accept", Answers: map[string][]string{"choice": {KeepFullHistory}}})
		return resp, err == nil
	}
	if slices.ContainsFunc(req.Questions, func(q agentproto.PendingQuestion) bool { return q.IsSecret }) {
		return s.refuseBot(sess, req, resolve, askedSecret)
	}
	s.openBotAsk(ctx, sess, req)
	if _, isAction := botaction.FromRequest(req); !isAction {
		return s.refuseBot(sess, req, resolve, askedQuestion)
	}
	return s.refuseBot(sess, req, resolve, askedForOK)
}

// refuseBot answers a request with no, and has the bot hear why.
func (s *Service) refuseBot(sess agentproto.Session, req agentproto.PendingRequest, resolve resolveRequest, why string) (resp any, answered bool) {
	d := agentproto.RequestDecision{Action: "decline", HandlerAttribution: agentproto.HandledByKong, Answers: map[string][]string{"reason": {why}}}
	codex := sess.ActiveEngine() == agentproto.EngineCodex && !fromKongTools(req)
	if codex || req.Kind == agentproto.PendingRequestMcpElicitation {
		// Codex has no place for a reason, and neither has an app's question.
		// To its own question Codex takes the note as the answer.
		if req.Kind == agentproto.PendingRequestUserInput {
			d.Action, d.Answers = "accept", map[string][]string{}
			for _, q := range req.Questions {
				d.Answers[q.ID] = []string{why}
			}
		} else {
			s.tellRunningTurn(sess.ID, why+"\nThis is about: "+botAsk{Req: req}.text())
		}
	}
	resp, _, err := resolve(d)
	return resp, err == nil
}

// tellRunningTurn gives the turn under way a note that nobody else sees, and
// waits a moment for it to arrive.
func (s *Service) tellRunningTurn(sessionID, text string) {
	if device := s.computerOf(context.Background(), sessionID); device != "" {
		s.goOnElsewhere(device, agentproto.GoOn{SessionID: sessionID, Text: text, Aside: true})
		return
	}
	sent, err := s.sendInternalSteer(sessionID, text)
	if err != nil || sent == nil {
		return
	}
	select {
	case <-sent:
	case <-time.After(steerWait):
	}
}

// openBotAsk writes a request down and shows its card, unless the same one
// is there already.
func (s *Service) openBotAsk(ctx context.Context, sess agentproto.Session, req agentproto.PendingRequest) {
	m := s.bots
	ask := botAsk{Req: clonePendingRequest(req), BotID: sess.BotID, BotHost: sess.BotHost, WorkID: sess.ID, WorkHost: s.computerOf(ctx, sess.ID), Key: botAskKey(req)}
	ask.Req.ID = newBotRandomID(agentproto.BotOKIDPrefix, 12)
	ask.Req.CreatedAt = s.currentTime().UnixMilli()
	ask.Req.Parked = true
	// The card outlives the turn and the step it comes from.
	ask.Req.ThreadID, ask.Req.TurnID, ask.Req.ItemID, ask.Req.SubagentSessionID, ask.Req.SubagentTitle = "", "", "", "", ""

	m.mu.Lock()
	if m.closed || ctx.Err() != nil {
		m.mu.Unlock()
		return
	}
	if b := m.bots[sess.BotID]; b != nil {
		ask.Req.SessionID = b.ChatSessionID
	}
	count, oldest := 0, ""
	for i, a := range m.meta.Asks {
		if a.BotID != ask.BotID || !a.open() {
			continue
		}
		if a.Key == ask.Key {
			// When a later piece of work wants the same, that one gets the answer.
			moved := a.WorkID != ask.WorkID
			if moved {
				m.meta.Asks[i].WorkID = ask.WorkID
				s.saveBotsNoteLocked("ask")
			}
			a = m.meta.Asks[i]
			m.mu.Unlock()
			if moved && a.BotHost != "" {
				s.passBotCard(a.BotHost, a, true)
			}
			return
		}
		if count++; oldest == "" {
			oldest = a.Req.ID
		}
	}
	m.meta.Asks = append(m.meta.Asks, ask)
	s.saveBotsNoteLocked("ask")
	m.mu.Unlock()
	if count >= maxBotAsks {
		_ = s.answerBotAsk(oldest, agentproto.RequestDecision{Action: "decline"}, agentproto.BotCardExpired, "")
	}
	s.showNewBotAsk(ask)
	if ask.BotHost != "" {
		s.passBotCard(ask.BotHost, ask, true)
	}
}

// showNewBotAsk shows a card that has just been written down and tells the user.
func (s *Service) showNewBotAsk(ask botAsk) {
	s.showBotAsk(ask)
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
	s.noteBotSessionChange()
	s.noticeBotRequest(ask.Req)
}

// showBotAsk puts a card into the bot's chat, also for work it does elsewhere.
func (s *Service) showBotAsk(ask botAsk) {
	s.reqs.reqMu.Lock()
	if s.reqs.reqClosed {
		s.reqs.reqMu.Unlock()
		return
	}
	s.reqs.pendingReqs[ask.Req.ID] = &pendingRequestEntry{req: clonePendingRequest(ask.Req)}
	s.reqs.reqMu.Unlock()
	shown := clonePendingRequest(ask.Req)
	s.emitEvent(agentproto.SessionEvent{Type: "request_opened", SessionID: shown.SessionID, RequestID: shown.ID, Request: &shown})
}

// hideBotAsk takes a card away again.
func (s *Service) hideBotAsk(id, outcome string) {
	s.reqs.reqMu.Lock()
	entry := s.reqs.pendingReqs[id]
	delete(s.reqs.pendingReqs, id)
	s.reqs.reqMu.Unlock()
	if entry == nil {
		return
	}
	s.emitEvent(agentproto.SessionEvent{
		Type: "request_resolved", SessionID: entry.req.SessionID, RequestID: id, RequestKind: entry.req.Kind, Outcome: outcome, HandlerAttribution: "user",
	})
}

// restoreBotAsks shows the open cards again after Kong started. What was
// allowed and not started yet goes on with the engine's first look.
func (s *Service) restoreBotAsks() {
	m := s.bots
	m.mu.Lock()
	var open []botAsk
	for i := range m.meta.Asks {
		a := &m.meta.Asks[i]
		if b := m.bots[a.BotID]; b != nil {
			a.Req.SessionID = b.ChatSessionID
		}
		if a.open() {
			open = append(open, *a)
		} else if a.allowed() && !a.Told && !slices.Contains(m.engine.allowed, a.WorkID) {
			m.engine.allowed = append(m.engine.allowed, a.WorkID)
		}
	}
	m.mu.Unlock()
	for _, a := range open {
		s.showBotAsk(a)
	}
}

// tendBotAsks closes the cards that waited too long or whose session is
// gone, and drops answers that nothing used.
func (s *Service) tendBotAsks(now time.Time) {
	m := s.bots
	m.mu.Lock()
	start := m.engine.allowed
	m.engine.allowed = nil
	asks := slices.Clone(m.meta.Asks)
	m.mu.Unlock()
	old := now.Add(-botWaitKeep).UnixMilli()
	gone := map[string]bool{}
	for _, a := range asks {
		if a.WorkHost != "" {
			continue // that computer says when its work is gone
		}
		work, _, ok := s.store.FindSession(a.WorkID)
		gone[a.WorkID] = !ok || work.ArchivedAt != nil
	}
	s.closeBotAsks(agentproto.BotCardClosed, func(a botAsk) bool { return gone[a.WorkID] })
	s.closeBotAsks(agentproto.BotCardExpired, func(a botAsk) bool { return max(a.Req.CreatedAt, a.AnsweredMs) < old })
	for _, id := range start {
		s.startAllowed(id)
	}
}

// closeBotAsks ends the cards that match without an answer, and forgets the
// answers that match.
func (s *Service) closeBotAsks(how string, matches func(botAsk) bool) {
	m := s.bots
	var open []string
	m.mu.Lock()
	before := len(m.meta.Asks)
	m.meta.Asks = slices.DeleteFunc(m.meta.Asks, func(a botAsk) bool {
		if !matches(a) {
			return false
		}
		if a.open() {
			open = append(open, a.Req.ID)
		}
		return !a.open()
	})
	if len(m.meta.Asks) != before {
		s.saveBotsNoteLocked("ask")
	}
	m.mu.Unlock()
	for _, id := range open {
		_ = s.answerBotAsk(id, agentproto.RequestDecision{Action: "decline"}, how, "")
	}
}
