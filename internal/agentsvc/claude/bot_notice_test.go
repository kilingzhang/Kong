//go:build !ios && !android

package claude

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

// Claude says which messages it did not read. A notice of Kong's among them
// goes back to where notices wait: the bot hears it once more in a turn of its
// own, and the user never sees it as a message they wrote.
func TestANoticeClaudeDidNotReadGoesBack(t *testing.T) {
	for _, how := range []string{"refused", "stopped", "exited"} {
		t.Run(how, func(t *testing.T) {
			for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
				t.Setenv(k, "")
			}
			var mu sync.Mutex
			var warnings []string
			svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir(), OnSessionEvent: func(ev agentproto.SessionEvent) {
				if ev.Type == "warning" {
					mu.Lock()
					warnings = append(warnings, ev.Text)
					mu.Unlock()
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			fp := newAlignmentFakeProc()
			svc.RegisterDriver(NewDriver(Options{Service: svc, ExecutablePath: "/fake/claude", DefaultConfigDir: t.TempDir(), ProcessFactory: fp.factory}))
			proj, _, err := svc.AddProject("Bots", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			chat := func(kind string) string {
				sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Engine: agentproto.EngineClaude, Model: "claude-sonnet-4-6"})
				if err != nil {
					t.Fatal(err)
				}
				if kind != "" {
					if _, _, err := svc.Store().UpdateSession(sess.ID, func(st *agentproto.Session) { st.Lineage.Kind, st.BotID = kind, "bot-1" }); err != nil {
						t.Fatal(err)
					}
				}
				return sess.ID
			}
			bot, other := chat(agentproto.LineageKindBot), chat("")
			if _, _, err := svc.StartTurnWithOptions(context.Background(), bot, "Paint the shed", agentproto.TurnOptions{Translation: agentproto.TranslationSkip}); err != nil {
				t.Fatal(err)
			}
			said := func(text string) (uuids []string) {
				for _, line := range fp.writtenFrames() {
					var frame struct {
						Type string `json:"type"`
						UUID string `json:"uuid"`
					}
					if json.Unmarshal([]byte(line), &frame) == nil && frame.Type == "user" && strings.Contains(line, text) {
						uuids = append(uuids, frame.UUID)
					}
				}
				return uuids
			}
			waitForCondition(t, 3*time.Second, "the turn", func() bool { return len(said("Paint the shed")) == 1 && svc.ActiveTurnForSession(bot) != "" })

			args, _ := json.Marshal(map[string]any{"session_id": bot, "prompt": "Use the red paint."})
			if _, err := svc.HandleSessionSendMCP(context.Background(), other, args); err != nil {
				t.Fatal(err)
			}
			waitForCondition(t, 3*time.Second, "the notice in the turn", func() bool { return len(said("Use the red paint.")) == 1 })
			if n := len(svc.PendingSystemEvents(bot)); n != 0 {
				t.Fatalf("%d notices wait, want it in the turn", n)
			}

			result := map[string]any{"type": "result", "subtype": "success", "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}
			switch how {
			case "refused":
				fp.emit(map[string]any{"type": "command_lifecycle", "command_uuid": said("Use the red paint.")[0], "state": "refused"})
				waitForCondition(t, 3*time.Second, "the notice in the queue", func() bool { return len(svc.PendingSystemEvents(bot)) == 1 })
				fp.emit(result)
			case "stopped":
				result["terminal_reason"] = "aborted_streaming"
				fp.mu.Lock()
				fp.afterControl = func(subtype string, _ json.RawMessage) {
					if subtype == "interrupt" {
						go fp.emit(result)
					}
				}
				fp.mu.Unlock()
				if err := svc.InterruptTurn(context.Background(), bot); err != nil {
					t.Fatal(err)
				}
			case "exited":
				fp.mu.Lock()
				out := fp.outW
				fp.mu.Unlock()
				_ = out.Close()
			}
			waitForCondition(t, 5*time.Second, "a turn of its own", func() bool { return len(said("Use the red paint.")) == 2 })
			time.Sleep(60 * time.Millisecond)
			if n, waiting, queued := len(said("Use the red paint.")), len(svc.PendingSystemEvents(bot)), svc.QueuedTurns(bot); n != 2 || waiting != 0 || len(queued) != 0 {
				t.Fatalf("sent %d times, %d wait, and the user's queue has %+v", n, waiting, queued)
			}
			mu.Lock()
			defer mu.Unlock()
			if all := strings.Join(warnings, "\n"); strings.Contains(all, "red paint") {
				t.Fatalf("the user was shown the notice: %s", all)
			}
		})
	}
}
