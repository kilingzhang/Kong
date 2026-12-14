//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// TestHeartbeatWatchesSessionsOnOtherComputers checks that a session on
// another of the user's computers is watched like one here: appearing is not
// news, waiting on the user wakes the bot early, and the prompt names the
// computer. A session both computers list counts once.
func TestHeartbeatWatchesSessionsOnOtherComputers(t *testing.T) {
	prev := botHeartbeatNudgeDelay
	botHeartbeatNudgeDelay = 20 * time.Millisecond
	t.Cleanup(func() { botHeartbeatNudgeDelay = prev })
	env := newHeartbeatEnv(t, nil)

	var mu sync.Mutex
	studio := agentproto.Session{ID: "sess-studio", Title: "Ship the iPad build", Status: "idle"}
	env.svc.SetPeerSessions(func() []PeerSessions {
		mu.Lock()
		defer mu.Unlock()
		return []PeerSessions{{HostID: "host-studio", Name: "Studio", Sessions: []agentproto.Session{studio, env.work}}}
	})
	env.beat(t)
	if got := env.prompts(); len(got) != 0 {
		t.Fatalf("a computer's sessions appearing woke the bot: %q", got)
	}

	mu.Lock()
	studio.PendingCount = 1
	studio.TopPending = &agentproto.PendingRequestSummary{ID: "req-s", Kind: agentproto.PendingRequestCommandExecution, Command: "xcodebuild archive"}
	waiting := studio
	mu.Unlock()
	env.clock.Advance(10 * time.Minute)
	env.driver.push(botTurnStep{report: &agentproto.BotReport{Status: agentproto.BotReportNeedsYou, Headline: "The iPad build waits on you"}})
	env.svc.NotePeerSessionWaiting(waiting)
	env.waitReports(t, env.bot.ID, 1)
	waitForSessionIdle(t, env.svc, env.bot.ChatSessionID)
	prompt := env.driver.lastPrompt()
	if want := `- "Ship the iPad build" (session sess-studio on "Studio"): waiting for me. approve a command: xcodebuild archive`; !strings.Contains(prompt, want) {
		t.Fatalf("prompt = %q, want %q", prompt, want)
	}
	if strings.Count(prompt, env.work.ID) != 0 {
		t.Fatalf("the user's quiet session became news: %q", prompt)
	}
}

// TestBotSessionListCoversEveryComputer checks that a bot's chat lists every
// project here and the sessions on the user's other computers by default,
// while an ordinary session lists its own project here.
func TestBotSessionListCoversEveryComputer(t *testing.T) {
	env := newHeartbeatEnv(t, nil)
	env.svc.SetPeerSessions(func() []PeerSessions {
		archivedAt := int64(1)
		return []PeerSessions{{Name: "Studio", Sessions: []agentproto.Session{
			{ID: "sess-studio", Title: "Ship the iPad build", Status: "idle"},
			{ID: "sess-old", Title: "Old work", Status: "archived", ArchivedAt: &archivedAt},
		}}}
	})
	list := func(callerID string) map[string]string {
		t.Helper()
		raw, err := env.svc.HandleSessionListMCP(t.Context(), callerID, nil)
		if err != nil {
			t.Fatalf("session_list: %v", err)
		}
		var out struct {
			Sessions []sessionListEntry `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		got := map[string]string{}
		for _, e := range out.Sessions {
			got[e.SessionID] = e.Computer
		}
		return got
	}
	got := list(env.bot.ChatSessionID)
	if c, ok := got[env.work.ID]; !ok || c != "" {
		t.Fatalf("bot's list = %v, want the session in another project here", got)
	}
	if got["sess-studio"] != "Studio" {
		t.Fatalf("bot's list = %v, want the Studio session", got)
	}
	if _, ok := got["sess-old"]; ok {
		t.Fatalf("bot's list = %v, want no archived session", got)
	}
	got = list(env.work.ID)
	if _, ok := got["sess-studio"]; ok || len(got) != 1 {
		t.Fatalf("ordinary session's list = %v, want only its own project here", got)
	}
}

// TestBotSessionSearchCoversEveryComputer checks that a bot's search runs on
// the user's other computers too: their hits join this computer's, newest
// first and naming the computer, a computer it could not search is listed,
// and an ordinary session searches only here.
func TestBotSessionSearchCoversEveryComputer(t *testing.T) {
	env := newHeartbeatEnv(t, nil)
	var asked []string
	var mu sync.Mutex
	newer := time.Now().Add(time.Hour).UnixMilli()
	env.svc.SetPeerSessionSearch(func(_ context.Context, args json.RawMessage) []PeerSearch {
		mu.Lock()
		asked = append(asked, string(args))
		mu.Unlock()
		studio := fmt.Sprintf(`{"query":"release","hits":[
			{"session_id":"sess-studio","title":"Release the iPad build","updated_at_ms":%d,"snippets":["...release notes..."]},
			{"session_id":%q,"title":"Fix release script","updated_at_ms":%d}]}`, newer, env.work.ID, newer)
		return []PeerSearch{
			{Name: "Studio", Result: json.RawMessage(studio)},
			{Name: "Laptop", Err: errors.New("not connected right now")},
		}
	})
	search := func(callerID string) (hits []sessionSearchHit, unsearched []unsearchedComputer) {
		t.Helper()
		raw, err := env.svc.HandleSessionSearchMCP(t.Context(), callerID, json.RawMessage(`{"query":"release"}`))
		if err != nil {
			t.Fatalf("session_search: %v", err)
		}
		var out struct {
			Hits       []sessionSearchHit   `json:"hits"`
			Unsearched []unsearchedComputer `json:"unsearched_computers"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return out.Hits, out.Unsearched
	}

	hits, unsearched := search(env.bot.ChatSessionID)
	var got []string
	for _, h := range hits {
		got = append(got, h.SessionID+"@"+h.Computer)
	}
	if want := []string{"sess-studio@Studio", env.work.ID + "@"}; !slices.Equal(got, want) {
		t.Fatalf("bot's hits = %v, want %v: newest first, a session found on both computers once, as this one's", got, want)
	}
	if len(unsearched) != 1 || unsearched[0].Computer != "Laptop" || unsearched[0].Reason != "not connected right now" {
		t.Fatalf("unsearched computers = %+v, want Laptop, not connected", unsearched)
	}
	if len(asked) != 1 || !strings.Contains(asked[0], `"release"`) {
		t.Fatalf("other computers were asked %q, want the bot's query once", asked)
	}

	hits, unsearched = search(env.work.ID)
	if len(hits) != 1 || hits[0].SessionID != env.work.ID || hits[0].Computer != "" || len(unsearched) != 0 || len(asked) != 1 {
		t.Fatalf("ordinary session's search = %+v unsearched %+v (others asked %d times), want this computer's hit only", hits, unsearched, len(asked))
	}
}
