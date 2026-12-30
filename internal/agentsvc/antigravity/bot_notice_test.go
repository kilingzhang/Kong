//go:build !ios && !android

package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A notice joins a bot's turn on Antigravity without breaking it off, and waits
// for a turn of its own when that turn fails.
func TestANoticeJoinsABotsAntigravityTurn(t *testing.T) {
	for _, fails := range []bool{false, true} {
		peer := newMockACPPeer(t)
		var mu sync.Mutex
		var prompts []string
		hold := make(chan struct{})
		peer.promptHandler = func(_ *mockACPPeerConn, _ string, blocks []map[string]any) (string, error) {
			text, _ := blocks[0]["text"].(string)
			mu.Lock()
			prompts = append(prompts, text)
			n := len(prompts)
			mu.Unlock()
			if n <= 2 {
				<-hold
			}
			if n == 2 && fails {
				return "", errors.New("provider exploded")
			}
			return "end_turn", nil
		}
		sent := func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), prompts...)
		}
		wait := func(what string, ok func() bool) {
			t.Helper()
			for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("fails %v: timed out waiting for %s: %q", fails, what, sent())
				}
			}
		}
		svc, _ := setupIsolatedAntigravityService(t, peer, nil)
		drv := mustAgyDriver(t, svc)
		drv.configureAuth(context.Background(), agentproto.AntigravityAuthConfig{Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "test-key"})
		proj, _, err := svc.AddProject("Bots", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		chat := func(bot bool) string {
			sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity, Model: "gemini-4-carbon"})
			if err != nil {
				t.Fatal(err)
			}
			if bot {
				if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) { st.Lineage.Kind, st.BotID = agentproto.LineageKindBot, "bot-1" }); err != nil {
					t.Fatal(err)
				}
			}
			return sess.ID
		}
		bot, other := chat(true), chat(false)
		if _, _, err := svc.StartTurnWithOptions(context.Background(), bot, "Paint the shed", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
			t.Fatal(err)
		}
		wait("the turn", func() bool { return len(sent()) == 1 && svc.ActiveTurnForSession(bot) != "" })
		drv.agy.rt.mu.Lock()
		drv.agy.rt.client.runtimeVersion = "1.5.2"
		drv.agy.rt.mu.Unlock()
		args, _ := json.Marshal(map[string]any{"session_id": bot, "prompt": "Use the red paint."})
		if _, err := svc.HandleSessionSendMCP(context.Background(), other, args); err != nil {
			t.Fatal(err)
		}
		wait("the notice in the turn", func() bool { return len(sent()) == 2 && strings.Contains(sent()[1], "Use the red paint.") })
		if n := len(svc.PendingSystemEvents(bot)); n != 0 {
			t.Fatalf("%d notices wait, want it in the turn", n)
		}
		close(hold)
		want := 2
		if fails {
			want = 3
			wait("a turn of its own", func() bool { return len(sent()) == 3 })
			if again := sent()[2]; !strings.Contains(again, "Use the red paint.") {
				t.Fatalf("the next turn began with %q", again)
			}
		}
		wait("rest", func() bool { return svc.ActiveTurnForSession(bot) == "" })
		time.Sleep(60 * time.Millisecond)
		if got := sent(); len(got) != want || len(svc.PendingSystemEvents(bot)) != 0 {
			t.Fatalf("fails %v: %d prompts, want %d: %q", fails, len(got), want, got)
		}
		peer.mu.Lock()
		cancels := len(peer.cancelledSessions)
		peer.mu.Unlock()
		if cancels != 0 {
			t.Fatalf("the turn was broken off %d times", cancels)
		}
	}
}
