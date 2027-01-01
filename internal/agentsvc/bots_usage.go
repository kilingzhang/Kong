//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Every model call of a bot has an owner: who asked for it. The count is kept
// in bot_usage, a row for each owner and day (docs/specs/bot-runtime-tech.md 10).
// There is no limit anywhere; the numbers are for the user to see.

// botUsageKeepDays is how long usage is kept.
const botUsageKeepDays = 90

// botTurnOwner says who a settled turn of a bot's session counts under, and
// for a routine or a piece of the bot's own work which one.
func (s *Service) botTurnOwner(sess agentproto.Session, outcome TurnOutcome) (kind, owner string) {
	if !sess.IsBotChat() {
		if sess.Helper != nil && sess.Helper.RoutineID != "" {
			return agentproto.BotUsageRoutine, sess.Helper.RoutineID
		}
		if sess.Helper != nil && sess.Helper.WorkID != "" {
			return agentproto.BotUsageOwnWork, sess.Helper.WorkID
		}
		if routine := s.flowRoutineOf(sess); routine != "" {
			return agentproto.BotUsageRoutine, routine
		}
		if sess.Helper != nil && !sess.Helper.ForUser {
			return agentproto.BotUsageUpkeep, ""
		}
		return agentproto.BotUsageWork, ""
	}
	switch outcome.Origin {
	case TurnOriginCheckIn, TurnOriginFollowUp, TurnOriginNews:
		return agentproto.BotUsageOnItsOwn, ""
	case TurnOriginSystem, TurnOriginWorkDone:
		// Kong woke it for work that ended, which a message of the user began.
		return agentproto.BotUsageWork, ""
	}
	return agentproto.BotUsageTalk, ""
}

// countBotTurn counts a settled turn of a bot of this computer, and the
// reviews its engine made of the turn's commands.
func (s *Service) countBotTurn(b agentproto.Bot, sess agentproto.Session, outcome TurnOutcome) {
	kind, owner := s.botTurnOwner(sess, outcome)
	s.addBotUsage(b.ID, kind, owner, outcome.Use)
	s.countBotSidesSoon(b.ID, sess, kind, owner)
}

// countWorkElsewhere counts a turn of a bot's work on another computer.
func (s *Service) countWorkElsewhere(t agentproto.TurnEnded) {
	use := t.Use
	if use.Tokens <= 0 {
		use = agentproto.ModelUse{Calls: 1, Tokens: t.Tokens} // from a Kong that counts only this
	}
	s.addBotUsage(t.BotID, agentproto.BotUsageWork, "", use)
}

// addBotUsage adds what model calls used to today's row of their owner.
func (s *Service) addBotUsage(botID, kind, owner string, use agentproto.ModelUse) {
	if use.Tokens <= 0 || s.db == nil {
		return
	}
	if _, ok := s.Bot(botID); !ok {
		return
	}
	now := s.botNow()
	err := s.db.AddBotUsage(kongdb.BotUsageRow{
		Day: now.Format(time.DateOnly), BotID: botID, Kind: kind, Owner: owner,
		Calls: max(use.Calls, 1), Tokens: use.Tokens, Input: use.Input, Cached: use.Cached, Output: use.Output,
	}, now.AddDate(0, 0, -botUsageKeepDays).Format(time.DateOnly))
	if err != nil {
		s.diagEvent("agent", "bots.usage_failed", map[string]any{"bot_id": botID, "error": err.Error()})
	}
}

// BotUsage returns what each owner used of each bot's tokens, day by day.
func (s *Service) BotUsage(in agentproto.BotUsageInput) agentproto.BotUsageResult {
	days := in.Days
	if days <= 0 {
		days = 7
	}
	days = min(days, botUsageKeepDays)
	now := s.botNow()
	out := agentproto.BotUsageResult{Rows: []agentproto.BotUsageRow{}}
	for i := days - 1; i >= 0; i-- {
		out.Days = append(out.Days, now.AddDate(0, 0, -i).Format(time.DateOnly))
	}
	if s.db == nil {
		return out
	}
	rows, err := s.db.ListBotUsage(out.Days[0])
	if err != nil {
		s.diagEvent("agent", "bots.usage_failed", map[string]any{"error": err.Error()})
		return out
	}
	names := map[string]string{}
	s.bots.mu.Lock()
	for id, r := range s.bots.routines {
		names[id] = r.Routine.Name
	}
	for id, w := range s.bots.own.pieces {
		names[id] = w.Title
	}
	s.bots.mu.Unlock()
	for _, r := range rows {
		out.Rows = append(out.Rows, agentproto.BotUsageRow{
			Day: r.Day, BotID: r.BotID, Kind: r.Kind, Owner: r.Owner, OwnerName: names[r.Owner],
			Calls: r.Calls, Tokens: r.Tokens, Input: r.Input, Cached: r.Cached, Output: r.Output,
		})
	}
	slices.SortFunc(out.Rows, func(a, b agentproto.BotUsageRow) int {
		return cmp.Or(cmp.Compare(a.Day, b.Day), cmp.Compare(a.BotID, b.BotID), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Owner, b.Owner))
	})
	return out
}

// moveOldBotUsage moves the usage an older Kong kept beside the bots into
// bot_usage, once. Each of its sources has an owner today.
func (s *Service) moveOldBotUsage(metaJSON string) {
	var was struct {
		Usage map[string]map[string]map[string]int64 `json:"usage_by_source"`
	}
	if json.Unmarshal([]byte(metaJSON), &was) != nil || len(was.Usage) == 0 || s.db == nil {
		return
	}
	kinds := map[string]string{"chat": agentproto.BotUsageTalk, "routine": agentproto.BotUsageRoutine, "check_in": agentproto.BotUsageOnItsOwn, "work": agentproto.BotUsageWork}
	for botID, days := range was.Usage {
		for day, sources := range days {
			for source, tokens := range sources {
				kind := cmp.Or(kinds[source], agentproto.BotUsageTalk)
				if err := s.db.AddBotUsage(kongdb.BotUsageRow{Day: day, BotID: botID, Kind: kind, Calls: 1, Tokens: tokens}, ""); err != nil {
					s.diagEvent("agent", "bots.usage_failed", map[string]any{"bot_id": botID, "error": err.Error()})
					return // it stays where it was, for the next start
				}
			}
		}
	}
	s.bots.mu.Lock()
	s.saveBotsNoteLocked("usage") // without the old count
	s.bots.mu.Unlock()
}

// Codex reviews the commands of a turn in a conversation of its own, which it
// keeps beside the reviewed one and adds to with every review. Kong does not
// run that conversation, but it can read its record.

const (
	// botSideKept is how long a side conversation that no longer grows is remembered.
	botSideKept = 7 * 24 * time.Hour
	// botSideTail is how much of the end of a record is read for its last count.
	botSideTail   = 256 << 10
	botReviewKind = "guardian"
)

// botSideCount is how much of a side conversation is counted.
type botSideCount struct {
	Use  agentproto.ModelUse `json:"use"`
	AtMs int64               `json:"at_ms"`
}

// countBotSidesSoon counts in the background what the engine used beside a
// bot's session since the last look: its reviewer of commands, and the
// sub-agents the engine started itself. Kong owns none of those
// conversations, so their usage is read from the engine's own records.
func (s *Service) countBotSidesSoon(botID string, sess agentproto.Session, kind, owner string) {
	thread := sess.ActiveNativeThreadID()
	dir := codexSessionsDir(lookupCodexRolloutPath(thread))
	if thread == "" || dir == "" {
		return
	}
	m := s.bots
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		s.countBotSides(botID, thread, dir, s.currentTime(), kind, owner)
	}()
}

// countBotSides adds what the side conversations of one conversation used
// since they were last counted: a review under review, anything else under
// kind and owner, which is who the conversation itself works for. dir holds
// the engine's records, a folder for each day. A side conversation that began
// before Kong counted anything is counted from where it stands: what it used
// until then belongs to no day Kong has a row for.
func (s *Service) countBotSides(botID, thread, dir string, now time.Time, kind, owner string) {
	since := s.botUsageSince()
	var files []string
	for _, day := range []time.Time{now.AddDate(0, 0, -1), now} {
		found, _ := filepath.Glob(filepath.Join(dir, day.Format("2006/01/02"), "rollout-*.jsonl"))
		files = append(files, found...)
	}
	// A side conversation may have its own: a sub-agent's review, or the
	// sub-agent of a sub-agent. A record is written after the one it was
	// started from, so one pass in the order of their names finds them all.
	slices.Sort(files)
	family := map[string]bool{thread: true}
	var reviews, others agentproto.ModelUse
	remembered := false
	m := s.bots
	for _, file := range files {
		head := s.codexRolloutHead(file)
		id, sideKind := head.id, head.kind
		if id == "" || !family[head.parent] {
			continue
		}
		family[id] = true
		total := readCodexRolloutUse(file)
		m.mu.Lock()
		have := m.meta.Sides[id]
		if have == nil {
			have = &botSideCount{}
			if head.atMs > 0 && head.atMs < since {
				have.Use, have.AtMs, remembered = total, now.UnixMilli(), true
			}
			if m.meta.Sides == nil {
				m.meta.Sides = map[string]*botSideCount{}
			}
			m.meta.Sides[id] = have
		}
		if total.Tokens > have.Use.Tokens {
			added := agentproto.ModelUse{
				Calls: max(total.Calls-have.Use.Calls, 1), Tokens: total.Tokens - have.Use.Tokens,
				Input: max(total.Input-have.Use.Input, 0), Cached: max(total.Cached-have.Use.Cached, 0), Output: max(total.Output-have.Use.Output, 0),
			}
			if sideKind == botReviewKind {
				reviews = reviews.Plus(added)
			} else {
				others = others.Plus(added)
			}
			have.Use, have.AtMs = total, now.UnixMilli()
		}
		m.mu.Unlock()
	}
	m.mu.Lock()
	for id, c := range m.meta.Sides {
		if now.Sub(time.UnixMilli(c.AtMs)) > botSideKept {
			delete(m.meta.Sides, id)
		}
	}
	if remembered || reviews.Tokens+others.Tokens > 0 {
		s.saveBotsNoteLocked("sides")
	}
	m.mu.Unlock()
	s.addBotUsage(botID, agentproto.BotUsageReview, "", reviews)
	s.addBotUsage(botID, kind, owner, others)
}

// botUsageSince is when Kong began to count what bots use on this computer,
// read once, or 0 when nothing is on record.
func (s *Service) botUsageSince() int64 {
	t := &s.tokens
	t.tokenMu.Lock()
	defer t.tokenMu.Unlock()
	if !t.usageSinceRead && s.db != nil {
		t.usageSinceMs, _ = s.db.BotUsageSinceMs()
		t.usageSinceRead = true
	}
	return t.usageSinceMs
}

// codexRolloutHeadsKept is how many record heads are remembered.
const codexRolloutHeadsKept = 4096

// codexRolloutHead is who a record belongs to, and when its conversation began.
type codexRolloutHead struct {
	id, parent, kind string
	atMs             int64
}

// codexRolloutHead is readCodexRolloutHead, read once for each record: the
// head of a record never changes, and a day has hundreds of them.
func (s *Service) codexRolloutHead(file string) codexRolloutHead {
	t := &s.tokens
	t.tokenMu.Lock()
	h, ok := t.rolloutHeads[file]
	t.tokenMu.Unlock()
	if ok {
		return h
	}
	h = readCodexRolloutHead(file)
	if h.id == "" {
		return codexRolloutHead{} // not written yet: read it again next time
	}
	t.tokenMu.Lock()
	if len(t.rolloutHeads) >= codexRolloutHeadsKept {
		clear(t.rolloutHeads)
	}
	if t.rolloutHeads == nil {
		t.rolloutHeads = map[string]codexRolloutHead{}
	}
	t.rolloutHeads[file] = h
	t.tokenMu.Unlock()
	return h
}

// codexSessionsDir is the folder that holds Codex's records by day, given the
// record of one conversation: sessions/2026/12/26/rollout-….jsonl.
func codexSessionsDir(rollout string) string {
	if rollout == "" {
		return ""
	}
	dir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(rollout))))
	if dir == "." || dir == string(filepath.Separator) {
		return ""
	}
	return dir
}

// lookupCodexRolloutPath is the record of a conversation Kong has seen, or "".
func lookupCodexRolloutPath(threadID string) string {
	wireTraceCacheMu.Lock()
	defer wireTraceCacheMu.Unlock()
	return wireTracePathByThread[strings.TrimSpace(threadID)]
}

// readCodexRolloutHead reads who a record belongs to from its first line: its
// own conversation, the one it was started from, what kind of helper of the
// engine it is, "" for an ordinary conversation, and when it began.
func readCodexRolloutHead(file string) codexRolloutHead {
	f, err := os.Open(file)
	if err != nil {
		return codexRolloutHead{}
	}
	defer f.Close()
	// The first line carries the engine's whole instructions.
	line, err := bufio.NewReaderSize(f, 1<<20).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return codexRolloutHead{}
	}
	var head struct {
		At      string `json:"timestamp"`
		Payload struct {
			ID     string          `json:"id"`
			Parent string          `json:"parent_thread_id"`
			Source json.RawMessage `json:"source"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &head) != nil {
		return codexRolloutHead{}
	}
	var source struct {
		Subagent struct {
			Other string `json:"other"`
		} `json:"subagent"`
	}
	_ = json.Unmarshal(head.Payload.Source, &source)
	out := codexRolloutHead{id: head.Payload.ID, parent: head.Payload.Parent, kind: source.Subagent.Other}
	if at, err := time.Parse(time.RFC3339Nano, head.At); err == nil {
		out.atMs = at.UnixMilli()
	}
	return out
}

// readCodexRolloutUse reads what a conversation used so far from the last
// count in its record.
func readCodexRolloutUse(file string) agentproto.ModelUse {
	f, err := os.Open(file)
	if err != nil {
		return agentproto.ModelUse{}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return agentproto.ModelUse{}
	}
	from := max(info.Size()-botSideTail, 0)
	buf := make([]byte, info.Size()-from)
	if _, err := f.ReadAt(buf, from); err != nil && err != io.EOF {
		return agentproto.ModelUse{}
	}
	lines := bytes.Split(buf, []byte("\n"))
	if from > 0 {
		lines = lines[1:] // the first is cut
	}
	var use agentproto.ModelUse
	for _, line := range slices.Backward(lines) {
		if !bytes.Contains(line, []byte(`"token_count"`)) {
			continue
		}
		var ev struct {
			Payload struct {
				Info *struct {
					Total struct {
						Input  int64 `json:"input_tokens"`
						Cached int64 `json:"cached_input_tokens"`
						Output int64 `json:"output_tokens"`
						Total  int64 `json:"total_tokens"`
					} `json:"total_token_usage"`
				} `json:"info"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &ev) != nil || ev.Payload.Info == nil {
			continue
		}
		t := ev.Payload.Info.Total
		use = agentproto.ModelUse{Tokens: t.Total, Input: t.Input, Cached: t.Cached, Output: t.Output}
		break
	}
	if use.Tokens > 0 {
		// Each count in the record is one call of the reviewer.
		for _, line := range lines {
			if bytes.Contains(line, []byte(`"token_count"`)) && bytes.Contains(line, []byte(`"total_token_usage"`)) {
				use.Calls++
			}
		}
		if from > 0 {
			use.Calls = 0 // the record is longer than what was read, so the calls are not known
		}
	}
	return use
}
