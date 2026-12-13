//go:build !ios && !android

package antigravity

import (
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"testing"
)

// mergeAgyWire decodes one recorded Antigravity session/update and merges it into prev.
func mergeAgyWire(t *testing.T, prev agentproto.TurnItem, wire, projectRoot string) agentproto.TurnItem {
	t.Helper()
	var u agyRawToolUpdate
	if err := json.Unmarshal([]byte(wire), &u); err != nil {
		t.Fatal(err)
	}
	out, _, _ := mergeAntigravityToolItemWithEditCache(prev, u, projectRoot, nil)
	return out
}

// Payloads captured from agy reading a PNG over ACP: the completed update
// carries only a placeholder sentence, never the image bytes.
func TestAntigravityImageReadBecomesImageView(t *testing.T) {
	var events []agentproto.SessionEvent
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       t.TempDir(),
		Version:        "test",
		PurePATHOnly:   true,
		OnSessionEvent: func(ev agentproto.SessionEvent) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatal(err)
	}
	drv := NewDriver(Options{Service: svc})
	svc.RegisterDriver(drv)
	t.Cleanup(func() {
		_ = drv.Close()
		_ = svc.Close()
	})
	repoDir := t.TempDir()
	proj, _, err := svc.AddProject("AgyImage", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Agy Image", Engine: agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := &agyActiveTurnState{
		sessionID: sess.ID, threadID: "agy-thread-img", turnID: "turn-1", projectRoot: repoDir,
		startedAtMs: 1000, toolIdxByID: make(map[string]int),
		editPatchCache: make(map[string]agyCachedEditDiff), doneCh: make(chan struct{}),
	}
	agy := mustAgyDriver(t, svc)
	agy.agy.rt.mu.Lock()
	agy.agy.rt.activeTurns = map[string]*agyActiveTurnState{"agy-thread-img": ts}
	agy.agy.rt.mu.Unlock()

	imgPath := repoDir + "/assets/map_pad_locked.png"
	for _, update := range []string{
		`{"sessionUpdate":"tool_call","toolCallId":"call-img","name":"read_file","status":"in_progress","kind":"read",
			"title":"File assets/map_pad_locked.png","locations":[{"path":"` + imgPath + `"}],"rawInput":{"Path":"` + imgPath + `"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"call-img","name":"read_file","status":"completed","kind":"read",
			"title":"File assets/map_pad_locked.png","locations":[{"path":"` + imgPath + `"}],"rawInput":{"Path":"` + imgPath + `"},
			"rawOutput":"Showing binary file of type image/png",
			"content":[{"type":"content","content":{"type":"text","text":"Showing binary file of type image/png"}}]}`,
	} {
		agy.handleAntigravitySessionUpdate(agySessionNotification{SessionID: "agy-thread-img", Update: json.RawMessage(update)})
	}

	var started, completed *agentproto.TurnItem
	for _, ev := range events {
		if ev.Item == nil || ev.Item.ID != "call-img" {
			continue
		}
		switch ev.Type {
		case "item_started":
			started = ev.Item
		case "item_completed":
			completed = ev.Item
		}
	}
	if started == nil || started.Kind != "image_view" || started.Query != imgPath {
		t.Fatalf("item_started: want image_view of %s, got %+v (events %+v)", imgPath, started, events)
	}
	if completed == nil || completed.Kind != "image_view" || completed.Query != imgPath || completed.Status != "completed" {
		t.Fatalf("item_completed: want completed image_view of %s, got %+v", imgPath, completed)
	}
	if completed.Output != "" || completed.Command != "" || len(completed.Actions) != 0 {
		t.Fatalf("item_completed kept read-card fields: %+v", completed)
	}
}

func TestAntigravityFailedImageReadStaysReadCard(t *testing.T) {
	const root = "/repo"
	start := `{"sessionUpdate":"tool_call","toolCallId":"call-img","status":"in_progress","kind":"read",
		"rawInput":{"Path":"/repo/missing.jpg"}}`
	failed := `{"sessionUpdate":"tool_call_update","toolCallId":"call-img","status":"failed","kind":"read",
		"rawInput":{"Path":"/repo/missing.jpg"},"rawOutput":"open /repo/missing.jpg: no such file or directory"}`

	item := mergeAgyWire(t, agentproto.TurnItem{ID: "call-img", Kind: "command", Status: "running"}, start, root)
	item = mergeAgyWire(t, item, failed, root)
	if item.Kind != "command" || item.Query != "" || len(item.Actions) != 1 || item.Actions[0].Kind != "read" {
		t.Fatalf("failed image read: want read command card, got %+v", item)
	}
	if item.Output == "" {
		t.Fatalf("failed image read lost its error output: %+v", item)
	}
}

func TestAntigravityTextReadStaysReadCard(t *testing.T) {
	done := `{"sessionUpdate":"tool_call_update","toolCallId":"call-md","status":"completed","kind":"read",
		"rawInput":{"Path":"/repo/README.md"},"rawOutput":"# Title"}`
	item := mergeAgyWire(t, agentproto.TurnItem{ID: "call-md", Kind: "command", Status: "running"}, done, "/repo")
	if item.Kind != "command" || len(item.Actions) != 1 || item.Actions[0].Kind != "read" || item.Output != "# Title" {
		t.Fatalf("text read: want read command card, got %+v", item)
	}
}

func TestAntigravityHistoryPromotesSavedImageReads(t *testing.T) {
	turns := []agentproto.HydrateTurn{{
		TurnID: "t1",
		Items: []agentproto.TurnItem{
			{
				ID: "saved-img", Kind: "command", Status: "completed", Command: "read assets/ui_counter.png",
				Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: "/repo/assets/ui_counter.png", Name: "ui_counter.png"}},
				Output:  "Showing binary file of type image/png",
			},
			buildTranscriptToolTurnItem("transcript-img", "view_file", json.RawMessage(`{"AbsolutePath":"\"/repo/shot.JPG\""}`)),
			buildTranscriptToolTurnItem("transcript-md", "view_file", json.RawMessage(`{"AbsolutePath":"\"/repo/README.md\""}`)),
		},
	}}
	normalizeAntigravityHistoryTurns(turns)
	items := turns[0].Items
	if items[0].Kind != "image_view" || items[0].Query != "/repo/assets/ui_counter.png" || items[0].Output != "" {
		t.Fatalf("saved image read: want image_view, got %+v", items[0])
	}
	if items[1].Kind != "image_view" || items[1].Query != "/repo/shot.JPG" {
		t.Fatalf("transcript image read: want image_view, got %+v", items[1])
	}
	if items[2].Kind != "command" || len(items[2].Actions) != 1 || items[2].Actions[0].Kind != "read" {
		t.Fatalf("transcript text read: want read command, got %+v", items[2])
	}
}
