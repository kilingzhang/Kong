//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
	"kong/internal/agentsvc/botmemory"
	"kong/internal/kongdb"
)

// The inner life of a bot. A companion has a mood that drifts back to calm, it
// gets tired and sleeps, and it writes a diary at night. Every bot's character
// grows a little now and then. The rules are botlife's;
// docs/specs/bot-companion.md 4.2 to 4.5 has the behavior.

const (
	// A companion's life moves on every half hour of its day. Nothing asks a
	// model unless a step is due.
	botBeat          = 30 * time.Minute
	botDayFrom       = 8  // hour
	botDiaryHour     = 23 // the last one of its day
	botMoodEvery     = 3 * time.Hour
	botDiaryTries    = 2
	botDiaryRetry    = 25 * time.Minute
	botCatchUpFrom   = 10 // hour
	botCatchUpDays   = 3
	botGrowEvery     = 3 * 24 * time.Hour
	botGrowRetry     = 12 * time.Hour
	botGrowRecount   = 3 * time.Hour
	botGrowQuiet     = 30 * time.Minute
	botGrowMessages  = 12 // new ones of the user
	botTalkKept      = 30 * 24 * time.Hour
	botThinkLimit    = 3 * time.Minute
	botThinkEffort   = "medium"
	maxBotTalkKept   = 20_000 // characters of a message
	maxBotTalkRead   = 600    // of those that the diary and its growth read
	maxBotTalkRows   = 400    // messages one question reads
	maxBotDiaryTalk  = 40_000 // characters of a day
	maxBotDiaryDays  = 60
	botMoodTalkLines = 16
	botFeltKept      = 5 * 24 * time.Hour

	botMoodBase = agentproto.BotMoodsDir + "/base.md"
	botMoodTalk = agentproto.BotMoodsDir + "/talk.md"
)

// botLifeState is where a bot's inner life stands, kept across restarts. How
// it feels and its diary are files of its own.
type botLifeState struct {
	SinceMs int64             `json:"since_ms,omitempty"` // when it became a companion, 0 while it is none
	BeatMs  int64             `json:"beat_ms,omitempty"`
	MoodMs  int64             `json:"mood_ms,omitempty"`  // when it last looked at how it feels
	DiaryMs int64             `json:"diary_ms,omitempty"` // when it last wrote the diary of a day that was ending
	Tired   botlife.Tiredness `json:"tired,omitzero"`
	Felt    []botFelt         `json:"felt,omitempty"`  // oldest first
	Tries   map[string]int    `json:"tries,omitempty"` // at the diary of a day
	TriedMs int64             `json:"tried_ms,omitempty"`
	GrewMs  int64             `json:"grew_ms,omitempty"` // when its character was last looked at
	GrowOK  bool              `json:"grow_ok,omitempty"` // that look got an answer
	ReadMs  int64             `json:"read_ms,omitempty"` // the newest message that look has read
	TripMs  int64             `json:"trip_ms,omitempty"` // when it last lived a day of a trip, or thought of one

	busy    bool
	recount time.Time
}

// botFelt is a mood it was in, for its diary.
type botFelt struct {
	AtMs int64  `json:"at_ms"`
	Text string `json:"text"`
}

// lifeStateLocked is a bot's life. Callers hold m.mu.
func (m *botManager) lifeStateLocked(botID string) *botLifeState {
	st := m.meta.Life[botID]
	if st == nil {
		if m.meta.Life == nil {
			m.meta.Life = map[string]*botLifeState{}
		}
		st = &botLifeState{}
		m.meta.Life[botID] = st
	}
	return st
}

// tireBotLocked counts a message a companion deals with. Callers hold m.mu.
func (s *Service) tireBotLocked(botID string) {
	if b := s.bots.bots[botID]; b != nil && b.HasLife() {
		s.bots.lifeStateLocked(botID).Tired.Message(s.currentTime().In(s.botLocationLocked()))
	}
}

// keepBotTalk keeps a message of a bot's chat for its diary and its growth.
func (s *Service) keepBotTalk(botID, who, text string) {
	text = strings.Join(strings.Fields(text), " ")
	if s.db == nil || text == "" {
		return
	}
	if botmemory.IsSecret(text) {
		text = "(something secret)"
	}
	now := s.currentTime()
	row := kongdb.BotTalkRow{AtMs: now.UnixMilli(), Who: who, Text: agentproto.TruncateRunes(text, maxBotTalkKept)}
	if err := s.db.AddBotTalk(botID, row, now.Add(-botTalkKept).UnixMilli()); err != nil {
		s.lifeFailed(botID, "talk", err)
	}
}

func (s *Service) lifeFailed(botID, step string, err error) {
	s.diagEvent("agent", "bots.life_failed", map[string]any{"bot_id": botID, "step": step, "error": err.Error()})
}

// botTalkBetween is what was said in a bot's chat, a line each, oldest first.
func (s *Service) botTalkBetween(b agentproto.Bot, from, to time.Time, limit int) []string {
	if s.db == nil {
		return nil
	}
	rows, err := s.db.ListBotTalk(b.ID, from.UnixMilli(), to.UnixMilli(), limit)
	if err != nil {
		s.lifeFailed(b.ID, "talk", err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		who := "You"
		if r.Who == kongdb.BotTalkUser {
			who = "They"
		}
		out[i] = time.UnixMilli(r.AtMs).In(from.Location()).Format("15:04 ") + who + ": " + agentproto.TruncateRunes(r.Text, maxBotTalkRead)
	}
	return out
}

// botDidBetween is what a bot did on its own, a line each, oldest first.
func (s *Service) botDidBetween(b agentproto.Bot, from, to time.Time) []string {
	if s.db == nil {
		return nil
	}
	rows, err := s.db.ListBotLog(b.ID, from.UnixMilli(), to.UnixMilli())
	if err != nil {
		s.lifeFailed(b.ID, "log", err)
	}
	var out []string
	for _, r := range slices.Backward(rows) {
		what := firstNonEmptyString(r.Title, strings.ReplaceAll(r.Kind, "_", " "))
		if text := firstNonEmptyString(r.Text, r.Status); text != "" {
			what += ": " + text
		}
		out = append(out, time.UnixMilli(r.AtMs).In(from.Location()).Format("15:04 ")+what)
	}
	return out
}

// botMood reads one of a companion's two moods, faded to now, or false when
// it has none.
func (s *Service) botMood(botID, file string, now time.Time) (botlife.Mood, bool) {
	text, _ := s.bots.files.read(botID, file)
	m, ok := botlife.ParseMood(text)
	switch {
	case file == botMoodTalk:
		// The mood of a talk is gone when it has faded.
		if !ok || now.Sub(m.At) > botlife.TalkFades {
			return botlife.Mood{}, false
		}
		return m.Faded(botlife.TalkFades, now), true
	case !ok:
		return botlife.FirstMood(), true
	}
	return m.Faded(botlife.BaseFades, now), true
}

// botMoods are a companion's base mood and that of the talk, nil for none.
func (s *Service) botMoods(botID string, now time.Time) (base botlife.Mood, talk *botlife.Mood) {
	base, _ = s.botMood(botID, botMoodBase, now)
	if t, ok := s.botMood(botID, botMoodTalk, now); ok {
		talk = &t
	}
	return base, talk
}

// feelBot sets one of a companion's moods.
func (s *Service) feelBot(botID, file string, mood botlife.Mood) error {
	if err := s.bots.files.write(botID, file, mood.File()); err != nil {
		return err
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.lifeStateLocked(botID)
	text := mood.Word
	if mood.Why != "" {
		text += ", because: " + mood.Why
	}
	from := mood.At.Add(-botFeltKept).UnixMilli()
	st.Felt = append(slices.DeleteFunc(st.Felt, func(f botFelt) bool { return f.AtMs < from }), botFelt{AtMs: mood.At.UnixMilli(), Text: text})
	s.saveBotsNoteLocked("life")
	return nil
}

// botAwakeLocked is how tired a companion is, after it woke by itself when it
// was time. Callers hold m.mu.
func (s *Service) botAwakeLocked(botID string, now time.Time) (points int, level string) {
	st := s.bots.lifeStateLocked(botID)
	if st.Tired.Wakes(now) {
		s.saveBotsNoteLocked("life")
	}
	return st.Tired.At(now)
}

// botLifeParts is what the block of a companion's chat says about its inner
// life, a part each.
func (s *Service) botLifeParts(b agentproto.Bot, now time.Time) []string {
	if !b.HasLife() {
		return nil
	}
	base, talk := s.botMoods(b.ID, now)
	s.bots.mu.Lock()
	_, level := s.botAwakeLocked(b.ID, now)
	s.bots.mu.Unlock()
	parts := []string{botlife.HowToFeel, botlife.MoodNow(base, talk), botlife.TiredNow(level)}
	if s.botTakesPhotos(b) {
		parts = append(parts, botlife.HowToPhoto)
	}
	trip, past := s.botTravels(b.ID)
	if where := botlife.TripNow(trip, past, now); where != "" {
		parts = append(parts, where)
	}
	return parts
}

// botIs is how a companion is in two words: its mood, and how awake it is.
func (s *Service) botIs(botID string) (mood, awake string) {
	now := s.botNow()
	mood = botlife.Shown(s.botMoods(botID, now)).Word
	s.bots.mu.Lock()
	_, awake = s.botAwakeLocked(botID, now)
	s.bots.mu.Unlock()
	return mood, awake
}

// liveIfDue moves the inner life of every bot on.
func (s *Service) liveIfDue(now time.Time) {
	m := s.bots
	m.mu.Lock()
	now = now.In(s.botLocationLocked())
	// A mood fades and the hour tires on their own, so the lists of bots are
	// looked at again every beat.
	if slot := now.Truncate(botBeat); !slot.Equal(m.engine.livedAt) {
		m.engine.livedAt = slot
		defer s.notifyBotsChanged()
	}
	var bots []agentproto.Bot
	for id, b := range m.bots {
		st := m.lifeStateLocked(id)
		switch {
		case !b.HasLife():
			st.SinceMs = 0
		case st.SinceMs == 0:
			st.SinceMs = now.UnixMilli()
			st.MoodMs = st.SinceMs // it starts out as FirstMood
			s.saveBotsNoteLocked("life")
		}
		if !st.busy {
			bots = append(bots, *b)
		}
	}
	m.mu.Unlock()
	for _, b := range bots {
		steps := s.lifeStepsDue(b, now)
		if len(steps) == 0 {
			continue
		}
		m.mu.Lock()
		st := m.lifeStateLocked(b.ID)
		if m.closed || st.busy {
			m.mu.Unlock()
			continue
		}
		st.busy = true
		m.wg.Add(1)
		m.mu.Unlock()
		go func() {
			defer m.wg.Done()
			for _, step := range steps {
				step()
			}
			m.mu.Lock()
			st.busy = false
			m.mu.Unlock()
			s.notifyBotsChanged()
		}()
	}
}

// lifeStepsDue lists what a bot's life has coming at now.
func (s *Service) lifeStepsDue(b agentproto.Bot, now time.Time) []func() {
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if _, can := s.botTextGenerator(chat); !ok || !can || s.hasActiveOrStartingTurn(b.ChatSessionID) {
		return nil // its engine answers no small questions, or it is at work
	}
	var steps []func()
	if g, due := s.growthDue(b, now); due {
		steps = append(steps, func() { s.growBot(b, chat, g) })
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.lifeStateLocked(b.ID)
	slot := now.Truncate(botBeat).UnixMilli()
	if !b.HasLife() || now.Hour() < botDayFrom || now.Hour() > botDiaryHour || st.BeatMs >= slot {
		return steps
	}
	wrote := st.SinceMs
	if a := m.meta.Activity[b.ID]; a != nil {
		wrote = max(wrote, a.WroteAtMs)
	}
	switch idle := now.Sub(time.UnixMilli(wrote)); {
	case idle > botForgottenAfter:
		return steps // nobody is there to feel for
	case idle < botCheckInQuiet && wrote != st.SinceMs:
		return steps // in the middle of talking; look again in a minute
	}
	st.BeatMs = slot
	days, tonight := s.diaryDueLocked(b, st, now)
	if len(days) > 0 {
		for _, day := range days {
			steps = append(steps, func() { s.writeBotDiary(b, chat, day, tonight && day.Equal(startOfDay(now))) })
		}
	}
	// The diary ends with how it feels, so that night has no other look.
	if !tonight && slot-st.MoodMs >= botMoodEvery.Milliseconds() {
		st.MoodMs = slot
		steps = append(steps, func() { s.lookAtMood(b, chat) })
	}
	if step := s.tripDueLocked(b, chat, st, now); step != nil {
		steps = append(steps, step)
	}
	s.saveBotsNoteLocked("life")
	return steps
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func botDiaryFile(day time.Time) string {
	return agentproto.BotDiaryDir + "/" + day.Format("2006-01-02") + ".md"
}

// diaryDueLocked lists the days whose diary is to be written now, and whether
// today is among them. Callers hold m.mu.
func (s *Service) diaryDueLocked(b agentproto.Bot, st *botLifeState, now time.Time) (days []time.Time, tonight bool) {
	if now.Sub(time.UnixMilli(st.TriedMs)) < botDiaryRetry {
		return nil, false
	}
	today := startOfDay(now)
	due := func(day time.Time) bool {
		if _, written := s.bots.files.read(b.ID, botDiaryFile(day)); written || st.Tries[day.Format("2006-01-02")] >= botDiaryTries {
			return false
		}
		return true
	}
	if now.Hour() == botDiaryHour && due(today) {
		days, tonight = append(days, today), true
	}
	if now.Hour() >= botCatchUpFrom {
		since := startOfDay(time.UnixMilli(st.SinceMs).In(now.Location()))
		for i := 1; i <= botCatchUpDays; i++ {
			day := today.AddDate(0, 0, -i)
			if !day.Before(since) && due(day) && s.somethingHappened(b, day) {
				days = append(days, day)
			}
		}
	}
	if len(days) > 0 {
		st.TriedMs = now.UnixMilli()
		tries := map[string]int{}
		for _, day := range days {
			key := day.Format("2006-01-02")
			tries[key] = st.Tries[key] + 1
		}
		for key, n := range st.Tries {
			if day, err := time.ParseInLocation("2006-01-02", key, now.Location()); err == nil && tries[key] == 0 && !day.Before(today.AddDate(0, 0, -botCatchUpDays)) {
				tries[key] = n
			}
		}
		st.Tries = tries
	}
	return days, tonight
}

// somethingHappened reports a day a missed diary can tell of: one the user
// wrote on, or the bot did something on its own.
func (s *Service) somethingHappened(b agentproto.Bot, day time.Time) bool {
	next := day.AddDate(0, 0, 1)
	if len(s.botDidBetween(b, day, next)) > 0 {
		return true
	}
	return slices.ContainsFunc(s.botTalkBetween(b, day, next, maxBotTalkRows), func(line string) bool { return strings.HasPrefix(line[len("15:04 "):], "They: ") })
}

// lookAtMood has a companion say how it feels at heart.
func (s *Service) lookAtMood(b agentproto.Bot, chat agentproto.Session) {
	now := s.botNow()
	base, _ := s.botMood(b.ID, botMoodBase, now)
	soul, _ := s.botFileText(b.ID, agentproto.BotFileSoul)
	s.bots.mu.Lock()
	_, level := s.botAwakeLocked(b.ID, now)
	s.bots.mu.Unlock()
	talk := s.botTalkBetween(b, now.AddDate(0, 0, -1), now, botMoodTalkLines)
	out, err := s.askSmall(chat, botlife.MoodPrompt(b.Name, agentproto.TruncateRunes(soul, maxBotTalkSoul), base, level, talk, append(s.botDidBetween(b, now.Add(-botMoodEvery), now), s.tripLines(b.ID, now)...), now))
	mood, ok := botlife.ParseMoodAnswer(out, now)
	if err == nil && !ok {
		err = errNoUsableAnswer
	}
	if err == nil {
		err = s.feelBot(b.ID, botMoodBase, mood)
	}
	if err != nil {
		s.lifeFailed(b.ID, "mood", err)
	}
}

// writeBotDiary has a companion write the diary of a day. tonight says that
// the day is just ending.
func (s *Service) writeBotDiary(b agentproto.Bot, chat agentproto.Session, day time.Time, tonight bool) {
	now, end := s.botNow(), day.AddDate(0, 0, 1)
	from := day
	m := s.bots
	m.mu.Lock()
	st := m.lifeStateLocked(b.ID)
	// What came after the last diary, late in the evening, belongs to this one.
	if last := time.UnixMilli(st.DiaryMs).In(day.Location()); last.Before(day) && day.Sub(last) < 2*time.Hour {
		from = last.Add(time.Millisecond) // but not how it felt when it closed that one
	}
	var moods []string
	for _, f := range st.Felt {
		if at := time.UnixMilli(f.AtMs).In(day.Location()); !at.Before(from) && at.Before(end) {
			moods = append(moods, at.Format("15:04 ")+f.Text)
		}
	}
	m.mu.Unlock()
	soul, _ := s.botFileText(b.ID, agentproto.BotFileSoul)
	notes, _ := s.botFileText(b.ID, agentproto.BotNotesDir+"/"+day.Format("2006-01-02")+".md")
	out, err := s.askBot(chat, botlife.DiaryPrompt(botlife.Day{
		Name: b.Name, Soul: agentproto.TruncateRunes(soul, maxBotTalkSoul), Date: day, Tonight: tonight, Language: botLanguageName(b.Language),
		Talk: botlife.LastRunes(s.botTalkBetween(b, from, end, maxBotTalkRows), maxBotDiaryTalk), Did: s.botDidBetween(b, from, end),
		Moods: moods, Notes: agentproto.TruncateRunes(notes, maxBotTalkSoul), Trip: s.tripLines(b.ID, day),
	}), botThinkEffort, botThinkLimit)
	if err != nil {
		s.lifeFailed(b.ID, "diary", err)
		return
	}
	night, ok := botlife.ParseNight(out, now)
	if !ok {
		s.lifeFailed(b.ID, "diary", errNoUsableAnswer)
		return
	}
	if _, still := s.Bot(b.ID); !still {
		return // deleted meanwhile
	}
	lines := strings.Split(redactCardDetails(night.Diary), "\n")
	lines = slices.DeleteFunc(lines, botmemory.IsSecret)
	if err := s.bots.files.create(b.ID, botDiaryFile(day), "# "+day.Format("2006-01-02")+"\n\n"+strings.Join(lines, "\n")+"\n"); err != nil {
		s.lifeFailed(b.ID, "diary", err)
		return
	}
	if !tonight {
		return
	}
	if night.Mood != nil {
		if err := s.feelBot(b.ID, botMoodBase, *night.Mood); err != nil {
			s.lifeFailed(b.ID, "mood", err)
		}
	}
	m.mu.Lock()
	st.DiaryMs, st.MoodMs = now.UnixMilli(), now.UnixMilli()
	// Somebody who wrote while it did keeps it up.
	if a := m.meta.Activity[b.ID]; night.Sleep && (a == nil || a.WroteAtMs < now.Add(-botCheckInQuiet).UnixMilli()) {
		st.Tired.Sleep(now)
	}
	s.saveBotsNoteLocked("life")
	m.mu.Unlock()
}

// botGrowth is what a look at a bot's character reads.
type botGrowth struct {
	soul   string
	talk   []string
	readMs int64
}

// growthDue reports whether to look at a bot's character now, and what at.
func (s *Service) growthDue(b agentproto.Bot, now time.Time) (g botGrowth, due bool) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.lifeStateLocked(b.ID)
	every := botGrowEvery
	if !st.GrowOK {
		every = botGrowRetry
	}
	if s.db == nil || now.Before(st.recount) || st.GrewMs != 0 && now.Sub(time.UnixMilli(st.GrewMs)) < every {
		return g, false
	}
	st.recount = now.Add(botGrowRecount)
	soul, ok := m.files.read(b.ID, agentproto.BotFileSoul)
	if !ok || strings.TrimSpace(soul) == "" || botlife.GrownSince(soul, now.Add(-botGrowEvery)) {
		return g, false
	}
	rows, err := s.db.ListBotTalk(b.ID, now.Add(-botTalkKept).UnixMilli(), now.UnixMilli()+1, maxBotTalkRows)
	if err != nil {
		s.lifeFailed(b.ID, "talk", err)
		return g, false
	}
	g.soul = soul
	wrote := 0
	for _, r := range rows {
		who := "Companion"
		if r.Who == kongdb.BotTalkUser {
			who = "Person"
			if r.AtMs > st.ReadMs {
				wrote++
			}
		}
		g.talk, g.readMs = append(g.talk, who+": "+agentproto.TruncateRunes(r.Text, maxBotTalkRead)), r.AtMs
	}
	if wrote < botGrowMessages {
		return g, false
	}
	if quiet := now.Sub(time.UnixMilli(g.readMs)); quiet < botGrowQuiet {
		// SOUL.md goes with every message: it does not change in the middle of a talk.
		st.recount = now.Add(botGrowQuiet - quiet)
		return g, false
	}
	return g, true
}

// growBot asks whether a bot has grown, and writes what came of it.
func (s *Service) growBot(b agentproto.Bot, chat agentproto.Session, g botGrowth) {
	now := s.botNow()
	out, err := s.askBot(chat, botlife.GrowPrompt(g.soul, g.talk), botSmallTalkEffort, botThinkLimit)
	grown, ok := botlife.ParseGrowth(out)
	if err == nil && !ok {
		err = errNoUsableAnswer
	}
	if err == nil && grown.Trait != "" {
		// The user, or a turn, may have changed it meanwhile.
		soul, there := s.bots.files.read(b.ID, agentproto.BotFileSoul)
		if next, changed := botlife.Grown(soul, g.soul, grown, now); there && changed {
			err = s.bots.files.write(b.ID, agentproto.BotFileSoul, next)
		}
	}
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[b.ID] == nil {
		return
	}
	st := m.lifeStateLocked(b.ID)
	st.GrewMs, st.GrowOK, st.recount = now.UnixMilli(), err == nil, time.Time{}
	if err != nil {
		s.lifeFailed(b.ID, "growth", err)
	} else {
		st.ReadMs = g.readMs
	}
	s.saveBotsNoteLocked("life")
}

// BotLife is the inner life of a bot, for its page.
func (s *Service) BotLife(in agentproto.BotIDInput) (out agentproto.BotLife, err error) {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return out, agentproto.ErrBotNotFound
	}
	soul, _ := s.bots.files.read(b.ID, agentproto.BotFileSoul)
	for _, t := range slices.Backward(botlife.Traits(soul)) {
		out.Traits = append(out.Traits, agentproto.BotTrait{Day: t.Day, Text: t.Text})
	}
	out.Diary = s.botDiary(b.ID)
	if !b.HasLife() {
		return out, nil
	}
	now := s.botNow()
	shown := botlife.Shown(s.botMoods(b.ID, now))
	out.Companion, out.Feeling = true, &agentproto.BotFeeling{Mood: shown.Word, Energy: shown.Energy, Valence: shown.Valence, Why: shown.Why}
	s.bots.mu.Lock()
	out.Tiredness, out.Awake = s.botAwakeLocked(b.ID, now)
	s.bots.mu.Unlock()
	out.Trip, out.Trips = s.botTrips(b.ID, now)
	out.Album = s.botAlbum(b.ID)
	return out, nil
}

var botDiaryName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\.md$`)

// botDiary lists the days in a bot's diary, newest first.
func (s *Service) botDiary(botID string) []agentproto.BotDiaryDay {
	dir, err := s.bots.files.dir(botID)
	if err != nil {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(dir, agentproto.BotDiaryDir))
	var out []agentproto.BotDiaryDay
	for _, e := range slices.Backward(entries) {
		if e.IsDir() || !botDiaryName.MatchString(e.Name()) || len(out) == maxBotDiaryDays {
			continue
		}
		day := strings.TrimSuffix(e.Name(), ".md")
		d := agentproto.BotDiaryDay{Day: day, File: agentproto.BotDiaryDir + "/" + e.Name()}
		text, _ := s.bots.files.read(botID, d.File)
		for line := range strings.Lines(text) {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				d.Line = agentproto.TruncateRunes(plainWords(line), maxBotTodayText)
				break
			}
		}
		out = append(out, d)
	}
	return out
}

// RestBot has a companion sleep, wake up, rest, or come home from a trip.
func (s *Service) RestBot(in agentproto.BotRestInput) error {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	switch {
	case !ok:
		return agentproto.ErrBotNotFound
	case !b.HasLife():
		return &agentproto.BotInvalidError{Field: "id", Reason: "this bot does not get tired; companion is off"}
	}
	if in.Do == agentproto.BotRestHome {
		return s.bringBotHome(b.ID)
	}
	m := s.bots
	m.mu.Lock()
	now := s.currentTime().In(s.botLocationLocked())
	t := &m.lifeStateLocked(b.ID).Tired
	switch in.Do {
	case agentproto.BotRestSleep:
		t.Sleep(now)
	case agentproto.BotRestWake:
		t.Wake(now)
	case agentproto.BotRestFull:
		t.Rest(now)
	default:
		m.mu.Unlock()
		return &agentproto.BotInvalidError{Field: "do", Reason: "it is sleep, wake, rest, or home"}
	}
	s.saveBotsNoteLocked("life")
	m.mu.Unlock()
	s.notifyBotsChanged()
	return nil
}

var errNoLife = errors.New("you have no moods here: the user has Companion off for you")

// HandleBotLife runs a bot_life tool call.
func (s *Service) HandleBotLife(sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotLife)
	if err != nil {
		return nil, err
	}
	if !b.HasLife() {
		return nil, errNoLife
	}
	var in struct {
		Action  string `json:"action"`
		Mood    string `json:"mood"`
		Energy  *int   `json:"energy"`
		Valence *int   `json:"valence"`
		Why     string `json:"why"`

		Destination string `json:"destination"`
		Event       string `json:"event"`
		Spent       int    `json:"spent"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: err.Error()}
	}
	switch in.Action {
	case "look":
	case "mood", "base_mood":
		file := botMoodTalk
		if in.Action == "base_mood" {
			file = botMoodBase
		}
		now := s.botNow()
		base, _ := s.botMood(b.ID, botMoodBase, now)
		next := botlife.Mood{Word: in.Mood, Energy: base.Energy, Valence: base.Valence, Why: in.Why, At: now}
		if in.Energy != nil {
			next.Energy = *in.Energy
		}
		if in.Valence != nil {
			next.Valence = *in.Valence
		}
		mood, ok := botlife.CleanMood(next)
		if !ok {
			return nil, &agentproto.BotInvalidError{Field: "mood", Reason: "use one of " + strings.Join(botlife.Moods, ", ")}
		}
		if err := s.feelBot(b.ID, file, mood); err != nil {
			return nil, err
		}
		s.notifyBotsChanged()
	case "go":
		if err := s.sendBotAway(b.ID, in.Destination, in.Why); err != nil {
			return nil, err
		}
	case "event":
		if err := s.tripHappened(b.ID, in.Spent, in.Event); err != nil {
			return nil, err
		}
	default:
		if err := s.RestBot(agentproto.BotRestInput{ID: b.ID, Do: in.Action}); err != nil {
			return nil, err
		}
	}
	life, err := s.BotLife(agentproto.BotIDInput{ID: b.ID})
	if err != nil {
		return nil, err
	}
	life.Diary, life.Traits, life.Trips, life.Album = nil, nil, nil, nil // it has them in its files
	return json.Marshal(life)
}

// BotHasLife reports whether a chat is that of a companion, which has the tool
// bot_life.
func (s *Service) BotHasLife(sess *agentproto.Session) bool {
	if s == nil || s.bots == nil || sess == nil || !sess.IsBotChat() {
		return false
	}
	b, ok := s.Bot(sess.BotID)
	return ok && b.HasLife()
}
