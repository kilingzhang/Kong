//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"io"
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

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/citation"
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
	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})

	tcpA := findTCPListenerEndpoint(t, srvA)
	connectLocal := func(dir string) *Client {
		cli, err := ConnectControl(ctx, ClientOptions{
			Config: Config{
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
	if _, err := cliA.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("enable mesh translation on A: %v", err)
	}
	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.BaseURL = magpieA.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("configure local Magpie on A: %v", err)
	}

	// Verify plugin.translation.models & plugin.translation.test on Node A.
	var modelsOut TranslationModelsOutput
	if _, err := cliA.Call(ctx, "plugin.translation.models", nil, &modelsOut); err != nil {
		t.Fatalf("plugin.translation.models: %v", err)
	}
	if len(modelsOut.Models) != 1 || modelsOut.Models[0] != "magpie-qwen-fast" {
		t.Fatalf("unexpected models: %+v", modelsOut)
	}
	var testOut TranslationTestOutput
	if _, err := cliA.Call(ctx, "plugin.translation.test", nil, &testOut); err != nil || !testOut.OK {
		t.Fatalf("plugin.translation.test failed: out=%+v err=%v", testOut, err)
	}

	// Pair Linux Node B -> Mac Node A so B can borrow A's local Magpie gateway.
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Linux B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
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
	sentEN, transformed := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", "请帮我修复缓存失效问题", false)
	if !transformed || !strings.Contains(sentEN, "cache invalidation") {
		t.Fatalf("expected mesh-borrowed zh->en translation on B, got transformed=%v sent=%q", transformed, sentEN)
	}

	// 2. Disconnect all clients from B (zero connected clients) and simulate a completed assistant reply on Node B:
	// server must still translate via mesh borrow and persist the ready overlay in Node B's OverlayStore!
	cliB.Close(ctx)
	srvB.translator.ObserveSessionEvent(agentsvc.SessionEvent{
		SessionID: "sess-b-1",
		ItemID:    "item-asst-1",
		Type:      "item_completed",
		Item: &agentsvc.TurnItem{
			ID:     "item-asst-1",
			Kind:   "assistant",
			Status: "completed",
			Text:   "I fixed the cache invalidation bug and verified all tests pass.",
		},
	})

	deadline = time.Now().Add(5 * time.Second)
	var gotOv agentsvc.TurnItemOverlay
	var found bool
	for time.Now().Before(deadline) {
		if srvB.overlays != nil {
			items := []agentsvc.TurnItem{{
				ID:   "item-asst-1",
				Kind: "assistant",
				Text: "I fixed the cache invalidation bug and verified all tests pass.",
			}}
			srvB.overlays.HydrateTurnItems("sess-b-1", items)
			if ov := items[0].ExtensionOverlays[TranslationPluginID]; ov != nil && ov.Status == "ready" {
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

	// 3. Graceful degradation when Node A is offline and Node B has no local service.
	srvA.Shutdown()
	time.Sleep(150 * time.Millisecond)
	orig := "请检查另一个模块"
	outPrompt, didTransform := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", orig, false)
	if didTransform || outPrompt != orig {
		t.Fatalf("expected graceful pass-through when no gateway online, got transformed=%v out=%q", didTransform, outPrompt)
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
		liveUserEvents []agentsvc.SessionEvent
		createDoneCh   = make(chan struct{})
	)
	mockFactory := func(context.Context) (*appserver.Process, string, error) {
		tr := &stubCodexTransport{}
		client := protocol.NewClient(tr)
		proc := appserver.NewProcessFromClient(client)
		tr.onSend = func(_ context.Context, req protocol.Request) (protocol.Response, error) {
			switch req.Method {
			case "account/read":
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"requiresOpenaiAuth":false}`)}, nil
			case "model/list":
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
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
				return protocol.Response{ID: req.ID, Result: b}, nil
			case "turn/start":
				mu.Lock()
				turnStartRaw = append(turnStartRaw, string(req.Params))
				mu.Unlock()
				b, _ := json.Marshal(map[string]any{
					"turn": map[string]any{"id": "turn-trans-1", "status": "inProgress", "items": []any{}},
				})
				go func() {
					<-createDoneCh
					userItem := &protocol.UserMessageThreadItem{
						ID: "user-item-1",
						Content: []protocol.UserInput{
							&protocol.TextUserInput{Text: "Please fix the cache invalidation bug."},
						},
					}
					tr.emitNotify(context.Background(), protocol.NotifyItemCompleted, map[string]any{
						"threadId":      "thr-trans-init-1",
						"turnId":        "turn-trans-1",
						"completedAtMs": int64(1700000001),
						"item":          userItem,
					})
					tr.emitNotify(context.Background(), protocol.NotifyTurnCompleted, map[string]any{
						"threadId": "thr-trans-init-1",
						"turn":     map[string]any{"id": "turn-trans-1", "status": "completed", "items": []any{}},
					})
				}()
				return protocol.Response{ID: req.ID, Result: b}, nil
			default:
				return protocol.Response{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return proc, "mock-codex", nil
	}

	stateDir := t.TempDir()
	resolved, err := ResolveConfig(Config{
		StateDir:            stateDir,
		SocketPath:          filepath.Join(stateDir, "trans.sock"),
		CodexProcessFactory: mockFactory,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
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

	cli, _, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "trans-init-test",
		AutoStart:   false,
		OnEvent: func(ev SequencedEvent) {
			switch ev.Type {
			case "agent_session_event":
				var sev agentsvc.SessionEvent
				if json.Unmarshal(ev.Data, &sev) == nil && sev.Item != nil && sev.Item.Kind == "user" {
					mu.Lock()
					liveUserEvents = append(liveUserEvents, sev)
					mu.Unlock()
				}
			case "agent_session_events_batch":
				var batch []agentsvc.SessionEvent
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
	if _, err := cli.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = magpie.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentsvc.Project `json:"project"`
	}
	if _, err := cli.Call(ctx, "agent.project.add", map[string]any{"root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}

	var createOut struct {
		Session     agentsvc.Session `json:"session"`
		TurnStarted bool             `json:"turn_started"`
		TurnID      string           `json:"turn_id"`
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
	var hydratedLiveOv *agentsvc.TurnItemOverlay
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, ev := range liveUserEvents {
			if ev.Item != nil && ev.Item.ExtensionOverlays != nil {
				if ov := ev.Item.ExtensionOverlays[TranslationPluginID]; ov != nil {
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
	srv, _, dir := startPhase1TestServer(t, Config{})
	cli, err := ConnectControl(ctx, ClientOptions{
		Config: Config{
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
	if _, err := cli.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = magpie.URL + "/v1"
	if _, err := cli.Call(ctx, "config.node.set", NodeConfigSetInput{Config: nc}, nil); err != nil {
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
	outPrompt, didTransform := srv.translator.BeforeTurnSend(ctx, "sess-cit-1", "claude", expandedPrompt, false)
	if !didTransform {
		t.Fatalf("expected BeforeTurnSend to transform citation+prose prompt")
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
	outCommentOnly, didTransformCommentOnly := srv.translator.BeforeTurnSend(ctx, "sess-cit-2", "claude", commentOnlyExpanded, false)
	if !didTransformCommentOnly {
		t.Fatalf("expected BeforeTurnSend to translate Chinese citation.comment even when outer body has no Chinese")
	}
	_, commentOnlyEntries, ok := citation.SplitProviderBlock(outCommentOnly)
	if !ok || len(commentOnlyEntries) != 1 || citation.Comment(commentOnlyEntries[0].Citation) != "What if the screen says manual import" {
		t.Fatalf("expected translated citation.comment in comment-only prompt, ok=%v entries=%+v", ok, commentOnlyEntries)
	}
	if commentOnlyEntries[0].Citation.Text != enCit.Text || commentOnlyEntries[0].Citation.Prefix != enCit.Prefix || commentOnlyEntries[0].Citation.Suffix != enCit.Suffix {
		t.Fatalf("expected English citation text/prefix/suffix preserved intact, got %+v", commentOnlyEntries[0].Citation)
	}

	// Case 3: Single-character Chinese prompt ("好") must also translate.
	oneCharOut, oneCharTransformed := srv.translator.BeforeTurnSend(ctx, "sess-cit-3", "claude", "好", false)
	if !oneCharTransformed || oneCharOut != "OK" {
		t.Fatalf("expected 1-char Chinese input to translate to OK, got transformed=%v out=%q", oneCharTransformed, oneCharOut)
	}

	// Case 4: Remote-qualified session override ("@<hostID>/<sid>") set from mobile/another gateway
	// must match on the execution host even when engine override (e.g. codex=false) is disabled.
	mpRemote := srv.MeshProfileSnapshot()
	mpRemote.Translation.DefaultEnabled = false
	mpRemote.Translation.AgentOverrides = map[string]bool{"codex": false}
	mpRemote.Translation.SessionOverrides = map[string]bool{"@" + srv.hostID + "/sess-remote-cit": true}
	if _, err := cli.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: mpRemote}, nil); err != nil {
		t.Fatalf("config.mesh.set remote session override: %v", err)
	}
	if !srv.translator.enabledFor("sess-remote-cit", "codex") {
		t.Fatalf("expected @hostID/sid SessionOverrides entry to enable translation for codex session")
	}
}

func TestMergeMeshProfilesPreservesConfiguredTranslationAgainstUnconfiguredPeer(t *testing.T) {
	local := DefaultMeshProfile()
	local.Revision = 12
	local.Translation.Enabled = true
	local.Translation.DefaultEnabled = false
	local.Translation.LearningEnabled = true
	local.Translation.AgentOverrides = map[string]bool{"claude": true, "codex": false}
	local.Translation.SessionOverrides = map[string]bool{"sess-177a0de1b7e511e5": true}

	// Peer has higher revision from unrelated window/theme edits, but never touched Translation.
	incoming := DefaultMeshProfile()
	incoming.Revision = 240
	incoming.Interface.FontSize = 16

	merged, changed := MergeMeshProfiles(local, incoming)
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
	merged2, _ := MergeMeshProfiles(merged, explicitOff)
	if merged2.Translation.Enabled {
		t.Fatal("expected explicit user disable (with populated AgentOverrides) to turn off Translation")
	}
}

func TestPluginTranslationTranslateLocalAndMeshBorrow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	magpieA := newFakeTranslationGateway(t, "magpie-qwen-fast")
	srvA, _, dirA := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)

	connectLocal := func(dir string) *Client {
		cli, err := ConnectControl(ctx, ClientOptions{
			Config: Config{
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
	if _, err := cliA.Call(ctx, "config.node.set", NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("config.node.set A: %v", err)
	}
	var testOut TranslationTestOutput
	if _, err := cliA.Call(ctx, "plugin.translation.test", nil, &testOut); err != nil || !testOut.OK {
		t.Fatalf("plugin.translation.test A: out=%+v err=%v", testOut, err)
	}
	if !srvA.RedactedNodeConfig().Translation.Enabled {
		t.Fatalf("expected successful plugin.translation.test to enable local translation backend on Node A")
	}

	// 2. With AllowMeshBorrow=false, Node A must STILL serve its own plugin.translation.translate,
	//    while mesh.translate.invoke continues refusing peer borrowing with 503.
	var localOut MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     "I fixed the cache invalidation bug.",
		Learning: true,
	}, &localOut); err != nil {
		t.Fatalf("plugin.translation.translate on Node A with AllowMeshBorrow=false failed: %v", err)
	}
	if !strings.Contains(localOut.Translated, "缓存失效") {
		t.Fatalf("unexpected local translation output: %+v", localOut)
	}
	if _, err := cliA.Call(ctx, "mesh.translate.invoke", MeshTranslateInvokeInput{
		Op:   "analyze_chinese",
		Text: "architecture",
	}, &localOut); err == nil || !strings.Contains(err.Error(), "does not offer mesh translation borrowing") {
		t.Fatalf("expected mesh.translate.invoke to keep rejecting when AllowMeshBorrow=false, got err=%v", err)
	}

	// 3. Node B (Enabled=false, no peers yet) must return a clear 503 unavailability error,
	//    not the misleading mesh borrowing refusal error.
	if _, err := cliB.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
		Op:   "analyze_chinese",
		Text: "architecture",
	}, &localOut); err == nil || !strings.Contains(err.Error(), "no translation backend available on this node or mesh") {
		t.Fatalf("expected clear unavailability error on unconfigured Node B, got err=%v", err)
	}

	// 4. Enable AllowMeshBorrow on Node A and pair Node B -> Node A:
	//    Node B's plugin.translation.translate must automatically borrow from Node A.
	ncA = srvA.RedactedNodeConfig()
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("enable AllowMeshBorrow on A: %v", err)
	}
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Node B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
			ID:        "host:mac-a",
			Label:     "Mac A",
			Endpoints: []string{tcpA},
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-a")

	var borrowedOut MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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
	if !tp.emitFlightOverlay(flight, "sess", "item", agentsvc.TurnItemOverlay{Status: "translating"}) {
		t.Fatal("expected a live flight to emit progress frames")
	}

	if !tp.CancelAssistantItem("sess", "item") {
		t.Fatal("expected cancel to find the live flight")
	}
	if !canceled {
		t.Fatal("expected cancel to invoke the flight context cancel func")
	}
	if tp.emitFlightOverlay(flight, "sess", "item", agentsvc.TurnItemOverlay{Status: "translating"}) {
		t.Fatal("canceled flight must not publish progress frames")
	}
	if tp.finishFlight(flight, "sess", "item", "hash", agentsvc.TurnItemOverlay{Status: "ready"}) {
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

func startTestServerAtDir(t *testing.T, dir string, extra Config) (*Server, func()) {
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

	srvA, stopA := startTestServerAtDir(t, dirA, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	tcpA := findTCPListenerEndpoint(t, srvA)
	connectDir := func(dir string) *Client {
		cli, cErr := ConnectControl(ctx, ClientOptions{
			Config: Config{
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
	if _, err := cliA.Call(ctx, "config.mesh.set", MeshProfileSetInput{Profile: mp}, nil); err != nil {
		t.Fatalf("config.mesh.set: %v", err)
	}
	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.BaseURL = gw.server.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if _, err := cliA.Call(ctx, "config.node.set", NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	// 1. BeforeTurnSend caches single prompt; second BeforeTurnSend + selection RPC reuse it with 0 LLM calls.
	prompt1 := "请帮我修复缓存失效问题"
	sent1, ok1 := srvA.translator.BeforeTurnSend(ctx, "sess-cache-1", "codex", prompt1, false)
	if !ok1 || !strings.Contains(sent1, "cache invalidation") {
		t.Fatalf("first BeforeTurnSend failed: ok=%v sent=%q", ok1, sent1)
	}
	if got := gw.chatCalls.Load(); got != 1 {
		t.Fatalf("expected 1 gateway chat call after first prompt, got %d", got)
	}
	sent2, ok2 := srvA.translator.BeforeTurnSend(ctx, "sess-cache-2", "codex", prompt1, false)
	if !ok2 || sent2 != sent1 {
		t.Fatalf("second BeforeTurnSend mismatch: ok=%v sent=%q", ok2, sent2)
	}
	if got := gw.chatCalls.Load(); got != 1 {
		t.Fatalf("expected 0 extra gateway calls on repeated BeforeTurnSend, got %d", got)
	}
	var selToEN MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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
	outCit1, okCit1 := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c1", "claude", citPrompt1, false)
	if !okCit1 || !strings.Contains(outCit1, "The user guide says") {
		t.Fatalf("first citation prompt failed: ok=%v out=%q", okCit1, outCit1)
	}
	callsAfterCit1 := gw.chatCalls.Load()
	outCit2, okCit2 := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c2", "claude", citPrompt1, false)
	if !okCit2 || outCit2 != outCit1 || gw.chatCalls.Load() != callsAfterCit1 {
		t.Fatalf("expected identical citation prompt to hit cache with 0 LLM calls, calls=%d->%d", callsAfterCit1, gw.chatCalls.Load())
	}

	// Re-quoting the same Chinese excerpt with a brand-new comment reuses the cached quote translation.
	newComment := "新追问评论"
	citReused := cit
	citReused.Comment = &newComment
	citPromptNewComment := citation.ExpandForProvider("[Assistant quote](" + citation.FormatHref(citReused) + ")")
	outCitNew, okCitNew := srvA.translator.BeforeTurnSend(ctx, "sess-cit-c3", "claude", citPromptNewComment, false)
	if !okCitNew {
		t.Fatal("expected citation prompt with cached quote and new comment to succeed")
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
	var anOut1 MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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

	var anOut2 MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &anOut2); err != nil {
		t.Fatalf("analyze_chinese call 2: %v", err)
	}
	if !anOut2.Cached || anOut2.Translated != anOut1.Translated || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected learning=true cache hit, out=%+v calls=%d", anOut2, gw.chatCalls.Load())
	}

	var anOutNoLearn MeshTranslateInvokeOutput
	if _, err := cliA.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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
	var retrOv agentsvc.TurnItemOverlay
	if _, err := cliA.Call(ctx, "plugin.translation.retranslate_item", TranslationRetranslateInput{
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
	srvA.translator.ObserveSessionEvent(agentsvc.SessionEvent{
		SessionID: "sess-cache-2",
		ItemID:    "item-cache-2",
		Type:      "item_completed",
		Item: &agentsvc.TurnItem{
			ID:     "item-cache-2",
			Kind:   "assistant",
			Status: "completed",
			Text:   enReply,
		},
	})
	itemsObs := []agentsvc.TurnItem{{ID: "item-cache-2", Kind: "assistant", Text: enReply}}
	srvA.overlays.HydrateTurnItems("sess-cache-2", itemsObs)
	if ov := itemsObs[0].ExtensionOverlays[TranslationPluginID]; ov == nil || ov.Status != "ready" || gw.chatCalls.Load() != callsBeforeReply+1 {
		t.Fatalf("expected ObserveSessionEvent to hydrate from cache with 0 LLM calls, ov=%+v calls=%d", ov, gw.chatCalls.Load())
	}

	// retranslate_item with Force=true bypasses cache and calls gateway again.
	if _, err := cliA.Call(ctx, "plugin.translation.retranslate_item", TranslationRetranslateInput{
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

	// 4. Failed gateway calls must never be cached.
	gw.failNext.Store(true)
	failPrompt := "请不要缓存失败请求"
	if _, ok := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false); ok {
		t.Fatal("expected failed gateway call to degrade gracefully without transforming")
	}
	outRetry, okRetry := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false)
	if !okRetry || outRetry != "Do not cache failed requests." {
		t.Fatalf("expected retry after failure to succeed cleanly, ok=%v out=%q", okRetry, outRetry)
	}

	// 5. Mesh borrow caches locally on Node B so B works even after Node A stops.
	_, _, dirB := startPhase1TestServer(t, Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	cliB := connectDir(dirB)
	t.Cleanup(func() { cliB.Close(context.Background()) })
	tokAforB, _, err := cliA.MintPairedClient(ctx, "Node B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", HostsPutInput{
		Host: HostRecord{
			ID:        "host:mac-cache-a",
			Label:     "Mac A",
			Endpoints: []string{tcpA},
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-cache-a")

	var borrowOut1 MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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
	var borrowOut2 MeshTranslateInvokeOutput
	if _, err := cliB.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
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
	srvA2, stopA2 := startTestServerAtDir(t, dirA, Config{})
	defer stopA2()
	cliA2 := connectDir(dirA)
	defer cliA2.Close(context.Background())

	sentAfterRestart, okAfterRestart := srvA2.translator.BeforeTurnSend(ctx, "sess-restart", "codex", prompt1, false)
	if !okAfterRestart || sentAfterRestart != sent1 {
		t.Fatalf("expected BeforeTurnSend to hit persisted cache after restart, ok=%v sent=%q", okAfterRestart, sentAfterRestart)
	}
	var anAfterRestart MeshTranslateInvokeOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.translate", MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &anAfterRestart); err != nil {
		t.Fatalf("expected plugin.translation.translate to hit persisted cache after restart: %v", err)
	}
	if !anAfterRestart.Cached || anAfterRestart.Translated != anOut1.Translated {
		t.Fatalf("unexpected post-restart cached result: %+v", anAfterRestart)
	}

	var statsOut TranslationCacheStatsOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsOut); err != nil || statsOut.Entries == 0 {
		t.Fatalf("expected non-zero cache stats after restart, out=%+v err=%v", statsOut, err)
	}
	var clearOut TranslationCacheClearOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.clear", nil, &clearOut); err != nil || clearOut.Cleared != statsOut.Entries {
		t.Fatalf("expected cache clear to remove %d entries, out=%+v err=%v", statsOut.Entries, clearOut, err)
	}
	var statsAfterClear TranslationCacheStatsOutput
	if _, err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsAfterClear); err != nil || statsAfterClear.Entries != 0 {
		t.Fatalf("expected 0 entries after cache clear, out=%+v err=%v", statsAfterClear, err)
	}
}
