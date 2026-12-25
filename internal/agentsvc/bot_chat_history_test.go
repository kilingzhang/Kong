package agentsvc_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
)

// threadHistoryTransport is a Codex app-server holding several threads.
type threadHistoryTransport struct {
	codexMockTransport
	mu      sync.Mutex
	threads map[string][]string // thread ID → turn IDs, oldest first
	startAt map[string]int64    // turn ID → start, in seconds
}

func newThreadHistoryTransport() *threadHistoryTransport {
	tr := &threadHistoryTransport{threads: map[string][]string{}, startAt: map[string]int64{}}
	tr.codexMockTransport.onSend = tr.handle
	return tr
}

// addThread adds a thread of n turns named prefix-00 and on, each starting a
// minute after the last turn added, from a day ago.
func (h *threadHistoryTransport) addThread(threadID, prefix string, n int) []string {
	h.mu.Lock()
	from := time.Now().Add(-24*time.Hour).Unix() + int64(len(h.startAt))*60
	h.mu.Unlock()
	return h.addThreadAt(threadID, prefix, n, from)
}

// addThreadAt adds a thread whose turns start a minute apart from fromSec.
func (h *threadHistoryTransport) addThreadAt(threadID, prefix string, n int, fromSec int64) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("%s-%02d", prefix, i)
		h.startAt[ids[i]] = fromSec + int64(i)*60
	}
	h.threads[threadID] = ids
	return ids
}

func (h *threadHistoryTransport) turnWire(id string, full bool) map[string]any {
	h.mu.Lock()
	start := h.startAt[id]
	h.mu.Unlock()
	turn := map[string]any{"id": id, "status": "completed", "items": []any{}, "startedAt": start, "completedAt": start + 30}
	if full {
		turn["items"] = threadHistoryItems(id)
	} else {
		turn["itemsView"] = "notLoaded"
	}
	return turn
}

func threadHistoryItems(turnID string) []any {
	return []any{
		map[string]any{"type": "userMessage", "id": "u-" + turnID, "content": []any{map[string]any{"type": "text", "text": "prompt " + turnID}}},
		map[string]any{"type": "agentMessage", "id": "a-" + turnID, "text": "answer " + turnID},
	}
}

func (h *threadHistoryTransport) handle(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	var in struct {
		ThreadID      string `json:"threadId"`
		TurnID        string `json:"turnId"`
		Cursor        string `json:"cursor"`
		Limit         int    `json:"limit"`
		ItemsView     string `json:"itemsView"`
		SortDirection string `json:"sortDirection"`
	}
	_ = json.Unmarshal(req.Params, &in)
	h.mu.Lock()
	ids, ok := h.threads[in.ThreadID]
	h.mu.Unlock()
	var result any
	switch req.Method {
	case "thread/read":
		if !ok {
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("no thread %s", in.ThreadID)
		}
		result = map[string]any{"thread": map[string]any{
			"id": in.ThreadID, "projectId": nil, "sessionId": "s", "cliVersion": "1.0.0",
			"createdAt": 1700000000, "cwd": "/tmp", "modelProvider": "openai", "preview": "",
			"source": "exec", "status": map[string]any{"type": "idle"}, "historyMode": "paginated",
			"updatedAt": 1700000000, "ephemeral": false, "turns": []any{},
		}}
	case "thread/turns/list":
		if !ok {
			return agentsvc.MockJSONRPCResponse{}, fmt.Errorf("no thread %s", in.ThreadID)
		}
		ordered := slices.Clone(ids)
		if in.SortDirection == "desc" {
			slices.Reverse(ordered)
		}
		start, _ := strconv.Atoi(in.Cursor)
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		end := min(start+limit, len(ordered))
		data := make([]any, 0, end-start)
		for _, id := range ordered[start:end] {
			data = append(data, h.turnWire(id, in.ItemsView != "notLoaded"))
		}
		page := map[string]any{"data": data}
		if end < len(ordered) {
			page["nextCursor"] = strconv.Itoa(end)
		}
		result = page
	case "thread/items/list":
		if !ok || !slices.Contains(ids, in.TurnID) {
			result = map[string]any{"data": []any{}}
			break
		}
		var data []any
		for _, it := range threadHistoryItems(in.TurnID) {
			data = append(data, map[string]any{"turnId": in.TurnID, "item": it})
		}
		result = map[string]any{"data": data}
	default:
		result = map[string]any{}
	}
	body, err := json.Marshal(result)
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
}

// newBotChatHistoryService makes a bot chat whose Codex thread is thr-0.
func newBotChatHistoryService(t *testing.T, tr *threadHistoryTransport, botChat bool) (*agentsvc.Service, string) {
	t.Helper()
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("BotRepo", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Assistant", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(s *agentproto.Session) {
		if botChat {
			s.Lineage.Kind = agentproto.LineageKindBot
		}
		s.SetActiveNativeThreadID("thr-0")
	}); err != nil {
		t.Fatal(err)
	}
	return svc, sess.ID
}

// startNewChat clears the chat's context and, when threadID is set, binds
// the thread its next turn started.
func startNewChat(t *testing.T, svc *agentsvc.Service, sessionID, threadID string) {
	t.Helper()
	if _, err := svc.ClearSessionContext(context.Background(), sessionID); err != nil {
		t.Fatal(err)
	}
	if threadID == "" {
		return
	}
	if _, _, err := svc.TestStore().UpdateSession(sessionID, func(s *agentproto.Session) {
		s.SetActiveNativeThreadID(threadID)
	}); err != nil {
		t.Fatal(err)
	}
}

// A bot chat's New chat sets its thread aside instead of dropping it; any
// other session's clear drops the thread as before.
func TestNewChatSetsTheBotChatThreadAside(t *testing.T) {
	for _, botChat := range []bool{true, false} {
		tr := newThreadHistoryTransport()
		tr.addThread("thr-0", "old", 2)
		svc, sessionID := newBotChatHistoryService(t, tr, botChat)
		startNewChat(t, svc, sessionID, "")
		sess, _, ok := svc.FindSessionAny(sessionID)
		if !ok {
			t.Fatal("session lost")
		}
		var earlier []string
		for _, pt := range sess.EarlierThreads {
			earlier = append(earlier, pt.NativeThreadID)
		}
		want := []string{"thr-0"}
		if !botChat {
			want = nil
		}
		if !slices.Equal(earlier, want) || sess.ActiveNativeThreadID() != "" {
			t.Fatalf("bot chat %v: earlier threads %v, active %q; want %v and none", botChat, earlier, sess.ActiveNativeThreadID(), want)
		}
		if wire := agentproto.ProjectSessionForWire(sess); len(wire.EarlierThreads) != 0 {
			t.Fatalf("earlier threads went on the wire: %+v", wire.EarlierThreads)
		}
	}
}

// Every client that opens a bot chat after New chat sees the old
// conversation first, the New chat divider, then the new conversation,
// before and after the next turn.
func TestBotChatTimelineKeepsTheConversationBeforeNewChat(t *testing.T) {
	tr := newThreadHistoryTransport()
	old := tr.addThread("thr-0", "old", 3)
	svc, sessionID := newBotChatHistoryService(t, tr, true)
	ctx := context.Background()

	startNewChat(t, svc, sessionID, "")
	svc.EmitSchedulerEvent(sessionID, agentproto.SchedulerEventMeta{Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventNewChat, Title: "New chat"})
	res, err := svc.HydrateSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(turnIDs(res.Turns), old) || !endsWithNewChatDivider(res.Turns[len(old)-1]) || agentHydrateHasEarlier(res) {
		t.Fatalf("before the next turn: turns %v earlier=%v, want %v ending with the divider, and nothing earlier", turnIDs(res.Turns), agentHydrateHasEarlier(res), old)
	}

	cur := tr.addThreadAt("thr-1", "new", 2, time.Now().Add(time.Minute).Unix())
	if _, _, err := svc.TestStore().UpdateSession(sessionID, func(s *agentproto.Session) { s.SetActiveNativeThreadID("thr-1") }); err != nil {
		t.Fatal(err)
	}
	res, err = svc.HydrateSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if want := slices.Concat(old, cur); !slices.Equal(turnIDs(res.Turns), want) || !endsWithNewChatDivider(res.Turns[len(old)-1]) || agentHydrateHasEarlier(res) {
		t.Fatalf("after the next turn: turns %v earlier=%v, want %v with the divider closing the old conversation", turnIDs(res.Turns), agentHydrateHasEarlier(res), want)
	}
	res.Turns[len(old)-1].Items = res.Turns[len(old)-1].Items[:2]
	for _, turn := range res.Turns {
		if len(turn.Items) != 2 {
			t.Fatalf("turn %s lost its items: %+v", turn.TurnID, turn.Items)
		}
	}
}

// When the threads hold more than a page, the hydrate page fills from the
// newest threads and older pages continue from one thread into the one
// before it, passing over a thread Codex can no longer read.
func TestBotChatOlderPagesCrossIntoEarlierThreads(t *testing.T) {
	tr := newThreadHistoryTransport()
	first := tr.addThread("thr-0", "first", 30)
	svc, sessionID := newBotChatHistoryService(t, tr, true)
	ctx := context.Background()
	startNewChat(t, svc, sessionID, "thr-gone") // a thread whose rollout is gone
	startNewChat(t, svc, sessionID, "thr-1")
	second := tr.addThread("thr-1", "second", 30)
	startNewChat(t, svc, sessionID, "thr-2")
	third := tr.addThread("thr-2", "third", 30)

	res, err := svc.HydrateSession(ctx, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	page := agentsvc.HydrateTurnsPage()
	all := slices.Concat(first, second, third)
	if want := all[len(all)-page:]; !slices.Equal(turnIDs(res.Turns), want) || !agentHydrateHasEarlier(res) {
		t.Fatalf("hydrate page %v earlier=%v, want the newest %d turns and more", turnIDs(res.Turns), agentHydrateHasEarlier(res), page)
	}

	var got []string
	before := res.Turns[0].TurnID
	for range 10 {
		older, err := svc.LoadOlderTurns(ctx, sessionID, before)
		if err != nil {
			t.Fatal(err)
		}
		if len(older.Turns) == 0 {
			t.Fatalf("older page before %s is empty, has more %v", before, older.HasMore)
		}
		got = append(turnIDs(older.Turns), got...)
		before = older.Turns[0].TurnID
		if !older.HasMore {
			break
		}
	}
	if want := all[:len(all)-page]; !slices.Equal(got, want) {
		t.Fatalf("older pages gave %v, want %v", got, want)
	}

	// A client that only knows the active thread pages straight into the
	// threads before it.
	older, err := svc.LoadOlderTurns(ctx, sessionID, third[0])
	if err != nil {
		t.Fatal(err)
	}
	if want := second[len(second)-24:]; !slices.Equal(turnIDs(older.Turns), want) || !older.HasMore {
		t.Fatalf("page before the active thread %v more=%v, want %v and more", turnIDs(older.Turns), older.HasMore, want)
	}
}

// Showing a whole item of an old turn reads it from the thread it is in.
func TestBotChatItemDetailReadsEarlierThreads(t *testing.T) {
	tr := newThreadHistoryTransport()
	tr.addThread("thr-0", "old", 2)
	svc, sessionID := newBotChatHistoryService(t, tr, true)
	startNewChat(t, svc, sessionID, "thr-1")
	tr.addThread("thr-1", "new", 1)

	item, err := svc.LoadItemDetails(context.Background(), sessionID, "old-01", "a-old-01")
	if err != nil {
		t.Fatal(err)
	}
	if item.Item.ID != "a-old-01" || item.Item.Text != "answer old-01" {
		t.Fatalf("item detail of an old turn = %+v", item)
	}
}

func agentHydrateHasEarlier(res agentproto.HydrateResult) bool {
	if res.HasEarlierTurns != nil {
		return *res.HasEarlierTurns
	}
	return res.Truncated
}

// endsWithNewChatDivider reports whether turn's last item is the New chat divider.
func endsWithNewChatDivider(turn agentproto.HydrateTurn) bool {
	if len(turn.Items) == 0 {
		return false
	}
	ev := turn.Items[len(turn.Items)-1].SchedulerEvent
	return ev != nil && ev.EventKind == agentproto.BotEventNewChat
}
