package kongd

import (
	"context"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// A phone that is put in a pocket right after Send closes its request while
// the message is still being translated. The message goes on, and the phone
// hears what came of it when it asks again.
func TestAMessageGoesOnWhenItsSenderGoesAway(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, method := range []string{"agent.turn.start", "agent.turn.enqueue"} {
		t.Run(method, func(t *testing.T) {
			hs := startHomeServer(t, ctx, shortDir(t), t.TempDir())
			translating, translated := make(chan struct{}, 4), make(chan struct{})
			hs.agent.SetTurnPromptTransform(func(ctx context.Context, _, _, prompt string, _ bool) (string, bool, error) {
				translating <- struct{}{}
				select {
				case <-translated:
					return "in English: " + prompt, true, nil
				case <-ctx.Done():
					return "", false, ctx.Err()
				}
			})
			var added struct {
				Project agentproto.Project `json:"project"`
			}
			callInto(t, ctx, hs.rpc, "agent.project.add", map[string]any{"name": "Game", "root_path": t.TempDir()}, &added)
			var created struct {
				Session agentproto.Session `json:"session"`
			}
			callInto(t, ctx, hs.rpc, "agent.session.create", map[string]any{
				"project_id": added.Project.ID, "engine": agentproto.EngineFake, "title": "Chat",
			}, &created)

			message := map[string]any{"session_id": created.Session.ID, "prompt": "from a pocket", "client_message_id": "m1"}
			phone, pocket := context.WithCancel(ctx)
			defer pocket()
			answered := make(chan error, 1)
			go func() {
				_, err := hs.rpc.CallRaw(phone, method, message)
				answered <- err
			}()
			select {
			case <-translating:
			case <-ctx.Done():
				t.Fatal("the message is not translated")
			}
			pocket()
			if err := <-answered; err == nil {
				t.Fatal("the message was answered before it was translated")
			}
			time.Sleep(200 * time.Millisecond) // the server hears that the phone is gone
			close(translated)

			got := func() []string {
				hs.engine.mu.Lock()
				defer hs.engine.mu.Unlock()
				var out []string
				for _, turn := range hs.engine.turns {
					out = append(out, turn.Prompt)
				}
				return out
			}
			eventually(t, "the message to reach the agent", func() bool { return len(got()) > 0 })
			var again agentproto.EnqueueTurnResult
			callInto(t, ctx, hs.rpc, method, message, &again)
			if !again.Replayed || again.TurnID == "" {
				t.Fatalf("the phone hears %+v", again)
			}
			if sent := got(); len(sent) != 1 || !strings.Contains(sent[0], "in English: from a pocket") {
				t.Fatalf("the agent got %q", sent)
			}
		})
	}
}
