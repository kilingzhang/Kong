package kongd

import (
	"context"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"log"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func TestOverlayStorePersistHydrateForkDeleteAndLRU(t *testing.T) {
	dir := t.TempDir()
	store, err := NewOverlayStore(filepath.Join(dir, "extensions-data", "overlays"), 3)
	if err != nil {
		t.Fatalf("NewOverlayStore: %v", err)
	}

	ov1 := agentproto.TurnItemOverlay{
		PluginID:     "translation",
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "帮我检查日志",
		Translated:   "Please check the logs",
		ProviderKey:  "pk-1",
		UpdatedAtMs:  1000,
	}
	if err := store.Put("translation", "sess-1", "item-u1", "hash-u1", ov1); err != nil {
		t.Fatalf("Put ov1: %v", err)
	}
	ov2 := agentproto.TurnItemOverlay{
		PluginID:    "translation",
		Kind:        "assistant_translation",
		Status:      "ready",
		Translated:  "我已检查完日志。",
		ReadingText: "我已检查完日志。",
		Phrases: []agentproto.TranslationPhrase{
			{Expression: "look into", Meaning: "调查", Example: "I'll look into it."},
		},
		ProviderKey: "pk-1",
		UpdatedAtMs: 1001,
	}
	if err := store.Put("translation", "sess-1", "item-a1", "hash-a1", ov2); err != nil {
		t.Fatalf("Put ov2: %v", err)
	}

	// Verify 0600 SQLite DB on disk and reload from fresh store instance.
	diskPath := filepath.Join(dir, "kong.db")
	st, err := os.Stat(diskPath)
	if err != nil {
		t.Fatalf("expected persisted kong.db file: %v", err)
	}
	if st.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 file mode, got %o", st.Mode().Perm())
	}

	reloaded, err := NewOverlayStore(filepath.Join(dir, "extensions-data", "overlays"), 3)
	if err != nil {
		t.Fatalf("reload OverlayStore: %v", err)
	}

	items := []agentproto.TurnItem{
		{ID: "item-u1", Kind: "user", Text: "Please check the logs"},
		{ID: "item-a1", Kind: "assistant", Text: "I checked the logs."},
	}
	reloaded.HydrateTurnItems("sess-1", items)
	if items[0].ExtensionOverlays["translation"] == nil || items[0].ExtensionOverlays["translation"].OriginalText != "帮我检查日志" {
		t.Fatalf("expected user overlay hydrated, got %+v", items[0].ExtensionOverlays)
	}
	if items[1].ExtensionOverlays["translation"] == nil || items[1].ExtensionOverlays["translation"].Translated != "我已检查完日志。" {
		t.Fatalf("expected assistant overlay hydrated, got %+v", items[1].ExtensionOverlays)
	}

	// Fork copies session item mappings cleanly.
	if err := reloaded.CopySession("sess-1", "sess-fork"); err != nil {
		t.Fatalf("CopySession: %v", err)
	}
	forkItems := []agentproto.TurnItem{{ID: "item-a1", Kind: "assistant", Text: "I checked the logs."}}
	reloaded.HydrateTurnItems("sess-fork", forkItems)
	if forkItems[0].ExtensionOverlays["translation"] == nil || forkItems[0].ExtensionOverlays["translation"].Translated != "我已检查完日志。" {
		t.Fatalf("expected forked session overlay hydrated, got %+v", forkItems[0].ExtensionOverlays)
	}

	// Delete removes session index without breaking forked copy.
	if err := reloaded.DeleteSession("sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	deletedItems := []agentproto.TurnItem{{ID: "item-u1", Kind: "user", Text: "Please check the logs"}}
	reloaded.HydrateTurnItems("sess-1", deletedItems)
	if deletedItems[0].ExtensionOverlays["translation"] != nil {
		t.Fatalf("expected deleted session index to clear item mapping, got %+v", deletedItems[0].ExtensionOverlays)
	}
	forkItemsAfter := []agentproto.TurnItem{{ID: "item-a1", Kind: "assistant", Text: "I checked the logs."}}
	reloaded.HydrateTurnItems("sess-fork", forkItemsAfter)
	if forkItemsAfter[0].ExtensionOverlays["translation"] == nil {
		t.Fatal("expected forked session overlay to survive parent deletion")
	}

	// LRU cap (maxEntries = 3): inserting 2 more distinct hashes evicts oldest content entry.
	for _, id := range []string{"item-3", "item-4"} {
		_ = reloaded.Put("translation", "sess-2", id, "hash-"+id, agentproto.TurnItemOverlay{
			PluginID:   "translation",
			Kind:       "assistant_translation",
			Status:     "ready",
			Translated: "译文 " + id,
		})
	}
	if got := reloaded.ContentCount("translation"); got > 3 {
		t.Fatalf("expected LRU cap <= 3, got %d", got)
	}
}

func TestBuiltInTranslationCatalogAndManifestValidation(t *testing.T) {
	cat := kongrpc.BuiltInExtensionCatalog()
	var found bool
	for _, entry := range cat {
		if entry.ID == "translation" {
			found = true
			if entry.Runtime != "builtin" {
				t.Fatalf("expected builtin runtime for translation catalog entry, got %q", entry.Runtime)
			}
		}
	}
	if !found {
		t.Fatalf("expected translation entry in BuiltInExtensionCatalog, got %+v", cat)
	}

	mf := kongrpc.ExtensionManifest{
		SchemaVersion: kongrpc.ExtensionSchemaVersion,
		Mechanism:     "plugin",
		Runtime:       "builtin",
		ID:            "translation",
		Name:          "Phrase Translate",
		Version:       "1.0.0",
		Publisher:     kongrpc.ExtensionPublisher{Name: "Kong", TrustTier: kongrpc.ExtTrustOfficial},
		Permissions:   []string{kongrpc.ExtPermChatBeforeSend, kongrpc.ExtPermChatItemOverlay},
	}
	if err := mf.Validate(); err != nil {
		t.Fatalf("expected builtin manifest to validate, got %v", err)
	}
}

func TestTurnExtraContextAndOverlayPutRPC(t *testing.T) {
	opts := agentproto.StartTurnOptions{
		SessionID:    "sess-1",
		Prompt:       "Check the logs",
		ExtraContext: "Reply in English.",
	}
	raw, err := json.Marshal(opts)
	if err != nil {
		t.Fatalf("marshal StartTurnOptions: %v", err)
	}
	var decoded agentproto.StartTurnOptions
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal StartTurnOptions: %v", err)
	}
	if decoded.ExtraContext != "Reply in English." {
		t.Fatalf("expected ExtraContext round-trip, got %q", decoded.ExtraContext)
	}

	srv := newTestOverlayRPCServer(t)

	// Exercise plugin.overlay.put over server dispatch.
	in := kongrpc.PluginOverlayPutInput{
		PluginID:    "translation",
		SessionID:   "sess-rpc",
		ItemID:      "item-1",
		ContentHash: "hash-1",
		Overlay: agentproto.TurnItemOverlay{
			PluginID:   "translation",
			Kind:       "assistant_translation",
			Status:     "ready",
			Translated: "你好",
		},
	}
	payload, _ := json.Marshal(in)
	entry, ok := srv.goMethods["plugin.overlay.put"]
	if !ok {
		t.Fatal("expected plugin.overlay.put to be registered")
	}
	res, apiErr := entry.handler(context.Background(), kongproto.Principal{Transport: "internal"}, payload)
	if apiErr != nil {
		t.Fatalf("plugin.overlay.put failed: %v", apiErr)
	}
	if res == nil {
		t.Fatal("expected non-nil response")
	}
	items := []agentproto.TurnItem{{ID: "item-1", Kind: "assistant", Text: "Hello"}}
	srv.overlays.HydrateTurnItems("sess-rpc", items)
	if items[0].ExtensionOverlays["translation"] == nil || items[0].ExtensionOverlays["translation"].Translated != "你好" {
		t.Fatalf("expected hydrated overlay after RPC put, got %+v", items[0].ExtensionOverlays)
	}
}

func newTestOverlayRPCServer(t *testing.T) *Server {
	t.Helper()
	store, err := NewOverlayStore(filepath.Join(t.TempDir(), "overlays"), 16)
	if err != nil {
		t.Fatalf("NewOverlayStore: %v", err)
	}
	s := &Server{
		goMethods: make(map[string]goMethodEntry),
		overlays:  store,
		agentSubState: agentSubscriptionState{
			agentSubs: make(map[string]map[*controlConn]struct{}),
		},
	}
	s.registerExtensionMethods()
	return s
}

func TestOverlayStoreLRUTouchOnReadAndContentHashLookup(t *testing.T) {
	dir := t.TempDir()
	store, err := NewOverlayStore(filepath.Join(dir, "overlays"), 2)
	if err != nil {
		t.Fatalf("NewOverlayStore: %v", err)
	}
	defer store.Close()

	_ = store.Put("translation", "sess-1", "item-1", "hash-1", agentproto.TurnItemOverlay{
		PluginID: "translation", Kind: "assistant_translation", Status: "ready", Translated: "第一条",
	})
	// Advance clock slightly by directly setting older LastUsedMs on hash-1 and newer on hash-2.
	store.mu.Lock()
	e1 := store.byPlugin["translation"].Contents["hash-1"]
	e1.LastUsedMs = 100
	store.byPlugin["translation"].Contents["hash-1"] = e1
	store.mu.Unlock()

	_ = store.Put("translation", "sess-1", "item-2", "hash-2", agentproto.TurnItemOverlay{
		PluginID: "translation", Kind: "assistant_translation", Status: "ready", Translated: "第二条",
	})
	store.mu.Lock()
	e2 := store.byPlugin["translation"].Contents["hash-2"]
	e2.LastUsedMs = 200
	store.byPlugin["translation"].Contents["hash-2"] = e2
	store.mu.Unlock()

	// Touch hash-1 via HydrateTurnItems so hash-1 becomes MRU and hash-2 becomes LRU.
	items := []agentproto.TurnItem{{ID: "item-1", Kind: "assistant", Text: "First"}}
	store.HydrateTurnItems("sess-1", items)

	// Insert hash-3 -> should evict hash-2 (LRU), keeping hash-1!
	_ = store.Put("translation", "sess-1", "item-3", "hash-3", agentproto.TurnItemOverlay{
		PluginID: "translation", Kind: "assistant_translation", Status: "ready", Translated: "第三条",
	})
	if ov, ok := store.LookupByContentHash("translation", "hash-1"); !ok || ov.Translated != "第一条" {
		t.Fatalf("expected touched hash-1 to survive LRU eviction, ok=%v ov=%+v", ok, ov)
	}
	if _, ok := store.LookupByContentHash("translation", "hash-2"); ok {
		t.Fatal("expected untouched hash-2 to be evicted as LRU")
	}
}

func TestOverlayStoreUserItemIDCollisionGuard(t *testing.T) {
	store, err := NewOverlayStore(filepath.Join(t.TempDir(), "overlays"), 16)
	if err != nil {
		t.Fatalf("NewOverlayStore: %v", err)
	}
	defer store.Close()

	// Turn 1 stored under legacy item ID "item-u1".
	if err := store.Put("translation", "sess-u", "item-u1", "hash-u1", agentproto.TurnItemOverlay{
		PluginID:     "translation",
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "拉取下最新代码",
		Translated:   "Pull latest code",
		UpdatedAtMs:  1000,
	}); err != nil {
		t.Fatalf("Put turn 1: %v", err)
	}
	// Turn 2 recorded only in user_texts (or without overwriting item-u1), e.g. from another turn.
	if err := store.Put("translation", "sess-u", "", "hash-u2", agentproto.TurnItemOverlay{
		PluginID:     "translation",
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "啥意思",
		Translated:   "What does it mean?",
		UpdatedAtMs:  2000,
	}); err != nil {
		t.Fatalf("Put turn 2: %v", err)
	}

	// Colliding item-u1 with Turn 2's English text must reject Turn 1's overlay and match "啥意思" via userTextMap.
	items := []agentproto.TurnItem{
		{ID: "item-u1", Kind: "user", Text: "What does it mean?"},
		{ID: "item-u1", Kind: "user", Text: "Something completely different"},
	}
	store.HydrateTurnItems("sess-u", items)
	if ov := items[0].ExtensionOverlays["translation"]; ov == nil || ov.OriginalText != "啥意思" {
		t.Fatalf("expected mismatched item-u1 to fall back to matching text hash (啥意思), got %+v", ov)
	}
	if ov := items[1].ExtensionOverlays["translation"]; ov != nil {
		t.Fatalf("expected unmatched text on colliding item-u1 to leave overlay nil, got %+v", ov)
	}

	// Two distinct Chinese prompts that translate to identical English must keep per-ID accuracy.
	if err := store.Put("translation", "sess-dup", "t1-user", "hash-c1", agentproto.TurnItemOverlay{
		PluginID:     "translation",
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "继续",
		Translated:   "Continue",
		UpdatedAtMs:  3000,
	}); err != nil {
		t.Fatalf("Put c1: %v", err)
	}
	if err := store.Put("translation", "sess-dup", "t2-user", "hash-c2", agentproto.TurnItemOverlay{
		PluginID:     "translation",
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "接着往下做",
		Translated:   "Continue",
		UpdatedAtMs:  3001,
	}); err != nil {
		t.Fatalf("Put c2: %v", err)
	}
	dupItems := []agentproto.TurnItem{
		{ID: "t1-user", Kind: "user", Text: "Continue"},
		{ID: "t2-user", Kind: "user", Text: "Continue"},
	}
	store.HydrateTurnItems("sess-dup", dupItems)
	if ov := dupItems[0].ExtensionOverlays["translation"]; ov == nil || ov.OriginalText != "继续" {
		t.Fatalf("expected t1-user to keep 继续, got %+v", ov)
	}
	if ov := dupItems[1].ExtensionOverlays["translation"]; ov == nil || ov.OriginalText != "接着往下做" {
		t.Fatalf("expected t2-user to keep 接着往下做, got %+v", ov)
	}
}

func TestAgentSessionRollbackAndRevertHydrateOverlays(t *testing.T) {
	for _, name := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(name, "")
	}
	ctx := context.Background()
	repoDir := t.TempDir()
	turns := []string{"turn-1", "turn-2", "turn-3"}
	makeTurn := func(id string) map[string]any {
		return map[string]any{
			"id":     id,
			"status": "completed",
			"items": []any{
				map[string]any{
					"type": "userMessage",
					"id":   "u-" + id,
					"content": []any{
						map[string]any{"type": "text", "text": "prompt-" + id},
					},
				},
				map[string]any{
					"type": "agentMessage",
					"id":   "a-" + id,
					"text": "answer-" + id,
				},
			},
		}
	}
	threadObj := func(rawTurns []any) map[string]any {
		return map[string]any{
			"id": "thr-ov-1", "cwd": repoDir, "modelProvider": "openai", "source": "exec",
			"cliVersion": "1.0.0", "status": map[string]any{"type": "idle"}, "turns": rawTurns,
			"createdAt": 1700000000, "updatedAt": 1700000000, "preview": "", "ephemeral": false,
			"projectId": nil, "sessionId": "sess-ov",
		}
	}
	transport := &stubCodexTransport{onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		var result any = map[string]any{}
		switch req.Method {
		case "account/read":
			result = map[string]any{"requiresOpenaiAuth": false}
		case "model/list":
			result = map[string]any{"data": []any{}}
		case "thread/start", "thread/resume":
			result = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user",
				"cwd": repoDir, "model": "gpt-5.4", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"}, "thread": threadObj([]any{}),
			}
		case "turn/start":
			result = map[string]any{"turn": map[string]any{"id": "turn-1", "status": "inProgress", "items": []any{}}}
		case "thread/read":
			asc := make([]any, 0, len(turns))
			for _, tid := range turns {
				asc = append(asc, makeTurn(tid))
			}
			result = map[string]any{"thread": threadObj(asc)}
		case "thread/turns/list":
			desc := make([]any, 0, len(turns))
			for i := len(turns) - 1; i >= 0; i-- {
				desc = append(desc, makeTurn(turns[i]))
			}
			result = map[string]any{"data": desc}
		case "thread/revert":
			var in struct {
				BeforeTurnID string `json:"beforeTurnId"`
			}
			_ = json.Unmarshal(req.Params, &in)
			for i, tid := range turns {
				if tid == in.BeforeTurnID {
					turns = turns[:i]
					break
				}
			}
			result = map[string]any{"thread": threadObj([]any{})}
		case "thread/rollback":
			var in struct {
				NumTurns int `json:"numTurns"`
			}
			_ = json.Unmarshal(req.Params, &in)
			keep := max(0, len(turns)-in.NumTurns)
			turns = turns[:keep]
			result = map[string]any{"thread": threadObj([]any{})}
		}
		body, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: body}, err
	}}

	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return transport, "/opt/homebrew/bin/codex", nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.agent.Close() })
	t.Cleanup(func() { _ = srv.terms.Close() })

	proj, _, err := srv.agent.AddProject("OverlayRewind", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSession(proj.ID, "OverlayRewind", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.agent.StartTurn(ctx, sess.ID, "prompt-turn-1", "gpt-5.4", "medium"); err != nil {
		t.Fatal(err)
	}
	if err := srv.overlays.Put("translation", sess.ID, "a-turn-1", "", agentproto.TurnItemOverlay{
		PluginID:   "translation",
		Kind:       "assistant_translation",
		Status:     "ready",
		Translated: "第一轮回复",
	}); err != nil {
		t.Fatalf("overlays.Put: %v", err)
	}

	peer := &controlConn{outCh: make(chan []byte, 16)}
	assertHydratedOverlay := func(method string, params any, wantTurns int) {
		t.Helper()
		payload, _ := json.Marshal(params)
		raw, apiErr := srv.dispatchAgentMethod(ctx, peer, method, payload)
		if apiErr != nil {
			t.Fatalf("%s failed: %v", method, apiErr)
		}
		var hyd agentproto.HydrateResult
		if err := json.Unmarshal(raw, &hyd); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
		if len(hyd.Turns) != wantTurns {
			t.Fatalf("%s turns = %d, want %d", method, len(hyd.Turns), wantTurns)
		}
		ov := hyd.Turns[0].Items[1].ExtensionOverlays["translation"]
		if ov == nil || ov.Translated != "第一轮回复" {
			t.Fatalf("%s missing hydrated overlay on turn-1: %+v", method, hyd.Turns[0].Items[1].ExtensionOverlays)
		}
	}

	assertHydratedOverlay("agent.session.revert", map[string]any{
		"session_id":     sess.ID,
		"before_turn_id": "turn-3",
	}, 2)
	assertHydratedOverlay("agent.session.rollback", map[string]any{
		"session_id": sess.ID,
		"num_turns":  1,
	}, 1)
}
