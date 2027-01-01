//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// Asks (docs/specs/hive.md 5): a session_start or session_send with
// wake_when_done is an ask. The asker ends its turn, and Kong wakes it with
// the answer, the last message of the turn the ask started, once the
// answerer has nothing of its own left to wait for. Asks sent in one turn
// wake the asker once. One message from the person leads to at most askLimit
// asks: each ask lends its answerer half of what is left, and what the
// answerer does not use comes back.
//
// An ask to a chat on another computer is kept on both. The answerer's
// computer settles it like one of its own and sends the answer as a note
// (docs/specs/chat-home.md 7).
const (
	askLimit       = 20
	askAnswerRunes = 4000
	asksConfigKey  = "agent.asks"
)

// Ask states.
const (
	askPending   = "pending"
	askAnswered  = "answered"
	askFailed    = "failed"
	askWithdrawn = "withdrawn"
)

// ErrNoAsksLeft refuses an ask once the person's request has used its asks.
var ErrNoAsksLeft = errors.New("this request has used all of its " + strconv.Itoa(askLimit) + " asks: stop here, and tell the person what you have and what is still open")

type askRecord struct {
	ID        string `json:"id"`
	Tree      string `json:"tree"`
	Asker     string `json:"asker"`
	AskerTurn string `json:"asker_turn,omitempty"`
	Answerer  string `json:"answerer,omitempty"`
	Title     string `json:"title,omitempty"` // the answerer's, when asked
	Lent      int    `json:"lent"`
	State     string `json:"state"`
	Result    string `json:"result,omitempty"`
	// Sent: the message is with the answerer; Started: a turn of the
	// answerer has read it.
	Sent      bool  `json:"sent,omitempty"`
	Started   bool  `json:"started,omitempty"`
	Delivered bool  `json:"delivered,omitempty"`
	Check     bool  `json:"check,omitempty"` // Have another agent check
	CreatedMs int64 `json:"created_ms"`
	// AskerDevice is the computer of an asker elsewhere, which knows this ask
	// as LentID.
	AskerDevice string `json:"asker_device,omitempty"`
	LentID      string `json:"lent_id,omitempty"`
	// AnswererDevice is the computer of an answerer elsewhere. LoanOut is set
	// until it says what is left of the loan.
	AnswererDevice string `json:"answerer_device,omitempty"`
	LoanOut        bool   `json:"loan_out,omitempty"`
}

// askBudget is what a session may still ask within one request of the
// person. A session without one starts a new request when it asks.
type askBudget struct {
	Tree string `json:"tree"`
	Left int    `json:"left"`
	Ask  string `json:"ask,omitempty"` // the ask this session is answering
}

type askDoc struct {
	Seq     uint64                `json:"seq"`
	Asks    []*askRecord          `json:"asks,omitempty"`
	Budgets map[string]*askBudget `json:"budgets,omitempty"`
}

type askRegistry struct {
	mu      sync.Mutex
	loaded  bool
	seq     uint64
	asks    map[string]*askRecord
	budgets map[string]*askBudget
}

// asksLocked loads the registry on first use. Callers hold s.sched.asks.mu.
func (s *Service) asksLocked() *askRegistry {
	r := &s.sched.asks
	if r.loaded {
		return r
	}
	r.loaded = true
	r.asks = map[string]*askRecord{}
	r.budgets = map[string]*askBudget{}
	var doc askDoc
	if s.readConfigJSON(asksConfigKey, &doc) {
		r.seq = doc.Seq
		for _, a := range doc.Asks {
			if a != nil && a.ID != "" {
				r.asks[a.ID] = a
			}
		}
		for id, b := range doc.Budgets {
			if b != nil {
				r.budgets[id] = b
			}
		}
	}
	return r
}

// saveAsksLocked keeps what is still open: pending asks and answers not yet
// brought back.
func (s *Service) saveAsksLocked() {
	r := s.asksLocked()
	doc := askDoc{Seq: r.seq, Budgets: r.budgets}
	for _, a := range r.asks {
		if a.open() {
			doc.Asks = append(doc.Asks, a)
		}
	}
	slices.SortFunc(doc.Asks, func(a, b *askRecord) int { return strings.Compare(a.ID, b.ID) })
	_ = s.writeConfigJSON(asksConfigKey, doc)
}

// open reports whether an ask still has something to do.
func (a *askRecord) open() bool {
	return a.State == askPending || !a.Delivered || a.LoanOut
}

// mayAsk reports whether a session's wake_when_done is an ask: root sessions
// and room members ask; a bot's sessions report back the way bots do.
func mayAsk(sess agentproto.Session) bool {
	return sess.BotID == "" && !sess.IsBotChat() && !sess.IsHiddenChild()
}

// beginAsk takes one ask from the caller's request and lends the answerer
// half of what is left. The answerer is named once its session exists. A
// check is the person's own request, so it starts a new one.
func (s *Service) beginAsk(caller agentproto.Session, check bool) (*askRecord, error) {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	r := s.asksLocked()
	b := r.budgets[caller.ID]
	if b == nil || check {
		r.seq++
		b = &askBudget{Tree: "req-" + strconv.FormatUint(r.seq, 10), Left: askLimit}
		r.budgets[caller.ID] = b
	}
	if b.Left < 1 {
		return nil, ErrNoAsksLeft
	}
	b.Left--
	lent := b.Left / 2
	b.Left -= lent
	r.seq++
	a := &askRecord{
		ID:        "ask-" + strconv.FormatUint(r.seq, 10),
		Tree:      b.Tree,
		Asker:     caller.ID,
		AskerTurn: s.ActiveTurnID(caller.ID),
		Lent:      lent,
		State:     askPending,
		Check:     check,
		CreatedMs: s.currentTime().UnixMilli(),
	}
	r.asks[a.ID] = a
	s.saveAsksLocked()
	return cloneAsk(a), nil
}

// beginAskFor begins the ask of a caller, or takes over the one that comes
// with a caller on another computer.
func (s *Service) beginAskFor(ctx context.Context, caller agentproto.Session) (*askRecord, error) {
	from := callFromElsewhere(ctx)
	if from == nil {
		return s.beginAsk(caller, false)
	}
	if from.Ask == nil || from.Ask.ID == "" {
		return nil, errors.New("the ask did not come with the message")
	}
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	r := s.asksLocked()
	a := &askRecord{
		ID:          from.Ask.ID + "@" + from.Device,
		Tree:        from.Ask.Tree + "@" + from.Device,
		Asker:       caller.ID,
		AskerDevice: from.Device,
		LentID:      from.Ask.ID,
		Lent:        from.Ask.Lent,
		State:       askPending,
		Check:       from.Ask.Check,
		CreatedMs:   s.currentTime().UnixMilli(),
	}
	r.asks[a.ID] = a
	s.saveAsksLocked()
	return cloneAsk(a), nil
}

// askElsewhere names a chat on another computer as the answerer of an ask,
// and returns the ask as it goes there.
func (s *Service) askElsewhere(askID, device string) *agentproto.LentAsk {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	a := s.asksLocked().asks[askID]
	if a == nil {
		return nil
	}
	a.AnswererDevice, a.LoanOut = device, true
	s.saveAsksLocked()
	return &agentproto.LentAsk{ID: a.ID, Tree: a.Tree, Lent: a.Lent, Check: a.Check}
}

// applyAskAnswered brings an answer from another computer to its asker. An ask
// that is gone, or was answered before, stays as it is.
func (s *Service) applyAskAnswered(_ context.Context, from string, in agentproto.AskAnswered) error {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	a := r.asks[in.AskID]
	if a == nil || a.AnswererDevice != from || !a.LoanOut {
		s.sched.asks.mu.Unlock()
		return nil
	}
	a.LoanOut = false
	r.giveBack(a, in.Unused)
	if a.State == askPending {
		a.State, a.Result = in.State, strings.TrimSpace(in.Result)
	}
	asker := a.Asker
	s.pruneAsksLocked()
	s.saveAsksLocked()
	s.sched.asks.mu.Unlock()
	s.deliverAskAnswers(asker)
	return nil
}

// giveBack returns to the asker what its answerer did not use of the loan.
func (r *askRegistry) giveBack(a *askRecord, unused int) {
	if b := r.budgets[a.Asker]; b != nil && b.Tree == a.Tree {
		b.Left += unused
	}
}

func cloneAsk(a *askRecord) *askRecord {
	cp := *a
	return &cp
}

// askRef is what a message carries to say which ask it is.
func askRef(a *askRecord) string {
	if a == nil {
		return ""
	}
	return a.ID
}

// askTo names who answers an ask, before its message goes out: the turn
// that reads it may start at once.
func (s *Service) askTo(askID, answererID, title string) {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	if a := s.asksLocked().asks[askID]; a != nil {
		a.Answerer, a.Title = answererID, strings.TrimSpace(title)
		s.saveAsksLocked()
	}
}

// askSent records that an ask's message is with its answerer.
func (s *Service) askSent(askID string) {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	if a := s.asksLocked().asks[askID]; a != nil {
		a.Sent = true
		s.saveAsksLocked()
	}
}

// failAsk ends an ask that cannot reach its answerer.
func (s *Service) failAsk(askID, why string) {
	s.sched.asks.mu.Lock()
	a := s.asksLocked().asks[askID]
	if a == nil || a.State != askPending {
		s.sched.asks.mu.Unlock()
		return
	}
	s.resolveAskLocked(a, askFailed, why)
	asker := a.Asker
	s.sched.asks.mu.Unlock()
	s.deliverAskAnswers(asker)
}

// cancelAsk takes back an ask whose message never left: the asker gets
// its ask and the loan back.
func (s *Service) cancelAsk(askID string) {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	r := s.asksLocked()
	a := r.asks[askID]
	if a == nil {
		return
	}
	delete(r.asks, askID)
	r.giveBack(a, 1+a.Lent)
	s.saveAsksLocked()
}

// noteAskTurnStarted runs as any turn starts. A turn carrying an ask works
// within that ask's loan; a message from the person starts a new request.
func (s *Service) noteAskTurnStarted(sessionID, origin string, refs []string) {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	changed := false
	for _, ref := range refs {
		a := r.asks[ref]
		if a == nil || a.Answerer != "" && a.Answerer != sessionID || a.State != askPending || a.Started {
			continue
		}
		// A new session's first turn may start before it is named.
		a.Answerer, a.Started = sessionID, true
		r.budgets[sessionID] = &askBudget{Tree: a.Tree, Left: a.Lent, Ask: a.ID}
		changed = true
	}
	if !changed && origin == TurnOriginUser {
		if _, ok := r.budgets[sessionID]; ok {
			delete(r.budgets, sessionID)
			changed = true
		}
	}
	if changed {
		s.saveAsksLocked()
	}
	s.sched.asks.mu.Unlock()
	// A new turn means the one before it ended: its answers may go back now.
	s.deliverAskAnswers(sessionID)
}

// RenewAsks starts a new request for a session the person spoke to outside
// its chat, as in a room.
func (s *Service) RenewAsks(sessionID string) {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	r := s.asksLocked()
	if _, ok := r.budgets[sessionID]; ok {
		delete(r.budgets, sessionID)
		s.saveAsksLocked()
	}
}

// noteAskSessionIdle runs when a session's turn settles with nothing queued.
// The asks it answers end with this turn's last message, unless it still
// waits for answers of its own; then the turn that brings them back answers.
func (s *Service) noteAskSessionIdle(sessionID, status, lastMessage string) {
	status = normalizeWakeStatus(status)
	if status == "completed" && strings.TrimSpace(lastMessage) == "" && s.answersAsk(sessionID) {
		if sess, _, ok := s.store.FindSessionAny(sessionID); ok {
			lastMessage = s.wakeSummaryFallback(sess, status)
		}
	}
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	// It waits while its own asks are out, or back but not yet brought to it.
	waiting := false
	for _, a := range r.asks {
		if a.Asker == sessionID && (a.State == askPending || !a.Delivered && a.State != askWithdrawn) {
			waiting = true
			break
		}
	}
	queued := s.hasQueuedTurns(sessionID)
	var askers []string
	for _, a := range r.asks {
		if a.Answerer != sessionID || a.State != askPending {
			continue
		}
		why := strings.TrimSpace(lastMessage)
		if why == "" || status == "completed" {
			why = "its turn " + status
		}
		switch {
		case a.Started && status == "completed" && !waiting:
			s.resolveAskLocked(a, askAnswered, lastMessage)
		case a.Started && status != "completed":
			s.resolveAskLocked(a, askFailed, why)
		case a.Sent && !a.Started && !queued && !s.hasActiveOrStartingTurn(sessionID) && !s.hasActiveWorktreeLaunch(sessionID):
			if status == "completed" {
				why = "the message was dropped before it was read"
			}
			s.resolveAskLocked(a, askFailed, why)
		default:
			continue
		}
		askers = append(askers, a.Asker)
	}
	s.sched.asks.mu.Unlock()
	askers = append(askers, sessionID) // its own turn ended too
	slices.Sort(askers)
	for _, id := range slices.Compact(askers) {
		s.deliverAskAnswers(id)
	}
}

// answersAsk reports whether a turn of the session has read an ask it has
// not answered yet.
func (s *Service) answersAsk(sessionID string) bool {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	for _, a := range s.asksLocked().asks {
		if a.Answerer == sessionID && a.State == askPending && a.Started {
			return true
		}
	}
	return false
}

// noteAskSetupEnded settles an ask to a new copy whose setup ended before
// the ask named it: the setup's own report came too early to count.
func (s *Service) noteAskSetupEnded(sessionID string) {
	if s.wt.worktreeSetupTracker == nil {
		return
	}
	snap := s.wt.worktreeSetupTracker.Get(sessionID)
	if snap == nil {
		return
	}
	switch snap.Phase {
	case agentproto.WorktreeSetupPhaseFailed:
		s.noteAskSessionIdle(sessionID, "failed", snap.Error)
	case agentproto.WorktreeSetupPhaseCancelled:
		s.noteAskSessionIdle(sessionID, "interrupted", "Worktree setup cancelled.")
	}
}

// resolveAskLocked gives an ask its result and the asker back what the
// answerer did not use of its loan. The answer to an asker elsewhere leaves
// here.
func (s *Service) resolveAskLocked(a *askRecord, state, result string) {
	r := s.asksLocked()
	a.State, a.Result = state, strings.TrimSpace(result)
	unused := 0
	if b := r.budgets[a.Answerer]; b != nil && b.Ask == a.ID {
		unused = b.Left
		// Spent: what wakes it later is still part of this request, until
		// the person speaks to it.
		r.budgets[a.Answerer] = &askBudget{Tree: a.Tree}
	} else if !a.Started {
		unused = a.Lent
	}
	switch {
	case a.AskerDevice != "":
		s.sendAnswerLocked(a, unused)
	case !a.LoanOut: // the answerer's computer says what is left
		r.giveBack(a, unused)
	}
	s.saveAsksLocked()
}

// sendAnswerLocked sends the end of an ask to the asker's computer. One that
// could not be noted down goes out after the next start.
func (s *Service) sendAnswerLocked(a *askRecord, unused int) {
	// One more than an answer shows, so the asker's computer sees it was cut.
	result := a.Result
	if runes := []rune(result); len(runes) > askAnswerRunes {
		result = string(runes[:askAnswerRunes+1])
	}
	err := s.sendPeerNote(a.AskerDevice, agentproto.PeerNoteAskAnswered, agentproto.AskAnswered{AskID: a.LentID, State: a.State, Result: result, Unused: unused})
	if err != nil {
		s.diagEvent("agent", "ask.answer_not_sent", map[string]any{"session_id": a.Answerer, "error": err.Error()})
	}
	a.Delivered = err == nil
}

// withdrawAsks ends the asker's asks to answerer: the asker stopped it.
func (s *Service) withdrawAsks(askerID, answererID string) {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	for _, a := range r.asks {
		if a.Asker == askerID && a.Answerer == answererID && a.State == askPending {
			s.resolveAskLocked(a, askWithdrawn, "")
		}
	}
	s.sched.asks.mu.Unlock()
	s.deliverAskAnswers(askerID)
}

// asksSessionGone ends what an archived or deleted session asked or was
// asked: its own asks are withdrawn, and asks to it fail.
func (s *Service) asksSessionGone(sessionID, why string) {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	var askers []string
	for _, a := range r.asks {
		switch {
		case a.Asker == sessionID && a.State == askPending:
			s.resolveAskLocked(a, askWithdrawn, "")
			a.Delivered = true
		case a.Asker == sessionID:
			a.Delivered = true
		case a.Answerer == sessionID && a.State == askPending:
			s.resolveAskLocked(a, askFailed, why)
			askers = append(askers, a.Asker)
		}
	}
	delete(r.budgets, sessionID)
	s.pruneAsksLocked()
	s.saveAsksLocked()
	s.sched.asks.mu.Unlock()
	slices.Sort(askers)
	for _, id := range slices.Compact(askers) {
		s.deliverAskAnswers(id)
	}
}

// FailAsksTo fails every ask waiting on a session that cannot answer, such
// as a room member whose computer stayed out of reach (docs/specs/hive.md
// 4.9). The session's own asks stay as they are.
func (s *Service) FailAsksTo(sessionID, why string) {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	var askers []string
	for _, a := range r.asks {
		if a.Answerer == sessionID && a.State == askPending {
			s.resolveAskLocked(a, askFailed, why)
			askers = append(askers, a.Asker)
		}
	}
	if len(askers) == 0 {
		s.sched.asks.mu.Unlock()
		return
	}
	s.pruneAsksLocked()
	s.saveAsksLocked()
	s.sched.asks.mu.Unlock()
	slices.Sort(askers)
	for _, id := range slices.Compact(askers) {
		s.deliverAskAnswers(id)
	}
}

// hasPendingAsks reports whether a session waits for answers: asks still
// out, or answers on their way back to it.
func (s *Service) hasPendingAsks(sessionID string) bool {
	s.sched.asks.mu.Lock()
	defer s.sched.asks.mu.Unlock()
	for _, a := range s.asksLocked().asks {
		if a.Asker == sessionID && (a.State == askPending || !a.Delivered && a.State != askWithdrawn) {
			return true
		}
	}
	return false
}

func (s *Service) pruneAsksLocked() {
	r := s.asksLocked()
	for id, a := range r.asks {
		if !a.open() {
			delete(r.asks, id)
		}
	}
}

// deliverAskAnswers wakes an asker with the answers its ended turns are
// owed: once for the asks one turn sent, when all are back or one failed.
// Withdrawn asks alone wake nobody: the asker withdrew them.
func (s *Service) deliverAskAnswers(askerID string) {
	active := s.ActiveTurnID(askerID)
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	groups := map[string][]*askRecord{}
	for _, a := range r.asks {
		if a.Asker == askerID && a.AskerDevice == "" && !a.Delivered && (a.AskerTurn == "" || a.AskerTurn != active) {
			groups[a.AskerTurn] = append(groups[a.AskerTurn], a)
		}
	}
	var wakes []string
	for _, group := range groups {
		slices.SortFunc(group, func(a, b *askRecord) int { return cmpAskID(a.ID, b.ID) })
		var done []*askRecord
		allBack, failed := true, false
		for _, a := range group {
			if a.State == askPending {
				allBack = false
				continue
			}
			failed = failed || a.State == askFailed
			done = append(done, a)
		}
		if len(done) == 0 || !allBack && !failed {
			continue
		}
		for _, a := range done {
			a.Delivered = true
		}
		if prompt := askWakePrompt(done); prompt != "" {
			wakes = append(wakes, prompt)
		}
	}
	if len(groups) > 0 {
		s.pruneAsksLocked()
		s.saveAsksLocked()
	}
	s.sched.asks.mu.Unlock()
	for _, prompt := range wakes {
		s.deliverAskWake(askerID, prompt)
	}
}

func cmpAskID(a, b string) int {
	na, _ := strconv.ParseUint(strings.TrimPrefix(a, "ask-"), 10, 64)
	nb, _ := strconv.ParseUint(strings.TrimPrefix(b, "ask-"), 10, 64)
	switch {
	case na < nb:
		return -1
	case na > nb:
		return 1
	}
	return 0
}

// askWakePrompt is the one wake that brings a group's answers back.
func askWakePrompt(asks []*askRecord) string {
	var b strings.Builder
	status, check := agentproto.SubagentStatusCompleted, false
	shown := 0
	for _, a := range asks {
		if a.State == askWithdrawn {
			continue
		}
		shown++
		name := firstNonEmptyString(a.Title, a.Answerer)
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		switch a.State {
		case askAnswered:
			fmt.Fprintf(&b, "%s answered:\n%s", name, cutAnswer(a.Result, a.Answerer))
		case askFailed:
			status = "failed"
			fmt.Fprintf(&b, "%s did not answer: %s", name, firstNonEmptyString(a.Result, "it failed"))
		}
		if a.Answerer != "" {
			fmt.Fprintf(&b, "\n(session_read(session_id=%q) has its whole conversation.)", a.Answerer)
		}
		check = check || a.Check
	}
	if shown == 0 {
		return ""
	}
	title := firstNonEmptyString(asks[0].Title, asks[0].Answerer)
	if shown > 1 {
		title = strconv.Itoa(shown) + " answers"
	}
	if check {
		b.WriteString("\n\nThe person asked for this check. Tell them what it found and what you make of it.")
	}
	env := agentproto.SystemEventEnvelope{
		Kind:   agentproto.TurnItemSourceSessionWake,
		Status: status,
		Title:  title,
		Detail: status,
		Body:   b.String(),
	}
	if shown == 1 {
		for _, a := range asks {
			if a.State != askWithdrawn {
				env.SourceSessionID = a.Answerer
				if line := truncateRunes(firstLine(a.Result), 200); line != "" {
					env.Detail = line // answers lead with the point
				}
			}
		}
	}
	return agentproto.FormatSystemEventPrompt(env)
}

// cutAnswer keeps an answer to askAnswerRunes, saying where the rest is.
func cutAnswer(text, sessionID string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "(no message)"
	}
	runes := []rune(text)
	if len(runes) <= askAnswerRunes {
		return text
	}
	return string(runes[:askAnswerRunes]) + fmt.Sprintf("\n[cut at %d characters; session_read(session_id=%q) has the rest]", askAnswerRunes, sessionID)
}

// deliverAskWake wakes the asker, now or after its current turn.
func (s *Service) deliverAskWake(askerID, prompt string) {
	s.deliverToChat(askerID, prompt, false)
}

// deliverToChat brings a notice to a chat that rests, or to one at work after
// its turn. With steer it joins the running turn instead, unless that turn
// itself waits for the user.
func (s *Service) deliverToChat(askerID, prompt string, steer bool) {
	if s.closed.Load() {
		return
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		for attempt := 0; attempt <= len(sessionWakeRetryDelays); attempt++ {
			if ctx.Err() != nil || s.closed.Load() {
				return
			}
			if asker, _, ok := s.store.FindSession(askerID); !ok || asker.ArchivedAt != nil {
				return
			}
			_, eventID, _, _, err := s.deliverSystemEventTurn(ctx, askerID, prompt, agentproto.TurnOptions{Translation: agentproto.TranslationSkip}, false, nil)
			if err == nil && steer && eventID != "" && !s.WaitsOnUser(askerID) {
				if _, sErr := s.SteerQueuedTurn(ctx, askerID, eventID); sErr != nil {
					s.diagEvent("agent", "notice.steer_failed", map[string]any{"session_id": askerID, "error": sErr.Error()})
				}
			}
			if err == nil || errors.Is(err, ErrSessionNotFound) {
				return
			}
			s.diagEvent("agent", "ask.wake_failed", map[string]any{"session_id": askerID, "attempt": attempt + 1, "error": err.Error()})
			if attempt < len(sessionWakeRetryDelays) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(sessionWakeRetryDelays[attempt]):
				}
			}
		}
	}()
}

// reconcileAsks settles, after a restart, the asks whose answers were lost
// with it: a message that was still queued, or a turn the restart stopped.
func (s *Service) reconcileAsks() {
	s.sched.asks.mu.Lock()
	r := s.asksLocked()
	var askers, idle, restarted []string
	for _, a := range r.asks {
		switch {
		case a.State != askPending && a.AskerDevice != "" && !a.Delivered:
			s.sendAnswerLocked(a, 0)
			continue
		case a.State != askPending:
			if !a.Delivered {
				askers = append(askers, a.Asker)
			}
			continue
		case a.AnswererDevice != "" && a.Sent:
			continue // that computer says how it ends
		case a.AnswererDevice != "":
			s.resolveAskLocked(a, askFailed, "Kong restarted before the message was sent")
			askers = append(askers, a.Asker)
			continue
		}
		ans, _, ok := s.store.FindSession(a.Answerer)
		switch {
		case a.Answerer == "" || !ok || ans.ArchivedAt != nil:
			s.resolveAskLocked(a, askFailed, "its session is gone")
		case !a.Started:
			s.resolveAskLocked(a, askFailed, "Kong restarted before the message was read")
		case ans.Status == "interrupted" && ans.InterruptedByRestart:
			restarted = append(restarted, ans.ID) // it may still be resumed
			continue
		case ans.Status == "interrupted" || ans.Status == "error":
			s.resolveAskLocked(a, askFailed, firstNonEmptyString(strings.TrimSpace(ans.LastError), "its turn "+ans.Status))
		case ans.Status == "idle":
			idle = append(idle, ans.ID)
			continue
		default:
			continue
		}
		askers = append(askers, a.Asker)
	}
	s.sched.asks.mu.Unlock()
	slices.Sort(idle)
	for _, id := range slices.Compact(idle) {
		if sess, _, ok := s.store.FindSession(id); ok {
			s.noteAskSessionIdle(id, "completed", s.wakeSummaryFallback(sess, "completed"))
		}
	}
	slices.Sort(restarted)
	for _, id := range slices.Compact(restarted) {
		s.failAskIfNotResumed(id)
	}
	slices.Sort(askers)
	for _, id := range slices.Compact(askers) {
		s.deliverAskAnswers(id)
	}
}

// failAskIfNotResumed gives an answerer the restart stopped the same grace
// as a child it interrupted: unless it is working again by then, its asks
// fail.
func (s *Service) failAskIfNotResumed(sessionID string) {
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		timer := time.NewTimer(sessionWakeRestartGrace)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if s.closed.Load() || ctx.Err() != nil {
			return
		}
		latest, _, ok := s.store.FindSession(sessionID)
		if ok && (latest.Status != "interrupted" || !latest.InterruptedByRestart) {
			return
		}
		if s.hasActiveOrStartingTurn(sessionID) || s.hasQueuedTurns(sessionID) {
			return
		}
		s.noteAskSessionIdle(sessionID, "interrupted", "Kong restarted while it was answering, and it did not resume")
	}()
}

// CheckReply is Have another agent check: the session asks another agent to
// check its last reply, and tells the person what came back. The checker
// works in the session's permission mode. Without a
// choice, the checker is an agent of a different engine on this computer, or
// the session's own agent when there is no other.
func (s *Service) CheckReply(ctx context.Context, sessionID string, choice *agentproto.ExecutionProfile) (_ agentproto.Session, err error) {
	sess, _, ok := s.store.FindSession(strings.TrimSpace(sessionID))
	if !ok {
		return agentproto.Session{}, ErrSessionNotFound
	}
	if !mayAsk(sess) {
		return agentproto.Session{}, fmt.Errorf("%w: this session cannot ask another agent", ErrCapabilityDenied)
	}
	var sel agentproto.ExecutionProfile
	if choice != nil && (strings.TrimSpace(choice.Driver) != "" || strings.TrimSpace(choice.ProviderInstanceID) != "") {
		sel = choice.Clone()
	} else {
		sel = s.otherAgent(ctx, sess.EffectiveUserSelection())
	}
	ask, err := s.beginAsk(sess, true)
	if err != nil {
		return agentproto.Session{}, err
	}
	defer func() {
		if err != nil {
			s.cancelAsk(ask.ID)
		}
	}()
	name := firstNonEmptyString(strings.TrimSpace(sess.Title), sess.ID)
	checker, _, err := s.CreateSessionWithContext(ctx, agentproto.CreateSessionOptions{
		ProjectID:     sess.ProjectID,
		ProjectHost:   sess.ProjectHost,
		Title:         truncateRunes("Check: "+name, 60),
		RuntimeMode:   sess.RuntimeModeFor(""),
		UserSelection: &sel,
		Lineage:       &agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: sess.ID, ReportsBack: true},
	})
	if err != nil {
		return agentproto.Session{}, err
	}
	s.askTo(ask.ID, checker.ID, checker.Title)
	prompt := agentproto.FormatSystemEventPrompt(agentproto.SystemEventEnvelope{
		Kind:            agentproto.TurnItemSourceSessionHandoff,
		Status:          agentproto.SubagentStatusCompleted,
		Title:           checker.Title,
		SourceSessionID: sess.ID,
		Detail:          name,
		Ref:             ask.ID,
		Body: fmt.Sprintf("The person asked you to check the last reply of the session %q. Read it with session_read(session_id=%q), "+
			"then check it against the files, commands, and facts it relies on. Do not change anything.\n\n"+
			"Start with one line that says whether it holds up. Then list what is wrong, missing, or unproven, with the evidence for each.", name, sess.ID),
	})
	if _, err = s.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: checker.ID, Prompt: prompt, SkipTranslation: true}); err != nil {
		return agentproto.Session{}, err
	}
	s.askSent(ask.ID)
	if latest, _, ok := s.store.FindSessionAny(checker.ID); ok {
		return latest, nil
	}
	return checker, nil
}
