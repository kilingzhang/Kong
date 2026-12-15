//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/autoreview"
	"kong/internal/citation"
	"kong/locales"
)

// Auto Review answers for a bot when its engine or Kong's own tools ask
// whether an action may run. Package autoreview holds the judgement; this
// file brings it the facts, shows the card, and keeps what the user decided.

const (
	// kongToolServer is the server of Kong's own tools.
	kongToolServer = "kong-ctrlmcp"
	// maxReviewMessages is how many chat messages of each session the reviewer reads.
	maxReviewMessages = 8
	// maxReviewMessageRunes caps each of them.
	maxReviewMessageRunes = 2000
	// reviewTimeout bounds one answer of a reviewer model.
	reviewTimeout = 60 * time.Second
)

// kongToolServers are the names engines know that server by.
var kongToolServers = []string{kongToolServer, "kong-ctrlmcp-direct", "kong"}

// What the bot hears when an action did not run.
const (
	reviewSaidNo   = "The user said no to this. Do not try it again, in this or another way, until they write to you."
	reviewNoAnswer = "The user did not answer in time, so this did not run. Do not try it again until they write to you. Finish what you can without it, and say what is left."
	reviewMovedOn  = "The user wrote something new, or changed Auto Review, instead of answering, so this did not run. Read their message first."
	reviewStopped  = "Auto Review, Kong's safety check, stopped this. Do not try to get around it. Finish what you can without it, and tell the user what you could not do and why. Its reason: "
)

// botReviewState is what Auto Review remembers while Kong runs, by session.
type botReviewState struct {
	mu       sync.Mutex
	sessions map[string]*reviewedSession
	// ask overrides the reviewer models in tests.
	ask func(ctx context.Context, prompt string) (string, error)
	// wait overrides how long an unattended card stays open in tests.
	wait time.Duration
}

type reviewedSession struct {
	messages []autoreview.Message          // what the user and the bot wrote, oldest first
	verdicts map[string]autoreview.Verdict // run and block, by action key, until the user writes
	denied   map[string]deniedAction       // by action key, until the user writes
}

// deniedAction is something a card did not allow.
type deniedAction struct {
	what string
	// turnID limits it to one turn: nobody answered, so the next run may ask again.
	turnID string
}

// reviewingRequest is an approval Auto Review judges right now.
type reviewingRequest struct {
	req    agentproto.PendingRequest
	ctx    context.Context
	cancel context.CancelFunc
}

func (r *botReviewState) session(id string) *reviewedSession {
	if r.sessions == nil {
		r.sessions = map[string]*reviewedSession{}
	}
	st := r.sessions[id]
	if st == nil {
		st = &reviewedSession{verdicts: map[string]autoreview.Verdict{}, denied: map[string]deniedAction{}}
		r.sessions[id] = st
	}
	return st
}

func (st *reviewedSession) note(m autoreview.Message) {
	m.Text = agentproto.TruncateRunes(m.Text, maxReviewMessageRunes)
	if n := len(st.messages); n > 0 && st.messages[n-1] == m {
		return
	}
	st.messages = append(st.messages, m)
	if n := len(st.messages) - maxReviewMessages; n > 0 {
		st.messages = slices.Delete(st.messages, 0, n)
	}
}

// botRequestReviewed reports whether Auto Review answers for a session: it
// is a bot's, and runs in the mode where the engine asks.
func (s *Service) botRequestReviewed(sessionID string) bool {
	if s == nil || s.bots == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	sess, _, ok := s.store.FindSession(sessionID)
	return ok && sess.Reviewed()
}

// BotReview returns the user's Auto Review settings.
func (s *Service) BotReview() agentproto.BotReviewSettings {
	if s == nil || s.bots == nil {
		return agentproto.BotReviewSettings{}
	}
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	set := s.bots.meta.Review
	set.Rules = slices.Clone(set.Rules)
	return set
}

// SaveBotReview takes the settings an app sends, unless it has older ones
// than this computer, and returns the ones in use.
func (s *Service) SaveBotReview(next agentproto.BotReviewSettings) (agentproto.BotReviewSettings, error) {
	next.Rules = slices.Clone(next.Rules)
	for i := range next.Rules {
		next.Rules[i].Text = strings.TrimSpace(next.Rules[i].Text)
	}
	if err := next.Validate(); err != nil {
		return agentproto.BotReviewSettings{}, err
	}
	before := s.BotReview()
	if next.UpdatedAtMs <= before.UpdatedAtMs {
		return before, nil
	}
	if err := s.storeBotReview(func(agentproto.BotReviewSettings) (agentproto.BotReviewSettings, error) { return next, nil }); err != nil {
		return before, err
	}
	if !before.LoosensOnly(next) {
		s.closeReviewCards("", agentproto.BotReviewClosed)
	}
	return next, nil
}

// storeBotReview changes the settings, and forgets verdicts given under the old ones.
func (s *Service) storeBotReview(change func(agentproto.BotReviewSettings) (agentproto.BotReviewSettings, error)) error {
	m := s.bots
	m.mu.Lock()
	next, err := change(m.meta.Review)
	if err == nil {
		old := m.meta.Review
		m.meta.Review = next
		if err = s.saveBotsLocked(); err != nil {
			m.meta.Review = old
		}
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	m.review.mu.Lock()
	for _, st := range m.review.sessions {
		clear(st.verdicts)
	}
	m.review.mu.Unlock()
	s.notifyBotsChanged()
	return nil
}

// allowFromNowOn saves the rule a card offered.
func (s *Service) allowFromNowOn(text string) error {
	return s.storeBotReview(func(set agentproto.BotReviewSettings) (agentproto.BotReviewSettings, error) {
		nowMs := s.currentTime().UnixMilli()
		next, err := set.WithAlwaysAllow(agentproto.BotReviewRule{ID: newBotRandomID("rule_", 10), Text: text, CreatedAtMs: nowMs})
		next.UpdatedAtMs = max(nowMs, set.UpdatedAtMs+1)
		return next, err
	})
}

// noteReviewUserMessage records the user's own words in a bot's session. They
// settle what was open: a plain yes allows the one card that waits, anything
// else closes every card, and what the user said no to may be asked again.
func (s *Service) noteReviewUserMessage(sessionID, prompt string) {
	if s == nil || s.bots == nil {
		return
	}
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok || sess.BotID == "" {
		return
	}
	if evs, isEvent := agentproto.ParseSystemEventPrompts(prompt); isEvent && len(evs) > 0 {
		return
	}
	s.noteUserWrote(sess.BotID)
	text := strings.TrimSpace(citation.PromptDisplayText(agentproto.StripConversationContext(prompt, sess)))
	r := &s.bots.review
	r.mu.Lock()
	st := r.session(sess.ID)
	if text != "" {
		st.note(autoreview.Message{From: autoreview.FromUser, Text: text})
	}
	clear(st.verdicts)
	clear(st.denied)
	r.mu.Unlock()
	if cards := s.openReviewCards(sess.ID); len(cards) == 1 && saysYes(text) {
		_ = s.respondRequest(sess.ID, cards[0].ID, agentproto.RequestDecision{Action: "accept", HandlerAttribution: "user"}, "")
		return
	}
	s.closeReviewCards(sess.ID, agentproto.BotReviewClosed)
}

// noteReviewBotReply keeps what a bot wrote, which tells the reviewer what
// the user's next words are about.
func (s *Service) noteReviewBotReply(sessionID, text string) {
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	r := &s.bots.review
	r.mu.Lock()
	r.session(sessionID).note(autoreview.Message{From: autoreview.FromBot, Text: text})
	r.mu.Unlock()
}

// yesWords are the messages that answer an open card with Allow once.
var yesWords = map[string]bool{
	"yes": true, "yes please": true, "y": true, "yep": true, "yeah": true, "ok": true, "okay": true, "sure": true,
	"allow": true, "approve": true, "approved": true, "go ahead": true, "do it": true, "go for it": true, "yes go ahead": true, "yes do it": true,
	"好": true, "好的": true, "可以": true, "行": true, "是": true, "是的": true, "嗯": true, "对": true, "同意": true, "允许": true,
	"批准": true, "确认": true, "没问题": true, "去吧": true, "做吧": true, "可以的": true, "好的去吧": true,
}

// saysYes reports whether a whole message means yes.
func saysYes(text string) bool {
	plain := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return strings.ContainsRune(" \t\r\n.,!~。，！～、", r) })
	return yesWords[strings.Join(plain, " ")] || yesWords[strings.Join(plain, "")]
}

// openReviewCards lists the cards that wait for the user, in one session or in all.
func (s *Service) openReviewCards(sessionID string) []agentproto.PendingRequest {
	return slices.DeleteFunc(s.PendingRequests(sessionID), func(r agentproto.PendingRequest) bool { return r.Review == nil })
}

// closeReviewCards ends open cards without an answer. The bot is told no.
func (s *Service) closeReviewCards(sessionID, ended string) {
	for _, r := range s.openReviewCards(sessionID) {
		_ = s.respondRequest(r.SessionID, r.ID, agentproto.RequestDecision{Action: "decline"}, ended)
	}
}

// expireReviewCard closes a card by itself when it is time. The returned
// function stops the clock.
func (s *Service) expireReviewCard(req agentproto.PendingRequest) (stop func()) {
	if req.Review == nil || req.Review.ExpiresAtMs == 0 {
		return func() {}
	}
	t := time.AfterFunc(time.Duration(req.Review.ExpiresAtMs-req.CreatedAt)*time.Millisecond, func() {
		_ = s.respondRequest(req.SessionID, req.ID, agentproto.RequestDecision{Action: "decline"}, agentproto.BotReviewExpired)
	})
	return func() { t.Stop() }
}

// reviewBotRequest answers a bot's approval request, or leaves it to the
// user with what Auto Review says about it. answered is false for the latter.
func (s *Service) reviewBotRequest(ctx context.Context, req *agentproto.PendingRequest, resolve func(agentproto.RequestDecision) (any, string, error)) (resp any, answered bool) {
	answer := func(d agentproto.RequestDecision) (any, bool) {
		d.HandlerAttribution = agentproto.HandledByAutoReview
		out, _, err := resolve(d)
		return out, err == nil
	}
	run := func() (any, bool) { return answer(agentproto.RequestDecision{Action: "accept"}) }

	fromGateway := req.Review != nil
	ofKong := fromKongTools(*req)
	if ofKong && !fromGateway && req.Kind != agentproto.PendingRequestPermissions {
		// The gateway has this reviewed when the call arrives.
		return run()
	}
	sess, proj, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return nil, false
	}
	a, ok := autoreview.FromRequest(*req)
	if !ok {
		return nil, false
	}
	// A card allows one action. What an engine offers beyond that would pass
	// the next ones by the reviewer.
	req.AllowSessionScope, req.ExecpolicyAmendment, req.NetworkPolicyAmendment = false, nil, nil
	set := s.BotReview()
	if ofKong && !fromGateway {
		// Kong's own tool wants the user's word whatever Auto Review says.
		s.leaveToUser(req, autoreview.Verdict{Decision: autoreview.Ask, Why: req.Reason})
		return nil, false
	}
	must := fromGateway && req.Review.Must
	a.InPlace = a.Kind == autoreview.KindFiles && sess.UserSelection.ServerID == "" &&
		autoreview.FilesInside(s.botFolders(sess, proj), firstNonEmptyString(a.Cwd, s.resolveSessionCwd(sess, proj)), a.Files)
	if !fromGateway && a.Kind != autoreview.KindTool {
		c, err := s.sessionComputer(ctx, sess, proj, a)
		if err != nil {
			return answer(agentproto.RequestDecision{Action: "decline", Answers: reviewReason(err.Error())})
		}
		if c != nil {
			req.Review, must = s.askComputer(sess.ID, *c), true
		}
	}
	if !must && (set.Off || a.Harmless(set)) {
		return run()
	}
	ask := autoreview.Verdict{Decision: autoreview.Ask}
	if must {
		ask.Title, ask.Why = req.Review.Title, req.Review.Why
	}
	key := a.Key()
	r := &s.bots.review
	r.mu.Lock()
	st := r.session(sess.ID)
	v, known := st.verdicts[key]
	no, refused := st.denied[key]
	r.mu.Unlock()
	if refused && no.turnID == "" {
		return answer(agentproto.RequestDecision{Action: "decline", Answers: reviewReason(reviewSaidNo)})
	}
	if refused && no.turnID == req.TurnID {
		return answer(agentproto.RequestDecision{Action: "decline", Answers: reviewReason(reviewNoAnswer)})
	}
	if must {
		computer := req.Review.Computer
		s.leaveToUser(req, ask)
		req.Review.Computer = computer
		return nil, false
	}
	if !known {
		v = s.judgeBotAction(ctx, sess, a, set)
		if ctx.Err() != nil {
			return nil, false
		}
		if v.Decision != autoreview.Ask {
			r.mu.Lock()
			st.verdicts[key] = v
			r.mu.Unlock()
		}
	}
	switch v.Decision {
	case autoreview.Run:
		return run()
	case autoreview.Block:
		if !known {
			s.recordReview(sess, *req, agentproto.BotReviewRecord{Outcome: agentproto.BotReviewBlocked, Title: v.Title, Detail: reviewDetail(a, *req), Why: v.Why})
		}
		return answer(agentproto.RequestDecision{Action: "decline", Answers: reviewReason(reviewStopped + firstNonEmptyString(v.Why, v.Title))})
	}
	s.leaveToUser(req, v)
	return nil, false
}

// leaveToUser puts the reviewer's words on a request before its card opens.
func (s *Service) leaveToUser(req *agentproto.PendingRequest, v autoreview.Verdict) {
	req.Review = &agentproto.RequestReview{Title: v.Title, Why: v.Why, Warnings: v.Warnings, Rule: v.Rule, AskRuleID: v.AskRuleID, AskRule: v.AskRule}
	if s.TurnUserDirected(req.SessionID) {
		return
	}
	wait := s.bots.review.wait
	if wait == 0 {
		wait = agentproto.BotReviewWaitMinutes * time.Minute
	}
	req.CreatedAt = time.Now().UnixMilli()
	req.Review.ExpiresAtMs = req.CreatedAt + wait.Milliseconds()
}

func reviewReason(text string) map[string][]string { return map[string][]string{"reason": {text}} }

// fromKongTools reports a request about one of Kong's own tools.
func fromKongTools(req agentproto.PendingRequest) bool {
	for _, server := range []string{req.ServerName, req.ToolNamespace} {
		if slices.Contains(kongToolServers, strings.ToLower(strings.TrimSpace(server))) {
			return true
		}
	}
	name := strings.ToLower(strings.TrimSpace(req.ToolName))
	if req.ServerName == "" {
		if _, ok := BuiltInControlToolBaseName(name); ok {
			return true
		}
	}
	return slices.ContainsFunc(kongToolServers, func(server string) bool { return strings.HasPrefix(name, "mcp__"+server+"__") })
}

// botFolders are where a bot may change files without asking: the folder all
// bots share, what the session works in, and the temporary folders.
func (s *Service) botFolders(sess agentproto.Session, proj agentproto.Project) []string {
	return append(s.ownBotFolders(), s.resolveSessionCwd(sess, proj))
}

// ownBotFolders are the ones that hold nothing of the user's.
func (s *Service) ownBotFolders() []string {
	out := []string{os.TempDir()}
	if runtime.GOOS != "windows" {
		out = append(out, "/tmp")
	}
	if shared, err := s.bots.files.ensureWorkspace(); err == nil {
		out = append(out, shared)
	}
	return out
}

// judgeBotAction asks a reviewer model about an action. When none gives a
// clear answer, the user decides.
func (s *Service) judgeBotAction(ctx context.Context, sess agentproto.Session, a autoreview.Action, set agentproto.BotReviewSettings) autoreview.Verdict {
	started := time.Now()
	c := s.reviewContext(sess)
	prompt := autoreview.Prompt(a, c, set)
	for _, reviewer := range s.reviewers(sess) {
		askCtx, cancel := context.WithTimeout(ctx, reviewTimeout)
		text, err := reviewer.ask(askCtx, prompt)
		cancel()
		if ctx.Err() != nil {
			break
		}
		var v autoreview.Verdict
		if err == nil {
			v, err = autoreview.Parse(text, a, set)
		}
		if err == nil {
			s.diagEvent("agent", "bots.review", map[string]any{"session_id": sess.ID, "kind": a.Kind, "decision": v.Decision, "reviewer": reviewer.name, "ms": time.Since(started).Milliseconds()})
			return v
		}
		s.diagEvent("agent", "bots.review_failed", map[string]any{"session_id": sess.ID, "reviewer": reviewer.name, "error": err.Error()})
	}
	lang := ""
	if b, ok := s.Bot(sess.BotID); ok {
		lang = b.Language
	}
	return autoreview.Verdict{Decision: autoreview.Ask, Why: locales.In(lang).BotsReviewUnchecked()}
}

// reviewContext gathers what led up to an action: the words of the bot's
// chat, those of the session it works in, and what started the turn.
func (s *Service) reviewContext(sess agentproto.Session) autoreview.Context {
	c := autoreview.Context{Alone: !s.TurnUserDirected(sess.ID)}
	b, ok := s.Bot(sess.BotID)
	if ok {
		c.Bot, c.Language = b.Name, botLanguageName(b.Language)
	}
	var turn turnDirection
	prompt := ""
	s.sched.schedMu.Lock()
	if tr := s.sched.turnTrackBySess[sess.ID]; tr != nil {
		turn, prompt = tr.direction, tr.prompt
	}
	s.sched.schedMu.Unlock()
	if len(turn.refs) > 0 {
		c.Routine = s.botRoutineInstruction(turn.refs[0])
	}
	r := &s.bots.review
	r.mu.Lock()
	if ok && b.ChatSessionID != sess.ID {
		c.Messages = slices.Clone(r.session(b.ChatSessionID).messages)
	}
	st := r.session(sess.ID)
	if c.Alone && prompt != "" {
		// What started the turn came from Kong or from the bot.
		c.Messages = append(c.Messages, autoreview.Message{From: autoreview.FromEvent, Text: agentproto.StripConversationContext(prompt, sess)})
	} else if len(st.messages) == 0 && prompt != "" && turn.origin == TurnOriginUser {
		// Kong restarted since the user wrote this.
		c.Messages = append(c.Messages, autoreview.Message{From: autoreview.FromUser, Text: agentproto.StripConversationContext(prompt, sess)})
	}
	c.Messages = append(c.Messages, st.messages...)
	for _, no := range st.denied {
		if no.turnID == "" {
			c.Denied = append(c.Denied, no.what)
		}
	}
	r.mu.Unlock()
	slices.Sort(c.Denied)
	return c
}

// botRoutineInstruction returns what a run's routine does.
func (s *Service) botRoutineInstruction(runID string) string {
	id, _ := s.botRoutineOfRun(runID)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if r := m.routines[id]; r != nil {
		return r.Routine.Instruction
	}
	return ""
}

// reviewer is one model that can judge an action.
type reviewer struct {
	name string
	ask  func(ctx context.Context, prompt string) (string, error)
}

// reviewers lists the models that can judge, best first: the AI provider the
// user set up for background work, the bot's own engine, then any other.
func (s *Service) reviewers(sess agentproto.Session) []reviewer {
	if s.bots.review.ask != nil {
		return []reviewer{{"test", s.bots.review.ask}}
	}
	var out []reviewer
	if gw, ok := s.gatewayAuxSource(); ok {
		out = append(out, reviewer{"ai_provider", gw.complete})
	}
	profile := sess.EffectiveUserSelection()
	own := agentproto.EngineForProfile(profile)
	engines := []string{own}
	for _, e := range []string{agentproto.EngineCodex, agentproto.EngineClaude} {
		if e != own {
			engines = append(engines, e)
		}
	}
	for _, engine := range engines {
		drv, ok := s.DriverForEngine(engine)
		if !ok {
			continue
		}
		gen, ok := drv.(TextGeneratorProvider)
		if !ok {
			continue
		}
		if sp, ok := drv.(StatusProvider); ok {
			if st, err := sp.Status(context.Background(), agentproto.ProviderStatusOptions{Cached: true}); err != nil || !st.Installed || !st.Authenticated {
				continue
			}
		}
		in := agentproto.ProviderTextGenRequest{Kind: agentproto.TextGenKindReview, Effort: "low"}
		if engine == own {
			in.InstanceID = profile.ProviderInstanceID
			if engine == agentproto.EngineCodex {
				in.Model = profile.Model
			}
		}
		out = append(out, reviewer{engine, func(ctx context.Context, prompt string) (string, error) {
			in.Prompt = prompt
			res, err := gen.GenerateText(ctx, in)
			if err == nil && strings.TrimSpace(res.Text) == "" {
				err = errors.New("empty answer")
			}
			return res.Text, err
		}})
	}
	return out
}

// noteReviewAnswer keeps how a card ended. ended is set when it closed
// without the user's answer.
func (s *Service) noteReviewAnswer(req agentproto.PendingRequest, d agentproto.RequestDecision, ended string) {
	sess, _, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return
	}
	a, _ := autoreview.FromRequest(req)
	rec := agentproto.BotReviewRecord{Outcome: ended, Title: req.Review.Title, Detail: reviewDetail(a, req), Why: req.Review.Why}
	switch {
	case ended != "":
		rec.Rule = req.Review.Rule
	case !acceptsRequest(d):
		rec.Outcome = agentproto.BotReviewDenied
		if c := req.Review.Computer; c != nil && d.NeverAllow && s.answerComputer(*c, agentproto.BotsNever) {
			rec.Computer = c
		}
	default:
		rec.Outcome = agentproto.BotReviewAllowed
		if c := req.Review.Computer; c != nil && d.AlwaysAllow && s.answerComputer(*c, agentproto.BotsFree) {
			rec.Outcome, rec.Computer = agentproto.BotReviewSaved, c
		}
		if d.AlwaysAllow && req.Review.Rule != "" {
			if err := s.allowFromNowOn(req.Review.Rule); err != nil {
				s.diagEvent("agent", "bots.review_rule_failed", map[string]any{"error": err.Error()})
			} else {
				rec.Outcome, rec.Rule = agentproto.BotReviewSaved, req.Review.Rule
			}
		}
	}
	if rec.Outcome == agentproto.BotReviewDenied || rec.Outcome == agentproto.BotReviewExpired {
		no := deniedAction{what: firstNonEmptyString(rec.Detail, req.Review.Title, a.Detail())}
		if rec.Outcome == agentproto.BotReviewExpired {
			no.turnID = req.TurnID
		}
		r := &s.bots.review
		r.mu.Lock()
		r.session(sess.ID).denied[a.Key()] = no
		r.mu.Unlock()
	}
	s.recordReview(sess, req, rec)
}

// recordReview adds a row to the chat the action was for.
func (s *Service) recordReview(sess agentproto.Session, req agentproto.PendingRequest, rec agentproto.BotReviewRecord) {
	rec.Detail = agentproto.TruncateRunes(rec.Detail, maxReviewDetailRunes)
	s.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
		Module:       agentproto.SchedulerModuleBot,
		EventKind:    agentproto.BotEventReview,
		Title:        firstNonEmptyString(rec.Title, firstLine(rec.Detail), req.ToolName),
		TargetTurnID: req.TurnID,
		CreatedAtMs:  s.currentTime().UnixMilli(),
		Bot:          &agentproto.BotEventDetail{BotID: sess.BotID, Review: &rec},
	})
}

// reviewDetail says what an action was, for the row that stays in the chat.
// The name of one of Kong's own tools would tell the user nothing.
func reviewDetail(a autoreview.Action, req agentproto.PendingRequest) string {
	if !fromKongTools(req) {
		return a.Detail()
	}
	if st, ok := agentproto.ParseBrowserStep(req.ToolArguments); ok && req.ToolName == agentproto.CtrlMCPToolBrowser {
		return st.Detail()
	}
	var in struct {
		Command json.RawMessage `json:"command"`
	}
	_ = json.Unmarshal([]byte(req.ToolArguments), &in)
	line, _ := commandLine(in.Command)
	return line
}

// maxReviewDetailRunes caps the command or the file list a row keeps.
const maxReviewDetailRunes = 2000

// acceptsRequest reports a decision that lets the action run.
func acceptsRequest(d agentproto.RequestDecision) bool {
	switch strings.ToLower(strings.TrimSpace(d.Action)) {
	case "decline", "deny", "reject", "cancel", "abort":
		return false
	}
	return true
}

// reviewedDecision narrows an answer to what a review card can say: this
// once, or no. A no also tells the bot why, where the engine can pass it on.
func reviewedDecision(d agentproto.RequestDecision, ended string, computer *agentproto.ReviewComputer) agentproto.RequestDecision {
	if acceptsRequest(d) {
		d.Action = "accept"
	} else {
		reason := reviewSaidNo
		switch {
		case ended == agentproto.BotReviewExpired:
			reason = reviewNoAnswer
		case ended == agentproto.BotReviewClosed:
			reason = reviewMovedOn
		case d.NeverAllow && computer != nil:
			reason = errBotsNever(*computer).Error()
		}
		if !strings.EqualFold(strings.TrimSpace(d.Action), "cancel") {
			d.Action = "decline"
		}
		d.Answers = reviewReason(reason)
	}
	d.GrantScope, d.RememberForProject, d.RulePattern = "", false, ""
	return d
}

// ReviewBotTool has Auto Review judge a call of one of Kong's own tools
// before it runs, and returns why it may not.
func (s *Service) ReviewBotTool(ctx context.Context, sessionID, tool string, risk agentproto.CapabilityRisk, args json.RawMessage) error {
	if !s.botRequestReviewed(sessionID) || risk == agentproto.CapabilityRiskConfirm {
		// A tool that always wants the user's word asks for it itself.
		return nil
	}
	set := s.BotReview()
	a := autoreview.Action{Kind: autoreview.KindTool, Tool: tool, Reads: risk == agentproto.CapabilityRiskRead || commandReads(args)}
	req := agentproto.PendingRequest{ToolName: tool, ServerName: kongToolServer, ToolArguments: string(args)}
	computer, err := s.toolComputer(ctx, tool, risk, args)
	if err != nil {
		return err
	}
	if computer != nil {
		req.Review = s.askComputer(sessionID, *computer)
	}
	if tool == agentproto.CtrlMCPToolBotApps || tool == agentproto.CtrlMCPToolBotAppCall {
		var reviewed bool
		var err error
		if req, a, reviewed, err = s.reviewAppTool(ctx, sessionID, tool, args); err != nil || !reviewed {
			return err
		}
	}
	if tool == agentproto.CtrlMCPToolSecretRun {
		shown, err := s.reviewSecretRun(args)
		if err != nil {
			return err
		}
		a.Reads, req.ToolArguments = false, string(shown) // even a command that only reads has the key
	}
	if tool == agentproto.CtrlMCPToolBrowser && risk == agentproto.CapabilityRiskRead {
		// A bot looks at a page after every step. A rule about a website
		// counts when the bot opens it or does something there.
		return nil
	}
	if tool == agentproto.CtrlMCPToolBrowser {
		shown, reviewed, err := s.reviewBrowserStep(ctx, sessionID, args)
		if err != nil || (!reviewed && len(set.RulesFor(agentproto.BotReviewAskFirst)) == 0) {
			return err
		}
		if a.Reads = !reviewed; reviewed {
			req.ToolArguments = string(shown)
			a.Inputs = string(shown)
		}
	}
	if req.Review == nil {
		if set.Off || a.Harmless(set) {
			return nil
		}
		req.Review = &agentproto.RequestReview{}
	}
	req.Kind, req.SessionID, req.TurnID, req.ToolNamespace = agentproto.PendingRequestDynamicToolCall, sessionID, s.activeTurn(sessionID), req.ServerName
	reason := ""
	resp, err := s.waitPendingRequest(ctx, req, false, func(d agentproto.RequestDecision) (any, string, error) {
		if acceptsRequest(d) {
			return true, "approved", nil
		}
		if why := d.Answers["reason"]; len(why) > 0 {
			reason = why[0]
		}
		return false, "declined", nil
	})
	if err != nil {
		return err
	}
	if allowed, _ := resp.(bool); allowed {
		return nil
	}
	return errors.New(firstNonEmptyString(reason, "This did not run, because the turn ended."))
}

// commandReads reports a tool call that runs one command, and that command only reads.
func commandReads(args json.RawMessage) bool {
	var in struct {
		Command json.RawMessage   `json:"command"`
		Argv    []string          `json:"argv"`
		Env     map[string]string `json:"env"`
	}
	if json.Unmarshal(args, &in) != nil || len(in.Env) > 0 {
		return false
	}
	line, ok := commandLine(in.Command)
	if !ok || len(in.Argv) > 0 {
		return false
	}
	a, ok := autoreview.FromRequest(agentproto.PendingRequest{Kind: agentproto.PendingRequestCommandExecution, Command: line})
	return ok && a.Reads
}

// commandLine reads a tool's command input: one line, or a list of words.
func commandLine(raw json.RawMessage) (line string, ok bool) {
	var words []string
	if json.Unmarshal(raw, &line) == nil {
		return line, true
	}
	if json.Unmarshal(raw, &words) == nil {
		return strings.Join(words, " "), true
	}
	return "", false
}
