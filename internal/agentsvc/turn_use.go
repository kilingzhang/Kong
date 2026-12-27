//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
)

// turnUseCount adds up what the model calls of one turn used. An engine
// reports its usage as running totals of the conversation, so a turn is the
// difference between the totals before its first call and after its last.
// Where an engine gives no totals, the calls themselves are added up.
type turnUseCount struct {
	calls   int64
	started bool
	start   agentproto.TokenUsageSnapshot // the totals before the turn's first call
	deltas  int64                         // what the calls said they added
	largest int64                         // the largest total a call named
}

// begin notes the conversation's totals before the turn, when Kong has them.
func (c *turnUseCount) begin(now agentproto.TokenUsageSnapshot, known bool) {
	if known && now.TotalTokens > 0 {
		c.started, c.start = true, now
	}
}

// step counts one model call. now is the conversation's usage after the call.
func (c *turnUseCount) step(step StepEvent, now agentproto.TokenUsageSnapshot, known bool) {
	c.calls++
	c.deltas += max(step.TokensDelta, 0)
	c.largest = max(c.largest, step.TotalTokens)
	if c.started || !known || now.TotalTokens <= 0 || now.LastTurnTotalTokens <= 0 || now.LastTurnTotalTokens > now.TotalTokens {
		return
	}
	// Nothing was known before the turn: the totals before this call are the
	// totals after it less the call itself.
	c.started = true
	c.start = agentproto.TokenUsageSnapshot{
		TotalTokens:       now.TotalTokens - now.LastTurnTotalTokens,
		InputTokens:       max(now.InputTokens-now.LastInputTokens, 0),
		CachedInputTokens: max(now.CachedInputTokens-now.LastCachedInputTokens, 0),
		OutputTokens:      max(now.OutputTokens-now.LastOutputTokens, 0),
	}
}

// total is what the turn used. end is the conversation's usage after it.
func (c *turnUseCount) total(end agentproto.TokenUsageSnapshot, known bool) agentproto.ModelUse {
	use := agentproto.ModelUse{Calls: c.calls}
	if c.started && known && end.TotalTokens > 0 {
		start := c.start
		if end.TotalTokens < start.TotalTokens {
			// The conversation began again during the turn, so its totals are the turn's.
			start = agentproto.TokenUsageSnapshot{}
		}
		use.Tokens = end.TotalTokens - start.TotalTokens
		use.Input = max(end.InputTokens-start.InputTokens, 0)
		use.Cached = max(end.CachedInputTokens-start.CachedInputTokens, 0)
		use.Output = max(end.OutputTokens-start.OutputTokens, 0)
	}
	if by := max(c.deltas, c.largest); by > use.Tokens {
		// The totals say less than the calls did, so the split is not the turn's either.
		use = agentproto.ModelUse{Calls: c.calls, Tokens: by}
	}
	if use.Tokens > 0 && use.Calls == 0 {
		use.Calls = 1
	}
	return use
}

// sessionTokenUsage is the usage a session's conversation has reported so far.
func (s *Service) sessionTokenUsage(sessionID string) (agentproto.TokenUsageSnapshot, bool) {
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	snap, ok := s.tokens.tokenUsageBySession[sessionID]
	return snap, ok
}

// looseThreadsKept is how many conversations without a session keep their usage.
const looseThreadsKept = 64

// looseThreadUse is the usage of a conversation that belongs to no session: a
// single question an engine answered beside its sessions.
type looseThreadUse struct {
	thread string
	use    agentproto.ModelUse
}

// noteLooseThreadUsage keeps the usage of a conversation without a session
// until whoever asked takes it.
func (s *Service) noteLooseThreadUsage(threadID string, snap agentproto.TokenUsageSnapshot) {
	if threadID == "" || snap.TotalTokens <= 0 {
		return
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	use := agentproto.ModelUse{Calls: 1, Tokens: snap.TotalTokens, Input: snap.InputTokens, Cached: snap.CachedInputTokens, Output: snap.OutputTokens}
	for i := range s.tokens.loose {
		if s.tokens.loose[i].thread == threadID {
			use.Calls = s.tokens.loose[i].use.Calls + 1
			s.tokens.loose[i].use = use
			return
		}
	}
	s.tokens.loose = append(s.tokens.loose, looseThreadUse{thread: threadID, use: use})
	if n := len(s.tokens.loose) - looseThreadsKept; n > 0 {
		s.tokens.loose = append(s.tokens.loose[:0], s.tokens.loose[n:]...)
	}
}

// TakeThreadUse returns what a conversation without a session used, once.
func (s *Service) TakeThreadUse(threadID string) agentproto.ModelUse {
	if s == nil || threadID == "" {
		return agentproto.ModelUse{}
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	for i, l := range s.tokens.loose {
		if l.thread == threadID {
			s.tokens.loose = append(s.tokens.loose[:i], s.tokens.loose[i+1:]...)
			return l.use
		}
	}
	return agentproto.ModelUse{}
}
