//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// A bot keeps its own rules, preferences, facts, and work log, and shares
// facts about the user (about_you) with every other bot. The bot decides what
// to save; the user sees, corrects, and removes entries by asking it. Entries
// live in kong.db, so New chat and engine switches never lose them.

var errBotMemoryNoDB = errors.New("bot memory needs this computer's Kong database")

// botMemoryResult is what bot_memory returns.
type botMemoryResult struct {
	Saved   *agentproto.BotMemoryEntry  `json:"saved,omitempty"`
	Updated *agentproto.BotMemoryEntry  `json:"updated,omitempty"`
	Forgot  *agentproto.BotMemoryEntry  `json:"forgot,omitempty"`
	Entries []agentproto.BotMemoryEntry `json:"entries,omitempty"`
	// AlreadySaved is true when save found the same entry and kept it.
	AlreadySaved bool `json:"already_saved,omitempty"`
	// More counts entries a list or search left out.
	More int `json:"more,omitempty"`
}

// HandleBotMemory runs a bot_memory call from a bot's chat.
func (s *Service) HandleBotMemory(sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok || !sess.IsBotChat() || sess.BotID == "" {
		return nil, &agentproto.BotInvalidError{Field: "session", Reason: "bot_memory is only for a bot's chat"}
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return nil, agentproto.ErrBotNotFound
	}
	var args agentproto.BotMemoryArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "arguments", Reason: err.Error()}
	}
	var res botMemoryResult
	var err error
	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "save":
		res, err = s.saveBotMemory(b, args.Kind, args.Text)
	case "update":
		res, err = s.updateBotMemory(b, args.ID, args.Text)
	case "forget":
		res, err = s.forgetBotMemory(b, args.ID)
	case "list", "":
		res, err = s.listBotMemory(b, args.Kind)
	case "search":
		res, err = s.searchBotMemory(b, args.Query)
	default:
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: "use save, update, forget, list, or search"}
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

func newBotMemoryID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, 10)
	for i := range buf {
		buf[i] = alphabet[rand.IntN(len(alphabet))]
	}
	return agentproto.BotMemoryIDPrefix + string(buf)
}

// normalizeBotMemoryText folds whitespace and checks the size of one entry.
func normalizeBotMemoryText(raw string) (string, error) {
	text := strings.Join(strings.Fields(raw), " ")
	if text == "" {
		return "", &agentproto.BotInvalidError{Field: "text", Reason: "required"}
	}
	if !utf8.ValidString(text) {
		return "", &agentproto.BotInvalidError{Field: "text", Reason: "not valid text"}
	}
	if len(text) > agentproto.MaxBotMemoryTextBytes {
		return "", &agentproto.BotInvalidError{Field: "text", Reason: fmt.Sprintf("at most %d bytes; save one thing per entry", agentproto.MaxBotMemoryTextBytes)}
	}
	return redactCardDetails(text), nil
}

// Card details never stay in memory, even when a bot saves them by mistake.
// Card numbers have 15 to 19 digits; shorter runs are phone or order numbers.
var (
	botMemoryCardNumber   = regexp.MustCompile(`\b\d(?:[ -]?\d){14,18}\b`)
	botMemoryCardExpiry   = regexp.MustCompile(`(?i)\b(exp(?:iry|ires|iration)?(?:\s+date)?|valid\s+(?:thru|through|until))(\s*[:=]?\s*)\d{1,2}\s*/\s*\d{2,4}\b`)
	botMemoryCardSecurity = regexp.MustCompile(`(?i)\b(cvv2?|cvc2?|cid|security\s+code)(\s*[:=]?\s*)\d{3,4}\b`)
)

// redactCardDetails replaces card numbers, expiry dates, and security codes with placeholders.
func redactCardDetails(text string) string {
	text = botMemoryCardNumber.ReplaceAllStringFunc(text, func(m string) string {
		if !luhnValid(m) {
			return m
		}
		return "[card number removed]"
	})
	text = botMemoryCardExpiry.ReplaceAllString(text, "${1}${2}[expiry removed]")
	return botMemoryCardSecurity.ReplaceAllString(text, "${1}${2}[security code removed]")
}

// luhnValid reports whether the digits in s pass the card number checksum.
func luhnValid(s string) bool {
	sum, double := 0, false
	for i := len(s) - 1; i >= 0; i-- {
		c := s[i]
		if c < '0' || c > '9' {
			continue
		}
		d := int(c - '0')
		if double {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

// botMemoryRows reads what a bot sees: its own entries and the shared ones.
func (s *Service) botMemoryRows(botID string) ([]kongdb.BotMemoryRow, error) {
	if s.db == nil {
		return nil, errBotMemoryNoDB
	}
	return s.db.ListBotMemory(botID, true)
}

func (s *Service) botMemoryEntry(r kongdb.BotMemoryRow, forBotID string) agentproto.BotMemoryEntry {
	e := agentproto.BotMemoryEntry{ID: r.ID, Kind: r.Kind, Text: r.Text, CreatedMs: r.CreatedMs, UpdatedMs: r.UpdatedMs}
	if r.BotID == "" && r.SavedBy != forBotID {
		if other, ok := s.Bot(r.SavedBy); ok {
			e.SavedBy = other.Name
		}
	}
	return e
}

func (s *Service) saveBotMemory(b agentproto.Bot, rawKind, rawText string) (botMemoryResult, error) {
	kind := agentproto.BotMemoryFact
	if strings.TrimSpace(rawKind) != "" {
		k, ok := agentproto.NormalizeBotMemoryKind(rawKind)
		if !ok {
			return botMemoryResult{}, &agentproto.BotInvalidError{Field: "kind", Reason: "use rule, preference, fact, about_you, or log"}
		}
		kind = k
	}
	text, err := normalizeBotMemoryText(rawText)
	if err != nil {
		return botMemoryResult{}, err
	}
	rows, err := s.botMemoryRows(b.ID)
	if err != nil {
		return botMemoryResult{}, err
	}
	owner := b.ID
	if kind == agentproto.BotMemoryAboutYou {
		owner = ""
	}
	capped := 0
	for _, r := range rows {
		if r.Kind == kind && r.BotID == owner && strings.EqualFold(r.Text, text) && kind != agentproto.BotMemoryLog {
			e := s.botMemoryEntry(r, b.ID)
			return botMemoryResult{Saved: &e, AlreadySaved: true}, nil
		}
		if r.Kind != agentproto.BotMemoryLog && r.BotID == owner {
			capped++
		}
	}
	if kind != agentproto.BotMemoryLog && capped >= agentproto.MaxBotMemoryEntries {
		return botMemoryResult{}, &agentproto.BotInvalidError{Field: "memory", Reason: fmt.Sprintf("memory is full (%d entries); merge or forget old entries first", agentproto.MaxBotMemoryEntries)}
	}
	nowMs := s.currentTime().UnixMilli()
	row := kongdb.BotMemoryRow{ID: newBotMemoryID(), BotID: owner, SavedBy: b.ID, Kind: kind, Text: text, CreatedMs: nowMs, UpdatedMs: nowMs}
	if err := s.db.InsertBotMemory(row); err != nil {
		return botMemoryResult{}, err
	}
	if kind == agentproto.BotMemoryLog {
		if err := s.db.PruneBotMemoryKind(b.ID, agentproto.BotMemoryLog, agentproto.MaxBotMemoryLogEntries); err != nil {
			s.diagEvent("agent", "bots.memory_prune_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
		}
	}
	e := s.botMemoryEntry(row, b.ID)
	return botMemoryResult{Saved: &e}, nil
}

// findBotMemory returns the entry a bot may see by ID.
func (s *Service) findBotMemory(b agentproto.Bot, id string) (kongdb.BotMemoryRow, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return kongdb.BotMemoryRow{}, &agentproto.BotInvalidError{Field: "id", Reason: "required; list or search memory to find it"}
	}
	rows, err := s.botMemoryRows(b.ID)
	if err != nil {
		return kongdb.BotMemoryRow{}, err
	}
	for _, r := range rows {
		if r.ID == id {
			return r, nil
		}
	}
	return kongdb.BotMemoryRow{}, &agentproto.BotInvalidError{Field: "id", Reason: "no such memory entry; list or search memory to find it"}
}

// updateBotMemory corrects an entry. Any bot may correct a shared fact about the user.
func (s *Service) updateBotMemory(b agentproto.Bot, id, rawText string) (botMemoryResult, error) {
	r, err := s.findBotMemory(b, id)
	if err != nil {
		return botMemoryResult{}, err
	}
	text, err := normalizeBotMemoryText(rawText)
	if err != nil {
		return botMemoryResult{}, err
	}
	nowMs := s.currentTime().UnixMilli()
	if _, err := s.db.UpdateBotMemoryText(r.ID, text, nowMs); err != nil {
		return botMemoryResult{}, err
	}
	r.Text, r.UpdatedMs = text, nowMs
	e := s.botMemoryEntry(r, b.ID)
	return botMemoryResult{Updated: &e}, nil
}

// forgetBotMemory removes an entry. A shared fact about the user is removed
// only by the bot that saved it; another bot can correct it instead.
func (s *Service) forgetBotMemory(b agentproto.Bot, id string) (botMemoryResult, error) {
	r, err := s.findBotMemory(b, id)
	if err != nil {
		return botMemoryResult{}, err
	}
	if r.BotID == "" && r.SavedBy != b.ID {
		name := "the bot that saved it"
		if other, ok := s.Bot(r.SavedBy); ok {
			name = other.Name
		}
		return botMemoryResult{}, &agentproto.BotInvalidError{Field: "id", Reason: fmt.Sprintf("only %s can remove this shared fact; correct it with update, or tell the user to ask %s", name, name)}
	}
	if _, err := s.db.DeleteBotMemory(r.ID); err != nil {
		return botMemoryResult{}, err
	}
	e := s.botMemoryEntry(r, b.ID)
	return botMemoryResult{Forgot: &e}, nil
}

// botMemoryListLogs is how many work log entries a plain list shows.
const botMemoryListLogs = 30

func (s *Service) listBotMemory(b agentproto.Bot, rawKind string) (botMemoryResult, error) {
	kind := ""
	if strings.TrimSpace(rawKind) != "" {
		k, ok := agentproto.NormalizeBotMemoryKind(rawKind)
		if !ok {
			return botMemoryResult{}, &agentproto.BotInvalidError{Field: "kind", Reason: "use rule, preference, fact, about_you, or log"}
		}
		kind = k
	}
	rows, err := s.botMemoryRows(b.ID)
	if err != nil {
		return botMemoryResult{}, err
	}
	res := botMemoryResult{Entries: []agentproto.BotMemoryEntry{}}
	var logs []kongdb.BotMemoryRow
	for _, r := range rows {
		if kind != "" && r.Kind != kind {
			continue
		}
		if r.Kind == agentproto.BotMemoryLog {
			logs = append(logs, r)
			continue
		}
		res.Entries = append(res.Entries, s.botMemoryEntry(r, b.ID))
	}
	keep := botMemoryListLogs
	if kind == agentproto.BotMemoryLog {
		keep = 100
	}
	if len(logs) > keep {
		res.More = len(logs) - keep
		logs = logs[len(logs)-keep:]
	}
	for _, r := range logs {
		res.Entries = append(res.Entries, s.botMemoryEntry(r, b.ID))
	}
	return res, nil
}

// searchBotMemory finds entries containing every word of the query, newest first.
func (s *Service) searchBotMemory(b agentproto.Bot, query string) (botMemoryResult, error) {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return botMemoryResult{}, &agentproto.BotInvalidError{Field: "query", Reason: "required"}
	}
	rows, err := s.botMemoryRows(b.ID)
	if err != nil {
		return botMemoryResult{}, err
	}
	var hits []kongdb.BotMemoryRow
	for _, r := range rows {
		text := strings.ToLower(r.Text)
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			hits = append(hits, r)
		}
	}
	slices.Reverse(hits) // newest saved first among entries changed in one millisecond
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].UpdatedMs > hits[j].UpdatedMs })
	res := botMemoryResult{Entries: []agentproto.BotMemoryEntry{}}
	if len(hits) > agentproto.MaxBotMemorySearchHits {
		res.More = len(hits) - agentproto.MaxBotMemorySearchHits
		hits = hits[:agentproto.MaxBotMemorySearchHits]
	}
	for _, r := range hits {
		res.Entries = append(res.Entries, s.botMemoryEntry(r, b.ID))
	}
	return res, nil
}

// deleteBotMemory removes a deleted bot's memory and the shared facts it saved.
func (s *Service) deleteBotMemory(botID string) {
	if s.db == nil {
		return
	}
	if err := s.db.DeleteBotMemoryOfBot(botID); err != nil {
		s.diagEvent("agent", "bots.memory_delete_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
}

// Caps on each part of memory the bot block carries. Entries past a cap are
// left out oldest first and stay findable with bot_memory search.
const (
	botBlockAboutYouBytes   = 2 * 1024
	botBlockRuleBytes       = 4 * 1024
	botBlockPreferenceBytes = 2 * 1024
	botBlockFactBytes       = 4 * 1024
	botBlockLogBytes        = 2 * 1024
	botBlockLogEntries      = 20
)

// botMemorySection is one part of memory in the bot block.
type botMemorySection struct {
	lines   []string
	omitted int
}

// botBlockMemory splits a bot's memory into the bot block's parts, newest
// kept first within each cap, then put back in saved order.
func botBlockMemory(rows []kongdb.BotMemoryRow, botID string, loc func(int64) string) map[string]botMemorySection {
	byKind := map[string][]kongdb.BotMemoryRow{}
	for _, r := range rows {
		if r.Kind == agentproto.BotMemoryAboutYou && r.BotID != "" {
			continue
		}
		if r.Kind != agentproto.BotMemoryAboutYou && r.BotID != botID {
			continue
		}
		byKind[r.Kind] = append(byKind[r.Kind], r)
	}
	caps := map[string]int{
		agentproto.BotMemoryAboutYou:   botBlockAboutYouBytes,
		agentproto.BotMemoryRule:       botBlockRuleBytes,
		agentproto.BotMemoryPreference: botBlockPreferenceBytes,
		agentproto.BotMemoryFact:       botBlockFactBytes,
		agentproto.BotMemoryLog:        botBlockLogBytes,
	}
	out := map[string]botMemorySection{}
	for kind, list := range byKind {
		// Rows arrive in saved order; keep it for entries saved in one millisecond.
		sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedMs < list[j].CreatedMs })
		budget := caps[kind]
		var kept []string
		omitted := 0
		for i := len(list) - 1; i >= 0; i-- {
			r := list[i]
			line := "- " + r.Text + " (" + r.ID + ")"
			if kind == agentproto.BotMemoryLog {
				line = "- " + loc(r.CreatedMs) + ": " + r.Text
			}
			if len(line)+1 > budget || (kind == agentproto.BotMemoryLog && len(kept) >= botBlockLogEntries) {
				omitted = i + 1
				break
			}
			budget -= len(line) + 1
			kept = append(kept, line)
		}
		slices.Reverse(kept)
		out[kind] = botMemorySection{lines: kept, omitted: omitted}
	}
	return out
}
