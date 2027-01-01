//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botinterests"
	"kong/internal/agentsvc/botrt"
	"kong/internal/citation"
	"kong/internal/kongdb"
)

// What the user cares about. Every computer keeps what they wrote on it for a
// while. Once a night the primary bot's model reads what is new on all of them
// and says what it changes about the list. Every computer has the whole list,
// so a bot begins with it wherever it lives, and a change made on one reaches
// the others. The rules are botinterests'; docs/specs/bot-initiative.md 3 has
// the behavior.

const (
	userWordsKept = 14 * 24 * time.Hour
	// sameWordsWithin is how long the same words in one chat are one message:
	// sent again over a weak network, or "go on" once more.
	sameWordsWithin = 24 * time.Hour
	userWordsPage   = 500
	userWordsWait   = 30 * time.Second // for one page of another computer

	interestsReader = "interests" // in bot_places: how far the words of each computer were read
	wordsSource     = "words:"
	interestsEffort = "low"
	interestsBatch  = 20_000 // tokens of messages in one question
	// interestsLimit ends a question that hangs. A model takes a minute or two.
	interestsLimit = 10 * time.Minute
	// fetchInterestsRetry is when a computer that did not give its list is
	// asked again.
	fetchInterestsRetry = 10 * time.Minute

	botInterestsPart       = "What your user cares about these days, learned from what they write. It tells you what matters to them. It is no order, and nothing to recite:"
	botHelperInterestsPart = "What the user cares about these days, as background. The task above comes first:"
)

// interestsState is where the reading of the user's words stands.
type interestsState struct {
	NightOn string `json:"night_on,omitempty"` // the last day that was read
	ReadMs  int64  `json:"read_ms,omitempty"`
	Tries   int    `json:"tries,omitempty"`
	Error   string `json:"error,omitempty"`

	busy  bool
	retry time.Time
}

// interestsShare is what sharing the list with other computers needs.
type interestsShare struct {
	change sync.Mutex // keeps changes of the list from interleaving
	// askAgain is when to ask a computer for its list again, zero once it is
	// known. The manager's lock guards it.
	askAgain map[string]time.Time
}

// HearUser keeps what the user wrote in a chat or a hive of this computer. A
// call an agent made and a notice Kong wrote are not their words.
func (s *Service) HearUser(ctx context.Context, sessionID, text string) {
	if s == nil || s.bots == nil || s.db == nil || isAgentCall(ctx) {
		return
	}
	if agentproto.IsSystemEventPrompt(text) {
		return
	}
	m := s.bots
	m.mu.Lock()
	off := m.closed || m.meta.Senses.WordsOff || len(m.bots) == 0 && m.meta.PrimaryHome == ""
	m.mu.Unlock()
	if off {
		return
	}
	sess, _, _ := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if text = botinterests.Keep(citation.PromptDisplayText(agentproto.StripConversationContext(text, sess))); text == "" {
		return
	}
	now := s.currentTime()
	row := kongdb.UserWordsRow{AtMs: now.UnixMilli(), SessionID: strings.TrimSpace(sessionID), Text: text}
	if sess.IsBotChat() {
		row.BotID = sess.BotID
	}
	if err := s.db.AddUserWords(row, now.Add(-sameWordsWithin).UnixMilli(), now.Add(-userWordsKept).UnixMilli()); err != nil {
		s.diagEvent("agent", "bots.words_save_failed", map[string]any{"error": err.Error()})
	}
}

// forgetUserWords forgets what the user wrote in a chat they deleted.
func (s *Service) forgetUserWords(sessionID string) {
	if s.db == nil {
		return
	}
	if err := s.db.ClearUserWords(sessionID); err != nil {
		s.diagEvent("agent", "bots.words_save_failed", map[string]any{"error": err.Error()})
	}
}

// UserWords is the agent.user.words call: what the user wrote on this
// computer, for the one that reads it at night.
func (s *Service) UserWords(in agentproto.UserWordsInput) (out agentproto.UserWordsResult, err error) {
	if s == nil || s.bots == nil || s.db == nil {
		return out, nil
	}
	m := s.bots
	m.mu.Lock()
	off := m.meta.Senses.WordsOff
	m.mu.Unlock()
	if off {
		return out, nil
	}
	limit := userWordsPage
	if in.Limit > 0 {
		limit = min(limit, in.Limit)
	}
	rows, err := s.db.ListUserWords(in.AfterID, limit+1)
	if err != nil {
		return out, err
	}
	out.More = len(rows) > limit
	from := s.currentTime().Add(-userWordsKept).UnixMilli()
	for _, r := range rows[:min(len(rows), limit)] {
		w := agentproto.UserWord{ID: r.ID, AtMs: r.AtMs, Text: r.Text, SessionID: r.SessionID, BotID: r.BotID}
		if r.AtMs < from {
			w.Text = "" // its number still says how far one has read
		}
		if sess, proj, ok := s.store.FindSessionAny(r.SessionID); ok && w.Text != "" {
			w.Title = agentproto.TruncateRunes(sess.Title, 120)
			if r.BotID == "" {
				w.Project = proj.Name
			}
		}
		out.Words = append(out.Words, w)
	}
	return out, nil
}

// interests reads the whole list.
func (s *Service) interests() (botinterests.List, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.ListInterests()
	if err != nil {
		return nil, err
	}
	out := make(botinterests.List, 0, len(rows))
	for _, r := range rows {
		var it agentproto.Interest
		if json.Unmarshal([]byte(r.DataJSON), &it) == nil && it.ID == r.ID {
			out = append(out, it)
		}
	}
	return out, nil
}

// AllInterests is the agent.interests.all call: the whole list, for another
// computer of the user.
func (s *Service) AllInterests() (agentproto.InterestsNote, error) {
	l, err := s.interests()
	return agentproto.InterestsNote{Interests: l}, err
}

// takeInterests puts copies of interests into the list of this computer and
// returns what they changed about it. What is there already may be newer than
// what a change was made from, so the two are always put together.
func (s *Service) takeInterests(in botinterests.List, drop []string) (changed botinterests.List, err error) {
	if s.db == nil {
		return nil, errors.New("the list needs the database")
	}
	s.bots.interests.change.Lock()
	defer s.bots.interests.change.Unlock()
	have, err := s.interests()
	if err != nil {
		return nil, err
	}
	at := map[string]agentproto.Interest{}
	for _, it := range have {
		at[it.ID] = it
	}
	var rows []kongdb.InterestRow
	for _, it := range in {
		mine, known := at[it.ID]
		switch {
		case it.ID == "" || !known && it.State == agentproto.InterestGone:
			continue
		case known:
			it = botinterests.Merge(mine, it)
			if botinterests.Same(mine, it) {
				continue
			}
		}
		raw, err := json.Marshal(it)
		if err != nil {
			return nil, err
		}
		at[it.ID] = it
		rows = append(rows, kongdb.InterestRow{ID: it.ID, ChangedMs: it.ChangedMs, DataJSON: string(raw)})
		changed = append(changed, it)
	}
	if len(rows)+len(drop) == 0 {
		return nil, nil
	}
	if err := s.db.PutInterests(rows, drop); err != nil {
		return nil, err
	}
	return changed, nil
}

// changeInterests changes the list here and on the user's other computers.
func (s *Service) changeInterests(in botinterests.List, drop []string) error {
	changed, err := s.takeInterests(in, drop)
	if err != nil || len(changed) == 0 {
		return err
	}
	s.bots.mu.Lock()
	devices := s.bots.devices
	s.bots.mu.Unlock()
	if devices == nil {
		return nil
	}
	for _, d := range devices() {
		if d.Self || d.HostID == "" {
			continue
		}
		if err := s.sendPeerNote(d.HostID, agentproto.PeerNoteInterests, agentproto.InterestsNote{Interests: changed}); err != nil {
			s.diagEvent("agent", "bots.interests_send_failed", map[string]any{"device": d.HostID, "error": err.Error()})
		}
	}
	return nil
}

// applyInterests takes what changed about the list on another computer.
func (s *Service) applyInterests(_ context.Context, _ string, in agentproto.InterestsNote) error {
	_, err := s.takeInterests(in.Interests, nil)
	return err
}

// tendInterests gets the list from computers that came near, and reads what
// the user wrote once a night.
func (s *Service) tendInterests(now time.Time) {
	s.fetchInterests(now)
	m := s.bots
	m.mu.Lock()
	st := &m.meta.Interests
	local := now.In(s.botLocationLocked())
	due := local.Hour() >= botNightHour && st.NightOn != local.Format("2006-01-02") && !now.Before(st.retry) && !m.meta.Senses.WordsOff
	m.mu.Unlock()
	if due {
		_ = s.startReadingInterests()
	}
}

// errReadsElsewhere is the answer on a computer the primary bot does not live on.
var errReadsElsewhere = &agentproto.BotInvalidError{Field: "computer", Reason: "the primary bot reads what the user wrote, and it does not live on this computer"}

// ReadInterests is the agent.bots.interests.read call: read what the user
// wrote now instead of at night.
func (s *Service) ReadInterests() error {
	if s == nil || s.bots == nil {
		return errReadsElsewhere
	}
	s.bots.mu.Lock()
	off := s.bots.meta.Senses.WordsOff
	s.bots.mu.Unlock()
	if off {
		return &agentproto.BotInvalidError{Field: "words", Reason: "the user switched off that Kong learns from what they write"}
	}
	return s.startReadingInterests()
}

func (s *Service) startReadingInterests() error {
	b, ok := s.primaryBot()
	if !ok || s.db == nil {
		return errReadsElsewhere
	}
	m := s.bots
	m.mu.Lock()
	if m.closed || m.meta.Interests.busy {
		m.mu.Unlock()
		return nil
	}
	m.meta.Interests.busy = true
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		words, changed, err := s.readInterests(b)
		now := s.currentTime()
		m.mu.Lock()
		st := &m.meta.Interests
		st.busy, st.Error = false, ""
		if err != nil && !m.closed {
			st.Error = agentproto.TruncateRunes(err.Error(), 300)
			if st.Tries++; st.Tries < maxBotMemoryTries {
				st.retry = now.Add(botMemoryRetry)
			}
		}
		if err == nil || st.Tries >= maxBotMemoryTries {
			st.Tries, st.retry, st.NightOn = 0, time.Time{}, now.In(s.botLocationLocked()).Format("2006-01-02")
		}
		if err == nil {
			st.ReadMs = now.UnixMilli()
		}
		if !m.closed {
			s.saveBotsNoteLocked("interests")
		}
		m.mu.Unlock()
		if err != nil {
			s.diagEvent("agent", "bots.interests_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		} else {
			s.diagEvent("agent", "bots.interests_read", map[string]any{"bot_id": b.ID, "messages": words, "changed": changed})
		}
	}()
	return nil
}

// readInterests has the bot's model read what the user wrote since the last
// time, on every computer that is there, and changes the list. How far it got
// is kept after every question, so a failure costs only the one it was at.
func (s *Service) readInterests(b agentproto.Bot) (read, changed int, err error) {
	words, seen, err := s.newUserWords()
	if err != nil {
		return 0, 0, err
	}
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if len(words) > 0 && !ok {
		return 0, 0, errors.New("the bot has no chat")
	}
	for _, batch := range botinterests.Batches(words, interestsBatch) {
		n, err := s.askAboutInterests(chat, b, batch)
		if err != nil {
			return read, changed, err
		}
		read, changed = read+len(batch), changed+n
		upTo := map[string]int64{}
		for _, w := range batch {
			upTo[w.Device] = max(upTo[w.Device], w.ID)
		}
		if err := s.wordsReadUpTo(upTo); err != nil {
			return read, changed, err
		}
	}
	if err := s.wordsReadUpTo(seen); err != nil {
		return read, changed, err
	}
	l, err := s.interests()
	if err != nil {
		return read, changed, err
	}
	aged, drop := botinterests.Age(l, s.botNow())
	return read, changed + len(aged), s.changeInterests(aged, drop)
}

// askAboutInterests asks what a part of the messages changes about the list,
// and changes it.
func (s *Service) askAboutInterests(chat agentproto.Session, b agentproto.Bot, words []botinterests.Word) (int, error) {
	l, err := s.interests()
	if err != nil {
		return 0, err
	}
	out, err := s.askBot(chat, botinterests.Prompt(l, words, botLanguageName(b.Language), s.botNow()), interestsEffort, interestsLimit)
	if err != nil {
		return 0, err
	}
	changes, ok := botinterests.Parse(out, len(l), len(words))
	if !ok {
		return 0, errNoUsableAnswer
	}
	changed := botinterests.Apply(l, changes, words, s.botNow(), func() string { return newID("care") })
	return len(changed), s.changeInterests(changed, nil)
}

// newUserWords collects what the user wrote that was not read yet, here and on
// every other computer that is there. One that is off is read another night;
// it keeps its words for long enough. seen is how far each one goes.
func (s *Service) newUserWords() (words []botinterests.Word, seen map[string]int64, err error) {
	places, err := s.db.ListBotPlaces(interestsReader)
	if err != nil {
		return nil, nil, err
	}
	after := map[string]int64{}
	for _, p := range places {
		if host, ok := strings.CutPrefix(p.Source, wordsSource); ok {
			after[host], _ = strconv.ParseInt(p.Mark, 10, 64)
		}
	}
	m := s.bots
	m.mu.Lock()
	devices, ask := m.devices, m.computers.Words
	m.mu.Unlock()
	self := s.selfDevice()
	self.Self = true
	from := []BotDevice{self}
	if devices != nil && ask != nil {
		for _, d := range devices() {
			if !d.Self && d.Online {
				from = append(from, d)
			}
		}
	}
	seen = map[string]int64{}
	for _, d := range from {
		mark := after[d.HostID]
		for more := true; more; {
			in := agentproto.UserWordsInput{AfterID: mark, Limit: userWordsPage}
			var page agentproto.UserWordsResult
			if d.Self {
				if page, err = s.UserWords(in); err != nil {
					return nil, nil, err
				}
			} else {
				ctx, cancel := context.WithTimeout(m.ctx, userWordsWait)
				page, err = ask(ctx, d.HostID, in)
				cancel()
				if err != nil {
					s.diagEvent("agent", "bots.words_not_read", map[string]any{"device": d.HostID, "error": err.Error()})
					break
				}
			}
			for _, w := range page.Words {
				mark = max(mark, w.ID)
				if w.Text != "" {
					words = append(words, botinterests.Word{UserWord: w, Device: d.HostID})
				}
			}
			more = page.More && len(page.Words) > 0
		}
		if mark > after[d.HostID] {
			seen[d.HostID] = mark
		}
	}
	return words, seen, nil
}

// wordsReadUpTo keeps how far the words of computers were read.
func (s *Service) wordsReadUpTo(marks map[string]int64) error {
	var rows []kongdb.BotPlaceRow
	for host, id := range marks {
		rows = append(rows, kongdb.BotPlaceRow{Reader: interestsReader, Source: wordsSource + host, Mark: strconv.FormatInt(id, 10), AtMs: s.currentTime().UnixMilli()})
	}
	return s.db.PutBotPlaces(rows)
}

// fetchInterests gets the list of every computer that is there, once while
// Kong runs. Later changes come by themselves; this is for a computer that is
// new, or that could not read them yet.
func (s *Service) fetchInterests(now time.Time) {
	m := s.bots
	m.mu.Lock()
	devices, ask := m.devices, m.computers.Interests
	m.mu.Unlock()
	if devices == nil || ask == nil || s.db == nil {
		return
	}
	for _, d := range devices() {
		if d.Self || !d.Online {
			continue
		}
		m.mu.Lock()
		again, asked := m.interests.askAgain[d.HostID]
		skip := m.closed || asked && (again.IsZero() || now.Before(again))
		if !skip {
			if m.interests.askAgain == nil {
				m.interests.askAgain = map[string]time.Time{}
			}
			m.interests.askAgain[d.HostID] = now.Add(fetchInterestsRetry)
			m.wg.Add(1)
		}
		m.mu.Unlock()
		if skip {
			continue
		}
		go func() {
			defer m.wg.Done()
			ctx, cancel := context.WithTimeout(m.ctx, userWordsWait)
			defer cancel()
			note, err := ask(ctx, d.HostID)
			if err == nil {
				_, err = s.takeInterests(note.Interests, nil)
			}
			if err != nil {
				if !errors.Is(err, ErrPeerOffline) {
					s.diagEvent("agent", "bots.interests_not_fetched", map[string]any{"device": d.HostID, "error": err.Error()})
				}
				return
			}
			m.mu.Lock()
			m.interests.askAgain[d.HostID] = time.Time{} // it is known
			m.mu.Unlock()
		}()
	}
}

// BotInterests is the agent.bots.interests.list call: the list as one bot
// knows it, or without a bot what all of them know.
func (s *Service) BotInterests(in agentproto.BotInterestsInput) (out agentproto.BotInterestsView, err error) {
	if s == nil || s.bots == nil {
		return out, nil
	}
	botID := strings.TrimSpace(in.BotID)
	if botID != "" {
		if _, ok := s.Bot(botID); !ok {
			return out, agentproto.ErrBotNotFound
		}
	}
	l, err := s.interests()
	if err != nil {
		return out, err
	}
	out.Interests = slices.DeleteFunc(l, func(it agentproto.Interest) bool { return !it.Shown(botID) })
	slices.SortFunc(out.Interests, agentproto.CompareInterests)
	if b, ok := s.primaryBot(); ok {
		out.Reader = b.ID
	}
	s.bots.mu.Lock()
	st := s.bots.meta.Interests
	out.Off = s.bots.meta.Senses.WordsOff
	s.bots.mu.Unlock()
	if out.Reader != "" {
		out.ReadMs, out.Reading, out.Error = st.ReadMs, st.busy, st.Error
	}
	return out, nil
}

// SaveInterest is the agent.bots.interests.save call: the user adds an
// interest, or changes one. Kong leaves alone what they chose.
func (s *Service) SaveInterest(in agentproto.BotInterestSaveInput) (agentproto.Interest, error) {
	invalid := func(field, reason string) (agentproto.Interest, error) {
		return agentproto.Interest{}, &agentproto.BotInvalidError{Field: field, Reason: reason}
	}
	if s == nil || s.bots == nil || s.db == nil {
		return agentproto.Interest{}, agentproto.ErrBotNotFound
	}
	now := s.currentTime().UnixMilli()
	it := agentproto.Interest{ID: strings.TrimSpace(in.ID), State: agentproto.InterestActive, Kind: agentproto.InterestTopic, MadeMs: now}
	if it.ID == "" {
		if it.ID, it.BotID = newID("care"), strings.TrimSpace(in.BotID); it.BotID != "" {
			if _, ok := s.Bot(it.BotID); !ok {
				return agentproto.Interest{}, agentproto.ErrBotNotFound
			}
		}
		if in.Subject == nil {
			return invalid("subject", "say what it is")
		}
		it.ByUser = true
	} else {
		l, err := s.interests()
		if err != nil {
			return agentproto.Interest{}, err
		}
		i := slices.IndexFunc(l, func(x agentproto.Interest) bool { return x.ID == it.ID && x.State != agentproto.InterestGone })
		if i < 0 {
			return invalid("id", "there is no such interest")
		}
		it = l[i]
	}
	for _, f := range []struct {
		name  string
		in    *string
		is    *string
		limit int
	}{{"subject", in.Subject, &it.Subject, agentproto.MaxInterestSubjectRunes}, {"about", in.About, &it.About, agentproto.MaxInterestAboutRunes}} {
		if f.in == nil {
			continue
		}
		text := strings.Join(strings.Fields(*f.in), " ")
		switch {
		case text == "" && f.name == "subject":
			return invalid("subject", "say what it is")
		case len([]rune(text)) > f.limit:
			return invalid(f.name, "at most "+strconv.Itoa(f.limit)+" characters")
		case text != "" && botinterests.Phrase(text, f.limit) == "":
			return invalid(f.name, "it looks as if it holds a password or a key")
		}
		*f.is, it.Worded = text, true
	}
	if in.Kind != nil {
		if !slices.Contains(agentproto.InterestKinds, *in.Kind) {
			return invalid("kind", "it is one of "+strings.Join(agentproto.InterestKinds, ", "))
		}
		it.Kind, it.Worded = *in.Kind, true
	}
	if in.State != nil {
		if *in.State != agentproto.InterestActive && *in.State != agentproto.InterestResting {
			return invalid("state", "it is active or resting")
		}
		it.State, it.ByUser, it.EndMs = *in.State, true, 0
	}
	return it, s.changeInterests(botinterests.List{byUser(it, now)}, nil)
}

// RemoveInterest is the agent.bots.interests.remove call: the user does not
// want it. What it was stays known, so that it does not come back.
func (s *Service) RemoveInterest(in agentproto.BotInterestRemoveInput) error {
	if s == nil || s.bots == nil || s.db == nil {
		return agentproto.ErrBotNotFound
	}
	l, err := s.interests()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(l, func(x agentproto.Interest) bool {
		return x.ID == strings.TrimSpace(in.ID) && x.State != agentproto.InterestGone
	})
	if i < 0 {
		return &agentproto.BotInvalidError{Field: "id", Reason: "there is no such interest"}
	}
	it := l[i]
	it.State, it.ByUser, it.Quotes, it.Days, it.Work, it.EndMs = agentproto.InterestRemoved, true, nil, nil, nil, 0
	return s.changeInterests(botinterests.List{byUser(it, s.currentTime().UnixMilli())}, nil)
}

// byUser marks a change as the user's, made now.
func byUser(it agentproto.Interest, now int64) agentproto.Interest {
	at := max(now, it.ChangedMs+1, it.UserMs+1)
	it.ChangedMs, it.UserMs = at, at
	return it
}

// dropInterestsOf forgets what only one bot knew, once it is deleted.
func (s *Service) dropInterestsOf(botID string) error {
	l, err := s.interests()
	if err != nil {
		return err
	}
	var gone botinterests.List
	for _, it := range l {
		if it.BotID == botID && it.State != agentproto.InterestGone {
			it.State, it.Subject, it.About, it.Quotes, it.Days, it.Work = agentproto.InterestGone, "", "", nil, nil, nil
			gone = append(gone, byUser(it, s.currentTime().UnixMilli()))
		}
	}
	return s.changeInterests(gone, nil)
}

// interestsPart is what a bot, or a helper of it, reads of the list, under
// its title and within its share. It is empty while there is nothing.
func (s *Service) interestsPart(botID, title string) botrt.Part {
	l, err := s.interests()
	if err != nil {
		s.diagEvent("agent", "bots.interests_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
	lines := botinterests.Lines(l, botID, botrt.BudgetInterests-botrt.Tokens(title)-1)
	if lines == "" {
		return botrt.Part{}
	}
	return botrt.Part{Title: title, Body: lines}
}
