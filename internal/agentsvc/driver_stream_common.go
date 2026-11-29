//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// NewProviderTurnID allocates a globally unique turn ID for providers whose
// native turn IDs are weak or synthesized per process (Claude, Pi, ACP), so
// reopening an idle session or restarting kongd never collides with prior turns.
func NewProviderTurnID(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" {
		p = "turn"
	}
	return newID(p)
}

// RawPromptUsage holds token fields from ACP/Antigravity prompt results prior to normalization.
type RawPromptUsage struct {
	InputTokens       int64
	OutputTokens      int64
	CachedReadTokens  int64
	CachedWriteTokens int64
	ThoughtTokens     int64
	TotalTokens       int64
}

// NormalizePromptUsage auto-detects exclusive vs inclusive cached-read and
// thought token conventions using TotalTokens and returns normalized counts.
func NormalizePromptUsage(u RawPromptUsage) (inTok, cachedTok, outTok, reasonTok, totalTok int64) {
	rawIn := max(u.InputTokens, 0)
	cachedTok = max(u.CachedReadTokens, 0)
	cacheWrite := max(u.CachedWriteTokens, 0)
	rawOut := max(u.OutputTokens, 0)
	rawThought := max(u.ThoughtTokens, 0)

	if cachedTok > 0 {
		if (u.TotalTokens > 0 && rawIn+cachedTok+rawOut <= u.TotalTokens+64) || rawIn < cachedTok {
			inTok = rawIn + cachedTok + cacheWrite
		} else {
			inTok = rawIn
		}
	} else {
		inTok = rawIn + cacheWrite
	}
	cachedTok = min(cachedTok, inTok)

	outTok = rawOut
	if rawThought > 0 {
		if rawThought > outTok || (u.TotalTokens > 0 && inTok+rawOut+rawThought <= u.TotalTokens+64 && inTok+rawOut < u.TotalTokens) {
			outTok = rawOut + rawThought
		}
	}
	reasonTok = min(rawThought, outTok)
	totalTok = inTok + outTok
	if totalTok <= 0 && u.TotalTokens > 0 {
		totalTok = u.TotalTokens
	}
	return inTok, cachedTok, outTok, reasonTok, totalTok
}

// TextStreamState tracks the active streamed text/thought item in ACP and Claude drivers.
type TextStreamState struct {
	Kind        string
	ID          string
	Text        string
	StartedAtMs int64
}

// BeginOrAppend transitions or extends the current streamed text/thought item.
// When switching item kinds, it returns the closed prior event (and whether it
// contained non-empty assistant text) along with the newly started TurnItem.
func (st *TextStreamState) BeginOrAppend(seq *int64, sessionID, nativeID, turnID, itemKind, delta string) (preClose *agentproto.SessionEvent, preCloseHadText bool, started *agentproto.TurnItem, itemID string) {
	if st.Kind != itemKind {
		if ev, hasText, ok := st.Close(sessionID, nativeID, turnID, "completed"); ok {
			preClose = &ev
			preCloseHadText = hasText
		}
		*seq++
		id := fmt.Sprintf("%s-%s-%d", turnID, itemKind, *seq)
		nowMs := time.Now().UnixMilli()
		st.Kind = itemKind
		st.ID = id
		st.Text = delta
		st.StartedAtMs = nowMs
		started = &agentproto.TurnItem{
			ID:          id,
			Kind:        itemKind,
			Status:      "running",
			StartedAtMs: nowMs,
		}
	} else {
		st.Text += delta
	}
	return preClose, preCloseHadText, started, st.ID
}

// Close finalizes any active streamed item and resets the state.
func (st *TextStreamState) Close(sessionID, nativeID, turnID, finalStatus string) (ev agentproto.SessionEvent, hasNonEmptyAssistantText bool, ok bool) {
	if st.Kind == "" || st.ID == "" {
		return agentproto.SessionEvent{}, false, false
	}
	if finalStatus == "" {
		finalStatus = "completed"
	}
	nowMs := time.Now().UnixMilli()
	var durMs int64
	if st.StartedAtMs > 0 && nowMs > st.StartedAtMs {
		durMs = nowMs - st.StartedAtMs
	}
	item := &agentproto.TurnItem{
		ID:            st.ID,
		Kind:          st.Kind,
		Status:        finalStatus,
		StartedAtMs:   st.StartedAtMs,
		CompletedAtMs: nowMs,
		DurationMs:    durMs,
	}
	if st.Kind == "thought" {
		item.ThoughtText = st.Text
	} else {
		item.Text = st.Text
		if strings.TrimSpace(st.Text) != "" {
			hasNonEmptyAssistantText = true
		}
	}
	ev = agentproto.SessionEvent{
		Type:       "item_completed",
		SessionID:  sessionID,
		ThreadID:   nativeID,
		TurnID:     turnID,
		ItemID:     st.ID,
		Status:     finalStatus,
		DurationMs: durMs,
		Item:       item,
	}
	*st = TextStreamState{}
	return ev, hasNonEmptyAssistantText, true
}

// Reset clears active stream tracking fields between turns.
func (st *TextStreamState) Reset() {
	*st = TextStreamState{}
}

// TextChunkEventInput carries the fields needed to emit text chunk lifecycle events.
type TextChunkEventInput struct {
	SessionID string
	NativeID  string
	TurnID    string
	ItemKind  string
	DeltaType string
	Delta     string
	CurID     string
	PreClose  *agentproto.SessionEvent
	Started   *agentproto.TurnItem
}

// EmitTextChunkEvents emits superseded item completion, new item_started, and delta events.
func EmitTextChunkEvents(emit func(agentproto.SessionEvent), in TextChunkEventInput) {
	if emit == nil {
		return
	}
	if in.PreClose != nil {
		emit(*in.PreClose)
	}
	if in.Started != nil {
		emit(agentproto.SessionEvent{
			Type:      "item_started",
			SessionID: in.SessionID,
			ThreadID:  in.NativeID,
			TurnID:    in.TurnID,
			ItemID:    in.CurID,
			Status:    in.ItemKind,
			Item:      in.Started,
		})
	}
	emit(agentproto.SessionEvent{
		Type:      in.DeltaType,
		SessionID: in.SessionID,
		ThreadID:  in.NativeID,
		TurnID:    in.TurnID,
		ItemID:    in.CurID,
		Status:    in.ItemKind,
		Delta:     in.Delta,
	})
}
