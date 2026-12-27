//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

// used has the agent of a session report what the turn under way used.
func (b *flowBench) used(sessionID string, tokens int64) {
	b.t.Helper()
	sess, _, ok := b.hs.agent.FindSession(sessionID)
	if !ok || len(sess.ProviderThreads) == 0 {
		b.t.Fatalf("no conversation of %s: %v", sessionID, ok)
	}
	b.hs.agent.RecordCodexTokenUsage(sess.ProviderThreads[0].NativeThreadID, "", agentproto.TokenUsageSnapshot{
		TotalTokens: tokens, InputTokens: tokens - 100, CachedInputTokens: tokens / 2, OutputTokens: 100,
		LastTurnTotalTokens: tokens, LastInputTokens: tokens - 100, LastCachedInputTokens: tokens / 2, LastOutputTokens: 100,
	})
}

// TestARunKnowsWhatItUsed takes a run of two nodes over a limit on a whole
// server: what the agents' turns used is counted at their nodes, a chat sets
// the limit in the person's words and reads what was used, and at the limit
// the run waits for the person (docs/specs/workflows.md 8.5).
func TestARunKnowsWhatItUsed(t *testing.T) {
	b := newFlowBench(t)
	var created struct {
		Session agentproto.Session `json:"session"`
	}
	callInto(t, b.ctx, b.hs.rpc, "agent.session.create", map[string]any{"project_id": b.projectID, "engine": agentproto.EngineFake, "title": "Chat"}, &created)
	chat := created.Session
	callInto(t, b.ctx, b.hs.rpc, "agent.turn.start", map[string]any{
		"session_id": chat.ID, "skip_translation": true, "prompt": "Ask me when it has used 60000 tokens. Go on with it.",
	}, nil)
	eventually(t, "the chat's turn to settle", func() bool { return !b.hs.agent.HasActiveTurn(chat.ID) })
	b.hs.engine.setHold(true)
	b.seen = b.turns()
	drawing := agentproto.FlowDrawing{
		Nodes: []agentproto.FlowNode{
			{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"},
			{ID: "build", Kind: agentproto.FlowNodeAgent, Name: "Build", Work: "Fix the typo."},
			{ID: "review", Kind: agentproto.FlowNodeReview, Name: "Review", Work: "Judge the fix."},
			{ID: "tell", Kind: agentproto.FlowNodeAgent, Name: "Tell", Work: "Write what changed."},
			{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"},
		},
		Wires: []agentproto.FlowWire{
			{ID: "w1", From: "start", Exit: agentproto.FlowExitOK, To: "build"},
			{ID: "w2", From: "build", Exit: agentproto.FlowExitOK, To: "review"},
			{ID: "w3", From: "review", Exit: agentproto.FlowExitOK, To: "tell"},
			{ID: "w4", From: "review", Exit: agentproto.FlowExitNo, To: "build"},
			{ID: "w5", From: "tell", Exit: agentproto.FlowExitOK, To: "end"},
		},
	}
	var begun agentproto.FlowOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.begin", agentproto.FlowBegin{
		Change: "cost-1", Drawing: &drawing, Name: "Typo", Wanted: "Fix the typo.", From: chat.ID,
		Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerChat, ID: chat.ID, Title: chat.Title},
	}, &begun)
	id := begun.Flow.ID

	// uses ends the turn of a node's session after its agent has used
	// tokens and said how the node came out.
	uses := func(node string, tokens int64, say map[string]any) {
		t.Helper()
		sid := b.working(id, node, 1)
		b.used(sid, tokens)
		b.must(sid, say)
		b.hs.engine.endHeldTurn("completed")
		eventually(t, "the turn of "+node+" to be counted", func() bool { return b.visit(id, node, 1).Use.Tokens > 0 })
	}
	limit := map[string]any{"action": "limit", "run": id, "tokens": 60_000}
	b.refused(chat.ID, "only the person can", limit)
	limit["said"] = "Ask me when it has used 60000 tokens"
	b.must(chat.ID, limit)
	uses("build", 40_000, map[string]any{"action": "done", "text": "Fixed it."})
	uses("review", 25_000, map[string]any{"action": "verdict", "holds": true, "text": "It does what was asked."})

	eventually(t, "the run to stop at its limit", func() bool { return b.run(id).State == agentproto.FlowPaused })
	if f := b.run(id); f.Why != agentproto.FlowWhySpent.Text("65000", "60000") || f.Limit != 60_000 {
		t.Fatalf("why it stands: %q, limit %d", f.Why, f.Limit)
	}
	var read struct {
		Tokens, Limit int64
		Asks          int64 `json:"asks_at_tokens"`
		Cached        int64 `json:"tokens_read_from_cache"`
		Spent         []struct {
			Node   string
			Round  int
			Tokens int64
		}
	}
	seen := b.must(chat.ID, map[string]any{"action": "read", "run": id})
	if err := json.Unmarshal([]byte(seen.raw), &read); err != nil || read.Tokens != 65_000 || read.Cached != 32_500 || read.Asks != 60_000 ||
		len(read.Spent) != 2 || read.Spent[0].Node != "build" || read.Spent[0].Round != 1 || read.Spent[0].Tokens != 40_000 || read.Spent[1].Tokens != 25_000 {
		t.Fatalf("a chat reads what was used: %v\n%s", err, seen.raw)
	}
	// The app's list of runs says it too, and the person's yes takes it on.
	var list agentproto.FlowListOutput
	callInto(t, b.ctx, b.hs.rpc, "agent.flow.list", map[string]any{}, &list)
	if len(list.Flows) != 1 || list.Flows[0].Use.Tokens != 65_000 {
		t.Fatalf("the list: %+v", list.Flows)
	}
	b.must(chat.ID, map[string]any{"action": "resume", "run": id, "said": "Go on with it"})
	uses("tell", 30_000, map[string]any{"action": "done", "text": "One word."})
	eventually(t, "the run to end", func() bool { return b.run(id).State == agentproto.FlowOver })
	if f := b.run(id); f.Use.Tokens != 95_000 || f.Limit != 0 || !strings.Contains(f.EndedHow, agentproto.FlowEnded) {
		t.Fatalf("at the end: %d tokens, limit %d, %s", f.Use.Tokens, f.Limit, f.EndedHow)
	}
}
