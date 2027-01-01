//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/agentsvc/botrt"
	"kong/locales"
)

// A bot talks; helpers do. A helper is a session of the bot's own that starts
// knowing only its task, has every tool the bot may use, and is gone when it
// has answered. Its answer goes to the user as it is, to the bot, or, where
// nobody asked for the work, wherever the helper decides with say
// (docs/specs/bot-runtime.md, section 5).

const (
	// maxHelpersPerBot and maxHelpersHere are how many helpers work side by
	// side for one bot and on this computer. The rest wait their turn.
	maxHelpersPerBot = 4
	maxHelpersHere   = 8
	// maxWaitingHelpers is how many may wait for one bot.
	maxWaitingHelpers = 40
	// maxHelperAnswers is how many answers stay for helpers that wait for them.
	maxHelperAnswers = 40
	// helperTaskRunes is how much of a task a list shows.
	helperTaskRunes = 300
	botVoiceRunes   = 800
	botAnswersDir   = "bot-answers"
)

// botHelperLine is the line of helpers that wait for a place. starting is
// held while one is started: two starts that looked together would start the
// same helper twice, and count the free places wrong.
type botHelperLine struct {
	starting sync.Mutex
}

// settle waits until no helper is being started.
func (l *botHelperLine) settle() {
	l.starting.Lock()
	defer l.starting.Unlock()
}

// botWaitingHelper is a helper that waits for a free place, or for the
// helpers it comes after.
type botWaitingHelper struct {
	ID    string               `json:"id"`
	BotID string               `json:"bot_id"`
	AtMs  int64                `json:"at_ms"`
	In    sessionStartMCPInput `json:"in"`
	Quote string               `json:"quote,omitempty"`
	// TryAtMs is when a start that failed is tried again.
	TryAtMs int64 `json:"try_at_ms,omitempty"`
}

const (
	// helperStartRetryFor is how long Kong keeps trying to start the work of a
	// routine, or a step of the bot's own work, while the agent does not start,
	// and helperStartRetryEvery how often. Work the user asked for fails at
	// once, so they hear of it.
	helperStartRetryFor   = 10 * time.Minute
	helperStartRetryEvery = time.Minute
)

type botWorkArgs struct {
	Action   string   `json:"action"`
	Task     string   `json:"task"`
	About    string   `json:"about"`
	Answer   string   `json:"answer"`
	After    []string `json:"after"`
	Computer string   `json:"computer"`
	Project  string   `json:"project"`
	ID       string   `json:"id"`
	// Workflow runs in place of a helper, and Exit is an answer to its run.
	Workflow string `json:"workflow"`
	Exit     string `json:"exit"`
	// GrantsOK says that the user agreed to what the scripts of a Workflow of
	// another computer may use where it starts.
	GrantsOK bool `json:"grants_ok"`
}

// HandleBotWork runs a work tool call of a bot's chat.
func (s *Service) HandleBotWork(ctx context.Context, sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotWork)
	if err != nil {
		return nil, err
	}
	var in botWorkArgs
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: err.Error()}
	}
	chat, _, _ := s.store.FindSession(sessionID)
	switch in.Action {
	case "list":
		out := map[string]any{"helpers": s.BotHelpers(b.ID)}
		if own := s.ownWorkLines(b, s.botNow()); len(own) > 0 {
			out["own_work"] = own
		}
		if runs, workflows := s.botFlowList(ctx, b.ID); len(workflows) > 0 {
			out["runs"], out["workflows"] = runs, workflows
		}
		return json.Marshal(out)
	case "start":
		if strings.TrimSpace(in.Workflow) != "" {
			return s.startBotFlow(ctx, b, chat, in)
		}
		return s.startBotHelper(ctx, b, chat, in)
	case "answer":
		return s.answerBotFlow(ctx, b, chat, in)
	case "tell":
		if _, ok := s.isBotFlow(b.ID, strings.TrimSpace(in.ID)); ok {
			return nil, &agentproto.BotInvalidError{Field: "id", Reason: "that is a Workflow run, which hears answers only. To change it, start a helper with what is to change; it has the flow tool"}
		}
		return s.tellHelperFromBot(ctx, b, chat, in)
	case "stop":
		if run, ok := s.isBotFlow(b.ID, strings.TrimSpace(in.ID)); ok {
			return s.stopBotFlow(ctx, chat, run)
		}
		return s.stopBotHelper(ctx, b, chat, strings.TrimSpace(in.ID))
	}
	return nil, &agentproto.BotInvalidError{Field: "action", Reason: "it is start, tell, answer, stop, or list"}
}

// startBotHelper gives a piece of work to a helper, or has it wait when all
// places are taken or it comes after others.
func (s *Service) startBotHelper(ctx context.Context, b agentproto.Bot, chat agentproto.Session, in botWorkArgs) (json.RawMessage, error) {
	task := strings.TrimSpace(in.Task)
	if task == "" {
		return nil, &agentproto.BotInvalidError{Field: "task", Reason: "say what the helper is to do, complete on its own"}
	}
	origin := s.TurnOrigin(chat.ID)
	forUser := origin == "" || s.TurnUserDirected(chat.ID)
	answer := strings.TrimSpace(in.Answer)
	switch answer {
	case agentproto.BotHelperAnswerUser, agentproto.BotHelperAnswerBot:
	case "":
		// Work the user asked for answers them. Work the bot thought of
		// itself answers nobody: the helper decides what they hear.
		answer = agentproto.BotHelperAnswerUser
		if !forUser {
			answer = agentproto.BotHelperAnswerNone
		}
	default:
		return nil, &agentproto.BotInvalidError{Field: "answer", Reason: "it is user or me"}
	}
	about := agentproto.TruncateRunes(strings.Join(strings.Fields(in.About), " "), 80)
	if about == "" {
		about = agentproto.TruncateRunes(firstLine(task), 60)
	}
	start := sessionStartMCPInput{
		Prompt: task, Title: about, WakeWhenDone: true,
		Helper: &agentproto.BotHelper{Task: agentproto.TruncateRunes(task, helperTaskRunes), About: about, Answer: answer, ForUser: forUser},
	}
	if name := strings.TrimSpace(in.Computer); name != "" {
		id, err := s.resolveComputer(name)
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "computer", Reason: err.Error()}
		}
		// This computer, when named, is meant: without a name the work goes to
		// the computer of its project.
		start.ServerID = firstNonEmptyString(id, s.thisComputer())
	}
	if name := strings.TrimSpace(in.Project); name != "" {
		id, host, err := s.projectNamed(ctx, name)
		if err != nil {
			return nil, &agentproto.BotInvalidError{Field: "project", Reason: err.Error()}
		}
		start.ProjectID, start.ProjectHost = id, host
	}
	after, err := s.helpersToWaitFor(b, in.After)
	if err != nil {
		return nil, err
	}
	start.Helper.After = in.After
	quote := ""
	if answer == agentproto.BotHelperAnswerUser {
		quote = s.lastAsked(chat)
	}
	w := &botWaitingHelper{ID: newID("help"), BotID: b.ID, AtMs: s.currentTime().UnixMilli(), In: start, Quote: quote}
	m := s.bots
	m.helpers.starting.Lock()
	defer m.helpers.starting.Unlock()
	if len(after) == 0 && s.helperPlaceFree(b.ID) {
		s.setOwnEffort(ctx, b, chat, w)
		started, err := s.launchHelper(ctx, b, chat, w)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"id": started, "started": true, "about": about, "answer": answer, "next": helperNext(answer)})
	}
	m.mu.Lock()
	waiting := 0
	for _, x := range m.meta.Waiting {
		if x.BotID == b.ID {
			waiting++
		}
	}
	if waiting >= maxWaitingHelpers {
		m.mu.Unlock()
		return nil, &agentproto.BotInvalidError{Field: "task", Reason: "too many helpers wait already. Let some finish first"}
	}
	m.meta.Waiting = append(m.meta.Waiting, w)
	s.saveBotsNoteLocked("helper")
	m.mu.Unlock()
	why := fmt.Sprintf("%d helpers are at work. It starts by itself when one is done.", maxHelpersPerBot)
	if len(after) > 0 {
		why = "It starts by itself with the answers of the helpers it comes after."
	}
	s.notifyBotsChanged()
	return json.Marshal(map[string]any{"id": w.ID, "waiting": true, "why": why, "about": about, "answer": answer})
}

// helpersToWaitFor checks the helpers a new one comes after, and returns
// those that have not answered yet.
func (s *Service) helpersToWaitFor(b agentproto.Bot, ids []string) ([]string, error) {
	var open []string
	for _, id := range ids {
		id = strings.TrimSpace(id)
		switch state := s.helperState(b.ID, id); state {
		case helperUnknown:
			return nil, &agentproto.BotInvalidError{Field: "after", Reason: "there is no helper " + id + ". work with action list shows yours"}
		case helperDone:
		default:
			open = append(open, id)
		}
	}
	return open, nil
}

const (
	helperUnknown = ""
	helperWaiting = "waiting"
	helperWorking = "working"
	helperDone    = "done"
)

// helperState says where a helper of a bot stands.
func (s *Service) helperState(botID, id string) string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.meta.Waiting {
		if w.ID == id && w.BotID == botID {
			return helperWaiting
		}
	}
	if job := m.meta.Jobs[id]; job != nil && job.BotID == botID {
		return helperWorking
	}
	if _, ok := m.meta.Answers[id]; ok {
		return helperDone
	}
	return helperUnknown
}

// helperPlaceFree reports whether another helper may start now for a bot.
func (s *Service) helperPlaceFree(botID string) bool {
	mine, here := 0, 0
	m := s.bots
	m.mu.Lock()
	for id, job := range m.meta.Jobs {
		if !job.Helper {
			continue
		}
		if job.BotID == botID {
			mine++
		}
		if _, _, local := s.store.FindSessionAny(id); local {
			here++
		}
	}
	m.mu.Unlock()
	return mine < maxHelpersPerBot && here < maxHelpersHere
}

// launchHelper starts a helper that waited or that found a free place. It
// returns the helper's ID, which is its session's.
func (s *Service) launchHelper(ctx context.Context, b agentproto.Bot, chat agentproto.Session, w *botWaitingHelper) (string, error) {
	in := w.In
	in.Prompt = s.helperFirstMessage(b, w)
	in.Helper = in.Helper.Clone()
	if in.Helper == nil {
		in.Helper = &agentproto.BotHelper{}
	}
	in.Helper.Was, in.Helper.Quote = w.ID, w.Quote
	started, err := s.executeSessionStart(ctx, chat.ID, in)
	if err != nil {
		return "", err
	}
	s.notifyBotsChanged() // executeSessionStart wrote its job down
	return started.ID, nil
}

// ownWorkEffort is the effort of a helper at work no message of the user
// asked for: what the bot's setting says, as an effort its model has, or ""
// to leave it at the effort of the bot's agent. Nobody waits for such work,
// and at the effort of the bot's agent one such helper used 12.9 million
// tokens (docs/specs/bot-runtime-tech.md, section 15.2).
//
// Without the list of the agent's models nothing is changed: an effort the
// model does not have would fail the helper, which costs more than it saves.
func (s *Service) ownWorkEffort(ctx context.Context, b agentproto.Bot, chat agentproto.Session) string {
	if b.OwnEffort == agentproto.BotOwnEffortAgent {
		return ""
	}
	picked := chat.EffectiveUserSelection()
	models, err := s.ProviderModels(ctx, agentproto.EngineForProfile(picked), "", false)
	if err != nil || len(models) == 0 {
		return ""
	}
	opt, listed := agentproto.FindModelOption(models, picked.Model)
	agent := firstNonEmptyString(picked.Effort, opt.DefaultReasoningEffort)
	if !listed || agent == "" {
		return "" // a model nothing is known of, or an agent without efforts
	}
	if want := b.OwnWorkEffort(agent); want != agent {
		return agentproto.FitEffort(opt.SupportedEfforts, want, agent)
	}
	return ""
}

// setOwnEffort gives a helper that waits the effort of work nobody asked
// for, before it leaves the list of those that wait: asking for the models
// takes a moment, and it is not to be listed nowhere meanwhile.
func (s *Service) setOwnEffort(ctx context.Context, b agentproto.Bot, chat agentproto.Session, w *botWaitingHelper) {
	s.bots.mu.Lock()
	own := w.In.Helper != nil && !w.In.Helper.ForUser && w.In.ReasoningEffort == ""
	s.bots.mu.Unlock()
	if !own {
		return
	}
	effort := s.ownWorkEffort(ctx, b, chat)
	s.bots.mu.Lock()
	w.In.ReasoningEffort = effort
	s.bots.mu.Unlock()
}

// helperFirstMessage is what a helper begins with: its task, the message of
// the user it came from, the answers of the helpers it came after, what the
// user cares about, and where they are. Everything else it finds with its tools.
func (s *Service) helperFirstMessage(b agentproto.Bot, w *botWaitingHelper) string {
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(w.In.Prompt))
	if w.Quote != "" {
		sb.WriteString("\n\nThe user's message this is for, word for word:\n> " + strings.ReplaceAll(w.Quote, "\n", "\n> "))
	}
	if w.In.Helper != nil {
		answers := s.helperAnswers(w.In.Helper.After)
		for i, id := range w.In.Helper.After {
			if i < len(answers) && answers[i] != "" {
				sb.WriteString("\n\nThe answer of the helper before you (" + id + "):\n" + answers[i])
			}
		}
	}
	if part := s.interestsPart(b.ID, botHelperInterestsPart).Text(); part != "" {
		sb.WriteString("\n\n" + part)
	}
	sb.WriteString("\n\n" + s.userSituationText(s.botNow()))
	sb.WriteString("\n" + botNowLine(s.botNow()))
	return sb.String()
}

// helperAnswers returns what ended helpers answered, by their IDs.
func (s *Service) helperAnswers(ids []string) []string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = m.meta.Answers[strings.TrimSpace(id)].Text
	}
	return out
}

// botHelperAnswer is what a helper answered, kept for the helpers that come
// after it.
type botHelperAnswer struct {
	Text string `json:"text"`
	AtMs int64  `json:"at_ms"`
}

// keepHelperAnswer keeps what a helper answered, under its ID and under the
// ID it waited with.
func (s *Service) keepHelperAnswer(ids []string, text string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.meta.Answers == nil {
		m.meta.Answers = map[string]botHelperAnswer{}
	}
	now := s.currentTime().UnixMilli()
	for _, id := range ids {
		if id != "" {
			m.meta.Answers[id] = botHelperAnswer{Text: agentproto.TruncateRunes(text, botrt.GlanceRunes), AtMs: now}
		}
	}
	for len(m.meta.Answers) > maxHelperAnswers {
		oldest := ""
		for id, a := range m.meta.Answers {
			if oldest == "" || a.AtMs < m.meta.Answers[oldest].AtMs {
				oldest = id
			}
		}
		delete(m.meta.Answers, oldest)
	}
	s.saveBotsNoteLocked("helper")
}

// startWaitingHelpers starts every helper that waited for a place or for
// others, as far as places are free. It runs when a helper ends and on the
// bots' timer.
func (s *Service) startWaitingHelpers() {
	// One at a time: two that looked together would start the same helper
	// twice, and count the free places wrong.
	s.bots.helpers.starting.Lock()
	defer s.bots.helpers.starting.Unlock()
	for {
		m := s.bots
		m.mu.Lock()
		var ready []*botWaitingHelper
		nowMs := s.currentTime().UnixMilli()
		for _, w := range m.meta.Waiting {
			can := w.TryAtMs <= nowMs
			if w.In.Helper != nil {
				for _, id := range w.In.Helper.After {
					if _, done := m.meta.Answers[strings.TrimSpace(id)]; !done {
						can = false
					}
				}
			}
			if can {
				ready = append(ready, w)
			}
		}
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return
		}
		// One bot whose places are taken does not hold up another's work.
		i := slices.IndexFunc(ready, func(w *botWaitingHelper) bool { return s.helperPlaceFree(w.BotID) })
		if i < 0 {
			return
		}
		next := ready[i]
		b, ok := s.Bot(next.BotID)
		chat, _, found := s.store.FindSession(b.ChatSessionID)
		if ok && found {
			s.setOwnEffort(s.bots.ctx, b, chat, next)
		}
		s.dropWaitingHelper(next.ID)
		if !ok || !found {
			continue
		}
		if _, err := s.launchHelper(s.bots.ctx, b, chat, next); err != nil {
			s.diagEvent("agent", "bots.helper_start_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			h := next.In.Helper
			if h != nil && (h.RunID != "" || h.WorkID != "") && nowMs-next.AtMs < helperStartRetryFor.Milliseconds() {
				// The agent may be back in a moment: the work waits for it.
				next.TryAtMs = nowMs + helperStartRetryEvery.Milliseconds()
				m.mu.Lock()
				m.meta.Waiting = append(m.meta.Waiting, next)
				s.saveBotsNoteLocked("helper")
				m.mu.Unlock()
				s.wakeBotEngine()
				continue
			}
			s.keepHelperAnswer([]string{next.ID}, "It could not be started: "+err.Error())
			if h != nil && h.RunID != "" {
				s.finishBotRuns([]string{h.RunID}, agentproto.BotRunFailed, firstLine(err.Error()), "")
			}
			if h != nil && h.WorkID != "" { // nobody waits for it, and it is tried again
				s.ownStepEnded(b, agentproto.WorkEnded{Status: "failed", Summary: err.Error()}, botJob{WorkID: h.WorkID}, false)
				continue
			}
			s.queueBotPost(b, botPost{BotID: b.ID, Title: next.In.Title, Status: "failed", Text: locFailedHelper(b, next.In.Title, err), Quote: next.Quote})
		}
	}
}

// helperStartsAgain reports whether a helper that just failed is tried again
// later instead: one that works for a routine, or takes a step of the bot's own
// work, and whose first message never reached its agent. The agent may be back in a moment, and nobody sits
// there to press Retry. After helperStartRetryFor the failure counts.
func (s *Service) helperStartsAgain(ended agentproto.WorkEnded) bool {
	sess, _, here := s.store.FindSessionAny(ended.SessionID)
	if !here || sess.Helper == nil || sess.Helper.RunID == "" && sess.Helper.WorkID == "" || ended.Status != "failed" || !s.hasQueuedTurns(sess.ID) {
		return false
	}
	nowMs := s.currentTime().UnixMilli()
	began := s.botRunStartedMs(sess.Helper.RunID)
	if own, ok := s.ownPiece(sess.Helper.WorkID); ok {
		began = own.StepMs
	}
	if began == 0 || nowMs-began >= helperStartRetryFor.Milliseconds() {
		return false
	}
	s.registerSessionWakeOnDone(sess.ID, "", ended.Home, ended.Title)
	m := s.bots
	m.mu.Lock()
	if m.meta.Retries == nil {
		m.meta.Retries = map[string]int64{}
	}
	m.meta.Retries[sess.ID] = nowMs + helperStartRetryEvery.Milliseconds()
	s.saveBotsNoteLocked("helper")
	m.mu.Unlock()
	s.wakeBotEngine()
	return true
}

// retryHelperStarts sends the first message of the helpers again whose time
// to try has come.
func (s *Service) retryHelperStarts(now time.Time) {
	m := s.bots
	m.mu.Lock()
	var due []string
	for id, at := range m.meta.Retries {
		if at <= now.UnixMilli() {
			due = append(due, id)
			delete(m.meta.Retries, id)
		}
	}
	if len(due) > 0 {
		s.saveBotsNoteLocked("helper")
	}
	m.mu.Unlock()
	for _, id := range due {
		m.wg.Go(func() { s.drainNextQueuedTurn(id) })
	}
}

func (s *Service) dropWaitingHelper(id string) bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.meta.Waiting)
	m.meta.Waiting = slices.DeleteFunc(m.meta.Waiting, func(w *botWaitingHelper) bool { return w.ID == id })
	if len(m.meta.Waiting) == n {
		return false
	}
	s.saveBotsNoteLocked("helper")
	return true
}

// tellHelperFromBot adds to what a helper does, or has one that ended go on.
func (s *Service) tellHelperFromBot(ctx context.Context, b agentproto.Bot, chat agentproto.Session, in botWorkArgs) (json.RawMessage, error) {
	id, text := strings.TrimSpace(in.ID), strings.TrimSpace(in.Task)
	if id == "" || text == "" {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "give the helper's id, and in task what to tell it"}
	}
	if s.isOwnWork(b.ID, id) {
		return s.tellOwnWork(ctx, b, chat, id, text)
	}
	m := s.bots
	m.mu.Lock()
	for _, w := range m.meta.Waiting {
		if w.ID == id && w.BotID == b.ID {
			w.In.Prompt += "\n\n" + text
			s.saveBotsNoteLocked("helper")
			m.mu.Unlock()
			return json.RawMessage(`{"ok":true,"waiting":true}`), nil
		}
	}
	m.mu.Unlock()
	if !s.isWorkOf(b.ID, id) {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "there is no helper " + id + ". work with action list shows yours"}
	}
	if sess, ok := s.botSession(ctx, id); ok && s.currentTime().UnixMilli()-sess.UpdatedAt > botHelperHearsFor.Milliseconds() {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "that helper ended more than a day ago and no longer knows what it read. Start a new one, and put its answer in the task"}
	}
	raw, _ := json.Marshal(map[string]any{"session_id": id, "prompt": text, "steer": true, "wake_when_done": true})
	if _, err := s.HandleSessionSendMCP(ctx, chat.ID, raw); err != nil {
		return nil, err
	}
	s.markHelperJob(id, b.ID, s.lastAsked(chat))
	return json.RawMessage(`{"ok":true}`), nil
}

// markHelperJob keeps a job that a message woke again counted as a helper.
func (s *Service) markHelperJob(sessionID, botID, quote string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.meta.Jobs[sessionID]
	if job == nil {
		return
	}
	job.Helper = true
	if quote != "" {
		job.Quote = quote
	}
	if sess, _, ok := s.store.FindSessionAny(sessionID); ok && sess.Helper != nil {
		job.Answer, job.About, job.RoutineID, job.RunID, job.WorkID = sess.Helper.Answer, sess.Helper.About, sess.Helper.RoutineID, "", sess.Helper.WorkID
	}
	s.saveBotsNoteLocked("helper")
}

// tellBotHelper is Kong telling a helper something: a message of it came
// back. It works for helpers on this computer.
func (s *Service) tellBotHelper(sessionID, text string) error {
	sess, _, ok := s.store.FindSession(sessionID)
	if !ok || !sess.IsBotWork() || sess.BotHost != "" {
		return errors.New("no such helper here")
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return agentproto.ErrBotNotFound
	}
	if sent, err := s.sendInternalSteer(sessionID, text); err == nil && sent != nil {
		return nil
	}
	s.registerSessionWakeOnDone(sess.ID, "", b.ChatSessionID, sess.Title)
	m := s.bots
	m.mu.Lock()
	if m.meta.Jobs == nil {
		m.meta.Jobs = map[string]*botJob{}
	}
	if m.meta.Jobs[sess.ID] == nil {
		m.meta.Jobs[sess.ID] = &botJob{BotID: b.ID, AtMs: s.currentTime().UnixMilli()}
	}
	m.mu.Unlock()
	s.markHelperJob(sess.ID, b.ID, "")
	ctx, cancel := context.WithTimeout(s.bots.ctx, scheduledTaskDispatchTimeout)
	defer cancel()
	_, _, _, _, err := s.deliverSystemEventTurn(ctx, sessionID, agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceBotFollowup,
		Status: agentproto.SubagentStatusCompleted,
		Title:  "A message of yours came back",
		Body:   strings.ReplaceAll(text, "</kong_system_event>", ""),
	}), agentproto.TurnOptions{}, false, nil)
	return err
}

// stopBotHelper ends a helper, or takes one out of the line.
func (s *Service) stopBotHelper(ctx context.Context, b agentproto.Bot, chat agentproto.Session, id string) (json.RawMessage, error) {
	if s.isOwnWork(b.ID, id) {
		return s.stopOwnWork(chat, id)
	}
	// A helper that is being started right now is stopped once it stands:
	// otherwise its start would write its job down again after the stop.
	s.bots.helpers.settle()
	if own := s.waitingStepOf(id); s.dropWaitingHelper(id) {
		s.keepHelperAnswer([]string{id}, "It was stopped before it started.")
		if own != "" {
			s.ownStepEnded(b, agentproto.WorkEnded{Status: "interrupted"}, botJob{WorkID: own}, false)
		}
		s.notifyBotsChanged()
		return json.RawMessage(`{"ok":true}`), nil
	}
	// One that waited when it was listed may have started since, and is then
	// known by its session.
	id = s.helperStartedAs(id)
	if !s.isWorkOf(b.ID, id) {
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "there is no helper " + id + ". work with action list shows yours"}
	}
	// A helper between turns, or one whose agent has not started yet, has
	// no turn to stop: it only gives up its place.
	if turnID, _ := s.runningTurn(id); turnID != "" {
		raw, _ := json.Marshal(map[string]any{"session_id": id, "action": "stop"})
		if _, err := s.HandleSessionSendMCP(ctx, chat.ID, raw); err != nil {
			// An agent that has no turn to stop, or has gone away, must not
			// keep the place: nobody waits for this helper any more.
			s.diagEvent("agent", "bots.helper_stop_failed", map[string]any{"session_id": id, "error": err.Error()})
		}
	}
	s.helperStopped(b, id)
	return json.RawMessage(`{"ok":true}`), nil
}

// helperStartedAs is the session of the helper that waited as id, or id.
func (s *Service) helperStartedAs(id string) string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for sessionID, job := range m.meta.Jobs {
		if job != nil && job.Helper && job.Was != "" && job.Was == id {
			return sessionID
		}
	}
	return id
}

// helperStopped ends the job of a helper that the bot, or the user from the
// list of helpers, stopped. Nobody is told, since whoever stopped it knows.
// Its place is free, the run it worked for ends, and what it read does not
// count as read.
func (s *Service) helperStopped(b agentproto.Bot, id string) {
	m := s.bots
	m.mu.Lock()
	job := m.meta.Jobs[id]
	if job == nil || !job.Helper {
		m.mu.Unlock()
		return
	}
	gone := *job
	delete(m.meta.Jobs, id)
	delete(m.meta.Retries, id)
	s.saveBotsNoteLocked("job")
	m.mu.Unlock()
	s.ClearQueuedTurns(id)
	s.keepHelperAnswer([]string{id, gone.Was}, "It was stopped before it answered.")
	s.helperEnded(b, agentproto.WorkEnded{SessionID: id, Status: "interrupted"}, gone, false)
	s.notifyBotsChanged()
	s.startWaitingHelpers()
}

// BotHelpers lists the helpers of a bot: those at work, and those that wait.
func (s *Service) BotHelpers(botID string) []agentproto.BotHelperView {
	if s == nil || s.bots == nil {
		return nil
	}
	now := s.currentTime()
	type jobAt struct {
		id  string
		job botJob
	}
	var jobs []jobAt
	var waiting []botWaitingHelper
	m := s.bots
	m.mu.Lock()
	for id, job := range m.meta.Jobs {
		if job.Helper && (botID == "" || job.BotID == botID) {
			jobs = append(jobs, jobAt{id, *job})
		}
	}
	for _, w := range m.meta.Waiting {
		if botID == "" || w.BotID == botID {
			waiting = append(waiting, *w)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(jobs, func(a, b jobAt) int { return int(a.job.AtMs - b.job.AtMs) })
	var out []agentproto.BotHelperView
	for _, j := range jobs {
		v := agentproto.BotHelperView{ID: j.id, BotID: j.job.BotID, About: j.job.About, Answer: j.job.Answer, RoutineID: j.job.RoutineID, StartedMs: j.job.AtMs, State: agentproto.BotHelperWorking, Quote: j.job.Quote}
		if sess, ok := s.botSession(context.Background(), j.id); ok {
			v.About = firstNonEmptyString(v.About, sess.Title)
			if sess.Helper != nil {
				v.Task = sess.Helper.Task
			}
			if at, _, here := s.chatElsewhere(context.Background(), j.id); here {
				v.Computer = at.Name
			}
			switch turnID, ran := s.runningTurn(j.id); {
			case s.botWorkWaits(j.id):
				v.State = agentproto.BotHelperNeedsYou
			case turnID != "":
				v.RanSeconds = int64(ran.Seconds())
			default:
				v.RanSeconds = int64(now.Sub(time.UnixMilli(j.job.AtMs)).Seconds())
			}
		}
		out = append(out, v)
	}
	for _, w := range waiting {
		v := agentproto.BotHelperView{ID: w.ID, BotID: w.BotID, About: w.In.Title, StartedMs: w.AtMs, State: agentproto.BotHelperWaiting, Quote: w.Quote}
		if w.In.Helper != nil {
			v.Task, v.Answer, v.After, v.RoutineID = w.In.Helper.Task, w.In.Helper.Answer, w.In.Helper.After, w.In.Helper.RoutineID
		}
		out = append(out, v)
	}
	return out
}

// TellBotHelper is the agent.bots.work.tell call: the user, or an agent of
// theirs, adds to what a helper does.
func (s *Service) TellBotHelper(ctx context.Context, in agentproto.BotHelperTellInput) error {
	b, chat, err := s.botAndChat(in.BotID)
	if err != nil {
		return err
	}
	_, err = s.tellHelperFromBot(ctx, b, chat, botWorkArgs{ID: in.ID, Task: in.Text})
	return err
}

// StopBotHelper is the agent.bots.work.stop call.
func (s *Service) StopBotHelper(ctx context.Context, in agentproto.BotHelperStopInput) error {
	b, chat, err := s.botAndChat(in.BotID)
	if err != nil {
		return err
	}
	_, err = s.stopBotHelper(ctx, b, chat, strings.TrimSpace(in.ID))
	return err
}

func (s *Service) botAndChat(botID string) (agentproto.Bot, agentproto.Session, error) {
	if s == nil || s.bots == nil {
		return agentproto.Bot{}, agentproto.Session{}, agentproto.ErrBotNotFound
	}
	b, ok := s.Bot(strings.TrimSpace(botID))
	if !ok {
		return agentproto.Bot{}, agentproto.Session{}, agentproto.ErrBotNotFound
	}
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok {
		return agentproto.Bot{}, agentproto.Session{}, ErrSessionNotFound
	}
	return b, chat, nil
}

// projectNamed finds one of the user's projects by its name or ID.
func (s *Service) projectNamed(_ context.Context, name string) (id, host string, err error) {
	name = strings.TrimSpace(name)
	type place struct{ id, host string }
	var found []place
	look := func(projects []agentproto.Project, host string) {
		for _, p := range projects {
			if p.ArchivedAt == nil && !p.IsBotWorkspace() && (p.ID == name || strings.EqualFold(p.Name, name) || strings.EqualFold(filepath.Base(p.OwnRoot()), name)) {
				found = append(found, place{p.ID, host})
			}
		}
	}
	look(s.Index().Projects, "")
	if len(found) == 0 { // the user's other computers have projects too
		for _, c := range s.otherComputers() {
			look(c.Projects, c.HostID)
		}
	}
	switch len(found) {
	case 0:
		return "", "", errors.New("there is no project called " + name + " on the user's computers. Leave it out, and name the folder in the task")
	case 1:
		return found[0].id, found[0].host, nil
	}
	return "", "", errors.New("several projects are called " + name + ". Give the ID of one")
}

// helperAnswerForBot is what a bot reads of a helper's answer: at most 4,000
// characters. A longer one is kept as a file, which another helper can read.
// The path is empty when nothing was cut.
func (s *Service) helperAnswerForBot(b agentproto.Bot, sessionID, answer string) (text, path string) {
	if len([]rune(answer)) <= botrt.GlanceRunes {
		return answer, ""
	}
	path = s.keepBotText(b.ID, botAnswersDir, sessionID, answer)
	head := agentproto.TruncateRunes(answer, botrt.GlanceRunes-400)
	if path == "" {
		return head + "\n(Cut here.)", ""
	}
	return fmt.Sprintf("%s\n(Cut here. The whole answer has %d characters and is in %s. A helper can read it.)", head, len([]rune(answer)), path), path
}

// keepBotText writes a long text into the bot's folder and returns its path.
func (s *Service) keepBotText(botID, dir, name, text string) string {
	root, err := s.bots.files.dir(botID)
	if err != nil {
		return ""
	}
	folder := filepath.Join(root, dir)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return ""
	}
	path := filepath.Join(folder, strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' {
			return '-'
		}
		return r
	}, name)+".md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		return ""
	}
	return path
}

// helperVoice is the bot's character in a few lines, for a helper that
// writes in its name.
func (s *Service) helperVoice(b agentproto.Bot) string {
	soul, _ := s.botFileText(b.ID, agentproto.BotFileSoul)
	return botpersona.Voice(b.Name, soul, botVoiceRunes)
}

// helperNext says what follows the start of a helper, so that the chat ends
// its turn: nothing there has to wait or look.
func helperNext(answer string) string {
	if answer == agentproto.BotHelperAnswerBot {
		return "Kong starts a new turn of yours with its answer when it is done. There is nothing to wait for: end this turn."
	}
	return "It answers the user itself when it is done. There is nothing to wait for: end this turn."
}

// locFailedHelper says in the bot's language that a helper could not start.
func locFailedHelper(b agentproto.Bot, title string, err error) string {
	return locales.In(b.Language).BotsJobFailed(title, agentproto.TruncateRunes(firstLine(err.Error()), maxBotFailRunes))
}

// helperEnded runs what follows from the end of a helper besides its answer:
// what it read counts as read when it ended well, the run of a routine it
// worked for ends, and the bot's own work it took a step of goes on.
func (s *Service) helperEnded(b agentproto.Bot, ended agentproto.WorkEnded, job botJob, well bool) {
	s.settleHelperPlaces(b, ended.SessionID, job, well)
	if job.RunID != "" {
		status, errText := agentproto.BotRunSucceeded, ""
		switch {
		case well:
		case ended.Lost:
			status, errText = agentproto.BotRunFailed, agentproto.BotRunErrRestart
		default:
			status, errText = agentproto.BotRunFailed, firstNonEmptyString(firstLine(ended.Summary), agentproto.BotRunErrStopped)
		}
		s.finishBotRuns([]string{job.RunID}, status, errText, ended.SessionID)
	}
	if job.WorkID != "" {
		s.ownStepEnded(b, ended, job, well)
	}
}
