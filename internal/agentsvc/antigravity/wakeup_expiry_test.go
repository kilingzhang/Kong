package antigravity

import (
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// An expired background wakeup is noticed by whoever asks about the session next,
// often while holding a server, store or queue lock. The follow-up work needs
// those same locks, so asking must never run it inline.
func TestExpiredAntigravityWakeupDoesNotDeadlockItsAsker(t *testing.T) {
	cases := []struct {
		name string
		ask  func(t *testing.T, env expiredWakeupEnv)
	}{
		{"status counts active turns under the server lock", func(_ *testing.T, env expiredWakeupEnv) {
			env.serverMu.Lock()
			defer env.serverMu.Unlock()
			env.svc.ActiveTurnCount()
		}},
		{"marking unread", func(t *testing.T, env expiredWakeupEnv) {
			if _, _, err := env.svc.SetSessionUnread(env.sessionID, true); err != nil {
				t.Errorf("SetSessionUnread: %v", err)
			}
		}},
		{"queueing a message", func(t *testing.T, env expiredWakeupEnv) {
			if _, err := env.svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
				SessionID: env.sessionID, Prompt: "next", SkipTranslation: true,
			}); err != nil {
				t.Errorf("EnqueueTurn: %v", err)
			}
		}},
		{"saving which sessions have background work", func(_ *testing.T, env expiredWakeupEnv) {
			env.svc.NotifyBackgroundWorkChanged()
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newExpiredWakeupEnv(t)
			done := make(chan struct{})
			go func() {
				defer close(done)
				tc.ask(t, env)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("deadlocked: the asker is waiting for a lock it already holds")
			}
		})
	}
}

type expiredWakeupEnv struct {
	svc       *agentsvc.Service
	sessionID string
	// serverMu stands in for kongd's main lock, which index publishing takes.
	serverMu *sync.Mutex
}

// newExpiredWakeupEnv runs one real turn against the mock agent, then leaves the
// session with a background wakeup whose deadline has just passed.
func newExpiredWakeupEnv(t *testing.T) expiredWakeupEnv {
	t.Helper()
	ctx := context.Background()
	serverMu := new(sync.Mutex)
	onIndex := func(agentproto.IndexSnapshot) {
		serverMu.Lock()
		defer serverMu.Unlock()
	}
	svc, _ := setupIsolatedAntigravityServiceWithIndex(t, newMockACPPeer(t), nil, onIndex)
	drv := mustAgyDriver(t, svc)
	if _, err := drv.configureAuth(ctx, agentproto.AntigravityAuthConfig{
		Method: agentproto.AntigravityAuthGeminiAPIKey, APIKey: "AIzaSyExpiredWakeup",
	}); err != nil {
		t.Fatalf("configureAuth: %v", err)
	}
	proj, _, err := svc.AddProject("AgyExpiredWakeup", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Expired wakeup", Engine: agentproto.EngineAntigravity,
		Model: "gemini-4-carbon", RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "hello", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
		t.Fatalf("StartTurn: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		cur, _, _ := svc.FindSession(sess.ID)
		if cur.Status == "idle" && svc.ActiveTurnCount() == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("turn did not settle: %q", cur.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	armed := 0
	drv.agy.rt.mu.Lock()
	for threadID, meta := range drv.agy.rt.loadedSessions {
		meta.pendingWakeupSessionID = sess.ID
		meta.pendingWakeupUntil = time.Now().Add(-time.Second)
		drv.agy.rt.loadedSessions[threadID] = meta
		armed++
	}
	drv.agy.rt.mu.Unlock()
	if armed != 1 {
		t.Fatalf("expected one loaded thread, got %d", armed)
	}
	return expiredWakeupEnv{svc: svc, sessionID: sess.ID, serverMu: serverMu}
}
