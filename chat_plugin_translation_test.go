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
