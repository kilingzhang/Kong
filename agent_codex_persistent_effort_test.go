package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// Codex lists Persistent as one more reasoning effort, after Ultra. Picking it on the
// slider must label it and send it on turn/start, and a later pick in the same loaded
// thread (here Max) must reach Codex too.
func TestAgentCodexPersistentEffortPickAndSend(t *testing.T) {
	const threadID = "thr-persistent-ui"
	efforts := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	var (
		mu       sync.Mutex
		notifyWG sync.WaitGroup
		rawTurns []string
	)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               h.repoDir,
				"model":             "gpt-6.3-astra",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload(threadID, h.repoDir),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			mu.Lock()
			rawTurns = append(rawTurns, string(req.Params))
			tid := fmt.Sprintf("turn-persistent-%d", len(rawTurns))
			mu.Unlock()
			notifyWG.Add(1)
			go func() {
				defer notifyWG.Done()
				tr.emitNotify(context.Background(), "turn/started", map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": tid, "status": "inProgress", "items": []any{}},
				})
				tr.emitNotify(context.Background(), "turn/completed", map[string]any{
					"threadId": threadID,
					"turn":     map[string]any{"id": tid, "status": "completed", "durationMs": 50, "items": []any{}},
				})
			}()
			b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": tid, "status": "inProgress", "items": []any{}}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
	t.Cleanup(func() {
		notifyWG.Wait()
		_ = h.svc.Close()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{{
			ID:                     "gpt-6.3-astra",
			Model:                  "gpt-6.3-astra",
			DisplayName:            "GPT-6.3-Astra",
			IsDefault:              true,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       efforts,
		}},
	}
	_, snap, err := h.svc.AddProject("Persistent", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	saveSnap := func(name string) {
		dir := os.Getenv("KONG_RENDER_DIR")
		if dir == "" || os.MkdirAll(dir, 0o755) != nil {
			return
		}
		if f, err := os.Create(filepath.Join(dir, name+".png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	pickEffort := func(trigger, effort string) {
		t.Helper()
		click(t, tt, trigger)
		tt.Frame()
		slider, ok := tt.AccessByRole(ui.RoleSlider, a.tx().AgentEffortGroupLabel())
		if !ok {
			t.Fatalf("missing effort slider, texts=%v", tt.Texts())
		}
		idx := -1
		for i, e := range efforts {
			if e == effort {
				idx = i
			}
		}
		frac := float32(idx) / float32(len(efforts)-1)
		x := slider.Bounds.X + chat.EffortStopInset + (slider.Bounds.W-2*chat.EffortStopInset)*frac
		tt.ClickAt(ui.Point{X: x, Y: slider.Bounds.Y + slider.Bounds.H/2})
		tt.Frame()
		label := kit.AgentEffortLabel(a.tx(), effort)
		if !tt.HasText(label) {
			t.Fatalf("effort title %q not shown after picking %s, texts=%v", label, effort, tt.Texts())
		}
		saveSnap("persistent-effort-picker-" + effort)
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
	send := func(text string) {
		t.Helper()
		if in, ok := tt.Find(a.tx().AgentComposerPlaceholder()); ok {
			tt.ClickAt(ui.Point{X: in.X + 16, Y: in.Y + 14})
		}
		tt.Type(text)
		tt.Frame()
		tt.Key(0, ui.KeyEnter)
		h.waitForEvent(t, a, tt, "turn_completed")
		tt.Frame()
	}

	pickEffort("Default Model · Medium", "persistent")
	if _, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Persistent"); !ok {
		t.Fatalf("composer trigger does not show Persistent, texts=%v", tt.Texts())
	}
	saveSnap("persistent-effort-composer")
	send("keep improving the build until it is fast")

	pickEffort("Default Model · Persistent", "max")
	send("now just think hard")

	mu.Lock()
	defer mu.Unlock()
	if len(rawTurns) != 2 {
		t.Fatalf("expected 2 turn/start requests, got %d", len(rawTurns))
	}
	for i, want := range []string{`"effort":"persistent"`, `"effort":"max"`} {
		if !strings.Contains(rawTurns[i], want) {
			t.Fatalf("turn %d: want %s in turn/start, got %s", i+1, want, rawTurns[i])
		}
	}
}
