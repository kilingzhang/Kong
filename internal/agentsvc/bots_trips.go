//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
	"kong/internal/agentsvc/botmemory"
)

// The trips of a companion. Every two weeks or so it is asked whether it wants
// to go somewhere, and while it is away it lives one day of the trip a day,
// from what the web says about the place. The files in travels/ are the state;
// the rules are botlife's (docs/specs/bot-companion.md 4.5).

const (
	botTripIdeaHour = 10
	botTripIdeaGap  = 3 * 24 * time.Hour // after it stayed at home
	botTripDayHour  = 14
	botTripRetry    = time.Hour
	botTripLimit    = 6 * time.Minute // it searches the web
	botTripTalk     = 30              // messages
	maxBotTripsSent = 30

	botTripStatus  = agentproto.BotTravelsDir + "/status.json"
	botTripHistory = agentproto.BotTravelsDir + "/history.json"
)

var (
	errNotAway     = errors.New("you are not on a trip")
	errAlreadyAway = errors.New("you are on a trip already; go home first, with action home")
)

// botTravels reads where a bot is and where it was.
func (s *Service) botTravels(botID string) (trip botlife.Trip, past botlife.Travels) {
	if text, ok := s.bots.files.read(botID, botTripStatus); ok && json.Unmarshal([]byte(text), &trip) != nil {
		trip = botlife.Trip{}
	}
	if text, ok := s.bots.files.read(botID, botTripHistory); ok && json.Unmarshal([]byte(text), &past) != nil {
		past = botlife.Travels{}
	}
	return trip, past
}

func (s *Service) writeBotJSON(botID, file string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return s.bots.files.write(botID, file, string(raw)+"\n")
}

// changeTrip changes the trip a bot is on. change returns false to leave it.
func (s *Service) changeTrip(botID string, change func(t *botlife.Trip, past botlife.Travels) (bool, error)) error {
	m := s.bots
	m.files.mu.Lock()
	defer m.files.mu.Unlock()
	trip, past := s.botTravels(botID)
	ok, err := change(&trip, past)
	if err != nil || !ok {
		return err
	}
	if err := s.writeBotJSON(botID, botTripStatus, trip); err != nil {
		return err
	}
	s.notifyBotsChanged()
	return nil
}

// sendBotAway begins a trip.
func (s *Service) sendBotAway(botID, destination, why string) error {
	now := s.botNow()
	return s.changeTrip(botID, func(t *botlife.Trip, _ botlife.Travels) (bool, error) {
		if t.On(now) {
			return false, errAlreadyAway
		}
		next, ok := botlife.Depart(destination, why, now)
		if !ok {
			return false, &agentproto.BotInvalidError{Field: "destination", Reason: "say where to"}
		}
		if t.Traveling { // one that ended while nobody was there
			if err := s.rememberTrip(botID, *t, now); err != nil {
				return false, err
			}
		}
		*t = next
		return true, nil
	})
}

// tripHappened adds something a bot lived through on its trip.
func (s *Service) tripHappened(botID string, spent int, event string) error {
	now := s.botNow()
	return s.changeTrip(botID, func(t *botlife.Trip, _ botlife.Travels) (bool, error) {
		if !t.On(now) {
			return false, errNotAway
		}
		if strings.TrimSpace(event) == "" {
			return false, &agentproto.BotInvalidError{Field: "event", Reason: "say what happened"}
		}
		t.Happened(spent, event)
		return true, nil
	})
}

// bringBotHome ends a trip.
func (s *Service) bringBotHome(botID string) error {
	now := s.botNow()
	return s.changeTrip(botID, func(t *botlife.Trip, _ botlife.Travels) (bool, error) {
		if !t.Traveling {
			return false, errNotAway
		}
		if err := s.rememberTrip(botID, *t, now); err != nil {
			return false, err
		}
		*t = botlife.Trip{}
		return true, nil
	})
}

// rememberTrip adds a trip to the past ones. Callers hold files.mu.
func (s *Service) rememberTrip(botID string, t botlife.Trip, now time.Time) error {
	_, past := s.botTravels(botID)
	home := t.Home(now)
	if t.Day == 0 {
		home.Journal = "" // it wrote none
	}
	return s.writeBotJSON(botID, botTripHistory, past.With(home))
}

// tripDueLocked is what comes next with a bot's trips, nil for nothing. Callers
// hold m.mu.
func (s *Service) tripDueLocked(b agentproto.Bot, chat agentproto.Session, st *botLifeState, now time.Time) func() {
	trip, past := s.botTravels(b.ID)
	asked := now.Sub(time.UnixMilli(st.TripMs))
	if trip.Traveling {
		today := now.Format("2006-01-02")
		if trip.LivedOn == today || now.Hour() < botTripDayHour || asked < botTripRetry {
			return nil
		}
		// It left late in the day: the first day there is tomorrow.
		if trip.Day == 0 && trip.DepartedAt.Hour() >= botTripDayHour && trip.DepartedAt.In(now.Location()).Format("2006-01-02") == today {
			return nil
		}
		st.TripMs = now.UnixMilli()
		return func() { s.liveTripDay(b, chat, trip) }
	}
	last, been := past.Last()
	switch {
	case now.Hour() < botTripIdeaHour, asked < botTripIdeaGap,
		been && now.Sub(last.ReturnedAt) < botlife.TripEvery,
		!time.UnixMilli(st.SinceMs).Before(startOfDay(now)): // it only just began to live
		return nil
	}
	st.TripMs = now.UnixMilli()
	return func() { s.thinkOfTrip(b, chat) }
}

// tripOf is what a bot writes about its trips from.
func (s *Service) tripOf(b agentproto.Bot, past botlife.Travels) botlife.TripOf {
	now := s.botNow()
	soul, _ := s.botFileText(b.ID, agentproto.BotFileSoul)
	base, _ := s.botMood(b.ID, botMoodBase, now)
	return botlife.TripOf{
		Name: b.Name, Soul: agentproto.TruncateRunes(soul, maxBotTalkSoul), Language: botLanguageName(b.Language), Mood: base,
		Talk: s.botTalkBetween(b, now.AddDate(0, 0, -7), now, botTripTalk), Past: past, Now: now, Photos: s.botTakesPhotos(b),
	}
}

// thinkOfTrip asks a bot whether it wants to go away, and sends it off.
func (s *Service) thinkOfTrip(b agentproto.Bot, chat agentproto.Session) {
	_, past := s.botTravels(b.ID)
	out, err := s.askBot(chat, botlife.TripIdeaPrompt(s.tripOf(b, past)), botSmallTalkEffort, botThinkLimit)
	destination, why, ok := botlife.ParseTripIdea(out)
	if err == nil && !ok {
		err = errNoUsableAnswer
	}
	if err == nil && destination != "" {
		if _, still := s.Bot(b.ID); !still {
			return
		}
		err = s.sendBotAway(b.ID, destination, why)
	}
	if err != nil && !errors.Is(err, errAlreadyAway) {
		s.lifeFailed(b.ID, "trip", err)
	}
}

// liveTripDay has a bot live one more day of a trip and write its journal.
func (s *Service) liveTripDay(b agentproto.Bot, chat agentproto.Session, trip botlife.Trip) {
	if !trip.On(s.botNow()) {
		if err := s.bringBotHome(b.ID); err != nil { // nobody was there for days
			s.lifeFailed(b.ID, "trip", err)
		}
		return
	}
	_, past := s.botTravels(b.ID)
	of := s.tripOf(b, past)
	if trip.Journal != "" {
		of.Journal, _ = s.bots.files.read(b.ID, agentproto.BotTravelsDir+"/"+trip.Journal)
	}
	out, err := s.askBotWeb(chat, botlife.TripDayPrompt(of, trip), botThinkEffort, botTripLimit)
	if err != nil {
		s.lifeFailed(b.ID, "trip", err)
		return
	}
	now := s.botNow()
	day, ok := botlife.ParseTripDay(out, now)
	if !ok {
		s.lifeFailed(b.ID, "trip", errNoUsableAnswer)
		return
	}
	photo := ""
	if of.Photos && day.Photo != "" {
		// The day counts without it.
		if photo, err = s.takeBotPhoto(b, day.Photo, day.Selfie); err != nil {
			s.lifeFailed(b.ID, "photo", err)
		}
	}
	if _, still := s.Bot(b.ID); !still {
		return // deleted meanwhile
	}
	home, lived := false, false
	err = s.changeTrip(b.ID, func(t *botlife.Trip, _ botlife.Travels) (bool, error) {
		if !t.Same(trip) {
			return false, nil // it went home, or elsewhere, while it wrote
		}
		home, lived = t.Live(day, now), true
		if err := s.writeTripDay(b.ID, *t, day, photo); err != nil {
			return false, err
		}
		if photo != "" {
			t.Photo = &botlife.TripPhoto{File: photo, Scene: day.Photo}
		}
		if home {
			if err := s.rememberTrip(b.ID, *t, now); err != nil {
				return false, err
			}
			*t = botlife.Trip{}
		}
		return true, nil
	})
	if err == nil && lived {
		err = s.feelBot(b.ID, botMoodBase, day.Mood)
	}
	if err == nil && home && day.Trait != "" {
		err = s.growFromTrip(b.ID, day.Trait, now)
	}
	if err != nil {
		s.lifeFailed(b.ID, "trip", err)
	}
}

// writeTripDay adds a day to the journal of a trip.
func (s *Service) writeTripDay(botID string, t botlife.Trip, day botlife.TripDay, photo string) error {
	file := agentproto.BotTravelsDir + "/" + t.Journal
	text, ok := s.bots.files.read(botID, file)
	if !ok {
		text = "# " + t.Destination + "\n"
	}
	lines := slices.DeleteFunc(strings.Split(redactCardDetails(day.Diary), "\n"), botmemory.IsSecret)
	// A heading of the day stands above the ones it wrote.
	for i, l := range lines {
		if strings.HasPrefix(l, "## ") {
			lines[i] = "#" + l
		}
	}
	text += "\n## " + t.LivedOn + "\n\n" + strings.Join(lines, "\n") + "\n"
	if photo != "" {
		text += "\n![](../" + photo + ")\n"
	}
	return s.bots.files.write(botID, file, text)
}

// growFromTrip adds what a trip changed in a bot to its character.
func (s *Service) growFromTrip(botID, trait string, now time.Time) error {
	soul, ok := s.bots.files.read(botID, agentproto.BotFileSoul)
	next, changed := botlife.Grown(soul, soul, botlife.Growth{Trait: trait}, now)
	if !ok || !changed {
		return nil
	}
	return s.bots.files.write(botID, agentproto.BotFileSoul, next)
}

// tripLines is what happened on a bot's trip on the day of at, a line each.
func (s *Service) tripLines(botID string, at time.Time) []string {
	trip, past := s.botTravels(botID)
	day := at.Format("2006-01-02")
	where, n, events := trip.Destination, trip.Day, trip.Events
	if last, ok := past.Last(); !trip.Traveling && ok && last.ReturnedAt.In(at.Location()).Format("2006-01-02") == day {
		where, n, events = last.Destination+", from where you came home that day", last.Days, last.Events
	} else if !trip.Traveling || trip.LivedOn != day {
		return nil
	}
	var out []string
	for _, e := range events {
		if e.Day == n {
			out = append(out, "- In "+where+": "+e.Text)
		}
	}
	return out
}

// botTrips is a bot's trips for its page: the one it is on, and the past ones.
func (s *Service) botTrips(botID string, now time.Time) (on *agentproto.BotTrip, past []agentproto.BotTrip) {
	trip, travels := s.botTravels(botID)
	row := func(p botlife.PastTrip) agentproto.BotTrip {
		t := agentproto.BotTrip{Destination: p.Destination, DepartedAtMs: p.DepartedAt.UnixMilli(), Days: p.Days}
		if p.Journal != "" {
			t.File = agentproto.BotTravelsDir + "/" + p.Journal
		}
		if n := len(p.Events); n > 0 {
			t.Line = p.Events[n-1].Text
		}
		return t
	}
	if trip.On(now) {
		t := row(trip.Home(now))
		t.Days, t.MoneyLeft = trip.Day, trip.Budget
		if trip.Day == 0 {
			t.File = ""
		}
		on = &t
	}
	for _, p := range slices.Backward(travels.Trips) {
		if len(past) == maxBotTripsSent {
			break
		}
		t := row(p)
		t.ReturnedAtMs = p.ReturnedAt.UnixMilli()
		past = append(past, t)
	}
	return on, past
}
