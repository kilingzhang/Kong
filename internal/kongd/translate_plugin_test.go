//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/citation"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func newFakeTranslationGateway(t *testing.T, modelID string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": modelID}},
		})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastUser := ""
		sysPrompt := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sysPrompt += m.Content
			}
			if m.Role == "user" {
				lastUser = m.Content
			}
		}

		// Distinguish zh->en input translation vs en->zh reply analysis.
		replyText := `{"text":"Please fix the cache invalidation bug."}`
		if strings.Contains(strings.ToLower(sysPrompt), "simplified chinese") || strings.Contains(strings.ToLower(lastUser), "fixed the cache") {
			replyText = `{"translation":"我修复了缓存失效问题并验证了全部测试通过。","phrases":[{"expression":"cache invalidation","meaning":"缓存失效","example":"Cache invalidation is tricky."}]}`
		} else if strings.Contains(lastUser, "使用说明写着") || strings.Contains(lastUser, "本质都是读取本地文件") || strings.Contains(lastUser, "如果界面写着手动导入") || strings.Contains(lastUser, "好") {
			out := strings.ReplaceAll(lastUser, "使用说明写着“不改动任何本地文件”", "The user guide says \"never changes any local file\"")
			out = strings.ReplaceAll(out, "本质都是读取本地文件", "The point is reading local files.")
			out = strings.ReplaceAll(out, "如果界面写着手动导入", "What if the screen says manual import")
			if strings.TrimSpace(out) == "好" || strings.Contains(out, "\n好\n") {
				out = strings.ReplaceAll(out, "好", "OK")
			}
			b, _ := json.Marshal(map[string]string{"text": out})
			replyText = string(b)
		}

		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{
					{"delta": map[string]any{"content": replyText}},
				},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": replyText}},
			},
		})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func TestServerTranslationPipelineOfflineClientAndMeshBorrow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Mock local Magpie translation gateway running ONLY on Mac Node A.
	magpieA := newFakeTranslationGateway(t, "magpie-qwen-fast")

	// Start Mac Node A (has local translation gateway) and Linux Node B (NO local translation gateway).
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})

	tcpA := findTCPListenerEndpoint(t, srvA)
	connectLocal := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := connectLocal(dirA)
	cliB := connectLocal(dirB)

	// Enable MeshProfile translation globally on A (replicates to B), and configure local Magpie ONLY on Node A.
	mp := srvA.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	mp.Translation.LearningEnabled = true
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("enable mesh translation on A: %v", err)
	}
	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.BaseURL = magpieA.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("configure local Magpie on A: %v", err)
	}

	// Verify plugin.translation.models & plugin.translation.test on Node A.
	var modelsOut kongrpc.TranslationModelsOutput
	if _, err := cliA.Call(ctx, "plugin.translation.models", nil, &modelsOut); err != nil {
		t.Fatalf("plugin.translation.models: %v", err)
	}
	if len(modelsOut.Models) != 1 || modelsOut.Models[0] != "magpie-qwen-fast" {
		t.Fatalf("unexpected models: %+v", modelsOut)
	}
	var testOut kongrpc.TranslationTestOutput
	if _, err := cliA.Call(ctx, "plugin.translation.test", nil, &testOut); err != nil || !testOut.OK {
		t.Fatalf("plugin.translation.test failed: out=%+v err=%v", testOut, err)
	}

	// Pair Linux Node B -> Mac Node A so B can borrow A's local Magpie gateway.
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Linux B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:mac-a",
			Label:     "Mac A",
			Endpoints: []string{tcpA},
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-a")

	// Wait for MeshProfile.Translation.Enabled to sync onto Linux Node B.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if srvB.MeshProfileSnapshot().Translation.Enabled {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !srvB.MeshProfileSnapshot().Translation.Enabled {
		t.Fatalf("MeshProfile.Translation.Enabled did not sync to Node B")
	}

	// Confirm Node B's NodeConfig still has its own default BaseURL and Enabled=false (NEVER polluted by Node A!).
	ncB := srvB.RedactedNodeConfig()
	if ncB.Translation.Enabled || ncB.Translation.BaseURL == magpieA.URL+"/v1" {
		t.Fatalf("Node B NodeConfig unexpectedly polluted: %+v", ncB.Translation)
	}

	// 1. Node B borrows Node A's Magpie for zh->en input transform, persisting user overlay on Node B!
	sentEN, transformed, err := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", "请帮我修复缓存失效问题", false)
	if err != nil || !transformed || !strings.Contains(sentEN, "cache invalidation") {
		t.Fatalf("expected mesh-borrowed zh->en translation on B, got transformed=%v sent=%q err=%v", transformed, sentEN, err)
	}

	// 2. Disconnect all clients from B (zero connected clients) and simulate a completed assistant reply on Node B:
	// server must still translate via mesh borrow and persist the ready overlay in Node B's OverlayStore!
	cliB.Close(ctx)
	srvB.translator.ObserveSessionEvent(agentproto.SessionEvent{
		SessionID: "sess-b-1",
		ItemID:    "item-asst-1",
		Type:      "item_completed",
		Item: &agentproto.TurnItem{
			ID:     "item-asst-1",
			Kind:   "assistant",
			Status: "completed",
			Text:   "I fixed the cache invalidation bug and verified all tests pass.",
		},
	})

	deadline = time.Now().Add(5 * time.Second)
	var gotOv agentproto.TurnItemOverlay
	var found bool
	for time.Now().Before(deadline) {
		if srvB.overlays != nil {
			items := []agentproto.TurnItem{{
				ID:   "item-asst-1",
				Kind: "assistant",
				Text: "I fixed the cache invalidation bug and verified all tests pass.",
			}}
			srvB.overlays.HydrateTurnItems("sess-b-1", items)
			if ov := items[0].ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil && ov.Status == "ready" {
				gotOv = *ov
				found = true
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !found || !strings.Contains(gotOv.Translated, "缓存失效") {
		t.Fatalf("expected persisted assistant translation overlay on B while clients disconnected, found=%v ov=%+v", found, gotOv)
	}

	// 3. Fail-closed when Node A is offline and Node B has no local service; skip=true passes through unchanged.
	srvA.Shutdown()
	time.Sleep(150 * time.Millisecond)
	orig := "请检查另一个模块"
	outPrompt, didTransform, bErr := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", orig, false)
	if bErr == nil || didTransform || outPrompt != orig {
		t.Fatalf("expected fail-closed error when no gateway online, got transformed=%v out=%q err=%v", didTransform, outPrompt, bErr)
	}
	skipPrompt, skipTransform, skipErr := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", orig, true)
	if skipErr != nil || skipTransform || skipPrompt != orig {
		t.Fatalf("expected skip=true pass-through when offline, got transformed=%v out=%q err=%v", skipTransform, skipPrompt, skipErr)
	}
}

func TestSessionCreateInitialTurnTranslatesAndHydratesLiveUserEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	magpie := newFakeTranslationGateway(t, "magpie-qwen-fast")
	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu             sync.Mutex
		turnStartRaw   []string
		liveUserEvents []agentproto.SessionEvent
		createDoneCh   = make(chan struct{})
	)
	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		tr := &stubCodexTransport{}
		tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/start":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id":            "thr-trans-init-1",
						"projectId":     nil,
						"sessionId":     "ws-trans-init",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/start":
				mu.Lock()
				turnStartRaw = append(turnStartRaw, string(req.Params))
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-trans-1", "status": "inProgress", "items": []any{}},
				})
				go func() {
					<-createDoneCh
					userItem := map[string]any{
						"type": "userMessage",
						"id":   "user-item-1",
						"content": []map[string]any{
							{"type": "text", "text": "Please fix the cache invalidation bug."},
						},
					}
					tr.emitNotify(context.Background(), "item/completed", map[string]any{
						"threadId":      "thr-trans-init-1",
						"turnId":        "turn-trans-1",
						"completedAtMs": int64(1700000001),
						"item":          userItem,
					})
					tr.emitNotify(context.Background(), "turn/completed", map[string]any{
						"threadId": "thr-trans-init-1",
						"turn":     map[string]any{"id": "turn-trans-1", "status": "completed", "items": []any{}},
					})
				}()
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "trans.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})
	for time.Now().Before(time.Now().Add(3 * time.Second)) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      resolved,
		ClientLabel: "trans-init-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			switch ev.Type {
			case "agent_session_event":
				var sev agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil && sev.Item != nil && sev.Item.Kind == "user" {
					mu.Lock()
					liveUserEvents = append(liveUserEvents, sev)
					mu.Unlock()
				}
			case "agent_session_events_batch":
				var batch []agentproto.SessionEvent
				if json.Unmarshal(ev.Data, &batch) == nil {
					mu.Lock()
					for _, sev := range batch {
						if sev.Item != nil && sev.Item.Kind == "user" {
							liveUserEvents = append(liveUserEvents, sev)
						}
					}
					mu.Unlock()
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	mp := srv.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = magpie.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cli.Call(ctx, "agent.project.add", map[string]any{"root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	var createOut struct {
		Session     agentproto.Session `json:"session"`
		TurnStarted bool               `json:"turn_started"`
		TurnID      string             `json:"turn_id"`
	}
	if _, err := cli.Call(ctx, "agent.session.create", map[string]any{
		"project_id": projOut.Project.ID,
		"attach":     true,
		"initial_turn": map[string]any{
			"prompt": "请帮我修复缓存失效问题",
		},
	}, &createOut); err != nil {
		t.Fatalf("agent.session.create with initial_turn: %v", err)
	}
	close(createDoneCh)
	if !createOut.TurnStarted || createOut.Session.ID == "" {
		t.Fatalf("expected initial_turn started, got %+v", createOut)
	}
	if createOut.Session.Title != "请帮我修复缓存失效问题" {
		t.Fatalf("expected session auto-title seeded from original Chinese prompt, got %q", createOut.Session.Title)
	}

	mu.Lock()
	gotStarts := append([]string(nil), turnStartRaw...)
	mu.Unlock()
	if len(gotStarts) != 1 {
		t.Fatalf("expected 1 turn/start request, got %d", len(gotStarts))
	}
	if !strings.Contains(gotStarts[0], "Please fix the cache invalidation bug.") || strings.Contains(gotStarts[0], "请帮我修复") {
		t.Fatalf("expected translated English prompt sent on session.create initial_turn, got %s", gotStarts[0])
	}
	if strings.Contains(gotStarts[0], "Use English for your reasoning") {
		t.Fatalf("unexpected hidden EnglishReplyGuidance injected into turn/start: %s", gotStarts[0])
	}

	deadline := time.Now().Add(4 * time.Second)
	var hydratedLiveOv *agentproto.TurnItemOverlay
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range liveUserEvents {
			if ev.Item != nil && ev.Item.ExtensionOverlays != nil {
				if ov := ev.Item.ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil {
					hydratedLiveOv = ov.Clone()
					break
				}
			}
		}
		mu.Unlock()
		if hydratedLiveOv != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if hydratedLiveOv == nil || hydratedLiveOv.OriginalText != "请帮我修复缓存失效问题" || hydratedLiveOv.Translated != "Please fix the cache invalidation bug." {
		mu.Lock()
		nEv := len(liveUserEvents)
		var firstText string
		if nEv > 0 && liveUserEvents[0].Item != nil {
			firstText = liveUserEvents[0].Item.Text
		}
		mu.Unlock()
		t.Fatalf("expected live user event to carry hydrated user_translation overlay, got %+v (liveUserEvents=%d firstText=%q overlaysNil=%v)",
			hydratedLiveOv, nEv, firstText, srv.overlays == nil)
	}
}

func TestBeforeTurnSendTranslatesCitationCommentsAndPreservesQuoteAnchors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	magpie := newFakeTranslationGateway(t, "magpie-qwen-fast")
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config: daemonctl.Config{
			StateDir:   dir,
			SocketPath: filepath.Join(dir, "s.sock"),
			Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
		},
	})
	if err != nil {
		t.Fatalf("connect test server: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	mp := srv.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = magpie.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	zhComment := "如果界面写着手动导入"
	cit := citation.Citation{
		Version:       1,
		EnvironmentID: "local",
		ThreadID:      "sess-177a0de1b7e511e5",
		MessageID:     "msg_18eb5df707f99cb800000063",
		Text:          "使用说明写着“不改动任何本地文件”",
		Comment:       &zhComment,
		Start:         10,
		End:           28,
		Prefix:        "示例工具：",
		Suffix:        "，如果属实",
	}

	// Case 1: Chinese citation.text (with Chinese quotes), Chinese comment, Chinese prefix/suffix, and Chinese outer prose.
	inlinePrompt := "[Assistant quote](" + citation.FormatHref(cit) + ") <session_reference>{\"session_id\":\"sess-ref-1\",\"title\":\"中文参考会话\"}</session_reference>\n本质都是读取本地文件"
	expandedPrompt := citation.ExpandForProvider(inlinePrompt)
	outPrompt, didTransform, err := srv.translator.BeforeTurnSend(ctx, "sess-cit-1", "claude", expandedPrompt, false)
	if err != nil || !didTransform {
		t.Fatalf("expected BeforeTurnSend to transform citation+prose prompt, err=%v", err)
	}
	gotBody, gotEntries, ok := citation.SplitProviderBlock(outPrompt)
	if !ok || len(gotEntries) != 1 {
		t.Fatalf("expected valid <assistant_citations> block after BeforeTurnSend, ok=%v out=%q", ok, outPrompt)
	}
	if !strings.Contains(gotBody, "[assistant-quote-1]") || !strings.Contains(gotBody, "<session_reference>{\"session_id\":\"sess-ref-1\",\"title\":\"中文参考会话\"}</session_reference>") || !strings.Contains(gotBody, "The point is reading local files.") {
		t.Fatalf("unexpected translated body: %q", gotBody)
	}
	if gotEntries[0].Citation.Text != "The user guide says \"never changes any local file\"" {
		t.Fatalf("expected Chinese citation.text (including Chinese quotes) translated to English, got %q", gotEntries[0].Citation.Text)
	}
	if gotEntries[0].Citation.Prefix != "" || gotEntries[0].Citation.Suffix != "" {
		t.Fatalf("expected Chinese prefix/suffix cleared in provider payload, got prefix=%q suffix=%q", gotEntries[0].Citation.Prefix, gotEntries[0].Citation.Suffix)
	}
	if gotEntries[0].Citation.Start != cit.Start || gotEntries[0].Citation.End != cit.End || gotEntries[0].Citation.MessageID != cit.MessageID {
		t.Fatalf("expected citation ID and start/end preserved for UI matching, got %+v", gotEntries[0].Citation)
	}
	if citation.Comment(gotEntries[0].Citation) != "What if the screen says manual import" {
		t.Fatalf("expected citation.comment translated to English, got %q", citation.Comment(gotEntries[0].Citation))
	}

	// Case 2: Only citation.comment has Chinese while citation.text is already English and outer body is "1. [assistant-quote-1]".
	enCit := cit
	enCit.Text = "1. Platform side: server logs, IP, User-Agent, and device fingerprints."
	enCit.Prefix = "More than you think. "
	enCit.Suffix = " Honeypot checks."
	commentOnlyExpanded := citation.ExpandForProvider("1. [Assistant quote](" + citation.FormatHref(enCit) + ")")
	outCommentOnly, didTransformCommentOnly, err := srv.translator.BeforeTurnSend(ctx, "sess-cit-2", "claude", commentOnlyExpanded, false)
	if err != nil || !didTransformCommentOnly {
		t.Fatalf("expected BeforeTurnSend to translate Chinese citation.comment even when outer body has no Chinese, err=%v", err)
	}
	_, commentOnlyEntries, ok := citation.SplitProviderBlock(outCommentOnly)
	if !ok || len(commentOnlyEntries) != 1 || citation.Comment(commentOnlyEntries[0].Citation) != "What if the screen says manual import" {
		t.Fatalf("expected translated citation.comment in comment-only prompt, ok=%v entries=%+v", ok, commentOnlyEntries)
	}
	if commentOnlyEntries[0].Citation.Text != enCit.Text || commentOnlyEntries[0].Citation.Prefix != enCit.Prefix || commentOnlyEntries[0].Citation.Suffix != enCit.Suffix {
		t.Fatalf("expected English citation text/prefix/suffix preserved intact, got %+v", commentOnlyEntries[0].Citation)
	}

	// Case 3: Single-character Chinese prompt ("好") must also translate.
	oneCharOut, oneCharTransformed, err := srv.translator.BeforeTurnSend(ctx, "sess-cit-3", "claude", "好", false)
	if err != nil || !oneCharTransformed || oneCharOut != "OK" {
		t.Fatalf("expected 1-char Chinese input to translate to OK, got transformed=%v out=%q err=%v", oneCharTransformed, oneCharOut, err)
	}

	// Case 4: Remote-qualified session override ("@<hostID>/<sid>") set from mobile/another gateway
	// must match on the execution host even when engine override (e.g. codex=false) is disabled.
	mpRemote := srv.MeshProfileSnapshot()
	mpRemote.Translation.DefaultEnabled = false
	mpRemote.Translation.AgentOverrides = map[string]bool{"codex": false}
	mpRemote.Translation.SessionOverrides = map[string]bool{"@" + srv.hostID + "/sess-remote-cit": true}
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mpRemote}, nil); err != nil {
		t.Fatalf("config.mesh.set remote session override: %v", err)
	}
	if !srv.translator.enabledFor("sess-remote-cit", "codex") {
		t.Fatalf("expected @hostID/sid SessionOverrides entry to enable translation for codex session")
	}
}

func TestMergeMeshProfilesPreservesConfiguredTranslationAgainstUnconfiguredPeer(t *testing.T) {
	local := kongproto.DefaultMeshProfile()
	local.Revision = 12
	local.Translation.Enabled = true
	local.Translation.DefaultEnabled = false
	local.Translation.LearningEnabled = true
	local.Translation.AgentOverrides = map[string]bool{"claude": true, "codex": false}
	local.Translation.SessionOverrides = map[string]bool{"sess-177a0de1b7e511e5": true}

	// Peer has higher revision from unrelated window/theme edits, but never touched Translation.
	incoming := kongproto.DefaultMeshProfile()
	incoming.Revision = 240
	incoming.Interface.FontSize = 16

	merged, changed := kongrpc.MergeMeshProfiles(local, incoming)
	if !changed {
		t.Fatal("expected MergeMeshProfiles to report changed")
	}
	if merged.Interface.FontSize != 16 {
		t.Fatalf("expected incoming scalar preference applied, got FontSize=%v", merged.Interface.FontSize)
	}
	if !merged.Translation.Enabled || !merged.Translation.SessionOverrides["sess-177a0de1b7e511e5"] || !merged.Translation.AgentOverrides["claude"] {
		t.Fatalf("expected configured Translation preserved against unconfigured peer default, got %+v", merged.Translation)
	}

	// Explicit user disable (Enabled=false with populated AgentOverrides) on higher revision MUST still win.
	explicitOff := merged
	explicitOff.Revision = 241
	explicitOff.Translation.Enabled = false
	merged2, _ := kongrpc.MergeMeshProfiles(merged, explicitOff)
	if merged2.Translation.Enabled {
		t.Fatal("expected explicit user disable (with populated AgentOverrides) to turn off Translation")
	}
}

func TestPluginTranslationTranslateLocalAndMeshBorrow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	magpieA := newFakeTranslationGateway(t, "magpie-qwen-fast")
	srvA, _, dirA := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)

	connectLocal := func(dir string) *kongrpc.Client {
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if err != nil {
			t.Fatalf("connect %s: %v", dir, err)
		}
		t.Cleanup(func() { cli.Close(context.Background()) })
		return cli
	}
	cliA := connectLocal(dirA)
	cliB := connectLocal(dirB)

	// 1. Configure Node A with BaseURL + Enabled=false, then run plugin.translation.test:
	//    a passing connectivity test should automatically mark Node A's local backend Enabled=true.
	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = false
	ncA.Translation.BaseURL = magpieA.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = false
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("config.node.set A: %v", err)
	}
	var testOut kongrpc.TranslationTestOutput
	if _, err := cliA.Call(ctx, "plugin.translation.test", nil, &testOut); err != nil || !testOut.OK {
		t.Fatalf("plugin.translation.test A: out=%+v err=%v", testOut, err)
	}
	if !srvA.RedactedNodeConfig().Translation.Enabled {
		t.Fatalf("expected successful plugin.translation.test to enable local translation backend on Node A")
	}

	// 2. With AllowMeshBorrow=false, Node A must STILL serve its own plugin.translation.translate,
	//    while mesh.translate.invoke continues refusing peer borrowing with 503.
	var localOut kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     "I fixed the cache invalidation bug.",
		Learning: true,
	}, &localOut); err != nil {
		t.Fatalf("plugin.translation.translate on Node A with AllowMeshBorrow=false failed: %v", err)
	}
	if !strings.Contains(localOut.Translated, "缓存失效") {
		t.Fatalf("unexpected local translation output: %+v", localOut)
	}
	if _, err := cliA.Call(ctx, "mesh.translate.invoke", kongrpc.MeshTranslateInvokeInput{
		Op:   "analyze_chinese",
		Text: "architecture",
	}, &localOut); err == nil || !strings.Contains(err.Error(), "does not offer mesh translation borrowing") {
		t.Fatalf("expected mesh.translate.invoke to keep rejecting when AllowMeshBorrow=false, got err=%v", err)
	}

	// 3. Node B (Enabled=false, no peers yet) must return a clear 503 unavailability error,
	//    not the misleading mesh borrowing refusal error.
	if _, err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:   "analyze_chinese",
		Text: "architecture",
	}, &localOut); err == nil || !strings.Contains(err.Error(), "no translation backend available on this node or mesh") {
		t.Fatalf("expected clear unavailability error on unconfigured Node B, got err=%v", err)
	}

	// 4. Enable AllowMeshBorrow on Node A and pair Node B -> Node A:
	//    Node B's plugin.translation.translate must automatically borrow from Node A.
	ncA = srvA.RedactedNodeConfig()
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("enable AllowMeshBorrow on A: %v", err)
	}
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Node B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:mac-a",
			Label:     "Mac A",
			Endpoints: []string{tcpA},
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-a")

	var borrowedOut kongrpc.MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     "I fixed the cache invalidation bug.",
		Learning: true,
	}, &borrowedOut); err != nil {
		t.Fatalf("expected Node B plugin.translation.translate to borrow from Node A, got err=%v", err)
	}
	if !strings.Contains(borrowedOut.Translated, "缓存失效") || borrowedOut.ProviderNodeID != srvA.hostID {
		t.Fatalf("unexpected borrowed output: %+v (want providerNodeID=%q)", borrowedOut, srvA.hostID)
	}
	if srvB.RedactedNodeConfig().Translation.Enabled {
		t.Fatalf("expected Node B local translation Enabled to remain false after mesh borrow")
	}
}

func TestTranslationCancelFlightSuppressesLatePublish(t *testing.T) {
	tp := &translatePlugin{inFlight: make(map[string]*translationFlight)}
	var canceled bool
	flight := &translationFlight{cancel: func() { canceled = true }}
	tp.inFlight["sess\x00item"] = flight

	if tp.CancelAssistantItem("sess", "missing-item") {
		t.Fatal("expected cancel to report no live flight for a different item")
	}
	if canceled {
		t.Fatal("expected unrelated flight to stay uncancelled")
	}
	if !tp.emitFlightOverlay(flight, "sess", "item", agentproto.TurnItemOverlay{Status: "translating"}) {
		t.Fatal("expected a live flight to emit progress frames")
	}

	if !tp.CancelAssistantItem("sess", "item") {
		t.Fatal("expected cancel to find the live flight")
	}
	if !canceled {
		t.Fatal("expected cancel to invoke the flight context cancel func")
	}
	if tp.emitFlightOverlay(flight, "sess", "item", agentproto.TurnItemOverlay{Status: "translating"}) {
		t.Fatal("canceled flight must not publish progress frames")
	}
	if tp.finishFlight(flight, "sess", "item", "hash", agentproto.TurnItemOverlay{Status: "ready"}) {
		t.Fatal("canceled flight must not publish a terminal overlay")
	}
}

type countingTranslationGateway struct {
	server      *httptest.Server
	chatCalls   atomic.Int32
	modelsCalls atomic.Int32
	failNext    atomic.Bool
}

func newCountingTranslationGateway(t *testing.T, modelID string) *countingTranslationGateway {
	t.Helper()
	cg := &countingTranslationGateway{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		cg.modelsCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": modelID}},
		})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		cg.chatCalls.Add(1)
		if cg.failNext.Swap(false) {
			http.Error(w, `{"error":"temporary upstream error"}`, http.StatusInternalServerError)
			return
		}
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastUser := ""
		sysPrompt := ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sysPrompt += m.Content
			}
			if m.Role == "user" {
				lastUser = m.Content
			}
		}

		replyText := `{"text":"Please fix the cache invalidation bug."}`
		switch {
		case strings.Contains(strings.ToLower(sysPrompt), "simplified chinese") || strings.Contains(strings.ToLower(lastUser), "fixed the cache"):
			replyText = `{"translation":"我修复了缓存失效问题并验证了全部测试通过。","phrases":[{"expression":"cache invalidation","meaning":"缓存失效","example":"Cache invalidation is tricky."}]}`
		case strings.Contains(lastUser, "不要缓存失败请求"):
			replyText = `{"text":"Do not cache failed requests."}`
		case strings.Contains(lastUser, "使用说明写着") || strings.Contains(lastUser, "本质都是读取本地文件") || strings.Contains(lastUser, "如果界面写着手动导入") || strings.Contains(lastUser, "新追问评论"):
			out := strings.ReplaceAll(lastUser, "使用说明写着“不改动任何本地文件”", "The user guide says \"never changes any local file\"")
			out = strings.ReplaceAll(out, "本质都是读取本地文件", "The point is reading local files.")
			out = strings.ReplaceAll(out, "如果界面写着手动导入", "What if the screen says manual import")
			out = strings.ReplaceAll(out, "新追问评论", "New follow-up comment")
			b, _ := json.Marshal(map[string]string{"text": out})
			replyText = string(b)
		}

		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{
					{"delta": map[string]any{"content": replyText}},
				},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": replyText}},
			},
		})
	})
	cg.server = httptest.NewServer(mux)
	t.Cleanup(cg.server.Close)
	return cg
}

func startTestServerAtDir(t *testing.T, dir string, extra daemonctl.Config) (*Server, func()) {
	t.Helper()
	cfg := extra
	cfg.StateDir = dir
	cfg.SocketPath = filepath.Join(dir, "s.sock")
	cfg.Endpoint = "unix://" + cfg.SocketPath
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer(%s): %v", dir, err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Run(runCtx)
	}()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(cfg.SocketPath); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatalf("timed out waiting for server at %s to stop", dir)
			}
		})
	}
	t.Cleanup(stop)
	return srv, stop
}

func TestTranslationCacheReuseAcrossPathsRestartAndMeshBorrow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	gw := newCountingTranslationGateway(t, "magpie-qwen-fast")
	dirA, err := os.MkdirTemp("/tmp", "kong-tcache-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dirA) })

	srvA, stopA := startTestServerAtDir(t, dirA, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	connectDir := func(dir string) *kongrpc.Client {
		cli, cErr := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{
				StateDir:   dir,
				SocketPath: filepath.Join(dir, "s.sock"),
				Endpoint:   "unix://" + filepath.Join(dir, "s.sock"),
			},
		})
		if cErr != nil {
			t.Fatalf("connect %s: %v", dir, cErr)
		}
		return cli
	}
	cliA := connectDir(dirA)

	mp := srvA.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	mp.Translation.LearningEnabled = true
	if _, err := cliA.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.BaseURL = gw.server.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	// 1. BeforeTurnSend caches single prompt; second BeforeTurnSend + selection RPC reuse it with 0 LLM calls.
	prompt1 := "请帮我修复缓存失效问题"
	sent1, ok1, err := srvA.translator.BeforeTurnSend(ctx, "sess-cache-1", "codex", prompt1, false)
	if err != nil || !ok1 || !strings.Contains(sent1, "cache invalidation") {
		t.Fatalf("first BeforeTurnSend failed: ok=%v sent=%q err=%v", ok1, sent1, err)
	}
	if got := gw.chatCalls.Load(); got != 1 {
		t.Fatalf("expected 1 gateway chat call after first prompt, got %d", got)
	}
	sent2, ok2, err := srvA.translator.BeforeTurnSend(ctx, "sess-cache-2", "codex", prompt1, false)
	if err != nil || !ok2 || sent2 != sent1 {
		t.Fatalf("second BeforeTurnSend mismatch: ok=%v sent=%q err=%v", ok2, sent2, err)
	}
	if got := gw.chatCalls.Load(); got != 1 {
		t.Fatalf("expected 0 extra gateway calls on repeated BeforeTurnSend, got %d", got)
	}
	var selToEN kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:   "to_english",
		Text: prompt1,
	}, &selToEN); err != nil {
		t.Fatalf("selection to_english from cache: %v", err)
	}
	if !selToEN.Cached || selToEN.Translated != sent1 || gw.chatCalls.Load() != 1 {
		t.Fatalf("expected cached selection translation reusing BeforeTurnSend entry, got %+v calls=%d", selToEN, gw.chatCalls.Load())
	}

	// 2. Citation prompt caches full batch + standalone quote segment.
	zhComment := "如果界面写着手动导入"
	cit := citation.Citation{
		Version:       1,
		EnvironmentID: "local",
		ThreadID:      "thr-c-1",
		MessageID:     "msg-c-1",
		Text:          "使用说明写着“不改动任何本地文件”",
		Comment:       &zhComment,
		Start:         1,
		End:           5,
	}
	citPrompt1 := citation.ExpandForProvider("[Assistant quote](" + citation.FormatHref(cit) + ")\n本质都是读取本地文件")
	outCit1, okCit1, err := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c1", "claude", citPrompt1, false)
	if err != nil || !okCit1 || !strings.Contains(outCit1, "The user guide says") {
		t.Fatalf("first citation prompt failed: ok=%v out=%q err=%v", okCit1, outCit1, err)
	}
	callsAfterCit1 := gw.chatCalls.Load()
	outCit2, okCit2, err := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c2", "claude", citPrompt1, false)
	if err != nil || !okCit2 || outCit2 != outCit1 || gw.chatCalls.Load() != callsAfterCit1 {
		t.Fatalf("expected identical citation prompt to hit cache with 0 LLM calls, calls=%d->%d err=%v", callsAfterCit1, gw.chatCalls.Load(), err)
	}

	// Re-quoting the same Chinese excerpt with a brand-new comment reuses the cached quote translation.
	newComment := "新追问评论"
	citReused := cit
	citReused.Comment = &newComment
	citPromptNewComment := citation.ExpandForProvider("[Assistant quote](" + citation.FormatHref(citReused) + ")")
	outCitNew, okCitNew, err := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c3", "claude", citPromptNewComment, false)
	if err != nil || !okCitNew {
		t.Fatalf("expected citation prompt with cached quote and new comment to succeed, err=%v", err)
	}
	_, reusedEntries, okSplit := citation.SplitProviderBlock(outCitNew)
	if !okSplit || len(reusedEntries) != 1 || !strings.Contains(reusedEntries[0].Citation.Text, "The user guide says") || citation.Comment(reusedEntries[0].Citation) != "New follow-up comment" {
		t.Fatalf("unexpected reused-quote citation result: ok=%v entries=%+v", okSplit, reusedEntries)
	}
	if gw.chatCalls.Load() != callsAfterCit1+1 {
		t.Fatalf("expected exactly 1 new gateway call for new comment only, got %d->%d", callsAfterCit1, gw.chatCalls.Load())
	}

	// 3. analyze_chinese caches across plugin.translation.translate (learning true/false), retranslate_item, and ObserveSessionEvent.
	enReply := "I fixed the cache invalidation bug and verified all tests pass."
	callsBeforeReply := gw.chatCalls.Load()
	var anOut1 kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &anOut1); err != nil {
		t.Fatalf("analyze_chinese call 1: %v", err)
	}
	if anOut1.Cached || !strings.Contains(anOut1.Translated, "缓存失效") || len(anOut1.Phrases) == 0 {
		t.Fatalf("unexpected analyze_chinese output 1: %+v", anOut1)
	}
	if gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected 1 gateway call for analyze_chinese, got %d", gw.chatCalls.Load()-callsBeforeReply)
	}

	var anOut2 kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &anOut2); err != nil {
		t.Fatalf("analyze_chinese call 2: %v", err)
	}
	if !anOut2.Cached || anOut2.Translated != anOut1.Translated || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected learning=true cache hit, out=%+v calls=%d", anOut2, gw.chatCalls.Load())
	}

	var anOutNoLearn kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: false,
	}, &anOutNoLearn); err != nil {
		t.Fatalf("analyze_chinese learning=false: %v", err)
	}
	if !anOutNoLearn.Cached || anOutNoLearn.Translated != anOut1.Translated || len(anOutNoLearn.Phrases) != 0 || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected learning=false to reuse cached translation without phrases, out=%+v calls=%d", anOutNoLearn, gw.chatCalls.Load())
	}

	// retranslate_item with Force=false returns ready overlay synchronously from cache with 0 LLM calls.
	var retrOv agentproto.TurnItemOverlay
	if _, err := cliA.Call(ctx, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
		SessionID: "sess-cache-1",
		ItemID:    "item-cache-1",
		Text:      enReply,
		Force:     false,
	}, &retrOv); err != nil {
		t.Fatalf("retranslate_item Force=false: %v", err)
	}
	if retrOv.Status != "ready" || retrOv.Translated != anOut1.Translated || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected immediate cached overlay on Force=false, ov=%+v calls=%d", retrOv, gw.chatCalls.Load())
	}

	// ObserveSessionEvent in another session also hits cache with 0 LLM calls.
	srvA.translator.ObserveSessionEvent(agentproto.SessionEvent{
		SessionID: "sess-cache-2",
		ItemID:    "item-cache-2",
		Type:      "item_completed",
		Item: &agentproto.TurnItem{
			ID:     "item-cache-2",
			Kind:   "assistant",
			Status: "completed",
			Text:   enReply,
		},
	})
	itemsObs := []agentproto.TurnItem{{ID: "item-cache-2", Kind: "assistant", Text: enReply}}
	srvA.overlays.HydrateTurnItems("sess-cache-2", itemsObs)
	if ov := itemsObs[0].ExtensionOverlays[kongrpc.TranslationPluginID]; ov == nil || ov.Status != "ready" || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected ObserveSessionEvent to hydrate from cache with 0 LLM calls, ov=%+v calls=%d", ov, gw.chatCalls.Load())
	}

	// retranslate_item with Force=true bypasses cache and calls gateway again.
	if _, err := cliA.Call(ctx, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
		SessionID: "sess-cache-1",
		ItemID:    "item-cache-force",
		Text:      enReply,
		Force:     true,
	}, nil); err != nil {
		t.Fatalf("retranslate_item Force=true: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) && gw.chatCalls.Load() == callsBeforeReply+1 {
		time.Sleep(20 * time.Millisecond)
	}
	if gw.chatCalls.Load() != callsBeforeReply+2 {
		t.Fatalf("expected Force=true to invoke gateway, calls=%d", gw.chatCalls.Load())
	}

	// 4. Failed gateway calls fail closed and must never be cached.
	gw.failNext.Store(true)
	failPrompt := "请不要缓存失败请求"
	if _, ok, fErr := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false); ok || fErr == nil {
		t.Fatalf("expected failed gateway call to fail closed without transforming, ok=%v err=%v", ok, fErr)
	}
	outRetry, okRetry, rErr := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false)
	if rErr != nil || !okRetry || outRetry != "Do not cache failed requests." {
		t.Fatalf("expected retry after failure to succeed cleanly, ok=%v out=%q err=%v", okRetry, outRetry, rErr)
	}

	// 5. Mesh borrow caches locally on Node B so B works even after Node A stops.
	_, _, dirB := startPhase1TestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	cliB := connectDir(dirB)
	t.Cleanup(func() { cliB.Close(context.Background()) })
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Node B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:mac-cache-a",
			Label:     "Mac A",
			Endpoints: []string{tcpA},
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-cache-a")

	var borrowOut1 kongrpc.MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &borrowOut1); err != nil {
		t.Fatalf("Node B first borrow: %v", err)
	}
	if !strings.Contains(borrowOut1.Translated, "缓存失效") {
		t.Fatalf("unexpected borrowed output on Node B: %+v", borrowOut1)
	}

	// Stop Node A and close the fake gateway completely!
	cliA.Close(context.Background())
	stopA()
	gw.server.Close()

	// Node B repeats the same request with A offline and gateway closed -> must hit Node B's own SQLite cache.
	var borrowOut2 kongrpc.MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &borrowOut2); err != nil {
		t.Fatalf("Node B repeat offline cache hit failed: %v", err)
	}
	if !borrowOut2.Cached || borrowOut2.Translated != borrowOut1.Translated {
		t.Fatalf("expected Node B cached hit after Node A offline, got %+v", borrowOut2)
	}

	// 6. Restart Node A on the same StateDir with fake gateway closed -> SQLite cache survives restart,
	//    and cache.stats / cache.clear work as expected.
	srvA2, stopA2 := startTestServerAtDir(t, dirA, daemonctl.Config{})
	defer stopA2()
	cliA2 := connectDir(dirA)
	defer cliA2.Close(context.Background())

	sentAfterRestart, okAfterRestart, err := srvA2.translator.BeforeTurnSend(ctx, "sess-restart", "codex", prompt1, false)
	if err != nil || !okAfterRestart || sentAfterRestart != sent1 {
		t.Fatalf("expected BeforeTurnSend to hit persisted cache after restart, ok=%v sent=%q err=%v", okAfterRestart, sentAfterRestart, err)
	}
	var anAfterRestart kongrpc.MeshTranslateInvokeOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &anAfterRestart); err != nil {
		t.Fatalf("expected plugin.translation.translate to hit persisted cache after restart: %v", err)
	}
	if !anAfterRestart.Cached || anAfterRestart.Translated != anOut1.Translated {
		t.Fatalf("unexpected post-restart cached result: %+v", anAfterRestart)
	}

	var statsOut kongrpc.TranslationCacheStatsOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsOut); err != nil || statsOut.Entries == 0 {
		t.Fatalf("expected non-zero cache stats after restart, out=%+v err=%v", statsOut, err)
	}
	var clearOut kongrpc.TranslationCacheClearOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.clear", nil, &clearOut); err != nil || clearOut.Cleared != statsOut.Entries {
		t.Fatalf("expected cache clear to remove %d entries, out=%+v err=%v", statsOut.Entries, clearOut, err)
	}
	var statsAfterClear kongrpc.TranslationCacheStatsOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsAfterClear); err != nil || statsAfterClear.Entries != 0 {
		t.Fatalf("expected 0 entries after cache clear, out=%+v err=%v", statsAfterClear, err)
	}
}

func TestServerTranslationFailClosedQuotaPersistenceAndAttachOverlaySync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Mock Magpie returning HTTP 429 quota exhaustion on every chat/completions call.
	quotaMux := http.NewServeMux()
	quotaMux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "auto/deepseek-v4.1-flash"}},
		})
	})
	quotaMux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"message": "OpenCode Go usage limit reached"},
		})
	})
	quotaGW := httptest.NewServer(quotaMux)
	t.Cleanup(quotaGW.Close)

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu            sync.Mutex
		turnStartRaw  []string
		mockTransport *stubCodexTransport
	)
	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		tr := &stubCodexTransport{}
		mockTransport = tr
		tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/read":
				mu.Lock()
				started := len(turnStartRaw) > 0
				mu.Unlock()
				turns := []any{}
				if started {
					turns = []any{map[string]any{
						"id":     "turn-fc-1",
						"status": "completed",
						"items": []any{
							map[string]any{
								"id":   "item-fc-asst-1",
								"type": "agentMessage",
								"text": "I can help set up that recorder for you now.",
							},
						},
					}}
				}
				b, _ := json.Marshal(map[string]any{
					"thread": map[string]any{
						"id":            "thr-fail-closed-1",
						"projectId":     nil,
						"sessionId":     "ws-fail-closed",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         turns,
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "thread/start":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id":            "thr-fail-closed-1",
						"projectId":     nil,
						"sessionId":     "ws-fail-closed",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/start":
				mu.Lock()
				turnStartRaw = append(turnStartRaw, string(req.Params))
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-fc-1", "status": "inProgress", "items": []any{}},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "s.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})
	for time.Now().Before(time.Now().Add(3 * time.Second)) {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: resolved, AutoStart: false})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	mp := srv.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = quotaGW.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cli.Call(ctx, "agent.project.add", map[string]any{"root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createOut struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cli.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID}, &createOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sessID := createOut.Session.ID

	// 1. agent.turn.start and agent.turn.enqueue reject with ErrCodeTranslationFailed on HTTP 429 and send 0 turns to provider.
	rawPrompt := "1. 可以读取内存"
	_, startErr := cli.Call(ctx, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     rawPrompt,
	}, nil)
	var apiErr *kongproto.APIError
	if !errors.As(startErr, &apiErr) || apiErr.Code != kongproto.ErrCodeTranslationFailed || !strings.Contains(apiErr.Message, "429") {
		t.Fatalf("expected ErrCodeTranslationFailed with HTTP 429 detail from agent.turn.start, got %v", startErr)
	}
	_, enqueueErr := cli.Call(ctx, "agent.turn.enqueue", map[string]any{
		"session_id": sessID,
		"prompt":     rawPrompt,
	}, nil)
	var enqAPI *kongproto.APIError
	if !errors.As(enqueueErr, &enqAPI) || enqAPI.Code != kongproto.ErrCodeTranslationFailed {
		t.Fatalf("expected ErrCodeTranslationFailed from agent.turn.enqueue, got %v", enqueueErr)
	}
	mu.Lock()
	if len(turnStartRaw) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 provider turn/start requests on translation failure, got %v", turnStartRaw)
	}
	mu.Unlock()

	// 2. Explicit skip_translation=true allows raw Chinese through.
	if _, err := cli.Call(ctx, "agent.turn.start", map[string]any{
		"session_id":       sessID,
		"prompt":           rawPrompt,
		"skip_translation": true,
	}, nil); err != nil {
		t.Fatalf("expected skip_translation=true turn start to succeed: %v", err)
	}
	mu.Lock()
	if len(turnStartRaw) != 1 || !strings.Contains(turnStartRaw[0], rawPrompt) {
		mu.Unlock()
		t.Fatalf("expected raw Chinese sent with skip_translation=true, got %v", turnStartRaw)
	}
	mu.Unlock()

	// Emit completed assistant item + turn into mock Codex stream so server hydrates turn items cleanly.
	mockTransport.emitNotify(ctx, "item/completed", map[string]any{
		"threadId":      "thr-fail-closed-1",
		"turnId":        "turn-fc-1",
		"completedAtMs": int64(1700000001),
		"item": map[string]any{
			"type": "agentMessage",
			"id":   "item-fc-asst-1",
			"text": "I can help set up that recorder for you now.",
		},
	})
	mockTransport.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "thr-fail-closed-1",
		"turn":     map[string]any{"id": "turn-fc-1", "status": "completed", "durationMs": 420, "items": []any{}},
	})

	// 3. Failed assistant reply translation persists real error overlay to OverlayStore (survives hydrate).
	deadline := time.Now().Add(5 * time.Second)
	var persistedErrOv *agentproto.TurnItemOverlay
	for time.Now().Before(deadline) {
		items := []agentproto.TurnItem{{ID: "item-fc-asst-1", Kind: "assistant", Text: "I can help set up that recorder for you now."}}
		srv.overlays.HydrateTurnItems(sessID, items)
		if ov := items[0].ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil && ov.Status == "error" {
			persistedErrOv = ov.Clone()
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if persistedErrOv == nil || !strings.Contains(persistedErrOv.Error, "429") {
		t.Fatalf("expected persisted assistant error overlay carrying HTTP 429 detail, got %+v", persistedErrOv)
	}

	// 4. Re-attaching with hydrate=false, after_seq=0, and stale known_turns OverlayVersion=0
	// must bypass replay-only fast path and deliver the newer OverlayStore turns.
	afterZero := uint64(0)
	ovZero := int64(0)
	var attachOut agentproto.HydrateResult
	if _, err := cli.Call(ctx, "agent.session.attach", map[string]any{
		"session_id": sessID,
		"hydrate":    false,
		"after_seq":  afterZero,
		"known_turns": []agentproto.KnownTurnFingerprint{{
			TurnID:         "turn-fc-1",
			Status:         "completed",
			ItemCount:      1,
			OverlayVersion: &ovZero,
		}},
	}, &attachOut); err != nil {
		t.Fatalf("agent.session.attach with stale overlay version: %v", err)
	}
	if attachOut.Replayed || len(attachOut.Turns) == 0 {
		t.Fatalf("expected attach to hydrate turns when OverlayStore is newer than known_turns, got replayed=%v turns=%d", attachOut.Replayed, len(attachOut.Turns))
	}
	var foundOvOnAttach bool
	for _, trn := range attachOut.Turns {
		for _, it := range trn.Items {
			if it.ID == "item-fc-asst-1" && it.ExtensionOverlays != nil {
				if ov := it.ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil && ov.Status == "error" && strings.Contains(ov.Error, "429") {
					foundOvOnAttach = true
				}
			}
		}
	}
	if !foundOvOnAttach {
		t.Fatalf("expected attach response to carry persisted error overlay on item-fc-asst-1, got %+v", attachOut.Turns)
	}
}

func TestQueuedTurnsDeferTranslationUntilDispatchOrSteer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var (
		transCalls atomic.Int32
		failTrans  atomic.Bool
	)
	transGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "magpie-qwen-fast"}},
			})
		case "/v1/chat/completions":
			transCalls.Add(1)
			if failTrans.Load() {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"HTTP 429: usage limit reached"}}`))
				return
			}
			var req struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			lastUser := ""
			for _, m := range req.Messages {
				if m.Role == "user" {
					lastUser = m.Content
				}
			}
			translated := "Translated fallback."
			switch {
			case strings.Contains(lastUser, "排队第一条"):
				translated = "First queued task in English."
			case strings.Contains(lastUser, "排队第二条"):
				translated = "Second queued steer in English."
			case strings.Contains(lastUser, "排队失败测试"):
				translated = "Queued fail test in English."
			}
			payload, _ := json.Marshal(map[string]string{"text": translated})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"role": "assistant", "content": string(payload)}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(transGW.Close)

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var (
		mu            sync.Mutex
		turnStarts    []string
		turnSteers    []string
		turnSeq       int
		mockTransport *stubCodexTransport
	)
	mockFactory := func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
		tr := &stubCodexTransport{}
		mockTransport = tr
		tr.onSend = func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "account/read":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/start":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               repoDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id":            "thr-qtrans-1",
						"projectId":     nil,
						"sessionId":     "ws-qtrans",
						"cliVersion":    "0.169.0",
						"createdAt":     1700000000,
						"cwd":           repoDir,
						"modelProvider": "openai",
						"preview":       "",
						"source":        "exec",
						"status":        map[string]any{"type": "idle"},
						"turns":         []any{},
						"updatedAt":     1700000000,
						"ephemeral":     false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/start":
				mu.Lock()
				turnSeq++
				tid := "turn-qt-" + string(rune('0'+turnSeq))
				turnStarts = append(turnStarts, string(req.Params))
				mu.Unlock()
				turnObj := map[string]any{"id": tid, "status": "inProgress", "items": []any{}}
				b, _ := json.Marshal(map[string]any{"turn": turnObj})
				go func() {
					time.Sleep(5 * time.Millisecond)
					tr.emitNotify(context.Background(), "turn/started", map[string]any{
						"threadId": "thr-qtrans-1",
						"turn":     turnObj,
					})
				}()
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "turn/steer":
				mu.Lock()
				turnSteers = append(turnSteers, string(req.Params))
				mu.Unlock()
				var p struct {
					ExpectedTurnID string `json:"expectedTurnId"`
				}
				_ = json.Unmarshal(req.Params, &p)
				b, _ := json.Marshal(map[string]any{"turnId": p.ExpectedTurnID})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := daemonctl.ResolveConfig(daemonctl.Config{
		StateDir:   stateDir,
		SocketPath: filepath.Join(stateDir, "s.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		CodexTransportFactory: mockFactory,
	}))
	if err != nil {
		t.Fatal(err)
	}
	runCtx, stopRun := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		stopRun()
		<-errCh
	})
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		if _, statErr := os.Stat(resolved.SocketPath); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cli, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: resolved, AutoStart: false})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	mp := srv.MeshProfileSnapshot()
	mp.Translation.Enabled = true
	mp.Translation.DefaultEnabled = true
	if _, err := cli.Call(ctx, "config.mesh.set", kongproto.MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = transGW.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := cli.Call(ctx, "agent.project.add", map[string]any{"root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createOut struct {
		Session agentproto.Session `json:"session"`
	}
	if _, err := cli.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID}, &createOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sessID := createOut.Session.ID

	// Start an English bootstrap turn so the session is running with 0 translation calls so far.
	if _, err := cli.Call(ctx, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     "Bootstrap running turn",
	}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}
	if got := transCalls.Load(); got != 0 {
		t.Fatalf("expected 0 translation calls for English turn, got %d", got)
	}

	// 1. Enqueue two Chinese messages while running: zero translation calls, original Chinese preserved in queue.
	const qPrompt1 = "请执行排队第一条任务"
	const qPrompt2 = "请立即引导排队第二条"
	var enq1 agentproto.EnqueueTurnResult
	if _, err := cli.Call(ctx, "agent.turn.enqueue", map[string]any{
		"session_id": sessID,
		"prompt":     qPrompt1,
	}, &enq1); err != nil {
		t.Fatalf("enqueue #1: %v", err)
	}
	if enq1.Dispatched || enq1.Queued == nil || enq1.Queued.Prompt != qPrompt1 {
		t.Fatalf("expected #1 queued untranslated, got %+v", enq1)
	}
	var enq2 agentproto.EnqueueTurnResult
	if _, err := cli.Call(ctx, "agent.turn.enqueue", map[string]any{
		"session_id": sessID,
		"prompt":     qPrompt2,
	}, &enq2); err != nil {
		t.Fatalf("enqueue #2: %v", err)
	}
	if enq2.Dispatched || enq2.Queued == nil || enq2.Queued.Prompt != qPrompt2 {
		t.Fatalf("expected #2 queued untranslated, got %+v", enq2)
	}
	if got := transCalls.Load(); got != 0 {
		t.Fatalf("expected 0 translation calls while items remain queued, got %d", got)
	}

	// 2. Steer #2: translates right when steered, sends English to turn/steer, persists user overlay.
	var steerOut agentproto.SteerQueuedTurnResult
	if _, err := cli.Call(ctx, "agent.turn.queue.steer", map[string]any{
		"session_id": sessID,
		"queue_id":   enq2.Queued.ID,
	}, &steerOut); err != nil {
		t.Fatalf("agent.turn.queue.steer: %v", err)
	}
	if got := transCalls.Load(); got != 1 {
		t.Fatalf("expected 1 translation call after steering #2, got %d", got)
	}
	mu.Lock()
	gotSteers := append([]string(nil), turnSteers...)
	mu.Unlock()
	if len(gotSteers) != 1 || !strings.Contains(gotSteers[0], "Second queued steer in English.") {
		t.Fatalf("expected translated English sent to turn/steer, got %v", gotSteers)
	}
	steerItems := []agentproto.TurnItem{{ID: "u-steer", Kind: "user", Text: "Second queued steer in English."}}
	srv.overlays.HydrateTurnItems(sessID, steerItems)
	if ov := steerItems[0].ExtensionOverlays[kongrpc.TranslationPluginID]; ov == nil || ov.OriginalText != qPrompt2 {
		t.Fatalf("expected user_translation overlay for steered item, got %+v", ov)
	}

	// 3. Complete Turn 1 -> auto-drain of #1 translates at dispatch time and sends English to turn/start.
	mockTransport.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "thr-qtrans-1",
		"turn":     map[string]any{"id": "turn-qt-1", "status": "completed", "items": []any{}},
	})
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(turnStarts)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	gotStarts := append([]string(nil), turnStarts...)
	mu.Unlock()
	if len(gotStarts) != 2 || !strings.Contains(gotStarts[1], "First queued task in English.") {
		t.Fatalf("expected auto-drained #1 translated to English at dispatch, got %v", gotStarts)
	}
	if got := transCalls.Load(); got != 2 {
		t.Fatalf("expected 2 translation calls after auto-draining #1, got %d", got)
	}
	drainItems := []agentproto.TurnItem{{ID: "u-drain", Kind: "user", Text: "First queued task in English."}}
	srv.overlays.HydrateTurnItems(sessID, drainItems)
	if ov := drainItems[0].ExtensionOverlays[kongrpc.TranslationPluginID]; ov == nil || ov.OriginalText != qPrompt1 {
		t.Fatalf("expected user_translation overlay for drained item, got %+v", ov)
	}

	// 4. Fail-closed while running: enqueue still succeeds untranslated; steer and auto-drain fail closed
	//    and restore the original Chinese prompt back to the queue.
	failTrans.Store(true)
	const qPrompt3 = "排队失败测试保留原文"
	var enq3 agentproto.EnqueueTurnResult
	if _, err := cli.Call(ctx, "agent.turn.enqueue", map[string]any{
		"session_id": sessID,
		"prompt":     qPrompt3,
	}, &enq3); err != nil {
		t.Fatalf("enqueue while running should succeed even when translator is failing: %v", err)
	}
	if enq3.Queued == nil || enq3.Queued.Prompt != qPrompt3 {
		t.Fatalf("expected #3 queued with original Chinese, got %+v", enq3)
	}
	if got := transCalls.Load(); got != 2 {
		t.Fatalf("expected enqueue #3 not to invoke translator, calls=%d", got)
	}

	_, steerErr := cli.Call(ctx, "agent.turn.queue.steer", map[string]any{
		"session_id": sessID,
		"queue_id":   enq3.Queued.ID,
	}, nil)
	var apiErr *kongproto.APIError
	if !errors.As(steerErr, &apiErr) || apiErr.Code != kongproto.ErrCodeTranslationFailed {
		t.Fatalf("expected ErrCodeTranslationFailed when steering #3 with failing translator, got %v", steerErr)
	}
	if q := srv.agent.QueuedTurns(sessID); len(q) != 1 || q[0].Prompt != qPrompt3 {
		t.Fatalf("expected original Chinese #3 restored to queue after steer translation failure, got %+v", q)
	}

	// Complete Turn 2 -> auto-drain attempts translation, fails closed, sends 0 extra turns, and keeps #3 in queue.
	callsBeforeDrain := transCalls.Load()
	mockTransport.emitNotify(ctx, "turn/completed", map[string]any{
		"threadId": "thr-qtrans-1",
		"turn":     map[string]any{"id": "turn-qt-2", "status": "completed", "items": []any{}},
	})
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if transCalls.Load() > callsBeforeDrain {
			// Give drain failure handler a moment to restore the queue item.
			time.Sleep(50 * time.Millisecond)
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if transCalls.Load() <= callsBeforeDrain {
		t.Fatalf("expected auto-drain of #3 to attempt translation")
	}
	mu.Lock()
	finalStarts := len(turnStarts)
	mu.Unlock()
	if finalStarts != 2 {
		t.Fatalf("expected 0 extra provider turns when auto-drain translation fails, got %d starts", finalStarts)
	}
	if q := srv.agent.QueuedTurns(sessID); len(q) != 1 || q[0].Prompt != qPrompt3 {
		t.Fatalf("expected original Chinese #3 restored to queue after auto-drain translation failure, got %+v", q)
	}
}
