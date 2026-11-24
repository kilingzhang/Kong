package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
	"kong/internal/translate"
)

type fakeTranslationSecretStore struct {
	mu   sync.Mutex
	vals map[string][]byte
}

func (f *fakeTranslationSecretStore) Get(account string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vals == nil {
		return nil, mygo.ErrSecretNotFound
	}
	v, ok := f.vals[account]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return append([]byte(nil), v...), nil
}

func (f *fakeTranslationSecretStore) Set(account string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vals == nil {
		f.vals = make(map[string][]byte)
	}
	f.vals[account] = append([]byte(nil), value...)
	return nil
}

func (f *fakeTranslationSecretStore) Delete(account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.vals, account)
	return nil
}

func TestTranslationPluginScopePrecedenceAndZeroOverheadWhenDisabled(t *testing.T) {
	prefs := defaultPreferences()
	if prefs.Translation.Enabled {
		t.Fatal("expected translation plugin disabled by default")
	}
	if prefs.Translation.BaseURL != translate.DefaultBaseURL {
		t.Fatalf("expected default base URL %q, got %q", translate.DefaultBaseURL, prefs.Translation.BaseURL)
	}
	if prefs.Translation.Model != "" {
		t.Fatalf("expected empty default model (auto-load from /models), got %q", prefs.Translation.Model)
	}

	a := &app{prefs: prefs}
	// Master switch off => always false regardless of overrides.
	a.prefs.Translation.AgentOverrides = map[string]bool{agentsvc.EngineClaude: true}
	a.prefs.Translation.SessionOverrides = map[string]bool{"local/sess-1": true}
	if a.translationEnabledFor("sess-1", agentsvc.EngineClaude) {
		t.Fatal("master switch off must disable all sessions")
	}

	// Master switch on => Session > Agent > Global DefaultEnabled.
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.DefaultEnabled = true
	a.prefs.Translation.AgentOverrides = map[string]bool{
		agentsvc.EngineClaude: true,
		agentsvc.EngineCodex:  false,
	}
	a.prefs.Translation.SessionOverrides = map[string]bool{
		"local/sess-codex-on":  true,
		"local/sess-claude-off": false,
	}
	if !a.translationEnabledFor("sess-default-agy", agentsvc.EngineAntigravity) {
		t.Fatal("expected antigravity to inherit DefaultEnabled=true")
	}
	if a.translationEnabledFor("sess-codex-default", agentsvc.EngineCodex) {
		t.Fatal("expected codex to inherit AgentOverride=false")
	}
	if !a.translationEnabledFor("sess-codex-on", agentsvc.EngineCodex) {
		t.Fatal("expected session override=true to win over agent override=false")
	}
	if a.translationEnabledFor("sess-claude-off", agentsvc.EngineClaude) {
		t.Fatal("expected session override=false to win over agent override=true")
	}
}

func TestTranslationPluginKeychainSecretIsolation(t *testing.T) {
	tmp := t.TempDir()
	prefsPath := filepath.Join(tmp, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	fakeKC := &fakeTranslationSecretStore{}
	origStore := translationPluginSecrets
	translationPluginSecrets = fakeKC
	defer func() { translationPluginSecrets = origStore }()

	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true
	if err := a.persistTranslationAPIKey("sk-keychain-only-secret"); err != nil {
		t.Fatalf("persistTranslationAPIKey: %v", err)
	}
	if got, errText := a.readTranslationAPIKey(); errText != "" || got != "sk-keychain-only-secret" {
		t.Fatalf("readTranslationAPIKey got=(%q, %q)", got, errText)
	}
	if err := writePreferences(prefsPath, a.prefs); err != nil {
		t.Fatalf("writePreferences: %v", err)
	}
	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		t.Fatalf("read preferences.json: %v", err)
	}
	if strings.Contains(string(raw), "sk-keychain-only-secret") {
		t.Fatalf("API key must never be serialized into preferences.json: %s", string(raw))
	}
}

func TestTranslationPluginBeforeSendFailClosedAndAutoModel(t *testing.T) {
	var modelsHit bool
	var sentModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			modelsHit = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "first-auto-model"}, {"id": "second-model"}},
			})
		case "/v1/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sentModel = body.Model
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"text":"Fix the null check in main.go"}`}},
				},
			})
		}
	}))
	defer srv.Close()

	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = srv.URL + "/v1"
	a.prefs.Translation.Model = "" // Auto-select first model from /models
	a.translation.httpClient = srv.Client()

	res, err := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
		SessionID: "sess-1",
		Engine:    agentsvc.EngineClaude,
		Prompt:    "帮我修复 main.go 里的空指针检查",
	})
	if err != nil {
		t.Fatalf("runChatBeforeSendTranslation: %v", err)
	}
	if !modelsHit || sentModel != "first-auto-model" {
		t.Fatalf("expected auto-picked first model, modelsHit=%v sentModel=%q", modelsHit, sentModel)
	}
	if !res.Transformed || res.SentPrompt != "Fix the null check in main.go" {
		t.Fatalf("unexpected transform result: %+v", res)
	}
	if res.UserOverlay == nil || res.UserOverlay.OriginalText != "帮我修复 main.go 里的空指针检查" {
		t.Fatalf("expected original text preserved in UserOverlay, got %+v", res.UserOverlay)
	}
	if !strings.Contains(res.ExtraContext, "Use English") {
		t.Fatalf("expected English reply guidance in ExtraContext, got %q", res.ExtraContext)
	}

	// SkipTransform bypasses translation cleanly.
	skipRes, err := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
		SessionID:     "sess-1",
		Engine:        agentsvc.EngineClaude,
		Prompt:        "原文直接发",
		SkipTransform: true,
	})
	if err != nil || skipRes.Transformed || skipRes.SentPrompt != "原文直接发" {
		t.Fatalf("expected SkipTransform passthrough, res=%+v err=%v", skipRes, err)
	}

	// Gateway failure must return error (fail-closed).
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gateway down", http.StatusBadGateway)
	}))
	defer failSrv.Close()
	a.prefs.Translation.BaseURL = failSrv.URL + "/v1"
	a.prefs.Translation.Model = "explicit-model"
	a.translation.httpClient = failSrv.Client()
	if _, err := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
		SessionID: "sess-1",
		Engine:    agentsvc.EngineClaude,
		Prompt:    "这段中文不应被静默发出",
	}); err == nil {
		t.Fatal("expected fail-closed error when gateway fails")
	}
}

func TestTranslationPluginObserveReplySkipsThoughtAndPersistsOverlay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": `{"translation":"我已修复此问题。","phrases":[]}`}},
			},
		})
	}))
	defer srv.Close()

	var putMu sync.Mutex
	var putCalled bool
	var putItemID string

	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = srv.URL + "/v1"
	a.prefs.Translation.Model = "fast-model"
	a.translation.httpClient = srv.Client()
	a.translation.dispatchMain = func(fn func()) { fn() }
	a.translation.persistOverlayFn = func(_ context.Context, _ string, sessionID, itemID, _ string, ov agentsvc.TurnItemOverlay) {
		putMu.Lock()
		putCalled = true
		putItemID = itemID
		putMu.Unlock()
	}

	sv := a.agent.ensureSessionView("sess-obs")
	thought := &agentRenderItem{ID: "th-1", Kind: "thought", Text: "Let me think through this carefully.", Completed: true}
	asst := &agentRenderItem{ID: "asst-1", Kind: "assistant", Text: "I have fixed the issue by guarding the nil pointer.", Completed: true}
	sv.items = append(sv.items, thought, asst)
	sv.indexRenderItem(thought)
	sv.indexRenderItem(asst)

	a.observeCompletedTurnItemForTranslation("sess-obs", agentsvc.EngineClaude, sv, thought)
	if thought.ExtensionOverlays != nil && thought.ExtensionOverlays["translation"] != nil {
		t.Fatal("thought item must not be auto-translated")
	}

	a.observeCompletedTurnItemForTranslation("sess-obs", agentsvc.EngineClaude, sv, asst)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if asst.ExtensionOverlays != nil && asst.ExtensionOverlays["translation"] != nil && asst.ExtensionOverlays["translation"].Status == "ready" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	ov := asst.ExtensionOverlays["translation"]
	if ov == nil || ov.Status != "ready" || ov.Translated != "我已修复此问题。" {
		t.Fatalf("expected ready assistant overlay, got %+v", ov)
	}
	putMu.Lock()
	called, pid := putCalled, putItemID
	putMu.Unlock()
	if !called || pid != "asst-1" {
		t.Fatalf("expected persistOverlayFn called for asst-1, called=%v id=%q", called, pid)
	}

	// Verify incoming SessionEventExtensionOverlay merges onto item cleanly.
	a.applyAgentExtensionOverlayEvent(sv, agentsvc.SessionEvent{
		SessionID: "sess-obs",
		ItemID:    "asst-1",
		Type:      agentsvc.SessionEventExtensionOverlay,
		Overlay: &agentsvc.TurnItemOverlay{
			PluginID:   "translation",
			Kind:       "assistant_translation",
			Status:     "ready",
			Translated: "远端同步译文",
		},
	})
	if asst.ExtensionOverlays["translation"].Translated != "远端同步译文" {
		t.Fatalf("expected overlay event merge, got %+v", asst.ExtensionOverlays["translation"])
	}
}

func TestTranslationAutoModelCachedAcrossCalls(t *testing.T) {
	var modelsHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			modelsHits++
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "cached-model-1"}},
			})
		case "/v1/chat/completions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"content": `{"text":"Hello world"}`}},
				},
			})
		}
	}))
	defer srv.Close()

	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = srv.URL + "/v1"
	a.prefs.Translation.Model = ""
	a.translation.httpClient = srv.Client()

	for i := 0; i < 2; i++ {
		if _, err := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
			SessionID: "sess-cache",
			Engine:    agentsvc.EngineClaude,
			Prompt:    "你好世界",
		}); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}
	if modelsHits != 1 {
		t.Fatalf("expected /models to be fetched once and cached, got %d hits", modelsHits)
	}
}

func TestTranslationUserOverlayPersistsNonEmptyHashAndSurvivesHydrateAndCache(t *testing.T) {
	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true

	var gotHash string
	done := make(chan struct{}, 1)
	a.translation.persistOverlayFn = func(_ context.Context, _ string, _, _, contentHash string, _ agentsvc.TurnItemOverlay) {
		gotHash = contentHash
		select {
		case done <- struct{}{}:
		default:
		}
	}

	uOv := &agentsvc.TurnItemOverlay{
		PluginID:     translationPluginID,
		Kind:         "user_translation",
		Status:       "ready",
		OriginalText: "检查构建脚本",
		Translated:   "Check the build script",
		ProviderKey:  "pk-1",
	}
	a.recordPendingUserTranslation("sess-u1", "blk-1", "Check the build script", uOv, "")

	// Simulate optimistic user item creation + persistence helper.
	a.attachAndPersistPendingUserOverlay("sess-u1", "blk-1", "Check the build script", &agentRenderItem{
		ID: "opt-1", Kind: "user", Text: "Check the build script", optimistic: true,
	})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for persistOverlayFn")
	}
	if strings.TrimSpace(gotHash) == "" {
		t.Fatal("expected non-empty contentHash when persisting user_translation overlay without itemID")
	}

	// Verify renderItemToTurnItem preserves ExtensionOverlays for client disk cache.
	ri := &agentRenderItem{
		ID:   "u-1",
		Kind: "user",
		Text: "Check the build script",
		ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
			translationPluginID: uOv.Clone(),
		},
	}
	ti := renderItemToTurnItem(ri)
	if ti.ExtensionOverlays == nil || ti.ExtensionOverlays[translationPluginID] == nil || ti.ExtensionOverlays[translationPluginID].OriginalText != "检查构建脚本" {
		t.Fatalf("expected renderItemToTurnItem to preserve ExtensionOverlays, got %+v", ti.ExtensionOverlays)
	}

	// Verify reconcileAgentTurnCompletedItems preserves existing ExtensionOverlays when incoming item lacks them.
	sv := a.agent.ensureSessionView("sess-u1")
	sv.items = []*agentRenderItem{ri}
	sv.indexRenderItem(ri)
	a.reconcileAgentTurnCompletedItems(sv, agentsvc.SessionEvent{
		SessionID: "sess-u1",
		TurnID:    "t-1",
		Type:      "turn_completed",
		Status:    "completed",
		TurnItems: []agentsvc.TurnItem{
			{ID: "u-1", Kind: "user", Text: "Check the build script", Status: "completed"},
			{
				ID: "a-1", Kind: "assistant", Text: "Checked.", Status: "completed",
				ExtensionOverlays: map[string]*agentsvc.TurnItemOverlay{
					translationPluginID: {PluginID: translationPluginID, Kind: "assistant_translation", Status: "ready", Translated: "已检查。"},
				},
			},
		},
	})
	if ri.ExtensionOverlays == nil || ri.ExtensionOverlays[translationPluginID] == nil {
		t.Fatal("expected existing ExtensionOverlays to survive reconcileAgentTurnCompletedItems")
	}
	a1 := sv.lookupRenderItem("", "a-1")
	if a1 == nil || a1.ExtensionOverlays == nil || a1.ExtensionOverlays[translationPluginID] == nil || a1.ExtensionOverlays[translationPluginID].Translated != "已检查。" {
		t.Fatalf("expected new TurnItem ExtensionOverlays to be copied on reconcile, got %+v", a1)
	}
}

func TestTranslationBeforeSendSessionSwitchDiscardsStaleCompletion(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		http.Error(w, "gateway failed", http.StatusBadGateway)
	}))
	defer srv.Close()

	_, a, _, _, sessA, blkID := newM2AppHarness(t, nil)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = srv.URL + "/v1"
	a.prefs.Translation.Model = "m1"
	a.translation.httpClient = srv.Client()
	a.runtimeReady = true

	doneCh := make(chan struct{}, 1)
	a.translation.dispatchMain = func(fn func()) {
		fn()
		select {
		case doneCh <- struct{}{}:
		default:
		}
	}

	blk := a.ensureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)
	pv.draft = "会话A的中文消息"
	a.agentSubmitOrSteerMode(blkID, pv.draft, false)
	if !pv.transBusy {
		t.Fatal("expected transBusy=true while async translation is in flight")
	}

	// Switch pane to Session B before translation completes.
	a.switchBlockSessionWithDraftProject(blk, "sess-B-other", "")
	if pv.transBusy {
		t.Fatal("expected switchBlockSessionWithDraftProject to clear transBusy")
	}

	close(release)
	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stale translation callback")
	}
	if pv.transErr != "" || pv.transFailedDraft != "" {
		t.Fatalf("expected stale session A failure to be discarded after switch to session B, err=%q draft=%q", pv.transErr, pv.transFailedDraft)
	}
	_ = sessA
}

func TestTranslationMobileOutboxEnglishExtraContextAndFailClosed(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := &app{prefs: defaultPreferences()}
	a.agent.sessions = make(map[string]*agentSessionView)
	a.prefs.Translation.Enabled = true
	a.prefs.Translation.BaseURL = "http://127.0.0.1:1/v1"
	a.prefs.Translation.Model = "m1"

	// 1. English prompt still produces ExtraContext (EnglishReplyGuidance) without hitting gateway.
	res, err := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
		SessionID: "sess-mob-1",
		Engine:    agentsvc.EngineClaude,
		Prompt:    "Please check the logs",
	})
	if err != nil {
		t.Fatalf("expected English prompt to pass through without error, got %v", err)
	}
	if !strings.Contains(res.ExtraContext, "Use English") {
		t.Fatalf("expected EnglishReplyGuidance ExtraContext for English prompt, got %q", res.ExtraContext)
	}

	// 2. Chinese prompt against unreachable gateway returns translationSendError (NOT retryable net err).
	_, trErr := a.runChatBeforeSendTranslation(context.Background(), chatBeforeSendInput{
		SessionID: "sess-mob-1",
		Engine:    agentsvc.EngineClaude,
		Prompt:    "帮我检查日志",
	})
	if trErr == nil {
		t.Fatal("expected translation error on unreachable gateway")
	}
	if !isTranslationSendError(trErr) {
		t.Fatalf("expected translationSendError wrapper so mobile outbox marks Failed, got %T (%v)", trErr, trErr)
	}
}
