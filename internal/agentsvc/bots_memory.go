//go:build !ios && !android

package agentsvc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botmemory"
	"kong/internal/kongdb"
)

// What a bot remembers of its user by itself. Once a talk rests, a small model
// picks what is worth keeping; a turn is given what fits its message; and at
// night copies go and what belongs together is merged. The rules are
// botmemory's; docs/specs/bot-companion.md 4.7 has the behavior.

const (
	// botMemoryRest is how long the user has to be silent before Kong looks at
	// what they said, so that a talk is one question and not one a message.
	botMemoryRest = 2 * time.Minute
	// maxBotUnsaved is how many messages wait at most before Kong looks.
	maxBotUnsaved      = 24
	maxBotUnsavedRunes = 4_000 // of one message of the user
	botMemoryRetry     = 10 * time.Minute
	maxBotMemoryTries  = 3
	// A question about new memories shows the stored ones it may touch: all
	// while there are few, or else those about the same things and the newest.
	maxBotMemoriesShown  = 40
	botMemoriesAlike     = 25
	botNightHour         = 3
	maxBotMergesPerNight = 5
	botArchiveKept       = 30 * 24 * time.Hour
	// People a turn is told about are the ones its message names.
	maxBotPeopleTold   = 4
	maxBotPersonRunes  = 1_200
	maxBotPeopleListed = 60
	botTalkUser        = "User"
)

// Why a memory was archived.
const (
	botMemoryReplaced = "replaced"
	botMemoryCopy     = "copy"
	botMemoryExpired  = "expired"
	botMemoryMerged   = "merged"
)

// botMemoryState is where a bot's memory stands, kept across restarts.
type botMemoryState struct {
	// Unsaved is the talk nobody looked at yet, and WroteMs when the user last
	// wrote in it, 0 when only the bot did.
	Unsaved []botmemory.Line `json:"unsaved,omitempty"`
	WroteMs int64            `json:"wrote_ms,omitempty"`
	Tries   int              `json:"tries,omitempty"`
	// NightOn is the last day tidied, and Judged the groups a model has seen.
	NightOn string   `json:"night_on,omitempty"`
	Judged  []string `json:"judged,omitempty"`

	busy  bool
	retry time.Time
}

func (m *botManager) memoryStateLocked(botID string) *botMemoryState {
	st := m.meta.Memory[botID]
	if st == nil {
		if m.meta.Memory == nil {
			m.meta.Memory = map[string]*botMemoryState{}
		}
		st = &botMemoryState{}
		m.meta.Memory[botID] = st
	}
	return st
}

// keepForMemoryLocked keeps a message of a bot's chat until the talk rests.
// Callers hold m.mu.
func (s *Service) keepForMemoryLocked(chatID, who, text string) {
	m := s.bots
	for id, b := range m.bots {
		if b.ChatSessionID != chatID {
			continue
		}
		st := m.memoryStateLocked(id)
		limit := maxBotTalkRunes
		if who == botTalkUser {
			limit = maxBotUnsavedRunes
			st.WroteMs = s.currentTime().UnixMilli()
		}
		st.Unsaved = append(st.Unsaved, botmemory.Line{Who: who, Text: agentproto.TruncateRunes(text, limit), At: s.currentTime()})
		if st.WroteMs == 0 { // the bot alone: the last thing it said is what an answer refers to
			st.Unsaved = st.Unsaved[len(st.Unsaved)-1:]
		}
		s.saveBotsNoteLocked("memory")
	}
}

// tendMemories looks at the talks that rest, and tidies at night.
func (s *Service) tendMemories(now time.Time) {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || s.db == nil {
		return
	}
	local := now.In(s.botLocationLocked())
	for id, b := range m.bots {
		st := m.memoryStateLocked(id)
		if st.busy || now.Before(st.retry) {
			continue
		}
		rests := now.Sub(time.UnixMilli(st.WroteMs)) >= botMemoryRest || len(st.Unsaved) >= maxBotUnsaved
		var run func(agentproto.Bot)
		switch {
		case st.WroteMs > 0 && rests:
			talk := slices.Clone(st.Unsaved)
			run = func(b agentproto.Bot) { s.saveMemories(b, talk) }
		case local.Hour() >= botNightHour && st.NightOn != local.Format("2006-01-02"):
			st.NightOn = local.Format("2006-01-02")
			s.saveBotsNoteLocked("memory")
			run = s.tidyMemories
		default:
			continue
		}
		st.busy = true
		m.wg.Add(1)
		go func(b agentproto.Bot) {
			defer m.wg.Done()
			run(b)
			m.mu.Lock()
			st.busy = false
			m.mu.Unlock()
		}(*b)
	}
}

// saveMemories asks what of a talk to remember, and remembers it.
func (s *Service) saveMemories(b agentproto.Bot, talk []botmemory.Line) {
	added, gone, err := s.saveMemoriesOf(b, talk)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[b.ID] == nil {
		return // deleted meanwhile
	}
	st := m.memoryStateLocked(b.ID)
	if err != nil {
		s.diagEvent("agent", "bots.memory_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		if st.Tries++; st.Tries < maxBotMemoryTries {
			st.retry = s.currentTime().Add(botMemoryRetry)
			s.saveBotsNoteLocked("memory")
			return
		}
	}
	st.Tries, st.WroteMs = 0, 0
	st.Unsaved = slices.Clone(st.Unsaved[min(len(talk), len(st.Unsaved)):])
	for _, l := range st.Unsaved {
		if l.Who == botTalkUser {
			st.WroteMs = l.At.UnixMilli()
		}
	}
	s.saveBotsNoteLocked("memory")
	if added+gone > 0 {
		s.diagEvent("agent", "bots.memory_saved", map[string]any{"bot_id": b.ID, "added": added, "gone": gone})
	}
}

func (s *Service) saveMemoriesOf(b agentproto.Bot, talk []botmemory.Line) (added, gone int, err error) {
	var said strings.Builder
	var at time.Time
	for _, l := range talk {
		if l.Who == botTalkUser {
			said.WriteString(l.Text + "\n")
			at = l.At
		}
	}
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if !ok || !botmemory.SaysSomething(said.String()) {
		return 0, 0, nil
	}
	if _, ok := s.botTextGenerator(chat); !ok {
		return 0, 0, nil // its engine answers no small questions, and the bot has its files
	}
	stored, err := s.botMemories(b.ID)
	if err != nil {
		return 0, 0, err
	}
	if len(stored) > maxBotMemoriesShown {
		alike := botmemory.Rank(said.String(), stored)
		alike = alike[:min(len(alike), botMemoriesAlike)]
		for _, m := range stored {
			if len(alike) < maxBotMemoriesShown && !slices.Contains(alike, m) {
				alike = append(alike, m)
			}
		}
		stored = alike
	}
	// What is known about people is listed after the memories.
	people := s.peopleFacts(b.ID, said.String())
	listed := slices.Clone(stored)
	for _, f := range people {
		listed = append(listed, f.Memory())
	}
	out, err := s.askSmall(chat, botmemory.ExtractPrompt(talk, botTalkUser, listed, s.botNow()))
	if err != nil {
		return 0, 0, err
	}
	changes, ok := botmemory.ParseChanges(out, len(listed))
	if !ok {
		return 0, 0, errNoUsableAnswer
	}
	var drop []kongdb.BotMemoryArchive
	var dropFacts []botmemory.Fact
	for _, i := range changes.Delete {
		if i >= len(stored) {
			dropFacts = append(dropFacts, people[i-len(stored)])
			continue
		}
		drop = append(drop, kongdb.BotMemoryArchive{ID: stored[i].ID, Reason: botMemoryReplaced})
	}
	if err := s.changeMemories(b.ID, changes.Add, "talk", at, drop); err != nil {
		return 0, 0, err
	}
	for _, p := range changes.People {
		if err := s.noteBotPerson(b.ID, p); err != nil {
			return 0, 0, err
		}
	}
	for _, f := range dropFacts {
		if err := s.dropBotPersonFact(b.ID, f); err != nil {
			return 0, 0, err
		}
	}
	return len(changes.Add) + len(changes.People), len(changes.Delete), nil
}

// changeMemories adds memories and archives others in one step.
func (s *Service) changeMemories(botID string, add []botmemory.Memory, source string, saidAt time.Time, drop []kongdb.BotMemoryArchive) error {
	now := s.currentTime()
	rows := make([]kongdb.BotMemoryEntry, 0, len(add))
	for _, m := range add {
		if m.SaidAt.IsZero() {
			m.SaidAt = saidAt
		}
		rows = append(rows, kongdb.BotMemoryEntry{
			ID: newID("mem"), BotID: botID, Content: m.Content, Temporary: m.Temporary,
			Source: source, SaidAtMs: m.SaidAt.UnixMilli(), SavedAtMs: now.UnixMilli(), Uses: m.Uses,
		})
	}
	if len(rows)+len(drop) == 0 {
		return nil
	}
	return s.db.ChangeBotMemories(botID, rows, drop, now.UnixMilli())
}

// botMemories returns what a bot remembers, newest first.
func (s *Service) botMemories(botID string) ([]botmemory.Memory, error) {
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.ListBotMemories(botID)
	if err != nil {
		return nil, err
	}
	zone := s.botNow().Location()
	out := make([]botmemory.Memory, len(rows))
	for i, r := range rows {
		out[i] = botmemory.Memory{ID: r.ID, Content: r.Content, Temporary: r.Temporary, SaidAt: time.UnixMilli(r.SaidAtMs).In(zone), Uses: r.Uses}
	}
	return out, nil
}

// tidyMemories is a bot's nightly run.
func (s *Service) tidyMemories(b agentproto.Bot) {
	now := s.currentTime()
	copies, expired, merged := 0, 0, 0
	err := s.db.DropBotMemoryArchive(b.ID, now.Add(-botArchiveKept).UnixMilli())
	ms, listErr := s.botMemories(b.ID)
	if err == nil {
		err = listErr
	}
	if err == nil && len(ms) > 0 {
		var drop []kongdb.BotMemoryArchive
		same := botmemory.Copies(ms)
		ms = slices.DeleteFunc(ms, func(m botmemory.Memory) bool {
			into, isCopy := same[m.ID]
			switch {
			case isCopy:
				drop = append(drop, kongdb.BotMemoryArchive{ID: m.ID, Reason: botMemoryCopy, Into: into})
				copies++
			case botmemory.IsExpired(m, now):
				drop = append(drop, kongdb.BotMemoryArchive{ID: m.ID, Reason: botMemoryExpired})
				expired++
			default:
				return false
			}
			return true
		})
		if err = s.changeMemories(b.ID, nil, "", now, drop); err == nil {
			merged, err = s.mergeMemories(b, ms)
		}
	}
	if err != nil {
		s.diagEvent("agent", "bots.memory_night_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
	if copies+expired+merged > 0 {
		s.diagEvent("agent", "bots.memory_night", map[string]any{"bot_id": b.ID, "copies": copies, "expired": expired, "merged": merged})
	}
}

// mergeMemories has a model put together what is about the same subject. A
// group it has judged is not asked about again until it changes.
func (s *Service) mergeMemories(b agentproto.Bot, ms []botmemory.Memory) (merged int, err error) {
	chat, _, ok := s.store.FindSession(b.ChatSessionID)
	if _, can := s.botTextGenerator(chat); !ok || !can {
		return 0, nil
	}
	m := s.bots
	m.mu.Lock()
	judged := slices.Clone(m.memoryStateLocked(b.ID).Judged)
	m.mu.Unlock()
	var seen []string
	asked := 0
	for _, cluster := range botmemory.Clusters(ms) {
		key := clusterKey(cluster)
		if slices.Contains(judged, key) {
			seen = append(seen, key)
			continue
		}
		if asked == maxBotMergesPerNight || err != nil {
			continue // another night
		}
		asked++
		var out string
		if out, err = s.askSmall(chat, botmemory.MergePrompt(cluster)); err != nil {
			continue
		}
		seen = append(seen, key)
		merge, ok := botmemory.ParseMerge(out, cluster)
		if !ok || len(merge.Delete) == 0 {
			continue
		}
		for i := range merge.Add {
			for _, c := range cluster {
				if slices.Contains(merge.Delete, c.ID) {
					merge.Add[i].Uses = max(merge.Add[i].Uses, c.Uses)
				}
			}
		}
		drop := make([]kongdb.BotMemoryArchive, len(merge.Delete))
		for i, id := range merge.Delete {
			drop[i] = kongdb.BotMemoryArchive{ID: id, Reason: botMemoryMerged}
		}
		if err = s.changeMemories(b.ID, merge.Add, "night", s.currentTime(), drop); err == nil {
			merged += len(drop)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.bots[b.ID] != nil {
		m.memoryStateLocked(b.ID).Judged = seen
		s.saveBotsNoteLocked("memory")
	}
	return merged, err
}

func clusterKey(cluster []botmemory.Memory) string {
	ids := make([]string, len(cluster))
	for i, m := range cluster {
		ids[i] = m.ID
	}
	slices.Sort(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, " ")))
	return hex.EncodeToString(sum[:8])
}

const (
	botMemoryPart  = "What you remember about your user:"
	botPeoplePart  = "People in their life you know about, by the names of their files in " + agentproto.BotPeopleDir + "/ in your folder:"
	botPersonPart  = "About the people they mention:"
	botJustSaid    = "What they said just before this conversation began:"
	botJustSaidFor = 6 // messages
)

// botMemoryParts is what a turn is told of what the bot remembers: what goes
// with the message that starts it and what was said right before.
func (s *Service) botMemoryParts(b agentproto.Bot, sess agentproto.Session) []string {
	talk, _ := s.botTalkOf(sess.ID)
	message := strings.Join(talk[max(0, len(talk)-3):], "\n")
	var parts []string
	ms, err := s.botMemories(b.ID)
	if err != nil {
		s.diagEvent("agent", "bots.memory_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
	}
	if found := botmemory.Recall(message, ms); len(found) > 0 {
		all := len(found) == len(ms)
		if !all {
			s.countMemoryUses(b.ID, found)
		}
		parts = append(parts, botMemoryPart+"\n"+botmemory.Context(found, all))
	}
	people := s.botPeople(b.ID)
	names := make([]string, len(people))
	var about []string
	for i, p := range people {
		names[i] = p.Name
		if len(about) < maxBotPeopleTold && botmemory.Names(message, p.Name) {
			about = append(about, "- "+p.Name+": "+agentproto.TruncateRunes(strings.Join(p.Facts, "; "), maxBotPersonRunes))
		}
	}
	if len(names) > 0 {
		parts = append(parts, botPeoplePart+"\n"+strings.Join(names, ", "))
	}
	if len(about) > 0 {
		parts = append(parts, botPersonPart+"\n"+strings.Join(about, "\n"))
	}
	// Right after Start over, what was said before it is not saved yet.
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	var just []string
	if st := s.bots.meta.Memory[b.ID]; st != nil {
		for _, l := range st.Unsaved {
			if l.At.UnixMilli() < sess.ContextClearedAtMs {
				just = append(just, "- "+l.Who+": "+agentproto.TruncateRunes(l.Text, maxBotTalkRunes))
			}
		}
	}
	if len(just) > 0 {
		parts = append(parts, botJustSaid+"\n"+strings.Join(just[max(0, len(just)-botJustSaidFor):], "\n"))
	}
	return parts
}

func (s *Service) countMemoryUses(botID string, ms []botmemory.Memory) {
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
	}
	if err := s.db.CountBotMemoryUses(botID, ids); err != nil {
		s.diagEvent("agent", "bots.memory_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
}

// botPeople reads what a bot knows about the people in its user's life.
func (s *Service) botPeople(botID string) []agentproto.BotPerson {
	dir, err := s.bots.files.dir(botID)
	if err != nil {
		return nil
	}
	entries, _ := os.ReadDir(filepath.Join(dir, agentproto.BotPeopleDir))
	var out []agentproto.BotPerson
	for _, e := range entries {
		name, isText := strings.CutSuffix(e.Name(), ".md")
		if !isText || e.IsDir() || strings.HasPrefix(name, ".") || len(out) == maxBotPeopleListed {
			continue
		}
		p := agentproto.BotPerson{Name: name, File: agentproto.BotPeopleDir + "/" + e.Name()}
		text, _ := s.bots.files.read(botID, p.File)
		for line := range strings.Lines(text) {
			if f := personFact(line); f != "" {
				p.Facts = append(p.Facts, f)
			}
		}
		out = append(out, p)
	}
	return out
}

// maxPeopleFactsShown is how many facts about people a question lists.
const maxPeopleFactsShown = 60

// peopleFacts lists what is known about people, those that text names first.
func (s *Service) peopleFacts(botID, text string) []botmemory.Fact {
	var named, others []botmemory.Fact
	for _, p := range s.botPeople(botID) {
		for _, f := range p.Facts {
			if fact := (botmemory.Fact{Name: p.Name, Text: f}); botmemory.Names(text, p.Name) {
				named = append(named, fact)
			} else {
				others = append(others, fact)
			}
		}
	}
	all := append(named, others...)
	return all[:min(len(all), maxPeopleFactsShown)]
}

// dropBotPersonFact takes a fact out of the file of somebody in the user's life.
func (s *Service) dropBotPersonFact(botID string, f botmemory.Fact) error {
	file := agentproto.BotPeopleDir + "/" + f.Name + ".md"
	text, ok := s.bots.files.read(botID, file)
	if !ok {
		return nil
	}
	lines := strings.Split(text, "\n")
	kept := slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return personFact(line) == f.Text })
	if len(kept) == len(lines) {
		return nil
	}
	return s.bots.files.write(botID, file, strings.Join(kept, "\n"))
}

// personFact is the fact on a line of a person's file, "" for a heading.
func personFact(line string) string {
	line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "-*"))
	if strings.HasPrefix(line, "#") {
		return ""
	}
	return line
}

// noteBotPerson adds a fact to the file of somebody in the user's life.
func (s *Service) noteBotPerson(botID string, f botmemory.Fact) error {
	name := strings.TrimSpace(strings.Trim(strings.TrimPrefix(f.Name, "@"), ". "))
	if name == "" || strings.ContainsAny(name, `/\:*?"<>|`) || len(name) > 80 {
		return nil // no name a file can have
	}
	for _, p := range s.botPeople(botID) {
		if strings.EqualFold(p.Name, name) {
			if slices.ContainsFunc(p.Facts, func(have string) bool { return strings.EqualFold(have, f.Text) }) {
				return nil
			}
			name = p.Name
		}
	}
	file := agentproto.BotPeopleDir + "/" + name + ".md"
	text, ok := s.bots.files.read(botID, file)
	if !ok {
		text = "# " + name + "\n\n"
	}
	return s.bots.files.write(botID, file, strings.TrimRight(text, "\n")+strings.Repeat("\n", map[bool]int{true: 1, false: 2}[ok])+"- "+f.Text+"\n")
}

// BotMemories lists what a bot remembers.
func (s *Service) BotMemories(in agentproto.BotMemoriesInput) (out agentproto.BotMemoriesResult, err error) {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return out, agentproto.ErrBotNotFound
	}
	ms, err := s.botMemories(b.ID)
	if err != nil {
		return out, err
	}
	out.People = s.botPeople(b.ID)
	if query := strings.TrimSpace(in.Query); query != "" {
		ms = botmemory.Rank(query, ms)
		out.People = slices.DeleteFunc(out.People, func(p agentproto.BotPerson) bool {
			return len(botmemory.Rank(query, []botmemory.Memory{{Content: p.Name + " " + strings.Join(p.Facts, " ")}})) == 0
		})
	}
	for _, m := range ms {
		out.Memories = append(out.Memories, agentproto.BotMemory{ID: m.ID, Content: m.Content, Temporary: m.Temporary, SaidAtMs: m.SaidAt.UnixMilli()})
	}
	return out, nil
}

// ForgetBotMemory removes a memory for good.
func (s *Service) ForgetBotMemory(in agentproto.BotForgetInput) error {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return agentproto.ErrBotNotFound
	}
	found, err := s.db.ForgetBotMemory(b.ID, strings.TrimSpace(in.MemoryID))
	if err == nil && !found {
		return &agentproto.BotInvalidError{Field: "memory_id", Reason: "there is no such memory"}
	}
	return err
}

// HandleBotMemory runs a bot_memory tool call.
func (s *Service) HandleBotMemory(sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotMemory)
	if err != nil {
		return nil, err
	}
	var in struct {
		Action    string `json:"action"`
		Query     string `json:"query"`
		Content   string `json:"content"`
		Person    string `json:"person"`
		Temporary bool   `json:"temporary"`
		ID        string `json:"id"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: err.Error()}
	}
	switch in.Action {
	case "search":
		found, err := s.BotMemories(agentproto.BotMemoriesInput{ID: b.ID, Query: in.Query})
		if err != nil {
			return nil, err
		}
		found.Memories = found.Memories[:min(len(found.Memories), maxBotMemoriesShown)]
		used := make([]botmemory.Memory, len(found.Memories))
		for i, m := range found.Memories {
			used[i].ID = m.ID
		}
		if in.Query != "" {
			s.countMemoryUses(b.ID, used)
		}
		return json.Marshal(found)
	case "add":
		content := strings.Join(strings.Fields(in.Content), " ")
		switch {
		case content == "":
			return nil, &agentproto.BotInvalidError{Field: "content", Reason: "say what to remember"}
		case botmemory.IsSecret(content):
			return nil, &agentproto.BotInvalidError{Field: "content", Reason: "this looks like a password, a key, or a card number, which are never remembered"}
		}
		if in.Person != "" {
			if err := s.noteBotPerson(b.ID, botmemory.Fact{Name: in.Person, Text: agentproto.TruncateRunes(content, 600)}); err != nil {
				return nil, err
			}
			break
		}
		ms, err := s.botMemories(b.ID)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(ms, func(m botmemory.Memory) bool { return strings.EqualFold(m.Content, content) }) {
			add := []botmemory.Memory{{Content: agentproto.TruncateRunes(content, 600), Temporary: in.Temporary}}
			if err := s.changeMemories(b.ID, add, "bot", s.currentTime(), nil); err != nil {
				return nil, err
			}
		}
	case "forget":
		if err := s.ForgetBotMemory(agentproto.BotForgetInput{ID: b.ID, MemoryID: in.ID}); err != nil {
			return nil, err
		}
	default:
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "it is search, add, or forget"}
	}
	return json.RawMessage(`{"ok":true}`), nil
}
