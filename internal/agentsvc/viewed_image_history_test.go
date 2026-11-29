package agentsvc_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewedImageHistoryRecoversMissingOriginal(t *testing.T) {
	tmp := t.TempDir()
	stateDir := filepath.Join(tmp, "state")
	rolloutPath := filepath.Join(tmp, "rollout.jsonl")
	missingPath := filepath.Join(tmp, "screenshot.png")
	existingPath := filepath.Join(tmp, "existing.png")
	var screenshot bytes.Buffer
	if err := png.Encode(&screenshot, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingPath, screenshot.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(screenshot.Bytes())
	var rollout bytes.Buffer
	writeRecord := func(payload map[string]any) {
		t.Helper()
		if err := json.NewEncoder(&rollout).Encode(map[string]any{"type": "response_item", "payload": payload}); err != nil {
			t.Fatal(err)
		}
	}
	writeCall := func(id, name string) {
		writeRecord(map[string]any{"type": "function_call", "call_id": id, "name": name})
	}
	writeOutput := func(id, imageURL string) {
		writeRecord(map[string]any{"type": "function_call_output", "call_id": id, "output": []any{
			map[string]string{"type": "input_text", "text": strings.Repeat("x", agentsvc.TestRolloutScanChunkSize)},
			map[string]string{"type": "input_image", "image_url": imageURL},
		}})
	}
	const otherImage = "data:image/gif;base64,R0lGODlhAQABAPAAAAAAAP///yH5BAAAAAAALAAAAAABAAEAAAICRAEAOw=="
	writeCall("unrelated", "view_image")
	writeOutput("unrelated", otherImage)
	writeCall("wrong-tool", "different_tool")
	writeOutput("wrong-tool", otherImage)
	writeCall("existing", "view_image")
	writeOutput("existing", otherImage)
	writeCall("restore", "view_image")
	writeOutput("restore", "data:image/png;base64,"+encoded)
	if err := os.WriteFile(rolloutPath, rollout.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	viewed := func(callID, path string) map[string]any {
		return map[string]any{"type": "imageView", "id": callID, "path": path}
	}
	turns := []any{
		map[string]any{"id": "older", "status": "completed", "itemsView": "full", "items": []any{
			viewed("restore", missingPath),
			viewed("wrong-tool", filepath.Join(tmp, "wrong-tool.png")),
			viewed("existing", existingPath),
		}},
		map[string]any{"id": "newer", "status": "completed", "itemsView": "full", "items": []any{}},
	}
	const threadID = "image-history-thread"
	thread := m2ThreadWire(threadID, tmp, turns)
	thread["path"] = rolloutPath
	tr := &codexMockTransport{}
	m2BaseTransportHandlers(tmp, tr, func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		var result any
		switch req.Method {
		case "thread/read":
			result = map[string]any{"thread": thread}
		case "thread/turns/list":
			result = map[string]any{"data": turns}
		default:
			return agentsvc.MockJSONRPCResponse{}, false, nil
		}
		wire, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: wire}, true, err
	})
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir, CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		return tr, "/opt/homebrew/bin/codex", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	proj, _, err := svc.AddProject("Image history", tmp)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "Viewed images", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.TestStore().UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.SetActiveNativeThreadID(threadID)
	}); err != nil {
		t.Fatal(err)
	}

	check := func(t *testing.T, got []agentproto.HydrateTurn, response any) {
		t.Helper()
		if len(got) == 0 || got[0].TurnID != "older" || len(got[0].Items) != 3 {
			t.Fatalf("unexpected history: %+v", got)
		}
		item := got[0].Items[0]
		if item.ID != "restore" || item.Kind != "image_view" || item.Query != missingPath || len(item.Media) != 1 {
			t.Fatalf("missing restored image: %+v", item)
		}
		media := item.Media[0]
		if media.Kind != agentproto.MediaKindLocalImage || media.Name != "screenshot.png" || media.URL != "" ||
			filepath.Dir(media.Path) != filepath.Join(stateDir, "pasted-images", agentsvc.TestCleanSessionMediaKey(sess.ID)) {
			t.Fatalf("unexpected image media: %+v", media)
		}
		data, err := os.ReadFile(media.Path)
		if err != nil || !bytes.Equal(data, screenshot.Bytes()) {
			t.Fatalf("restored screenshot differs from rollout: %v", err)
		}
		if len(got[0].Items[1].Media) != 0 || len(got[0].Items[2].Media) != 0 {
			t.Fatalf("unexpected fallback on another step: %+v", got[0].Items[1:])
		}
		wire, err := json.Marshal(response)
		if err != nil || bytes.Contains(wire, []byte(encoded)) || bytes.Contains(wire, []byte("data:image/")) {
			t.Fatalf("response should contain image paths only: %v", err)
		}
	}
	t.Run("hydrate", func(t *testing.T) {
		res, err := svc.HydrateSession(context.Background(), sess.ID)
		if err != nil {
			t.Fatal(err)
		}
		check(t, res.Turns, res)
	})
	t.Run("load older turns", func(t *testing.T) {
		res, err := svc.LoadOlderTurns(context.Background(), sess.ID, "newer", 0)
		if err != nil {
			t.Fatal(err)
		}
		check(t, res.Turns, res)
	})
}
