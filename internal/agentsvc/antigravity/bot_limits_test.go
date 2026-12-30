//go:build !ios && !android

package antigravity

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/resourcediag"
)

// A bot's work on Antigravity is never stopped for its silence or its length,
// only warned about. A chat of the user's keeps the limits.
func TestAntigravityNeverStopsABotsWork(t *testing.T) {
	svc, _ := setupIsolatedAntigravityService(t, newMockACPPeer(t), nil)
	drv := mustAgyDriver(t, svc)
	proj, _, err := svc.AddProject("Bot limits", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, bot := range []bool{true, false} {
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineAntigravity, Model: "gemini-4-carbon"})
		if err != nil {
			t.Fatal(err)
		}
		if bot {
			if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) { st.BotID = "bot-1" }); err != nil {
				t.Fatal(err)
			}
		}
		warn, stop, _ := drv.detachedStallPolicy(sess.ID, resourcediag.SessionActivity{}, false)
		if silence, run := drv.promptSilenceLimit(sess.ID), drv.detachedRunLimit(sess.ID); (silence == 0) != bot || (run == 0) != bot || (stop == 0) != bot || warn == 0 {
			t.Errorf("bot %v: silence %v, run %v, warn %v, stop %v", bot, silence, run, warn, stop)
		}

		day := time.Now().Add(-24 * time.Hour)
		ref := &agyDetachedToolRef{sessionID: sess.ID, threadID: "thread", turnID: "turn", toolCallID: "call", startedAt: day, lastOutputAt: day}
		drv.agy.rt.mu.Lock()
		drv.agy.rt.detachedTools = map[string]map[string]*agyDetachedToolRef{ref.threadID: {ref.toolCallID: ref}}
		drv.agy.rt.mu.Unlock()
		goesOn, _ := drv.evaluateAntigravityDetachedLogStall(agyDetachedLogStallInput{
			st:  &agyDetachedLogTailState{ref: ref, sessionID: sess.ID, threadID: ref.threadID, turnID: ref.turnID, toolCallID: ref.toolCallID, interval: time.Second},
			now: time.Now(), startedAt: day, lastOutputAt: day, cmdTitle: "train.py",
		})
		drv.agy.rt.mu.Lock()
		quiet := ref.stallState == nil
		drv.agy.rt.detachedTools = nil
		drv.agy.rt.mu.Unlock()
		if goesOn != bot || bot && quiet {
			t.Errorf("bot %v: a command silent for a day goes on %v, no warning %v", bot, goesOn, quiet)
		}
	}
}
