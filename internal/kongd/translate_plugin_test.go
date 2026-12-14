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
	"kong/internal/translate"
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

	magpieA := newFakeTranslationGateway(t, "magpie-qwen-fast")

	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
	srvB, dirB, _ := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})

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

	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.Plugin.Enabled = true
	ncA.Translation.Plugin.Configured = true
	ncA.Translation.Plugin.DefaultEnabled = true
	ncA.Translation.Plugin.LearningEnabled = true
	ncA.Translation.BaseURL = magpieA.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("configure local Magpie on A: %v", err)
	}

	// Verify plugin.translation.models & plugin.translation.test on Node A.
	var modelsOut kongrpc.TranslationModelsOutput
	if err := cliA.Call(ctx, "plugin.translation.models", nil, &modelsOut); err != nil {
		t.Fatalf("plugin.translation.models: %v", err)
	}
	if len(modelsOut.Models) != 1 || modelsOut.Models[0] != "magpie-qwen-fast" {
		t.Fatalf("unexpected models: %+v", modelsOut)
	}
	var testOut kongrpc.TranslationTestOutput
	if err := cliA.Call(ctx, "plugin.translation.test", nil, &testOut); err != nil || !testOut.OK {
		t.Fatalf("plugin.translation.test failed: out=%+v err=%v", testOut, err)
	}

	tokAforB, _, err := cliA.MintPairedClient(ctx, "Linux B")
	if err != nil {
		t.Fatalf("mint token on A: %v", err)
	}
	if _, err := cliB.CallRaw(ctx, "hosts.put", kongproto.HostsPutInput{
		Host: kongproto.HostRecord{
			ID:        "host:mac-a",
			Label:     "Mac A",
			Endpoints: []string{deviceEndpoint(cardA)},
			Card:      &cardA,
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-a")

	// Node A's per-device plugin settings must not replicate to Node B.
	ncBAfter := srvB.RedactedNodeConfig()
	if ncBAfter.Translation.Enabled || ncBAfter.Translation.BaseURL == magpieA.URL+"/v1" {
		t.Fatalf("Node B backend NodeConfig unexpectedly polluted by A: %+v", ncBAfter.Translation)
	}
	if ncBAfter.Translation.Plugin.Enabled {
		t.Fatalf("Node A's plugin enable leaked into Node B's NodeConfig: %+v", ncBAfter.Translation)
	}

	// Node B opts in on its own device and borrows A's backend for this turn.
	ncB := srvB.RedactedNodeConfig()
	ncB.Translation.Plugin.Enabled = true
	ncB.Translation.Plugin.Configured = true
	ncB.Translation.Plugin.DefaultEnabled = true
	ncB.Translation.Plugin.LearningEnabled = true
	ncB.Translation.AllowMeshBorrow = true
	if err := cliB.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncB}, nil); err != nil {
		t.Fatalf("enable translation plugin on B: %v", err)
	}

	sentEN, transformed, err := srvB.translator.BeforeTurnSend(ctx, "sess-b-1", "codex", "请帮我修复缓存失效问题", false)
	if err != nil || !transformed || !strings.Contains(sentEN, "cache invalidation") {
		t.Fatalf("expected mesh-borrowed zh->en translation on B, got transformed=%v sent=%q err=%v", transformed, sentEN, err)
	}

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

	deadline := time.Now().Add(5 * time.Second)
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

	srvA, stopA := startTestServerAtDir(t, dirA, linkedTestConfig(daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}}))
	cardA := waitLinkedCard(t, srvA)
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

	ncA := srvA.RedactedNodeConfig()
	ncA.Translation.Enabled = true
	ncA.Translation.Plugin.Enabled = true
	ncA.Translation.Plugin.Configured = true
	ncA.Translation.Plugin.DefaultEnabled = true
	ncA.Translation.Plugin.LearningEnabled = true
	ncA.Translation.BaseURL = gw.server.URL + "/v1"
	ncA.Translation.AllowMeshBorrow = true
	if err := cliA.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: ncA}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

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
	if err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:   "to_english",
		Text: prompt1,
	}, &selToEN); err != nil {
		t.Fatalf("selection to_english from cache: %v", err)
	}
	if !selToEN.Cached || selToEN.Translated != sent1 || gw.chatCalls.Load() != 1 {
		t.Fatalf("expected cached selection translation reusing BeforeTurnSend entry, got %+v calls=%d", selToEN, gw.chatCalls.Load())
	}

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

	enReply := "I fixed the cache invalidation bug and verified all tests pass."
	callsBeforeReply := gw.chatCalls.Load()
	var anOut1 kongrpc.MeshTranslateInvokeOutput
	if err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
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
	if err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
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
	if err := cliA.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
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
	if err := cliA.Call(ctx, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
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

	if err := cliA.Call(ctx, "plugin.translation.retranslate_item", kongrpc.TranslationRetranslateInput{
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

	gw.failNext.Store(true)
	failPrompt := "请不要缓存失败请求"
	if _, ok, fErr := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false); ok || fErr == nil {
		t.Fatalf("expected failed gateway call to fail closed without transforming, ok=%v err=%v", ok, fErr)
	}
	outRetry, okRetry, rErr := srvA.translator.BeforeTurnSend(ctx, "sess-fail", "codex", failPrompt, false)
	if rErr != nil || !okRetry || outRetry != "Do not cache failed requests." {
		t.Fatalf("expected retry after failure to succeed cleanly, ok=%v out=%q err=%v", okRetry, outRetry, rErr)
	}

	_, dirB, _ := startLinkedTestServer(t, daemonctl.Config{ExtraListeners: []string{"tcp://127.0.0.1:0"}})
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
			Endpoints: []string{deviceEndpoint(cardA)},
			Card:      &cardA,
			Token:     tokAforB,
		},
	}); err != nil {
		t.Fatalf("B hosts.put A: %v", err)
	}
	waitForMeshNodeOnline(t, ctx, cliB, "host:mac-cache-a")

	var borrowOut1 kongrpc.MeshTranslateInvokeOutput
	if err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &borrowOut1); err != nil {
		t.Fatalf("Node B first borrow: %v", err)
	}
	if !strings.Contains(borrowOut1.Translated, "缓存失效") {
		t.Fatalf("unexpected borrowed output on Node B: %+v", borrowOut1)
	}

	cliA.Close(context.Background())
	stopA()
	gw.server.Close()

	// Node B repeats the same request with A offline and gateway closed -> must hit Node B's own SQLite cache.
	var borrowOut2 kongrpc.MeshTranslateInvokeOutput
	if err := cliB.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:       "analyze_chinese",
		Text:     enReply,
		Learning: true,
	}, &borrowOut2); err != nil {
		t.Fatalf("Node B repeat offline cache hit failed: %v", err)
	}
	if !borrowOut2.Cached || borrowOut2.Translated != borrowOut1.Translated {
		t.Fatalf("expected Node B cached hit after Node A offline, got %+v", borrowOut2)
	}

	srvA2, stopA2 := startTestServerAtDir(t, dirA, daemonctl.Config{})
	defer stopA2()
	cliA2 := connectDir(dirA)
	defer cliA2.Close(context.Background())

	sentAfterRestart, okAfterRestart, err := srvA2.translator.BeforeTurnSend(ctx, "sess-restart", "codex", prompt1, false)
	if err != nil || !okAfterRestart || sentAfterRestart != sent1 {
		t.Fatalf("expected BeforeTurnSend to hit persisted cache after restart, ok=%v sent=%q err=%v", okAfterRestart, sentAfterRestart, err)
	}
	var anAfterRestart kongrpc.MeshTranslateInvokeOutput
	if err := cliA2.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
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
	if err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsOut); err != nil || statsOut.Entries == 0 {
		t.Fatalf("expected non-zero cache stats after restart, out=%+v err=%v", statsOut, err)
	}
	var clearOut kongrpc.TranslationCacheClearOutput
	if err := cliA2.Call(ctx, "plugin.translation.cache.clear", nil, &clearOut); err != nil || clearOut.Cleared != statsOut.Entries {
		t.Fatalf("expected cache clear to remove %d entries, out=%+v err=%v", statsOut.Entries, clearOut, err)
	}
	var statsAfterClear kongrpc.TranslationCacheStatsOutput
	if err := cliA2.Call(ctx, "plugin.translation.cache.stats", nil, &statsAfterClear); err != nil || statsAfterClear.Entries != 0 {
		t.Fatalf("expected 0 entries after cache clear, out=%+v err=%v", statsAfterClear, err)
	}
}

func TestServerTranslationFailClosedQuotaPersistenceAndAttachOverlaySync(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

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

	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.Plugin.Enabled = true
	nc.Translation.Plugin.Configured = true
	nc.Translation.Plugin.DefaultEnabled = true
	nc.Translation.BaseURL = quotaGW.URL + "/v1"
	if err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{Config: nc}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if err := cli.Call(ctx, "agent.project.add", map[string]any{"root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var createOut struct {
		Session agentproto.Session `json:"session"`
	}
	if err := cli.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID}, &createOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sessID := createOut.Session.ID

	rawPrompt := "1. 可以读取内存"
	startErr := cli.Call(ctx, "agent.turn.start", map[string]any{
		"session_id": sessID,
		"prompt":     rawPrompt,
	}, nil)
	var apiErr *kongproto.APIError
	if !errors.As(startErr, &apiErr) || apiErr.Code != kongproto.ErrCodeTranslationFailed || !strings.Contains(apiErr.Message, "429") {
		t.Fatalf("expected ErrCodeTranslationFailed with HTTP 429 detail from agent.turn.start, got %v", startErr)
	}
	enqueueErr := cli.Call(ctx, "agent.turn.enqueue", map[string]any{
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

	if err := cli.Call(ctx, "agent.turn.start", map[string]any{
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

	afterZero := uint64(0)
	ovZero := int64(0)
	var attachOut agentproto.HydrateResult
	if err := cli.Call(ctx, "agent.session.attach", map[string]any{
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

func TestRequestUserInputTranslationDedupAnsweredCarryoverAndCustomAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var (
		gwMu            sync.Mutex
		failNextGW      atomic.Bool
		seenSingleTexts []string
		seenBatchCounts []int
		seenEnPrompts   []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "test-tr-model"}}})
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if failNextGW.Swap(false) {
			http.Error(w, `{"error":"rate limited"}`, http.StatusTooManyRequests)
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
		sys, user := "", ""
		for _, m := range req.Messages {
			if m.Role == "system" {
				sys += m.Content
			}
			if m.Role == "user" {
				user = m.Content
			}
		}
		reply := `{"text":"Translated answer"}`
		switch {
		case strings.Contains(sys, `{"translations"`):
			openEnd := strings.IndexByte(user, '\n')
			closeStart := strings.LastIndexByte(user, '\n')
			var inputs []string
			if err := json.Unmarshal([]byte(user[openEnd+1:closeStart]), &inputs); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			gwMu.Lock()
			seenBatchCounts = append(seenBatchCounts, len(inputs))
			gwMu.Unlock()
			outs := make([]string, len(inputs))
			for i, src := range inputs {
				switch src {
				case "Execution policy":
					outs[i] = "执行策略"
				case "Should the assistant apply changes without asking?":
					outs[i] = "助手是否应在未询问时直接修改设置？"
				case "Only when I ask (Recommended)":
					outs[i] = "仅在我询问时（推荐）"
				case "Ask before editing":
					outs[i] = "修改前先向我确认"
				case "Yes, use judgment":
					outs[i] = "是的，自行判断"
				case "Token":
					outs[i] = "令牌"
				case "Enter API token":
					outs[i] = "输入 API 密钥"
				default:
					outs[i] = "译：" + src
				}
			}
			b, _ := json.Marshal(map[string]any{"translations": outs})
			reply = string(b)
		case strings.Contains(strings.ToLower(sys), "simplified chinese"):
			gwMu.Lock()
			seenSingleTexts = append(seenSingleTexts, user)
			gwMu.Unlock()
			b, _ := json.Marshal(map[string]string{"translation": "译：" + user})
			reply = string(b)
		default:
			gwMu.Lock()
			seenEnPrompts = append(seenEnPrompts, user)
			gwMu.Unlock()
			if strings.Contains(user, "仅在工作时间自动执行") {
				reply = `{"text":"Only apply automatically during work hours"}`
			} else if strings.Contains(user, "稍后再定") {
				reply = `{"text":"Decide later"}`
			}
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{"delta": map[string]any{"content": reply}}},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": reply}}},
		})
	})
	gwSrv := httptest.NewServer(mux)
	defer gwSrv.Close()

	repoDir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var (
		mu             sync.Mutex
		mockTransport  *stubCodexTransport
		submittedResps []json.RawMessage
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
				b, _ := json.Marshal(map[string]any{"thread": map[string]any{
					"id":            "thr-req-1",
					"projectId":     nil,
					"sessionId":     "ws-req-1",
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
				}})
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
						"id":            "thr-req-1",
						"projectId":     nil,
						"sessionId":     "ws-req-1",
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
				b, _ := json.Marshal(map[string]any{"turn": map[string]any{"id": "turn-req-1", "status": "inProgress", "items": []any{}}})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			default:
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
			}
		}
		return tr, "0.169.0", nil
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
	socketDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(socketDeadline) {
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

	nc := srv.RedactedNodeConfig()
	nc.Translation.Enabled = true
	nc.Translation.BaseURL = gwSrv.URL + "/v1"
	nc.Translation.Model = "test-tr-model"
	nc.Translation.APIKey = "sk-test-req"
	nc.Translation.Plugin.Enabled = true
	nc.Translation.Plugin.Configured = true
	nc.Translation.Plugin.DefaultEnabled = true
	nc.Translation.Plugin.LearningEnabled = false
	if err := cli.Call(ctx, "config.node.set", kongproto.NodeConfigSetInput{
		Config: nc,
	}, nil); err != nil {
		t.Fatalf("config.node.set: %v", err)
	}

	var projOut struct {
		Project agentproto.Project `json:"project"`
	}
	if err := cli.Call(ctx, "agent.project.add", map[string]any{"name": "reqproj", "root_path": repoDir}, &projOut); err != nil {
		t.Fatalf("agent.project.add: %v", err)
	}
	var sessOut struct {
		Session agentproto.Session `json:"session"`
	}
	if err := cli.Call(ctx, "agent.session.create", map[string]any{"project_id": projOut.Project.ID, "engine": "codex", "title": "Req"}, &sessOut); err != nil {
		t.Fatalf("agent.session.create: %v", err)
	}
	sessID := sessOut.Session.ID
	if err := cli.Call(ctx, "agent.turn.start", map[string]any{"session_id": sessID, "prompt": "Ask me"}, nil); err != nil {
		t.Fatalf("agent.turn.start: %v", err)
	}

	// Open a multi-question AskUserQuestion where option 2 duplicates its label in description and q2 is secret.
	go func() {
		resp, err := mockTransport.sendServerRequest(ctx, 201, "item/tool/requestUserInput", map[string]any{
			"isBlocking": true,
			"itemId":     "ask-item-1",
			"threadId":   "thr-req-1",
			"turnId":     "turn-req-1",
			"questions": []any{
				map[string]any{
					"id":       "q_policy",
					"header":   "Execution policy",
					"question": "Should the assistant apply changes without asking?",
					"isOther":  true,
					"options": []any{
						map[string]any{"label": "Only when I ask (Recommended)", "description": "Ask before editing"},
						map[string]any{"label": "Yes, use judgment", "description": "Yes, use judgment"},
					},
				},
				map[string]any{
					"id":       "q_secret",
					"header":   "Token",
					"question": "Enter API token",
					"isSecret": true,
				},
			},
		})
		if err == nil {
			mu.Lock()
			submittedResps = append(submittedResps, resp.Result)
			mu.Unlock()
		}
	}()

	var openReq agentproto.PendingRequest
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var attachRes agentproto.HydrateResult
		if err := cli.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessID, "hydrate": false}, &attachRes); err == nil {
			if len(attachRes.PendingRequests) == 1 {
				cand := attachRes.PendingRequests[0]
				if ov := cand.ExtensionOverlays[kongrpc.TranslationPluginID]; ov != nil && ov.Status == "ready" {
					openReq = cand
					break
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if openReq.ID == "" {
		t.Fatalf("timed out waiting for hydrated ready translation overlay on pending request")
	}
	ov := openReq.ExtensionOverlays[kongrpc.TranslationPluginID]
	if len(ov.Questions) != 2 || ov.Questions[0].Question != "助手是否应在未询问时直接修改设置？" ||
		ov.Questions[0].Options[0].Label != "仅在我询问时（推荐）" ||
		ov.Questions[0].Options[0].Description != "修改前先向我确认" ||
		ov.Questions[0].Options[1].Label != "是的，自行判断" ||
		ov.Questions[0].Options[1].Description != "" || // duplicate Description intentionally omitted
		ov.Questions[1].Header != "令牌" ||
		ov.Questions[1].Question != "输入 API 密钥" {
		t.Fatalf("unexpected request translation overlay: %+v", ov)
	}
	gwMu.Lock()
	if len(seenBatchCounts) != 1 || seenBatchCounts[0] != 7 {
		t.Fatalf("expected exactly 1 batch call with 7 unique segments, got %v", seenBatchCounts)
	}
	gwMu.Unlock()

	// Verify retranslate_request RPC returns cached overlay immediately without hitting gateway again.
	var reReqOv agentproto.TurnItemOverlay
	if err := cli.Call(ctx, "plugin.translation.retranslate_request", kongrpc.TranslationRetranslateRequestInput{
		SessionID: sessID,
		RequestID: openReq.ID,
	}, &reReqOv); err != nil {
		t.Fatalf("retranslate_request cached failed: %v", err)
	}
	if reReqOv.Status != "ready" || len(reReqOv.Questions) != 2 {
		t.Fatalf("unexpected retranslate_request cached output: %+v", reReqOv)
	}

	// Custom Chinese Other answer + Secret answer: first fail-closed on gateway 429 error.
	failNextGW.Store(true)
	err = cli.Call(ctx, "agent.request.respond", map[string]any{
		"session_id": sessID,
		"request_id": openReq.ID,
		"decision": agentproto.RequestDecision{
			Action: "accept",
			Answers: map[string][]string{
				"q_policy": {"仅在工作时间自动执行"},
				"q_secret": {"sk-never-translate-secret"},
			},
			HandlerAttribution: "user",
		},
	}, nil)
	var apiErr *kongproto.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != kongproto.ErrCodeTranslationFailed {
		t.Fatalf("expected ErrCodeTranslationFailed on custom Chinese answer error, got %v", err)
	}
	if len(srv.agent.PendingRequests(sessID)) != 1 {
		t.Fatal("expected failed answer translation to leave pending request open")
	}

	// Retry respond: must translate custom Chinese answer (zh->en), never send secret to gateway, and pass EN to Codex.
	if err := cli.Call(ctx, "agent.request.respond", map[string]any{
		"session_id": sessID,
		"request_id": openReq.ID,
		"decision": agentproto.RequestDecision{
			Action: "accept",
			Answers: map[string][]string{
				"q_policy": {"仅在工作时间自动执行"},
				"q_secret": {"sk-never-translate-secret"},
			},
			HandlerAttribution: "user",
		},
	}, nil); err != nil {
		t.Fatalf("agent.request.respond retry: %v", err)
	}

	gwMu.Lock()
	for _, p := range seenEnPrompts {
		if strings.Contains(p, "sk-never-translate-secret") {
			t.Fatalf("secret answer leaked to translation gateway: %q", p)
		}
	}
	gwMu.Unlock()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(submittedResps)
		mu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(submittedResps) != 1 || !strings.Contains(string(submittedResps[0]), "Only apply automatically during work hours") ||
		!strings.Contains(string(submittedResps[0]), "sk-never-translate-secret") {
		t.Fatalf("unexpected Codex tool response payload: %s", string(submittedResps[0]))
	}
	mu.Unlock()

	// Verify HydrateAnsweredInputs preserves BOTH question translations AND AnswerOriginals/AnswerTranslated.
	var hydOut agentproto.HydrateResult
	if err := cli.Call(ctx, "agent.session.attach", map[string]any{"session_id": sessID, "hydrate": true}, &hydOut); err != nil {
		t.Fatalf("hydrate after answer: %v", err)
	}
	if len(hydOut.AnsweredInputs) != 1 {
		t.Fatalf("expected 1 AnsweredInputRecord, got %d", len(hydOut.AnsweredInputs))
	}
	ansRec := hydOut.AnsweredInputs[0]
	ansOv := ansRec.ExtensionOverlays[kongrpc.TranslationPluginID]
	if ansOv == nil || len(ansOv.Questions) != 2 ||
		len(ansOv.AnswerOriginals["q_policy"]) != 1 || ansOv.AnswerOriginals["q_policy"][0] != "仅在工作时间自动执行" ||
		len(ansOv.AnswerTranslated["q_policy"]) != 1 || ansOv.AnswerTranslated["q_policy"][0] != "Only apply automatically during work hours" {
		t.Fatalf("expected merged request + answer translation overlay on AnsweredInput, got %+v", ansOv)
	}

	// Open second request and verify SkipTranslation bypasses custom answer translation & preset labels stay intact.
	req2ErrCh := make(chan error, 1)
	go func() {
		resp, err := mockTransport.sendServerRequest(ctx, 202, "item/tool/requestUserInput", map[string]any{
			"isBlocking": true,
			"itemId":     "ask-item-2",
			"threadId":   "thr-req-1",
			"turnId":     "turn-req-1",
			"questions": []any{
				map[string]any{
					"id":       "q_pick",
					"header":   "Choice",
					"question": "Should the assistant apply changes without asking?",
					"isOther":  true,
					"options": []any{
						map[string]any{"label": "Only when I ask (Recommended)", "description": "Ask before editing"},
					},
				},
			},
		})
		if err != nil {
			req2ErrCh <- err
			return
		}
		mu.Lock()
		submittedResps = append(submittedResps, resp.Result)
		mu.Unlock()
	}()
	deadline = time.Now().Add(3 * time.Second)
	var req2ID string
	for time.Now().Before(deadline) {
		select {
		case rErr := <-req2ErrCh:
			t.Fatalf("second request failed before opening: %v", rErr)
		default:
		}
		if reqs := srv.agent.PendingRequests(sessID); len(reqs) == 1 && reqs[0].ID != openReq.ID {
			req2ID = reqs[0].ID
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if req2ID == "" {
		t.Fatal("expected second request to open")
	}
	if err := cli.Call(ctx, "agent.request.respond", map[string]any{
		"session_id": sessID,
		"request_id": req2ID,
		"decision": agentproto.RequestDecision{
			Action:          "accept",
			Answers:         map[string][]string{"q_pick": {"稍后再定"}},
			SkipTranslation: true,
		},
	}, nil); err != nil {
		t.Fatalf("skip_translation request respond: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(submittedResps)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	if len(submittedResps) < 2 || !strings.Contains(string(submittedResps[1]), "稍后再定") {
		t.Fatalf("expected raw Chinese preserved on skip_translation, got %v", submittedResps)
	}
	mu.Unlock()

	// Verify MeshTranslateInvoke batch analyze_chinese RPC path works directly for mesh borrowing.
	var meshBatchOut kongrpc.MeshTranslateInvokeOutput
	if err := cli.Call(ctx, "plugin.translation.translate", kongrpc.MeshTranslateInvokeInput{
		Op:   "analyze_chinese",
		Text: "Yes, use judgment",
		Batch: []translate.BatchSegment{
			{Text: "Yes, use judgment"},
			{Text: "Only when I ask (Recommended)"},
		},
	}, &meshBatchOut); err != nil {
		t.Fatalf("batch analyze_chinese RPC: %v", err)
	}
	if len(meshBatchOut.BatchTranslated) != 2 || meshBatchOut.BatchTranslated[0] != "是的，自行判断" || meshBatchOut.BatchTranslated[1] != "仅在我询问时（推荐）" {
		t.Fatalf("unexpected mesh batch analyze_chinese output: %+v", meshBatchOut)
	}
}
