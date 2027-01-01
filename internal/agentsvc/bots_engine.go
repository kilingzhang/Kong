//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strconv"
	"sync"
	"time"
)

// One loop drives everything bots do on their own: schedules, Kong events,
// watches, news, check-ins, and the work they took up themselves. It sleeps until the next thing is
// due, at most a minute, so a computer that slept catches up at once.

const (
	botEngineMaxSleep = time.Minute
	// botMissedRunLimit is how late a daily or weekly run may still start.
	botMissedRunLimit = 3 * time.Hour
)

// botObserveDelay gathers a burst of session changes, and gives a settled
// turn time to get its summary.
const botObserveDelay = 2 * time.Second

// botEngine is the loop's state. Its fields belong to botManager.mu, apart from tickMu.
type botEngine struct {
	tickMu sync.Mutex // one look at a time
	wake   chan struct{}

	observeAt time.Time // when to look at the sessions next; zero for every look
	sessions  botSessionWatch
	devices   map[string]*botDeviceState
	livedAt   time.Time // the last beat the lists of bots were looked at
	// draws says for which bots pictures can be made (bots_photos.go).
	draws           map[string]botDraws
	lookingForDraws bool
	runTimes        []botRunTime // the last hour's runs, oldest first
	checking        map[string]bool
	// forFlows says that runs of Workflows wait for something of the sessions
	// or the computers, and flowWatches what they last saw of the pages and
	// apps they wait for (flow_senses.go).
	forFlows    bool
	flowWatches map[string]*flowWatch
	// allowed lists sessions with something the user allowed that no turn
	// knows of yet, from before a restart.
	allowed []string
	// cut holds the turns a restart cut off until the first look. It is the
	// map of the saved state, so a chat the user writes in first drops out.
	cut map[string]*botOwnTurn
	// cutHelpers are the helpers a restart cut off, which go on once, and
	// lostHelpers those it cut off a second time.
	cutHelpers, lostHelpers []string
	// startedAt is when the loop began, and enginesThere that the engines of
	// the bots here were registered since.
	startedAt    time.Time
	enginesThere bool
}

const (
	// botEnginesGrace is how long the loop waits for an engine that is not
	// registered, so that one that never comes does not hold the others back.
	botEnginesGrace = time.Minute
	// botEnginesLook is how soon it looks again while it waits.
	botEnginesLook = 250 * time.Millisecond
)

// botEnginesThere reports whether the engine of every bot here is registered.
// Kong registers them a few seconds after its service starts. Until then a
// bot can do nothing: a turn that goes on after a restart would fail, and a
// conversation would end without the summary its engine writes.
func (s *Service) botEnginesThere() bool {
	m := s.bots
	m.mu.Lock()
	if m.engine.enginesThere {
		m.mu.Unlock()
		return true
	}
	waited := time.Since(m.engine.startedAt)
	chats := make([]string, 0, len(m.bots))
	for _, b := range m.bots {
		chats = append(chats, b.ChatSessionID)
	}
	m.mu.Unlock()
	there := waited >= botEnginesGrace
	if !there {
		there = true
		for _, chat := range chats {
			sess, _, ok := s.store.FindSession(chat)
			if !ok {
				continue
			}
			if _, ok := s.DriverForProfile(sess.EffectiveUserSelection()); !ok {
				there = false
				break
			}
		}
	}
	if there {
		m.mu.Lock()
		m.engine.enginesThere = true
		m.mu.Unlock()
	}
	return there
}

type botRunTime struct {
	routineID string
	at        time.Time
}

// takeRunSlot counts a run against the hourly limits: that of all runs, and
// limit for this one. Callers hold m.mu.
func (e *botEngine) takeRunSlot(routineID string, limit int, now time.Time) bool {
	kept := e.runTimes[:0]
	mine := 0
	for _, r := range e.runTimes {
		if now.Sub(r.at) < time.Hour {
			kept = append(kept, r)
			if r.routineID == routineID {
				mine++
			}
		}
	}
	e.runTimes = kept
	if len(kept) >= agentproto.MaxBotRunsPerHour || mine >= limit {
		return false
	}
	e.runTimes = append(e.runTimes, botRunTime{routineID, now})
	return true
}

func (s *Service) startBotEngine() {
	m := s.bots
	s.loadBotSessionMarks()
	m.mu.Lock()
	m.engine.wake = make(chan struct{}, 1)
	m.engine.startedAt = time.Now()
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		s.dropOldCheckIns()
		timer := time.NewTimer(botObserveDelay)
		defer timer.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case <-m.engine.wake:
			case <-timer.C:
			}
			now := s.currentTime()
			next := s.tickBots(now)
			if at := s.sendDueFlowAlerts(now); at.Before(next) {
				next = at
			}
			sleep := next.Sub(now)
			timer.Reset(min(max(sleep, 50*time.Millisecond), botEngineMaxSleep))
		}
	}()
}

// wakeBotEngine makes the loop look again now, after something it waits for changed.
func (s *Service) wakeBotEngine() {
	if s == nil || s.bots == nil {
		return
	}
	s.bots.mu.Lock()
	wake := s.bots.engine.wake
	s.bots.mu.Unlock()
	if wake == nil {
		return
	}
	select {
	case wake <- struct{}{}:
	default:
	}
}

// noteBotSessionChange has the engine look at the sessions soon, after one
// here or on another computer changed.
func (s *Service) noteBotSessionChange() {
	if s == nil || s.bots == nil {
		return
	}
	m := s.bots
	m.mu.Lock()
	idle := len(m.bots) == 0 && !m.engine.forFlows || m.closed || !m.engine.observeAt.IsZero()
	if !idle {
		m.engine.observeAt = s.currentTime().Add(botObserveDelay)
	}
	m.mu.Unlock()
	if !idle {
		s.wakeBotEngine()
	}
}

// tickBots does what is due at now and returns when to look again.
func (s *Service) tickBots(now time.Time) time.Time {
	m := s.bots
	m.engine.tickMu.Lock()
	defer m.engine.tickMu.Unlock()
	m.mu.Lock()
	closed, bots := m.closed, len(m.bots)
	m.mu.Unlock()
	switch {
	case closed:
		return now.Add(botEngineMaxSleep)
	case bots == 0:
		s.tendBotAsks(now) // work here can belong to a bot on another computer
		return s.tickForFlows(now)
	}
	if !s.botEnginesThere() {
		return now.Add(botEnginesLook)
	}
	m.mu.Lock()
	// A change was just noted: its burst is looked at once it is over.
	observe := !now.Before(m.engine.observeAt)
	if observe {
		m.engine.observeAt = time.Time{}
	}
	m.mu.Unlock()

	s.tendBotAsks(now)
	s.goOnWithCutTurns()
	s.goOnWithCutHelpers()
	s.goOnWithHeldMessages()
	s.sendAllBotPosts()
	var events []botEvent
	if observe {
		events = append(s.observeBotSessions(now), s.observeBotDevices(now)...)
		s.dispatchBotEvents(events)
		s.wakeOwnWorkFor(events)
	}
	flowsNext := s.tendFlowSenses(now, events)
	s.startDueBotSchedules(now)
	s.checkDueBotWatches(now)
	s.lookAtNewsIfDue(now)
	s.checkInIfDue(now)
	s.tendMemories(now)
	s.tendInterests(now)
	s.tendOwnWork(now)
	s.offerRewordings(now)
	s.learnFromEchoIfDue()
	s.lookForPictureTools(now)
	s.liveIfDue(now)
	s.startWaitingHelpers()
	s.retryHelperStarts(now)
	s.tendBotRuns(now)
	s.sendDueBotAlerts(now)

	next := now.Add(min(s.tendBotConvs(), s.sendDueSayings(), flowsNext.Sub(now)))
	sooner := func(at time.Time) {
		if !at.IsZero() && at.Before(next) {
			next = at
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sooner(m.engine.observeAt)
	for _, st := range m.meta.Memory {
		if st.WroteMs != 0 && !st.busy {
			sooner(time.UnixMilli(st.WroteMs).Add(botMemoryRest))
		}
	}
	for _, n := range m.meta.Notices {
		if n.PhoneAtMs != 0 {
			sooner(time.UnixMilli(n.PhoneAtMs))
		}
	}
	for _, r := range m.routines {
		if !r.Routine.Enabled {
			continue
		}
		for _, at := range r.NextMs {
			sooner(time.UnixMilli(at))
		}
	}
	for _, w := range m.meta.Waiting {
		if w.TryAtMs != 0 {
			sooner(time.UnixMilli(w.TryAtMs))
		}
	}
	for _, at := range m.meta.Retries {
		sooner(time.UnixMilli(at))
	}
	return next
}

// startDueBotSchedules starts every routine whose schedule has come.
func (s *Service) startDueBotSchedules(now time.Time) {
	m := s.bots
	var due []string
	changed := false
	m.mu.Lock()
	loc := s.botLocationLocked()
	for id, r := range m.routines {
		if !r.Routine.Enabled {
			continue
		}
		start, touched := false, false
		for _, t := range r.Routine.Triggers {
			at, ok := r.NextMs[t.ID]
			if !ok || at > now.UnixMilli() {
				continue
			}
			touched = true
			if next := agentproto.NextScheduledRunAt(t.Schedule(), now.In(loc)); next != nil {
				r.NextMs[t.ID] = next.UnixMilli()
			} else {
				delete(r.NextMs, t.ID)
			}
			late := now.Sub(time.UnixMilli(at))
			// One of a month or a year is too rare to leave out.
			if t.Schedule().Type == agentproto.ScheduleTypeFixedTime && late > botMissedRunLimit {
				r.Runs = append(r.Runs, agentproto.BotRoutineRun{
					ID: "missed_" + strconv.FormatInt(at, 36), Cause: agentproto.BotTriggerSchedule, Status: agentproto.BotRunFailed,
					Error: agentproto.BotRunErrMissed, StartedAtMs: at, FinishedAtMs: at,
				})
				changed = true
				continue
			}
			start = true
		}
		// A run that said when the next look is worth it, and a schedule that
		// comes more often than once an hour, start nothing.
		start = start && !r.held(now) && r.rested(now)
		if touched {
			s.saveBotRoutineLocked(r)
		}
		if start {
			due = append(due, id)
		}
	}
	m.mu.Unlock()
	for _, id := range due {
		_ = s.startBotRun(id, botRunCause{kind: agentproto.BotTriggerSchedule})
	}
	if changed {
		s.notifyBotsChanged()
	}
}
