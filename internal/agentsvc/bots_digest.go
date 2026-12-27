//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
)

// Each session has a digest: what it is for, where it stands, and what is
// open, in a few lines, with the position it goes up to. The clerk writes
// the next one from the old one and only the messages since, so a session of
// a thousand messages is never read whole again. It is written when somebody
// asks about the session, never for all sessions in advance, and kept on the
// computer where the session lives (docs/specs/bot-runtime.md, section 6.2).

const (
	// sessionDigestRunes caps a digest.
	sessionDigestRunes = 600
	// digestInputRunes caps what the clerk reads to write one.
	digestInputRunes = 24_000
	// digestMessageRunes caps one message of it.
	digestMessageRunes = 500
	// digestLag is how many messages a digest may be behind before the clerk
	// writes the next one.
	digestLag  = 12
	digestWait = 90 * time.Second
)

// SessionDigest is the agent.session.digest.get answer.
func (s *Service) SessionDigest(sessionID string) (agentproto.SessionDigest, bool) {
	if s.db == nil {
		return agentproto.SessionDigest{}, false
	}
	row, ok, err := s.db.GetSessionDigest(sessionID)
	if err != nil || !ok {
		return agentproto.SessionDigest{}, false
	}
	return agentproto.SessionDigest{SessionID: row.SessionID, Text: row.Text, Position: int(row.Position), AtMs: row.AtMs}, true
}

// PutSessionDigest stores the digest of a session that lives here, unless
// one that goes further is there already.
func (s *Service) PutSessionDigest(d agentproto.SessionDigest) error {
	if s.db == nil {
		return nil
	}
	if _, _, ok := s.store.FindSessionAny(d.SessionID); !ok {
		return ErrSessionNotFound
	}
	d.Text = agentproto.TruncateRunes(strings.TrimSpace(d.Text), sessionDigestRunes)
	if d.Text == "" {
		return &agentproto.BotInvalidError{Field: "text", Reason: "a digest needs a text"}
	}
	if d.AtMs == 0 {
		d.AtMs = s.currentTime().UnixMilli()
	}
	_, err := s.db.PutSessionDigest(kongdb.SessionDigestRow{SessionID: d.SessionID, Text: d.Text, Position: int64(d.Position), AtMs: d.AtMs})
	return err
}

// sessionDigest returns the digest of a session up to a position, or to its
// end when upTo is negative. One that is close enough is returned as it is;
// otherwise the bot's clerk writes the next one from the old one and the
// messages since.
func (s *Service) sessionDigest(ctx context.Context, asker agentproto.Session, sessionID string, upTo int) (text string, position int, ok bool) {
	if at, there, elsewhere := s.chatElsewhere(ctx, sessionID); elsewhere {
		return s.digestElsewhere(ctx, at, there, asker, upTo)
	}
	target, _, found := s.store.FindSessionAny(sessionID)
	if !found || s.db == nil {
		return "", 0, false
	}
	old, has := s.SessionDigest(sessionID)
	turns, err := s.loadTurnsForThreadRead(ctx, target)
	if err != nil {
		return old.Text, old.Position, has
	}
	var lines []string
	last, behind := -1, 0
	for pos, m := range HistoricalMessagesFromTurns(target.ID, turns) {
		if !isMessageViewKind(m.Kind) || upTo >= 0 && pos > upTo {
			continue
		}
		last = pos
		if has && pos <= old.Position {
			continue
		}
		behind++
		if body := strings.TrimSpace(m.Text); body != "" {
			lines = append(lines, fmt.Sprintf("%s: %s", firstNonEmptyString(m.Role, m.Kind), agentproto.TruncateRunes(body, digestMessageRunes)))
		}
	}
	if last < 0 || len(lines) == 0 || has && behind <= digestLag {
		return old.Text, old.Position, has
	}
	answer := s.writeDigest(asker, target.Title, old.Text, digestLines(lines))
	if answer == "" {
		return old.Text, old.Position, has
	}
	_ = s.PutSessionDigest(agentproto.SessionDigest{SessionID: sessionID, Text: answer, Position: last})
	return answer, last, true
}

// writeDigest has the clerk of the asking bot write a digest. It is empty
// when the clerk did not answer.
func (s *Service) writeDigest(asker agentproto.Session, title, old, lines string) string {
	chat := asker
	if b, ok := s.Bot(asker.BotID); ok {
		if c, _, ok := s.store.FindSession(b.ChatSessionID); ok {
			chat = c
		}
	}
	answer, err := s.askBot(chat, sessionDigestPrompt(title, old, lines), agentproto.BotTalkEffortDefault, digestWait)
	if err != nil {
		return ""
	}
	return agentproto.TruncateRunes(strings.TrimSpace(answer), sessionDigestRunes)
}

const (
	// digestHead and digestTail are how many messages after the last digest,
	// and how many of the newest, the clerk reads of a session on another
	// computer. What lies between is left out.
	digestHead = 6
	digestTail = 100
)

// digestElsewhere is sessionDigest for a session on another computer. The
// digest is kept there and the messages are read from there; the clerk works
// here, where the bot's agent is.
func (s *Service) digestElsewhere(ctx context.Context, at SessionComputer, there, asker agentproto.Session, upTo int) (text string, position int, ok bool) {
	s.bots.mu.Lock()
	computers := s.bots.computers
	s.bots.mu.Unlock()
	if computers.Digest == nil || computers.PutDigest == nil || !at.Online {
		return "", 0, false
	}
	old, has, err := computers.Digest(ctx, at.HostID, there.ID)
	if err != nil {
		return "", 0, false
	}
	after := -1
	if has {
		after = old.Position
	}
	read := func(args map[string]any) (ThreadReadResult, bool) {
		args["session_id"], args["max_chars_per_item"] = there.ID, digestMessageRunes
		raw, _ := json.Marshal(args)
		out, err := s.onChatComputer(ctx, at, &asker, agentproto.CtrlMCPToolSessionRead, raw)
		var res ThreadReadResult
		return res, err == nil && json.Unmarshal(out, &res) == nil
	}
	head, ok := read(map[string]any{"after_position": after, "limit": digestHead})
	if !ok {
		return old.Text, old.Position, has
	}
	newest := map[string]any{"limit": digestTail}
	if upTo >= 0 {
		newest["before_position"] = upTo + 1
	}
	tail, ok := read(newest)
	if !ok {
		return old.Text, old.Position, has
	}
	var lines []string
	last := after
	add := func(items []ThreadReadItem) {
		slices.SortFunc(items, func(a, b ThreadReadItem) int { return a.Position - b.Position })
		for _, it := range items {
			if it.Position <= last || upTo >= 0 && it.Position > upTo {
				continue
			}
			if gap := it.Position - last - 1; gap > 0 && len(lines) > 0 {
				lines = append(lines, fmt.Sprintf("(%d messages left out here)", gap))
			}
			last = it.Position
			if body := strings.TrimSpace(it.Text); body != "" {
				lines = append(lines, fmt.Sprintf("%s: %s", firstNonEmptyString(it.Role, it.Type), agentproto.TruncateRunes(body, digestMessageRunes)))
			}
		}
	}
	add(head.Items)
	add(tail.Items)
	if len(lines) == 0 || has && last-after <= digestLag {
		return old.Text, old.Position, has
	}
	answer := s.writeDigest(asker, there.Title, old.Text, digestLines(lines))
	if answer == "" {
		return old.Text, old.Position, has
	}
	if err := computers.PutDigest(ctx, at.HostID, agentproto.SessionDigest{SessionID: there.ID, Text: answer, Position: last}); err != nil {
		s.diagEvent("agent", "bots.digest_put_failed", map[string]any{"device": at.HostID, "error": err.Error()})
	}
	return answer, last, true
}

// digestLines fits the messages since the last digest into what the clerk
// reads: when there are too many, the first few and the newest stay.
func digestLines(lines []string) string {
	total := 0
	for _, line := range lines {
		total += len([]rune(line)) + 1
	}
	if total <= digestInputRunes {
		return strings.Join(lines, "\n")
	}
	const head = 6
	kept, size := []string{}, 0
	for i := len(lines) - 1; i >= head; i-- {
		n := len([]rune(lines[i])) + 1
		if size+n > digestInputRunes-head*(digestMessageRunes+1) {
			break
		}
		kept, size = append(kept, lines[i]), size+n
	}
	out := append([]string{}, lines[:min(head, len(lines))]...)
	out = append(out, fmt.Sprintf("(%d messages left out here)", len(lines)-head-len(kept)))
	for i := len(kept) - 1; i >= 0; i-- {
		out = append(out, kept[i])
	}
	return strings.Join(out, "\n")
}

func sessionDigestPrompt(title, old, fresh string) string {
	var b strings.Builder
	b.WriteString("Write the digest of a working session between a user and an AI agent: what it is for, where it stands now, and what is still open or waits for the user. Plain sentences, at most 600 characters, in the language the session is in. Answer with the digest only.\n\n")
	if title != "" {
		b.WriteString("Its title: " + title + "\n\n")
	}
	if old != "" {
		b.WriteString("The digest so far:\n" + old + "\n\nWhat was written since:\n")
	} else {
		b.WriteString("Its messages:\n")
	}
	b.WriteString(fresh)
	return b.String()
}
