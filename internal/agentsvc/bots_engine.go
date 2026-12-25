//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strconv"
	"sync"
	"time"
)

// One loop drives everything bots do on their own: schedules, Kong events,
// watches, news, and check-ins. It sleeps until the next thing is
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
	tickMu sync.Mutex             // one look at a time
	busy   map[string]botBusyTurn // by chat; belongs to tickMu
	wake   chan struct{}

	observeAt time.Time // when to look at the sessions next; zero for every look
	sessions  botSessionWatch
	devices   map[string]*botDeviceState
	livedAt   time.Time // the last beat the lists of bots were looked at
	// draws says for which bots pictures can be made (bots_photos.go).
	draws           map[string]botDraws
	lookingForDraws bool
	runTimes        []botRunTime // the last hour's runs, oldest first
	sortTimes       []time.Time  // the last hour's questions about news
	checking        map[string]bool
	// allowed lists sessions with something the user allowed that no turn
	// knows of yet, from before a restart.
	allowed []string
	// cut holds the turns a restart cut off until the first look. It is the
	// map of the saved state, so a chat the user writes in first drops out.
	cut map[string]*botOwnTurn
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
			sleep := s.tickBots(now).Sub(now)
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
	idle := len(m.bots) == 0 || m.closed || !m.engine.observeAt.IsZero()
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
	if m.closed || len(m.bots) == 0 {
		// Nobody is looking, so the first bot starts by taking stock.
		m.engine.sessions.known = false
		closed := m.closed
		m.mu.Unlock()
		if !closed {
			s.tendBotAsks(now) // work here can belong to a bot on another computer
		}
		return now.Add(botEngineMaxSleep)
	}
	// A change was just noted: its burst is looked at once it is over.
	observe := !now.Before(m.engine.observeAt)
	if observe {
		m.engine.observeAt = time.Time{}
	}
	m.mu.Unlock()

	s.tendBotAsks(now)
	s.goOnWithCutTurns()
	s.goOnWithHeldMessages()
	s.sendAllBotPosts()
	if observe {
		events := s.observeBotSessions(now)
		s.dispatchBotEvents(append(events, s.observeBotDevices(now)...))
	}
	s.startDueBotSchedules(now)
	s.checkDueBotWatches(now)
	s.sortNewsIfDue(now)
	s.checkInIfDue(now)
	s.tendMemories(now)
	s.lookForPictureTools(now)
	s.liveIfDue(now)
	s.tendBotRuns(now)
	s.sendDueBotAlerts(now)

	next := now.Add(s.tendBusyChats())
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
