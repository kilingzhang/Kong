//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botinterests"
	"kong/internal/agentsvc/botownwork"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/kongdb"
)

// Work a bot carries on of its own accord. The bots' loop takes it on without
// a model deciding whether to: it starts the next step of what is due, or has
// a bot look for something to take further. A step is a helper that begins
// with where the work stands; what it says with keep is what the next one
// begins with. The user hears of it once, when they have something in hand.
// The rules are botownwork's; docs/specs/bot-initiative.md 4 has the behavior.

const (
	ownWorkEffort = "medium" // choosing well decides whether any of it is worth it
	ownWorkLimit  = 10 * time.Minute
	ownWorkRetry  = 10 * time.Minute
	ownWorkTries  = 3
	// ownWorkID is what the ID of a piece of work begins with.
	ownWorkID = "own"
	// ownWorkDir holds what the steps write, a folder for each piece.
	ownWorkDir = "own-work"
	// ownWorkEcho is how long after its end Kong looks how the user took it.
	ownWorkEcho = 14 * 24 * time.Hour
	// ownWorkShown is how long work that is over stays on the bot's desk, and
	// maxOwnWorkLines how much of it there is.
	ownWorkShown    = 7 * 24 * time.Hour
	maxOwnWorkLines = 6
	// What the look for work is told of the user's sessions.
	maxGoingLines = 30
	goingFor      = 3 * 24 * time.Hour
	maxLookFile   = 1500 // runes of each of the bot's files
)

// botOwnWork is the work the bots of this computer carry on. The manager's
// lock guards it.
type botOwnWork struct {
	pieces map[string]*agentproto.OwnWork // by ID
	lookAt time.Time                      // when the loop looks at it next
	takes  sync.Mutex                     // one bot at a time takes an interest up; taken before the manager's lock
	// copying is held while a copy of a project is made, committed in, or
	// removed; taken before the manager's lock.
	copying sync.Mutex
}

// botOwnLook is where a bot stands with looking for work.
type botOwnLook struct {
	AtMs int64 `json:"at_ms,omitempty"`
	// Mark tells the list it was last asked about, with the day.
	Mark    string `json:"mark,omitempty"`
	Nothing string `json:"nothing,omitempty"`
	Tries   int    `json:"tries,omitempty"`
	Error   string `json:"error,omitempty"`

	busy  bool
	retry time.Time
}

func (s *Service) loadOwnWork() {
	rows, err := s.db.ListOwnWork()
	if err != nil {
		s.diagEvent("agent", "bots.own_work_load_failed", map[string]any{"error": err.Error()})
	}
	pieces := map[string]*agentproto.OwnWork{}
	for _, r := range rows {
		var w agentproto.OwnWork
		if json.Unmarshal([]byte(r.DataJSON), &w) == nil && w.ID == r.ID {
			pieces[w.ID] = &w
		}
	}
	s.bots.mu.Lock()
	s.bots.own.pieces = pieces
	s.bots.mu.Unlock()
}

// saveOwnWorkLocked keeps a piece of work and forgets those that were over
// long ago. Callers hold m.mu.
func (s *Service) saveOwnWorkLocked(w *agentproto.OwnWork) {
	own := &s.bots.own
	if own.pieces == nil {
		own.pieces = map[string]*agentproto.OwnWork{}
	}
	own.pieces[w.ID] = w
	var drop []string
	old := s.currentTime().Add(-botownwork.Kept).UnixMilli()
	for id, x := range own.pieces {
		if !x.GoesOn() && x.EndMs < old {
			drop = append(drop, id)
			delete(own.pieces, id)
		}
	}
	own.lookAt = time.Time{}
	if s.db == nil {
		return
	}
	raw, _ := json.Marshal(w)
	if err := s.db.PutOwnWork(kongdb.OwnWorkRow{ID: w.ID, BotID: w.BotID, MadeMs: w.MadeMs, DataJSON: string(raw)}, drop); err != nil {
		s.diagEvent("agent", "bots.own_work_save_failed", map[string]any{"bot_id": w.BotID, "error": err.Error()})
	}
}

// changeOwnWork changes a piece of work, keeps it, and tells every computer
// what the list of interests says about it. change reports whether it did
// anything.
func (s *Service) changeOwnWork(id string, change func(w *agentproto.OwnWork) bool) (agentproto.OwnWork, bool) {
	m := s.bots
	m.mu.Lock()
	w := m.own.pieces[id]
	if w == nil {
		m.mu.Unlock()
		return agentproto.OwnWork{}, false
	}
	next := w.Clone()
	if !change(&next) {
		m.mu.Unlock()
		return next, false
	}
	s.saveOwnWorkLocked(&next)
	m.mu.Unlock()
	s.listOwnWork(next)
	s.wakeBotEngine()
	return next, true
}

// listOwnWork writes a piece of work into the interest it is for, which
// keeps that interest from every other bot of the user while it goes on.
func (s *Service) listOwnWork(w agentproto.OwnWork) {
	l, err := s.interests()
	if err == nil {
		now := s.currentTime()
		it, ok := botinterests.PutWork(l, w.InterestID, botownwork.OnList(w, now))
		if !ok {
			return // the user took it off the list
		}
		it, _ = botinterests.RestAfter(it, now)
		err = s.changeInterests(botinterests.List{it}, nil)
	}
	if err != nil {
		s.diagEvent("agent", "bots.interests_failed", map[string]any{"bot_id": w.BotID, "error": err.Error()})
	}
}

// ownPieces is the work of a bot, or of all, oldest first.
func (s *Service) ownPieces(botID string) []agentproto.OwnWork {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []agentproto.OwnWork
	for _, w := range m.own.pieces {
		if botID == "" || w.BotID == botID {
			out = append(out, w.Clone())
		}
	}
	slices.SortFunc(out, func(a, b agentproto.OwnWork) int {
		return cmp.Or(cmp.Compare(a.MadeMs, b.MadeMs), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (s *Service) ownPiece(id string) (agentproto.OwnWork, bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.own.pieces[id]; w != nil {
		return w.Clone(), true
	}
	return agentproto.OwnWork{}, false
}

// interestOf is the interest a piece of work is for. It may have become part
// of another since the work began.
func interestOf(l botinterests.List, w agentproto.OwnWork) (agentproto.Interest, bool) {
	i := slices.IndexFunc(l, func(it agentproto.Interest) bool {
		return slices.ContainsFunc(it.Work, func(x agentproto.InterestWork) bool { return x.ID == w.ID })
	})
	if i < 0 {
		i = slices.IndexFunc(l, func(it agentproto.Interest) bool { return it.ID == w.InterestID })
	}
	if i < 0 {
		return agentproto.Interest{}, false
	}
	return l[i], true
}

// tendOwnWork takes the bots' own work on.
func (s *Service) tendOwnWork(now time.Time) {
	m := s.bots
	m.mu.Lock()
	skip := m.closed || s.db == nil || now.Before(m.own.lookAt)
	if !skip {
		m.own.lookAt = now.Add(botEngineMaxSleep)
	}
	m.mu.Unlock()
	if skip {
		return
	}
	l, err := s.interests()
	if err != nil {
		return
	}
	if s.settleOwnWork(l, now) {
		if l, err = s.interests(); err != nil {
			return
		}
	}
	s.clearOwnCopies()
	for _, b := range s.Bots() {
		if s.worksOnItsOwn(b, now) {
			s.takeOwnWorkOn(b, l, now)
		}
	}
}

// worksOnItsOwn reports whether a bot may begin something nobody asked for
// now. A bot whose check-ins are off does only what it is asked, and one that
// nobody writes to any more does nothing for them either.
func (s *Service) worksOnItsOwn(b agentproto.Bot, now time.Time) bool {
	if b.CheckIn.Off {
		return false
	}
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok {
		return false
	}
	if _, can := s.botTextGenerator(chat); !can {
		return false
	}
	if b.Primary || s.hasBotHeartbeat(b.ID) {
		return true
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.meta.Activity[b.ID]
	return a != nil && now.Sub(time.UnixMilli(a.WroteAtMs)) <= botForgottenAfter
}

// settleOwnWork sees to work whose ground has changed: a step that is gone, an
// interest that ended or that another bot was on first, and a result the user
// has taken in some way. It reports whether it changed anything.
func (s *Service) settleOwnWork(l botinterests.List, now time.Time) (changed bool) {
	m := s.bots
	alive := map[string]bool{}
	m.mu.Lock()
	for _, w := range m.meta.Waiting {
		if w.In.Helper != nil {
			alive[w.In.Helper.WorkID] = true
		}
	}
	for _, job := range m.meta.Jobs {
		alive[job.WorkID] = true
	}
	m.mu.Unlock()
	for _, w := range s.ownPieces("") {
		if !w.GoesOn() {
			if how := s.ownResultTaken(w, now); how != w.How {
				_, ok := s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool { w.How = how; return true })
				changed = changed || ok
			}
			continue
		}
		it, found := interestOf(l, w)
		owner, taken := botinterests.Taken(it, now)
		reason := ""
		switch {
		case !found || it.State == agentproto.InterestRemoved || it.State == agentproto.InterestGone:
			reason = "They took it off the list of what they care about."
		case it.State != agentproto.InterestActive:
			reason = "It is no longer on their mind."
		case taken && owner.ID != w.ID:
			reason = "Another bot was on it first."
		case !taken: // nobody knows of it, or only of long ago
			s.listOwnWork(w)
			changed = true
		}
		if reason != "" {
			s.giveUpOwnWork(w, reason, "")
			changed = true
			continue
		}
		if w.StepMs != 0 && !alive[w.ID] && now.UnixMilli()-w.StepMs > botRunStartGrace.Milliseconds() {
			_, ok := s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool {
				botownwork.End(w, botownwork.Ended{Why: "its helper was lost"}, now)
				return true
			})
			changed = changed || ok
		}
	}
	return changed
}

// giveUpOwnWork ends a piece of work before its time, and the step that is
// under way. how is how the user took it, "" when they said nothing.
func (s *Service) giveUpOwnWork(w agentproto.OwnWork, reason, how string) {
	w, ok := s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool {
		if w.GoesOn() {
			botownwork.GiveUp(w, reason, s.currentTime())
		}
		if how != "" {
			w.How = how
		}
		return true
	})
	if !ok {
		return
	}
	s.diagEvent("agent", "bots.own_work_given_up", map[string]any{"bot_id": w.BotID, "work": w.ID, "reason": reason})
	b, chat, err := s.botAndChat(w.BotID)
	if err != nil {
		return
	}
	for _, id := range s.ownStepHelpers(w.ID) {
		if _, err := s.stopBotHelper(s.bots.ctx, b, chat, id); err != nil {
			s.diagEvent("agent", "bots.helper_stop_failed", map[string]any{"session_id": id, "error": err.Error()})
		}
	}
}

// ownStepHelpers are the helpers that take a step of a piece of work: the one
// that waits for a place, or the one at work.
func (s *Service) ownStepHelpers(workID string) (ids []string) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.meta.Waiting {
		if w.In.Helper != nil && w.In.Helper.WorkID == workID {
			ids = append(ids, w.ID)
		}
	}
	for id, job := range m.meta.Jobs {
		if job.WorkID == workID {
			ids = append(ids, id)
		}
	}
	return ids
}

// waitingStepOf is the piece of work that a helper which waits for a place is
// to take a step of, "" for any other.
func (s *Service) waitingStepOf(id string) string {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range m.meta.Waiting {
		if w.ID == id && w.In.Helper != nil {
			return w.In.Helper.WorkID
		}
	}
	return ""
}

// ownSaying is the message that brought the result of a piece of work.
func (s *Service) ownSaying(w agentproto.OwnWork) (kongdb.BotSayingRow, botSaying, bool) {
	if w.Saying == "" || s.db == nil {
		return kongdb.BotSayingRow{}, botSaying{}, false
	}
	rows, _ := s.db.ListBotSayings(w.BotID, "", w.EndMs-ownWorkShown.Milliseconds(), 500)
	for _, row := range rows {
		if row.ID == w.Saying {
			return row, readBotSaying(row), true
		}
	}
	return kongdb.BotSayingRow{}, botSaying{}, false
}

// ownResultTaken is how the user took what came of a piece of work, as far as
// Kong can tell by now.
func (s *Service) ownResultTaken(w agentproto.OwnWork, now time.Time) string {
	judged := w.How == agentproto.BotTakenUseful || w.How == agentproto.BotTakenUnneeded
	if judged || now.UnixMilli()-w.EndMs > ownWorkEcho.Milliseconds() {
		return w.How
	}
	row, data, ok := s.ownSaying(w)
	if !ok || row.State != agentproto.BotSayingSaid {
		return w.How
	}
	return cmp.Or(takenOrLeft(data, now), w.How)
}

// ownResultWaits reports whether a result of a bot has not reached the user
// yet: it waits for its moment, or they have not seen it. Nobody puts the next
// thing on a desk while the last one lies there untouched. After a day it
// counts as left, and the bot goes on.
func (s *Service) ownResultWaits(botID string, now time.Time) bool {
	for _, w := range s.ownPieces(botID) {
		if w.State != agentproto.OwnWorkFinished || w.How != "" || now.UnixMilli()-w.EndMs > ownWorkShown.Milliseconds() {
			continue
		}
		if row, data, ok := s.ownSaying(w); ok && (row.State == agentproto.BotSayingHeld || row.State == agentproto.BotSayingSaid && takenOrLeft(data, now) == "") {
			return true
		}
	}
	return false
}

// takeOwnWorkOn begins the next step of what is due, or has the bot look for
// something new. A bot takes one step of its own at a time, and what the user
// asked for goes first.
func (s *Service) takeOwnWorkOn(b agentproto.Bot, l botinterests.List, now time.Time) {
	m := s.bots
	m.mu.Lock()
	waits := slices.ContainsFunc(m.meta.Waiting, func(w *botWaitingHelper) bool { return w.BotID == b.ID })
	m.mu.Unlock()
	if waits || !s.helperPlaceFree(b.ID) {
		return
	}
	var due []agentproto.OwnWork
	open := 0
	for _, w := range s.ownPieces(b.ID) {
		switch {
		case !w.GoesOn():
			continue
		case w.StepMs != 0:
			return
		case botownwork.Due(w, now):
			due = append(due, w)
		}
		open++
	}
	if len(due) > 0 {
		s.beginOwnStep(b, slices.MinFunc(due, func(a, b agentproto.OwnWork) int { return cmp.Compare(a.UntilMs, b.UntilMs) }), l, now)
		return
	}
	if open < botownwork.MaxOpen && !s.ownResultWaits(b.ID, now) {
		s.lookForOwnWork(b, l, now)
	}
}

// beginOwnStep gives the next step of a piece of work to a helper.
func (s *Service) beginOwnStep(b agentproto.Bot, w agentproto.OwnWork, l botinterests.List, now time.Time) {
	since := s.sinceOwnStep(w)
	it, _ := interestOf(l, w)
	folder := s.ownWorkFolder(w)
	chat, _, _ := s.store.FindSession(b.ChatSessionID)
	code := s.changesCode(w, chat.EffectiveUserSelection())
	w, ok := s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool {
		if !botownwork.Due(*w, now) {
			return false
		}
		w.InterestID = cmp.Or(it.ID, w.InterestID)
		botownwork.Begin(w, now)
		return true
	})
	if !ok {
		return
	}
	help := &botWaitingHelper{
		ID: newID("help"), BotID: b.ID, AtMs: now.UnixMilli(),
		In: sessionStartMCPInput{
			Prompt: botownwork.FirstMessage(botownwork.Step{Work: w, Interest: it, Bot: b.Name, Folder: folder, Projects: s.ownWorkProjects(w, it), Code: code, Since: since, Now: s.botNow()}),
			Title:  w.Title, WakeWhenDone: true,
			Helper: &agentproto.BotHelper{Task: agentproto.TruncateRunes(w.Goal, helperTaskRunes), About: w.Title, Answer: agentproto.BotHelperAnswerNone, WorkID: w.ID},
		},
	}
	m := s.bots
	m.mu.Lock()
	m.meta.Waiting = append(m.meta.Waiting, help)
	s.saveBotsNoteLocked("helper")
	m.mu.Unlock()
	s.diagEvent("agent", "bots.own_step", map[string]any{"bot_id": b.ID, "work": w.ID, "step": w.Count})
	m.wg.Go(s.startWaitingHelpers)
}

// ownWorkFolder is where the steps of a piece of work write.
func (s *Service) ownWorkFolder(w agentproto.OwnWork) string {
	root, err := s.bots.files.dir(w.BotID)
	if err != nil {
		return ""
	}
	dir := filepath.Join(root, ownWorkDir, w.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return dir
}

// ownWorkProjects are the projects of the user that a piece of work may be
// about, a line each: those of the chats the interest came up in, and those it
// names. Without them a step searches the computer for their folders.
func (s *Service) ownWorkProjects(w agentproto.OwnWork, it agentproto.Interest) []string {
	chats := map[string]bool{}
	for _, q := range it.Quotes {
		chats[q.SessionID] = q.SessionID != ""
	}
	text := strings.Join([]string{w.For, it.Subject, it.About, w.Title, w.Goal, w.Next}, "\n")
	index := s.Index()
	var out []string
	for i, c := range append([]SessionComputer{{Sessions: index.Sessions, Projects: index.Projects}}, s.otherComputers()...) {
		about := map[string]bool{}
		for _, sess := range c.Sessions {
			if chats[sess.ID] {
				about[sess.ProjectID] = true
			}
		}
		for _, p := range c.Projects {
			if p.IsSystem() || p.ArchivedAt != nil || p.RootPath == "" || !about[p.ID] && !namesProject(text, p.Name) {
				continue
			}
			line := "- " + p.Name + ": " + p.RootPath
			if i > 0 {
				line += " on " + c.name()
			}
			out = append(out, line)
		}
	}
	return out[:min(len(out), maxOwnWorkLines)]
}

// namesProject reports whether a text names a project. A name inside another
// word is none.
func namesProject(text, name string) bool {
	if name = strings.TrimSpace(name); len([]rune(name)) < 2 {
		return false
	}
	named, err := regexp.MatchString(`(?i)(^|[^a-z0-9])`+regexp.QuoteMeta(name)+`($|[^a-z0-9])`, text)
	return err == nil && named
}

// sinceOwnStep is what the user did since the last step about what the steps
// read, a line each.
func (s *Service) sinceOwnStep(w agentproto.OwnWork) []string {
	if len(w.Steps) == 0 || len(w.Subjects) == 0 || s.db == nil {
		return nil
	}
	traces, _ := s.db.ListUserTraces(w.Subjects, w.Steps[len(w.Steps)-1].AtMs, 20)
	return s.traceLines(traces)
}

// lookForOwnWork asks a bot what it could take further, once for a list and a
// day.
func (s *Service) lookForOwnWork(b agentproto.Bot, l botinterests.List, now time.Time) {
	from := botinterests.ToTakeFurther(l, b.ID, now)
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if len(from) == 0 || !ok {
		return
	}
	mark := agentproto.InterestDay(s.botNow()) + "/" + botinterests.Mark(from)
	m := s.bots
	m.mu.Lock()
	look := m.ownLookLocked(b.ID)
	if m.closed || look.busy || look.Mark == mark || now.Before(look.retry) {
		m.mu.Unlock()
		return
	}
	look.busy = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		choice, err := s.askForOwnWork(b, chat, from, l, now)
		if err == nil && choice.Nothing == "" {
			err = s.takeUpOwnWork(b, from[choice.Number], choice)
		}
		at := s.currentTime()
		m.mu.Lock()
		look := m.ownLookLocked(b.ID)
		look.busy, look.AtMs, look.Nothing, look.Error = false, at.UnixMilli(), choice.Nothing, ""
		switch {
		case err == nil:
			look.Mark, look.Tries = mark, 0
		case errors.Is(err, errOwnWorkTaken): // the list is another one now
		default:
			look.Error = agentproto.TruncateRunes(err.Error(), 300)
			if look.Tries++; look.Tries < ownWorkTries {
				look.retry = at.Add(ownWorkRetry)
			} else {
				look.Mark, look.Tries = mark, 0
			}
		}
		m.own.lookAt = time.Time{}
		if !m.closed {
			s.saveBotsNoteLocked("own_work")
		}
		m.mu.Unlock()
		fields := map[string]any{"bot_id": b.ID, "from": len(from), "nothing": choice.Nothing}
		if err != nil {
			fields["error"] = err.Error()
		}
		s.diagEvent("agent", "bots.own_work_look", fields)
		s.wakeBotEngine()
	}()
}

// ownLookLocked is where a bot stands with looking for work. Callers hold m.mu.
func (m *botManager) ownLookLocked(botID string) *botOwnLook {
	look := m.meta.OwnLooks[botID]
	if look == nil {
		if m.meta.OwnLooks == nil {
			m.meta.OwnLooks = map[string]*botOwnLook{}
		}
		look = &botOwnLook{}
		m.meta.OwnLooks[botID] = look
	}
	return look
}

func (s *Service) askForOwnWork(b agentproto.Bot, chat agentproto.Session, from, all botinterests.List, now time.Time) (botownwork.Choice, error) {
	look := botownwork.Look{Name: b.Name, Label: b.Label, From: from, Going: s.goingOn(now), Code: s.changesCode(agentproto.OwnWork{}, chat.EffectiveUserSelection()), Lang: botLanguageName(b.Language), Now: s.botNow()}
	var about []string
	for _, name := range []string{agentproto.BotFileAgents, agentproto.BotFileUser, agentproto.BotFileMemory} {
		if text, ok := s.botFileText(b.ID, name); ok && text != "" {
			about = append(about, agentproto.TruncateRunes(text, maxLookFile))
		}
	}
	look.About = strings.Join(about, "\n")
	for _, it := range all {
		if w, taken := botinterests.Taken(it, now); taken && it.Shown(b.ID) {
			look.Others = append(look.Others, "- "+it.Subject+": "+w.Title)
		}
	}
	out, err := s.askBot(chat, botownwork.Question(look), ownWorkEffort, ownWorkLimit)
	if err != nil {
		return botownwork.Choice{}, err
	}
	choice, ok := botownwork.ParseChoice(out, len(from))
	if !ok {
		return botownwork.Choice{}, errNoUsableAnswer
	}
	return choice, nil
}

// goingOn is what the user and their agents were on lately, a line for each
// chat, newest first.
func (s *Service) goingOn(now time.Time) []string {
	sessions := slices.DeleteFunc(s.watchedSessions(), func(cs computerSession) bool {
		return strings.TrimSpace(cs.Title) == "" || now.UnixMilli()-cs.UpdatedAt > goingFor.Milliseconds()
	})
	slices.SortFunc(sessions, func(a, b computerSession) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	zone := s.botNow().Location()
	var out []string
	for _, cs := range sessions[:min(len(sessions), maxGoingLines)] {
		state := ""
		if cs.HasActiveWork() {
			state = ", at work now"
		}
		project := ""
		if cs.project != "" {
			project = " (" + cs.project + ")"
		}
		out = append(out, "- "+time.UnixMilli(cs.UpdatedAt).In(zone).Format("01-02 15:04")+" "+agentproto.TruncateRunes(strings.Join(strings.Fields(cs.Title), " "), 100)+project+state)
	}
	return out
}

// errOwnWorkTaken says that another bot took the interest while this one chose.
var errOwnWorkTaken = errors.New("another bot is on it now")

// takeUpOwnWork begins a piece of work for an interest, unless another bot
// did so while this one chose.
func (s *Service) takeUpOwnWork(b agentproto.Bot, it agentproto.Interest, c botownwork.Choice) error {
	s.bots.own.takes.Lock()
	defer s.bots.own.takes.Unlock()
	now := s.currentTime()
	l, err := s.interests()
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(botinterests.ToTakeFurther(l, b.ID, now), func(x agentproto.Interest) bool { return x.ID == it.ID }) {
		return errOwnWorkTaken
	}
	w := agentproto.OwnWork{
		ID: newID(ownWorkID), BotID: b.ID, InterestID: it.ID, For: it.Subject, Title: c.Title, Goal: c.Goal, Why: c.Why,
		State: agentproto.OwnWorkOpen, Next: c.First, MadeMs: now.UnixMilli(),
	}
	m := s.bots
	m.mu.Lock()
	if m.closed || m.bots[b.ID] == nil {
		m.mu.Unlock()
		return agentproto.ErrBotNotFound
	}
	s.saveOwnWorkLocked(&w)
	m.mu.Unlock()
	s.listOwnWork(w)
	s.diagEvent("agent", "bots.own_work_began", map[string]any{"bot_id": b.ID, "work": w.ID, "interest": it.ID})
	return nil
}

// ownStepLacks reports what a step that ended still has to say: how the work
// goes on, or, when the user has something in hand, what they hear of it.
func (s *Service) ownStepLacks(workID string, said bool) (question string) {
	w, ok := s.ownPiece(workID)
	switch {
	case !ok:
	case w.StepMs != 0 && !w.Kept.Decided():
		return botownwork.Undecided
	case !said && w.Saying == "" && (w.State == agentproto.OwnWorkFinished || w.Kept != nil && w.Kept.End == agentproto.OwnWorkFinished):
		return botpersona.UndecidedHelper
	}
	return ""
}

// ownStepEnded takes a piece of work on after a step.
func (s *Service) ownStepEnded(b agentproto.Bot, ended agentproto.WorkEnded, job botJob, well bool) {
	step := botownwork.Ended{
		Well: well, Stopped: ended.Status == "interrupted" && !ended.Lost, Why: firstNonEmptyString(firstLine(ended.Summary), agentproto.BotRunErrStopped),
		Last: ended.Summary, SessionID: ended.SessionID,
	}
	sess, _, here := s.store.FindSessionAny(ended.SessionID)
	if here && sess.Helper != nil {
		step.Subjects = sess.Helper.Subjects
	}
	lockFails := here && s.noteLock(sess, job.WorkID, well, step.Stopped)
	w, ok := s.changeOwnWork(job.WorkID, func(w *agentproto.OwnWork) bool {
		if w.StepMs == 0 {
			return false // it was given up, and this is its helper coming to rest
		}
		w.Loose = w.Loose || lockFails
		botownwork.End(w, step, s.currentTime())
		return true
	})
	if !ok {
		return
	}
	s.diagEvent("agent", "bots.own_step_ended", map[string]any{"bot_id": b.ID, "work": w.ID, "step": w.Count, "state": w.State, "well": well, "why": step.Why, "loose": w.Loose})
	text := w.Result
	if w.GoesOn() {
		if n := len(w.Steps); well && n > 0 {
			text = w.Steps[n-1].Brought
		} else {
			text = ""
		}
	}
	if text != "" && !job.Spoke { // what it told them is on the day's record by itself
		s.logBotJob(botPost{BotID: b.ID, SessionID: ended.SessionID, Title: w.Title, Text: text}, agentproto.BotReportQuiet)
	}
}

// keepOwnStep runs a keep tool call of a step.
func (s *Service) keepOwnStep(ctx context.Context, workID string, in botKeepArgs, until time.Time) (json.RawMessage, error) {
	say := botownwork.Keep{Notes: in.Notes, Brought: in.Brought, Next: in.NextStep, End: in.End, Reason: in.Reason, Until: until, Session: strings.TrimSpace(in.WaitFor)}
	if say.Session != "" && !slices.ContainsFunc(s.watchedSessions(), func(cs computerSession) bool { return cs.ID == say.Session }) {
		return nil, &agentproto.BotInvalidError{Field: "wait_for", Reason: "there is no session " + say.Session + " of the user"}
	}
	committed := ""
	err := error(nil)
	if in.Commit != nil {
		if committed, err = s.commitOwnCopy(ctx, workID, *in.Commit); err != nil {
			return nil, &agentproto.BotInvalidError{Field: "commit", Reason: err.Error()}
		}
	}
	if in.End != nil && strings.TrimSpace(*in.End) == agentproto.OwnWorkFinished {
		if say.Open, err = s.openInCopy(ctx, workID); err != nil {
			return nil, &agentproto.BotInvalidError{Field: "end", Reason: err.Error()}
		}
	}
	err = agentproto.ErrBotNotFound
	now := s.botNow()
	w, _ := s.changeOwnWork(workID, func(w *agentproto.OwnWork) bool {
		err = botownwork.Say(w, say, now)
		return err == nil
	})
	if err != nil {
		return nil, &agentproto.BotInvalidError{Field: "keep", Reason: err.Error()}
	}
	out := map[string]any{"ok": true}
	if committed != "" {
		out["commit"] = committed
	}
	switch k := w.Kept; {
	case k.End == agentproto.OwnWorkFinished:
		out["next"] = "Now decide with say what the user hears of it. Then end this turn."
	case k.End != "":
		out["next"] = "The work ends here, and the user hears nothing of it. End this turn."
	case k.Next != "" && k.UntilMs != 0:
		out["next"] = "Kong starts the next step by " + time.UnixMilli(k.UntilMs).In(now.Location()).Format("2006-01-02 15:04") + " with your notes. End this turn."
	case k.Next != "":
		out["next"] = "Kong starts the next step with your notes. End this turn."
	default:
		out["next"] = "Kept. Before you end, say how the work goes on: next_step or end."
	}
	return json.Marshal(out)
}

// wakeOwnWorkFor lets work go on that waited for a session something happened
// in.
func (s *Service) wakeOwnWorkFor(events []botEvent) {
	for _, w := range s.ownPieces("") {
		if w.Session == "" || w.StepMs != 0 {
			continue
		}
		for _, e := range events {
			if e.SessionID != w.Session {
				continue
			}
			s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool {
				if w.Session != e.SessionID || w.StepMs != 0 {
					return false
				}
				w.State, w.UntilMs, w.Session = agentproto.OwnWorkOpen, 0, ""
				w.Next = agentproto.TruncateRunes("What this waited for happened: "+e.String()+"\n"+w.Next, 1600)
				return true
			})
			break
		}
	}
}

// mayTellOwnWork checks that a step tells the user of its work once, and when
// they have something in hand.
func (s *Service) mayTellOwnWork(workID, decision string) (agentproto.OwnWork, error) {
	w, ok := s.ownPiece(workID)
	if !ok || decision == agentproto.BotSayNothing {
		return w, nil
	}
	refuse := func(reason string) (agentproto.OwnWork, error) {
		return w, &agentproto.BotInvalidError{Field: "say", Reason: reason}
	}
	if w.State != agentproto.OwnWorkFinished && (w.Kept == nil || w.Kept.End != agentproto.OwnWorkFinished) {
		return refuse("nobody asked for this work, so the user hears of it when they have something in hand. Then keep end finished first. Until then go on without a word to them")
	}
	if row, _, ok := s.ownSaying(w); ok && (row.State == agentproto.BotSayingHeld || row.State == agentproto.BotSayingSaid) {
		return refuse("they were told of this work already, and once is enough")
	}
	return w, nil
}

// isOwnWork reports whether an ID is that of a piece of a bot's own work.
func (s *Service) isOwnWork(botID, id string) bool {
	w, ok := s.ownPiece(id)
	return ok && w.BotID == botID
}

// tellOwnWork takes a word about a bot's own work: the step under way hears
// it, and otherwise the work goes on with it now, also when it was over.
func (s *Service) tellOwnWork(ctx context.Context, b agentproto.Bot, chat agentproto.Session, id, text string) (json.RawMessage, error) {
	if text == "" {
		return nil, &agentproto.BotInvalidError{Field: "task", Reason: "say what the work is to hear"}
	}
	if helpers := s.ownStepHelpers(id); len(helpers) > 0 {
		return s.tellHelperFromBot(ctx, b, chat, botWorkArgs{ID: helpers[0], Task: text})
	}
	if s.TurnUserDirected(chat.ID) {
		if quote := s.lastAsked(chat); quote != "" {
			text += "\nTheir own words: " + quote
		}
	}
	s.bots.own.takes.Lock()
	defer s.bots.own.takes.Unlock()
	l, err := s.interests()
	if err != nil {
		return nil, err
	}
	w, _ := s.ownPiece(id)
	now := s.currentTime()
	it, found := interestOf(l, w)
	switch other, taken := botinterests.Taken(it, now); {
	case !found || it.State == agentproto.InterestRemoved || it.State == agentproto.InterestGone:
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "they took what this was for off the list of what they care about. Give the work to a helper instead"}
	case taken && other.ID != id:
		return nil, &agentproto.BotInvalidError{Field: "id", Reason: "another bot is on this now. Give what they want to a helper instead"}
	}
	if it.State != agentproto.InterestActive { // they want it after all
		it.State, it.EndMs = agentproto.InterestActive, 0
		it.ChangedMs = max(now.UnixMilli(), it.ChangedMs+1)
		if err := s.changeInterests(botinterests.List{it}, nil); err != nil {
			return nil, err
		}
	}
	s.changeOwnWork(id, func(w *agentproto.OwnWork) bool { botownwork.Hear(w, text); return true })
	s.notifyBotsChanged()
	return json.RawMessage(`{"ok":true,"next":"The work goes on with this by itself."}`), nil
}

// stopOwnWork ends a piece of a bot's own work. When the user has a hand in
// it they do not need it, so the interest rests until they come back to it.
func (s *Service) stopOwnWork(chat agentproto.Session, id string) (json.RawMessage, error) {
	w, _ := s.ownPiece(id)
	reason, how := "The bot stopped it.", ""
	if s.TurnOrigin(chat.ID) == "" || s.TurnUserDirected(chat.ID) {
		reason, how = "They do not need it.", agentproto.BotTakenUnneeded
		if w.Saying != "" {
			s.markSayingTaken(w.BotID, w.Saying, how, true)
		}
	}
	s.giveUpOwnWork(w, reason, how)
	s.notifyBotsChanged()
	return json.RawMessage(`{"ok":true}`), nil
}

// ownWorkLines is what a bot knows of its own work where it talks: what is
// under way, and what came of the last ones, newest first.
func (s *Service) ownWorkLines(b agentproto.Bot, now time.Time) []string {
	day := func(ms int64) string { return time.UnixMilli(ms).In(now.Location()).Format("Mon 01-02 15:04") }
	var out []string
	for _, w := range slices.Backward(s.ownPieces(b.ID)) {
		if !w.GoesOn() && now.UnixMilli()-w.EndMs > ownWorkShown.Milliseconds() || len(out) == maxOwnWorkLines {
			continue
		}
		line := fmt.Sprintf("- %s (%s): ", w.Title, w.ID)
		switch {
		case w.StepMs != 0:
			line += fmt.Sprintf("under way, step %d", w.Count)
		case w.State == agentproto.OwnWorkResting:
			line += "goes on " + day(w.UntilMs)
		case w.GoesOn():
			line += "goes on in a moment"
		case w.State == agentproto.OwnWorkFinished:
			line += "finished " + day(w.EndMs) + ", "
			switch row, _, _ := s.ownSaying(w); row.State {
			case agentproto.BotSayingHeld:
				line += "and they do not know yet. Kong tells them at the next break, or right after your answer"
			case agentproto.BotSayingSaid:
				line += cmp.Or(botownwork.Taken(w.How), "they have not said anything yet") + ". " + w.Result
			default:
				line += "and you told them nothing of it. " + w.Result
			}
		default:
			line += "given up " + day(w.EndMs) + ". " + w.Result
		}
		if w.GoesOn() {
			line += ". " + w.Goal
		} else if w.Copy.Committed() {
			line += " Its change is on the branch " + w.Copy.Branch + " of " + w.Copy.Project + ", unless they merged or deleted it. When they say so, a helper shows, merges, or deletes it."
		}
		out = append(out, agentproto.TruncateRunes(strings.Join(strings.Fields(line), " "), 700))
	}
	return out
}

// BotOwnWork is the agent.bots.own.list call.
func (s *Service) BotOwnWork(in agentproto.BotOwnWorkInput) (agentproto.BotOwnWorkView, error) {
	out := agentproto.BotOwnWorkView{Work: []agentproto.OwnWork{}}
	if s == nil || s.bots == nil {
		return out, nil
	}
	botID := strings.TrimSpace(in.BotID)
	if botID != "" {
		if _, ok := s.Bot(botID); !ok {
			return out, agentproto.ErrBotNotFound
		}
	}
	used := map[string]int64{}
	if s.db != nil {
		rows, err := s.db.ListBotUsage(s.botNow().AddDate(0, 0, -botUsageKeepDays).Format(time.DateOnly))
		if err != nil {
			return out, err
		}
		for _, r := range rows {
			if r.Kind == agentproto.BotUsageOwnWork {
				used[r.Owner] += r.Tokens
			}
		}
	}
	for _, w := range slices.Backward(s.ownPieces(botID)) {
		w.Tokens = used[w.ID]
		out.Work = append(out.Work, w)
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(m.meta.OwnLooks)) {
		if look := m.meta.OwnLooks[id]; botID == "" || botID == id {
			out.Looked = append(out.Looked, agentproto.BotOwnWorkLook{BotID: id, AtMs: look.AtMs, Nothing: look.Nothing, Error: look.Error})
		}
	}
	return out, nil
}

// dropOwnWorkOf frees what a deleted bot was on for the others.
func (s *Service) dropOwnWorkOf(botID string) {
	for _, w := range s.ownPieces(botID) {
		if w.GoesOn() {
			botownwork.GiveUp(&w, "Its bot was deleted.", s.currentTime())
			s.listOwnWork(w)
		}
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.own.pieces, func(_ string, w *agentproto.OwnWork) bool { return w.BotID == botID })
	delete(m.meta.OwnLooks, botID)
}
